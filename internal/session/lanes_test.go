package session

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/szymonrychu/any-agents-session-operator/internal/events"
)

func TestRegularMessageIsDeliveredAtNextToolBoundaryInsideTheTurn(t *testing.T) {
	h := newHarness(t, scenario("", turnOf("work", false, 0,
		`{"tool": "Bash", "input": {"command": "ls"}, "result": "a b", "sleep": 0.6}`, `{"text": "all done"}`)))
	h.start()
	turnID := h.submit("do some work")
	h.wait("tool call", ofType(events.AgentToolUse))
	d, err := h.sess.Deliver("also count them", LaneRegular)
	if err != nil || d.NewTurn || d.TurnID != turnID || d.MessageID == "" {
		t.Fatalf("delivery = %+v err %v", d, err)
	}
	delivered := h.wait("delivered", ofType(events.MessageDelivered))
	done := h.wait("completed", ofType(events.TurnCompleted))
	if delivered.MessageID != d.MessageID || delivered.TurnID != turnID || done.TurnID != turnID || done.Text != "all done" {
		t.Fatalf("delivered %+v done %+v", delivered, done)
	}
	if h.events.index(events.MessageDelivered) > h.events.index(events.TurnCompleted) {
		t.Fatalf("order = %v", h.events.types())
	}
	if h.events.count(events.MessageDropped) != 0 {
		t.Fatal("a delivered message must not be dropped")
	}
	in := h.inputs()
	want := "\x1b[200~also count them\n\n<!-- aaso message: " + d.MessageID + " -->\x1b[201~"
	if countInputs(in, want) != 1 || countInputs(in, "\x1b[13;5u") != 0 {
		t.Fatalf("inputs = %q", in)
	}
}

func TestInterruptLaneUsesCtrlEnterAndDeliversWithoutWaiting(t *testing.T) {
	h := newHarness(t, scenario("", turnOf("work", false, 0,
		`{"tool": "Bash", "input": {"command": "sleep"}, "result": "slept", "sleep": 2.5}`, `{"text": "all done"}`)))
	h.start()
	h.submit("do some work")
	h.wait("tool call", ofType(events.AgentToolUse))
	_, err := h.sess.Deliver("stop and look at this", LaneInterrupt)
	if err != nil {
		t.Fatal(err)
	}
	h.wait("delivered", ofType(events.MessageDelivered))
	if h.events.count(events.AgentToolResult) != 0 {
		t.Fatalf("the message arrived only at the tool boundary: %v", h.events.types())
	}
	if countInputs(h.inputs(), "\x1b[13;5u") != 1 {
		t.Fatalf("inputs = %q", h.inputs())
	}
	h.wait("completed", ofType(events.TurnCompleted))
}

