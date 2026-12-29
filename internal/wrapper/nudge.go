package wrapper

// The nudges: texts of the Agent that the wrapper types into the session when they are due.

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/szymonrychu/any-agents-session-operator/internal/events"
	"github.com/szymonrychu/any-agents-session-operator/internal/session"
	"github.com/szymonrychu/any-agents-session-operator/internal/wrapperclient"
)

const defaultNudgeEvery = time.Minute

// facts is what the conditions of a nudge are held against.
type facts struct {
	tokens int           // in the context of the main agent; 0 while unknown
	idle   time.Duration // since the agent did work; 0 while it does
	// toolWait is how long the oldest open tool call of the main agent has run; 0 without one.
	toolWait time.Duration
	// told is what the operator told last; 0 while unknown.
	told wrapperclient.Usage
}

// holds reports whether every condition n names holds.
func holds(n wrapperclient.Nudge, f facts) bool {
	percent := f.told.FiveHourPercent
	if n.Window == wrapperclient.WindowSevenDay {
		percent = f.told.SevenDayPercent
	}
	return (n.ContextLimit == 0 || f.tokens > n.ContextLimit) &&
		(n.InactivityTime == 0 || f.idle >= n.InactivityTime) &&
		(n.ToolWaitTime == 0 || f.toolWait >= n.ToolWaitTime) &&
		(n.SessionTokenUsage == 0 || f.told.SessionTokens >= n.SessionTokenUsage) &&
		(n.AuthTokenUsage == 0 || percent >= float64(n.AuthTokenUsage)) &&
		(n.AuthMonthlyCost == 0 || f.told.MonthlyCostUSD >= n.AuthMonthlyCost)
}

// decide returns the nudges that are due, and which of those said before still hold: the others
// may be said again.
func decide(nudges []wrapperclient.Nudge, f facts, said map[string]bool) (due []wrapperclient.Nudge, still map[string]bool) {
	still = map[string]bool{}
	for _, n := range nudges {
		switch {
		case !holds(n, f):
		case said[n.Name]:
			still[n.Name] = true
		default:
			due = append(due, n)
		}
	}
	return due, still
}

type nudgeState struct {
	said        map[string]bool // by name
	saidAt      map[string]time.Time
	compactions int
}

func (r *Runtime) nudges(stop <-chan struct{}) {
	every := r.cfg.NudgeEvery
	if every <= 0 {
		every = defaultNudgeEvery
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	state := nudgeState{saidAt: map[string]time.Time{}}
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			r.nudge(&state)
		}
	}
}

// postUsage takes the figures of the operator. It is no activity.
func (r *Runtime) postUsage(w http.ResponseWriter, req *http.Request) {
	var told wrapperclient.Usage
	if !decode(w, req, &told) {
		return
	}
	r.mu.Lock()
	r.told = told
	r.mu.Unlock()
	reply(w, http.StatusOK, map[string]string{})
}

// nudge types the nudges that are due, if any, as one message. A queued message goes first; a
// nudge that could not be typed is not spent.
func (r *Runtime) nudge(state *nudgeState) {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	r.mu.Lock()
	if r.sess == nil || !r.ready || r.exiting || r.wish != nil || r.inflight > 0 || !closed(r.booted) {
		r.mu.Unlock()
		return
	}
	sess, rested, nudgeTurn, told := r.sess, r.rested, r.nudgeTurn, r.told
	r.mu.Unlock()
	tokens, compactions, running, calling, ok := sess.NudgeState()
	if compactions != state.compactions {
		state.compactions = compactions
		// The context started anew. A nudge without a limit stays said: it would else follow
		// every compaction it asked for.
		for _, n := range r.cfg.Nudges {
			if n.ContextLimit > 0 {
				delete(state.said, n.Name)
			}
		}
	}
	if !ok {
		return
	}
	// Work since a nudge was said ended its inactivity, and a call begun since then says that the
	// one it was said in is over: both also when no check has seen it.
	for _, n := range r.cfg.Nudges {
		if n.InactivityTime > 0 && rested.After(state.saidAt[n.Name]) ||
			n.ToolWaitTime > 0 && calling.After(state.saidAt[n.Name]) {
			delete(state.said, n.Name)
		}
	}
	// A turn that is only a nudge's, or its /compact, is no work.
	idle := time.Since(rested)
	if running && !nudgeTurn {
		idle = 0
	}
	var toolWait time.Duration
	if !calling.IsZero() {
		toolWait = time.Since(calling)
	}
	due, still := decide(r.cfg.Nudges, facts{tokens, idle, toolWait, told}, state.said)
	state.said = still
	if len(due) == 0 {
		return
	}
	texts, names := make([]string, len(due)), make([]string, len(due))
	for i, n := range due {
		texts[i], names[i] = n.Text, n.Name
	}
	r.mu.Lock()
	// Checked again: the end may have been asked for meanwhile.
	if r.exiting || r.wish != nil {
		r.mu.Unlock()
		return
	}
	before := r.activity
	if !running {
		r.nudgeTurn = true // before the events of the turn it starts
	}
	var mine *time.Time
	if !running && r.quiet == nil {
		mine = &before
		r.quiet = mine
	}
	r.mu.Unlock()
	id := events.NudgeMessageID + newUUID()
	at := time.Now()
	d, err := sess.DeliverRef(id, strings.Join(texts, "\n\n"), session.LaneRegular)
	r.mu.Lock()
	switch {
	case running:
	case err != nil || !d.NewTurn:
		r.nudgeTurn = false // nothing typed, or typed into a turn that is work of its own
	}
	switch {
	case mine != nil && r.quiet == mine && (err != nil || !d.NewTurn):
		r.quiet = nil // nothing typed, or typed into a turn that is work of its own
	case running && err == nil && d.NewTurn && r.quiet == nil:
		r.quiet = &before // the turn ended meanwhile
	}
	r.mu.Unlock()
	if err != nil {
		slog.Warn("the nudge was not typed", "nudges", names, "err", err)
		return
	}
	if d.MessageID != "" {
		r.messageIDs[d.MessageID] = id
	}
	for _, name := range names {
		state.said[name], state.saidAt[name] = true, at
		r.broker.publish(events.Event{Type: events.SessionNudged, Name: name, ContextTokens: tokens, TurnID: d.TurnID})
	}
}