func TestDialogRefusesDelivery(t *testing.T) {
	h := newHarness(t, scenario("", turnOf("ask", false, 0,
		`{"tool": "Bash", "input": {"command": "x"}, "result": "ok", "permission": true}`, `{"text": "after"}`)))
	h.start()
	h.submit("ask me first")
	deadline := time.Now().Add(10 * time.Second)
	for !h.dialogOpen() {
		if time.Now().After(deadline) {
			t.Fatalf("the dialog never opened; screen: %s", h.sess.Tail(300))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := h.sess.Deliver("sneak in", LaneRegular); !errors.Is(err, ErrDialogOpen) {
		t.Fatalf("err = %v", err)
	}
	if _, err := h.sess.Deliver("sneak in", LaneInterrupt); !errors.Is(err, ErrDialogOpen) {
		t.Fatalf("interrupt lane err = %v", err)
	}
	for _, in := range h.inputs() {
		if strings.Contains(in, "sneak in") {
			t.Fatalf("text was typed into a dialog: %q", in)
		}
	}
	// ESC at the permission prompt interrupts the tool use and the turn.
	if err := h.sess.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.wait("interrupted", ofType(events.TurnInterrupted))
	h.waitState(StateReady)
}

func TestMessageLeftAtTurnEndRunsAsANewTurn(t *testing.T) {
	h := newHarness(t, scenario("", turnOf("quiet", false, 0, `{"sleep": 3}`, `{"text": "the end"}`)))
	h.start()
	turnID := h.submit("a quiet one")
	h.wait("turn started", ofType(events.TurnStarted))
	d, err := h.sess.Deliver("runs next", LaneRegular)
	if err != nil {
		t.Fatal(err)
	}
	delivered := h.wait("delivered", ofType(events.MessageDelivered))
	if delivered.MessageID != d.MessageID || !delivered.NewTurn || delivered.TurnID == turnID || delivered.TurnID == "" {
		t.Fatalf("delivered %+v, first turn %s", delivered, turnID)
	}
	second := h.wait("second turn", func(e Event) bool { return e.Type == events.TurnStarted && e.TurnID == delivered.TurnID })
	// The text of a turn is in user.message: turn.started carries only a slash command.
	h.wait("its text", func(e Event) bool { return e.Type == events.UserMessage && strings.Contains(e.Text, "runs next") })
	if second.Text != "" {
		t.Fatalf("started %+v", second)
	}
	done := h.wait("second completed", func(e Event) bool { return e.Type == events.TurnCompleted && e.TurnID == delivered.TurnID })
	if !strings.HasPrefix(done.Text, "echo: runs next") {
		t.Fatalf("done %+v", done)
	}
	first := h.wait("first completed", func(e Event) bool { return e.Type == events.TurnCompleted && e.TurnID == turnID })
	if first.Text != "the end" || h.events.count(events.MessageDropped) != 0 {
		t.Fatalf("first %+v, events %v", first, h.events.types())
	}
	h.waitState(StateReady)
}

func TestMessageOfAnEarlierTurnIsDroppedWhenALaterTurnEnds(t *testing.T) {
	h := newHarness(t, scenario("", `{"match": "slow", "drop_queue": true, "steps": [{"sleep": 30}]}`))
	h.start()
	turnID := h.submit("slow one")
	h.wait("turn started", ofType(events.TurnStarted))
	d, err := h.sess.Deliver("lost with the interrupt", LaneRegular)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.sess.Interrupt(context.Background()); err != nil { // the fake drops its queue
		t.Fatal(err)
	}
	h.wait("interrupted", ofType(events.TurnInterrupted))
	if h.events.count(events.MessageDropped) != 0 {
		t.Fatal("the ended turn's message is kept until a later turn ends")
	}
	h.submit("another")
	h.wait("completed", ofType(events.TurnCompleted))
	dropped := h.wait("dropped", ofType(events.MessageDropped))
	if dropped.MessageID != d.MessageID || dropped.Reason != "not_delivered" || dropped.TurnID != turnID {
		t.Fatalf("dropped %+v", dropped)
	}
	if h.events.count(events.MessageDelivered) != 0 {
		t.Fatal("not delivered")
	}
}

// A message typed as the turn ends, which claude never takes: with no later turn to show that it
// is gone, it is given up so that it can be sent again.
func TestMessageClaudeNeverTookIsDroppedOnAnIdleSession(t *testing.T) {
	h := newHarness(t, scenario("", `{"match": "quiet", "drop_queue": true, "steps": [{"sleep": 1}, {"text": "the end"}]}`),
		func(c *Config) { c.Timings.QueuedWait = time.Second })
	h.start()
	turnID := h.submit("a quiet one")
	h.wait("turn started", ofType(events.TurnStarted))
	d, err := h.sess.Deliver("too late for this turn", LaneRegular)
	if err != nil {
		t.Fatal(err)
	}
	h.wait("completed", ofType(events.TurnCompleted))
	dropped := h.wait("dropped", ofType(events.MessageDropped))
	if dropped.MessageID != d.MessageID || dropped.Reason != "not_delivered" || dropped.TurnID != turnID {
		t.Fatalf("dropped %+v", dropped)
	}
	again, err := h.sess.Deliver("too late for this turn", LaneRegular)
	if err != nil || !again.NewTurn {
		t.Fatalf("delivery = %+v err %v", again, err)
	}
	h.wait("second completed", func(e Event) bool { return e.Type == events.TurnCompleted && e.TurnID == again.TurnID })
}

// A prompt claude swallows leaves no hook and no record: the turn fails, so that the text can be
// sent again, also when a background turn runs meanwhile and stops.
func TestPromptClaudeNeverTookFailsAndRunsWhenSentAgain(t *testing.T) {
	const background = `, "self": {"prompt": "<task-notification>done</task-notification>"}`
	for name, tc := range map[string]struct {
		self    string
		earlier bool // a turn before it leaves its marker as the last one
	}{
		"opening":                       {},
		"after a turn":                  {earlier: true},
		"opening, background turn":      {self: background},
		"after a turn, background turn": {self: background, earlier: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, scenario("", `{"match": "lost", "swallow": true, "steps": [{"text": "found"}]`+tc.self+`}`),
				shortWaits(1500*time.Millisecond))
			h.start()
			if tc.earlier {
				id := h.submit("an earlier one")
				h.wait("earlier", func(e Event) bool { return e.Type == events.TurnCompleted && e.TurnID == id })
			}
			turnID := h.submit("lost one")
			failed := h.wait("failed", ofType(events.TurnFailed))
			if failed.TurnID != turnID || failed.Reason != "not_delivered" {
				t.Fatalf("failed %+v", failed)
			}
			h.waitState(StateReady)
			again := h.submit("lost one")
			done := h.wait("completed", func(e Event) bool { return e.Type == events.TurnCompleted && e.TurnID == again })
			if done.Text != "found" {
				t.Fatalf("done %+v", done)
			}
		})
	}
}

// A turn claude took is not failed for answering late.
func TestPromptClaudeTookIsNotFailedWhileItWorks(t *testing.T) {
	h := newHarness(t, scenario("", turnOf("slow", false, 0, `{"sleep": 2}`, `{"text": "the end"}`)),
		shortWaits(time.Second))
	h.start()
	turnID := h.submit("a slow one")
	done := h.wait("completed", ofType(events.TurnCompleted))
	if done.TurnID != turnID || h.events.count(events.TurnFailed) != 0 {
		t.Fatalf("done %+v, events %v", done, h.events.types())
	}
}

// claude takes a prompt typed behind a queued shell command only once that command is over.
func TestPromptBehindAQueuedShellCommandIsNotFailed(t *testing.T) {
	h := newHarness(t, scenario("", turnOf("first", false, 0, `{"sleep": 1}`, `{"text": "one"}`),
		`{"match": "^!", "seconds": 2.5, "steps": [{"text": "ran"}]}`),
		shortWaits(time.Second))
	h.start()
	first := h.submit("the first")
	h.wait("turn started", ofType(events.TurnStarted))
	if _, err := h.sess.Deliver("!make", LaneRegular); err != nil {
		t.Fatal(err)
	}
	h.wait("completed", func(e Event) bool { return e.Type == events.TurnCompleted && e.TurnID == first })
	second := h.submit("the second")
	h.wait("second completed", func(e Event) bool { return e.Type == events.TurnCompleted && e.TurnID == second })
	if h.events.count(events.TurnFailed) != 0 {
		t.Fatalf("events %v", h.events.types())
	}
}

// Only the record of a queued shell command counts it off, not that of the one running as the turn
// and not that of another queued one: claude holds a prompt until the last is over.
func TestAPromptBehindAQueuedShellCommandHasNoLimit(t *testing.T) {
	quiet := func(match, seconds string) string {
		return `{"match": "` + match + `", "seconds": ` + seconds + `, "quiet": true}`
	}
	for name, tc := range map[string]struct {
		first  string
		queued []string
		before string // the queued command whose record comes before the prompt
	}{
		"behind a shell command turn": {first: "!a", queued: []string{"!b"}},
		"two queued into one turn":    {first: "the first", queued: []string{"!a", "!b"}, before: "!a"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, scenario("", turnOf("first", false, 0, `{"sleep": 1.5}, {"text": "done"}`),
				quiet("^!a", "0.5"), quiet("^!b", "2.5")), shortWaits(time.Second))
			h.start()
			first := h.submit(tc.first)
			h.wait("turn started", ofType(events.TurnStarted))
			for _, text := range tc.queued {
				if _, err := h.sess.Deliver(text, LaneRegular); err != nil {
					t.Fatal(err)
				}
			}
			h.wait("first completed", func(e Event) bool { return e.Type == events.TurnCompleted && e.TurnID == first })
			if tc.before != "" {
				h.wait("the record", func(e Event) bool {
					return e.Type == events.UserMessage && strings.Contains(e.Text, "<bash-input>"+tc.before[1:]+"<")
				})
			}
			id := h.submit("a held one")
			end := h.wait("the end", func(e Event) bool {
				return e.TurnID == id && (e.Type == events.TurnCompleted || e.Type == events.TurnFailed)
			})
			if end.Type != events.TurnCompleted {
				t.Fatalf("end %+v", end)
			}
		})
	}
}

// shortWaits gives up a typed text after d, also the first prompt of a conversation.
func shortWaits(d time.Duration) func(*Config) {
	return func(c *Config) { c.Timings.QueuedWait, c.Timings.FirstPromptWait = d, d }
}

// claude holds a typed prompt until its SessionStart hooks are over: until it took one of the
// conversation, a late one is not lost.
func TestAHeldFirstPromptIsNotFailed(t *testing.T) {
	for name, before := range map[string]string{"opening": "", "after /clear": "/clear", "after a relaunch": "exit"} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, scenario("", `{"match": "held", "hold": 2, "steps": [{"text": "at last"}]}`,
				turnOf("exit", false, 0, `{"exit": 1}`)),
				func(c *Config) { c.Timings.QueuedWait = time.Second })
			h.start()
			if before != "" {
				id := h.submit("an earlier one")
				h.wait("earlier", func(e Event) bool { return e.Type == events.TurnCompleted && e.TurnID == id })
				h.submit(before)
				if before == "exit" {
					h.wait("relaunched", func(Event) bool { return h.events.count(events.SessionStarted) == 2 })
				}
				h.waitState(StateReady)
			}
			id := h.submit("a held one")
			end := h.wait("the end", func(e Event) bool {
				return e.TurnID == id && (e.Type == events.TurnCompleted || e.Type == events.TurnFailed)
			})
			if end.Type != events.TurnCompleted {
				t.Fatalf("end %+v", end)
			}
		})
	}
}

// claude records a queued shell command once it is over, and a new one has none queued: the next
// prompt has its limit again.
func TestAPromptAfterAQueuedShellCommandHasALimit(t *testing.T) {
	for name, tc := range map[string]struct{ work, after string }{
		"the command is over": {work: `{"sleep": 0.5}, {"text": "done"}`, after: "<bash-stdout>"},
		"claude relaunched":   {work: `{"sleep": 0.5}, {"exit": 1}`},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, scenario("", turnOf("first", false, 0, tc.work), `{"match": "lost", "swallow": true}`),
				shortWaits(time.Second))
			h.start()
			h.submit("the first")
			h.wait("turn started", ofType(events.TurnStarted))
			if _, err := h.sess.Deliver("!make", LaneRegular); err != nil {
				t.Fatal(err)
			}
			if tc.after != "" {
				h.wait("the record", func(e Event) bool {
					return e.Type == events.UserMessage && strings.HasPrefix(e.Text, tc.after)
				})
			} else {
				h.wait("relaunched", func(Event) bool { return h.events.count(events.SessionStarted) == 2 })
			}
			h.waitState(StateReady)
			id := h.submit("lost one")
			h.wait("failed", func(e Event) bool { return e.TurnID == id && e.Reason == "not_delivered" })
		})
	}
}

// The timer leaves a turn that is being interrupted to the interrupt: not_delivered would have
// the cancelled text sent again.
func TestAnInterruptedPromptIsNotFailedAsNotDelivered(t *testing.T) {
	h := newHarness(t, scenario("", `{"match": "lost", "swallow": true}`), shortWaits(time.Second),
		func(c *Config) { c.Timings.InterruptSettle = 2 * time.Second })
	h.start()
	h.submit("lost one")
	if err := h.sess.Interrupt(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.wait("interrupted", ofType(events.TurnInterrupted))
	if h.events.count(events.TurnFailed) != 0 {
		t.Fatalf("events %v", h.events.types())
	}
}

func TestDeliverOnReadySessionStartsATurn(t *testing.T) {
	h := newHarness(t, scenario(""))
	h.start()
	d, err := h.sess.Deliver("start me up", LaneRegular)
	if err != nil || !d.NewTurn || d.TurnID == "" || d.MessageID != "" {
		t.Fatalf("delivery = %+v err %v", d, err)
	}
	done := h.wait("completed", ofType(events.TurnCompleted))
	if done.TurnID != d.TurnID || done.Text != "echo: start me up" {
		t.Fatalf("done = %+v", done)
	}
}

func TestMessageQueuedAtInterruptRunsAsANewTurn(t *testing.T) {
	h := newHarness(t, scenario("", turnOf("long", false, 0, `{"sleep": 30}`)))
	h.start()
	turnID := h.submit("a long one")
	h.wait("turn started", ofType(events.TurnStarted))
	waitHookSeen(t, h, "UserPromptSubmit")
	d, err := h.sess.Deliver("after the interrupt", LaneRegular)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.sess.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.wait("interrupted", func(e Event) bool { return e.Type == events.TurnInterrupted && e.TurnID == turnID })
	delivered := h.wait("delivered", ofType(events.MessageDelivered))
	if delivered.MessageID != d.MessageID || !delivered.NewTurn || delivered.TurnID == turnID {
		t.Fatalf("delivered %+v, first turn %s", delivered, turnID)
	}
	h.wait("second turn", func(e Event) bool { return e.Type == events.TurnStarted && e.TurnID == delivered.TurnID })
	h.wait("second completed", func(e Event) bool { return e.Type == events.TurnCompleted && e.TurnID == delivered.TurnID })
}
