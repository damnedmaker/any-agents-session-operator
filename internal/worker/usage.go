package worker

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/damnedmaker/any-agents-session-operator/api/v1alpha1"
	"github.com/damnedmaker/any-agents-session-operator/internal/controller"
	"github.com/damnedmaker/any-agents-session-operator/internal/metrics"
	"github.com/damnedmaker/any-agents-session-operator/internal/render"
	"github.com/damnedmaker/any-agents-session-operator/internal/wrapperclient"
)

// limit is what the usage limit of a pool says now: the condition, nil without an enabled limit
// that can work, whether the pool starts no new Session, and whether the handoffs wait: a window is
// above the line of soft or selfClose, so a Session that followed one would be asked in turn. usage
// is asked only for such a limit.
func (d *dispatcher) limit(ctx context.Context, p *v1alpha1.SessionPool,
	usage func() (metrics.Usage, error)) (c *metav1.Condition, held, handoffsWait bool, err error) {
	t := p.Spec.MaxUsageThreshold
	if t == nil || !t.Enabled {
		return nil, false, false, nil
	}
	var (
		agent v1alpha1.Agent
		auth  v1alpha1.AgentAuth
	)
	err = d.client.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: string(p.Spec.AgentRef)}, &agent)
	if err == nil {
		err = d.client.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: string(agent.Spec.AuthRef)}, &auth)
	}
	// Without its login the limit cannot be checked, so nothing starts.
	if err != nil {
		return nil, true, false, client.IgnoreNotFound(err)
	}
	if render.CheckUsageLimit(t, &auth) != nil {
		return nil, true, false, nil
	}
	login := render.UsageLogin(&auth)
	used, err := usage()
	if err != nil {
		return nil, false, false, err
	}
	cred := metrics.Credential{Namespace: p.Namespace, Secret: login.Secret, Key: login.Key}
	now := time.Now().UTC()
	windows, unknown := limitedWindows(t, login.Kind, used.Windows[cred], used.Cost[login.Auth], now)
	var reached, ahead []string
	for _, w := range windows {
		if pace := t.Pace; pace != nil && pace.Soft != nil {
			_, above := w.over(now, pace.Soft.Percent, pace.Soft.NotBelow)
			handoffsWait = handoffsWait || above
			if pace.SelfClose != nil {
				_, asks := w.over(now, pace.SelfClose.Percent, pace.SelfClose.NotBelow)
				handoffsWait = handoffsWait || asks
			}
		}
		switch {
		case w.used >= w.limit && w.name == costWindow:
			reached = append(reached, fmt.Sprintf("cost %s this month, limit %s, starts again %s",
				w.figure(w.used), w.figure(w.limit), w.end.Format(time.RFC3339)))
		case w.used >= w.limit:
			reached = append(reached, fmt.Sprintf("%s %g%%, limit %g%%, resets %s",
				w.name, w.used, w.limit, w.end.Format(time.RFC3339)))
		case t.Pace != nil && t.Pace.Hard != nil:
			// The time it is back under, not the line: that one moves with every pass.
			if _, ok := w.over(now, t.Pace.Hard.Percent, t.Pace.Hard.NotBelow); ok {
				ahead = append(ahead, fmt.Sprintf("%s %s, above its pace, back under %s",
					w.name, w.figure(w.used), w.back(t.Pace.Hard.Percent).Format(time.RFC3339)))
			}
		}
	}
	c = &metav1.Condition{
		Type: v1alpha1.ConditionWithinUsageLimit, Status: metav1.ConditionTrue, Reason: "BelowLimit",
		ObservedGeneration: p.Generation,
	}
	switch {
	case len(reached) > 0:
		c.Status, c.Reason, c.Message = metav1.ConditionFalse, "LimitReached", strings.Join(reached, "; ")
	case len(ahead) > 0:
		c.Status, c.Reason, c.Message = metav1.ConditionFalse, "AbovePace", strings.Join(ahead, "; ")
	case len(unknown) > 0:
		c.Status, c.Reason, c.Message = metav1.ConditionUnknown, "NoFigure", strings.Join(unknown, "; ")
	}
	return c, c.Status == metav1.ConditionFalse, handoffsWait, nil
}

// costWindow is the calendar month of a limit in dollars.
const costWindow = "cost"

// window is one limited window of a login: what it used, its limit, and when it began and ends.
type window struct {
	name        string
	used, limit float64
	start, end  time.Time
}

// limitedWindows are the windows a pool limits that have a figure, and what to say of the others.
func limitedWindows(t *v1alpha1.UsageThreshold, kind string, used map[string]metrics.Window, cost float64,
	now time.Time) (known []window, unknown []string) {
	if kind == metrics.KindCost {
		// No row is no dollar spent, not an unknown figure.
		if t.Cost == nil {
			return nil, nil
		}
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		return []window{{costWindow, cost, *t.Cost, start, start.AddDate(0, 1, 0)}}, nil
	}
	for _, l := range []struct {
		name    string
		percent *int32
		length  time.Duration
	}{{metrics.WindowFiveHour, t.FiveHour, 5 * time.Hour}, {metrics.WindowWeekly, t.Weekly, 7 * 24 * time.Hour}} {
		if l.percent == nil {
			continue
		}
		if w, ok := used[l.name]; ok {
			end := w.ResetsAt.UTC()
			known = append(known, window{l.name, w.Percent, float64(*l.percent), end.Add(-l.length), end})
		} else {
			unknown = append(unknown, "no figure yet: "+l.name)
		}
	}
	return known, unknown
}

// line is what may be used by now of a window paced at percent.
func (w window) line(now time.Time, percent int32) float64 {
	share := float64(now.Sub(w.start)) / float64(w.end.Sub(w.start))
	return w.limit * min(max(share, 0), 1) * float64(percent) / 100
}

// back is when what is used is no longer above the line: at the latest when the window ends.
func (w window) back(percent int32) time.Time {
	share := w.used * 100 / (w.limit * float64(percent))
	return w.start.Add(time.Duration(min(share, 1) * float64(w.end.Sub(w.start)))).Round(time.Second)
}

// figure writes a used figure, a limit or a line of the window.
func (w window) figure(x float64) string {
	if w.name == costWindow {
		return fmt.Sprintf("$%.2f", x)
	}
	return strconv.FormatFloat(math.Round(x*10)/10, 'f', -1, 64) + "%"
}

// over is the line of a pace for the window, never above the limit, and whether the pace acts: at
// the limit, or above that line unless used is under notBelow percent of the limit.
func (w window) over(now time.Time, percent int32, notBelow *int32) (float64, bool) {
	line := min(w.line(now, percent), w.limit)
	return line, w.used >= w.limit || w.used > line && w.used*100 >= w.limit*float64(ptr.Deref(notBelow, 0))
}

// fill writes the message of a pace for the window.
func (w window) fill(message string, line float64, until time.Time, more ...string) string {
	return strings.NewReplacer(append(more, "{window}", w.name, "{used}", w.figure(w.used), "{line}", w.figure(line),
		"{until}", until.Format(time.RFC3339))...).Replace(message)
}

// allClear is the all-clear where there is no window to speak of.
const allClear = "Usage notice: the earlier usage notice no longer holds: work at your normal pace again."

// slowed are the windows, with their ends, that the message of SlowAsked names.
func slowed(message string) (out []window) {
	for _, part := range strings.Split(message, ", ") {
		name, end, _ := strings.Cut(part, " until ")
		at, _ := time.Parse(time.RFC3339, end)
		out = append(out, window{name: name, end: at})
	}
	return out
}

// softNow is what soft says by the windows of a login to a Session that was told of the ones in
// told: the windows that are above their line now, those that hold the Session (these included),
// and, if none does, the text of the all-clear.
func softNow(t *v1alpha1.UsageThreshold, windows, told []window, now time.Time) (above []window, held []string, text string) {
	soft := t.Pace.Soft
	floor := func(limit float64) float64 { return limit * float64(ptr.Deref(soft.NotBelow, 0)) / 100 }
	hold := func(w window) { held = append(held, w.name+" until "+w.end.Format(time.RFC3339)) }
	for _, w := range windows {
		if w.used > w.line(now, soft.Percent) && w.used >= floor(w.limit) {
			above = append(above, w)
			hold(w)
		}
	}
	fill := func(w window, line float64) {
		if text == "" {
			text = strings.NewReplacer("{window}", w.name, "{used}", w.figure(w.used), "{line}", w.figure(line)).
				Replace(cmp.Or(soft.Back.Message, allClear))
		}
	}
	for _, was := range told {
		named := func(w window) bool { return w.name == was.name }
		if slices.ContainsFunc(above, named) {
			continue
		}
		reset := !now.Before(was.end)
		if i := slices.IndexFunc(windows, named); i >= 0 {
			w := windows[i]
			line := w.line(now, soft.Percent) * 9 / 10
			if soft.Back.Percent > 0 {
				line = w.line(now, soft.Back.Percent)
			}
			switch line = max(line, floor(w.limit)); {
			case w.used <= line:
				fill(w, line)
			case reset: // not above the line of soft, as it is not in above
				fill(w, w.line(now, soft.Percent))
			default:
				hold(w)
			}
			continue
		}
		var percent *int32
		switch was.name {
		case metrics.WindowFiveHour:
			percent = t.FiveHour
		case metrics.WindowWeekly:
			percent = t.Weekly
		}
		// No figure says nothing, until the window has reset: then it has used nothing yet.
		switch {
		case percent == nil:
		case reset:
			fill(window{name: was.name}, floor(float64(*percent)))
		default:
			hold(was)
		}
	}
	switch {
	case len(held) > 0:
		text = ""
	case text == "":
		text = allClear // the pool limits none of the windows any more
	}
	return above, held, text
}

// watchPace tells the agent of a run while its login is above the soft line of its pool: once per
// window in each period of every, past the queue like a warning of runMax. The condition SlowAsked
// holds that the Session was told, also for its later runs; once no window holds it, it gets the
// all-clear, also when soft is gone, and after that a new crossing is told at once. The id of a
// text names the run, the window, the period and the time of the condition, so an operator that
// takes over does not say it again.
//
// Above the line of selfClose it asks the agent once to close itself, instead of the soft notice.
// The condition CloseAsked holds since when and with what words, so an operator that takes over
// goes on; the all-clear takes it back with SlowAsked, unless the agent has called self_close by
// then. While the agent has the words and the login is above hard, due is set, for watchIdle to
// end the run when idle. A pool without selfClose takes the asking back.
func (f *follower) watchPace(ctx context.Context, ref controller.SessionRef, to wrapperclient.Target,
	due *atomic.Bool, wake chan<- struct{}) {
	failed := func(what string, err error) {
		slog.Warn(what, "namespace", ref.Namespace, "session", ref.Name, "run", ref.Run, "err", err)
	}
	// A Session whose end is agreed is not told: a busy pod would take that end back.
	over := func() bool {
		_, _, ended, err := (slots{queue: f.Queue}).Ended(ctx, ref)
		return err != nil || ended
	}
	var (
		wait  time.Duration
		login *metrics.Login     // of the run, once read; empty for one that is not monitored
		tries = map[string]int{} // by id of a text; -1 once the agent has it
	)
	// say types the text of id until the agent has it, and reports that it has.
	say := func(id, text string) bool {
		try := tries[id]
		if try < 0 || over() {
			return try < 0
		}
		confirmed, err := f.warn(ctx, to, messageTimeout, id, &try, text)
		switch {
		case err != nil:
			failed("the usage notice was not typed", err)
		case confirmed:
			try = -1
		}
		tries[id] = try
		return try < 0
	}
	clearID := func(since metav1.Time) string { return fmt.Sprintf("%d:allclear:%d", ref.Run, since.Unix()) }
	forget := func() {
		err := f.condition(ctx, ref, func(s *v1alpha1.Session) bool {
			asked := meta.RemoveStatusCondition(&s.Status.Conditions, controller.ConditionCloseAsked)
			return meta.RemoveStatusCondition(&s.Status.Conditions, controller.ConditionSlowAsked) || asked
		})
		if err != nil {
			failed("taking back the asking to slow down failed", err)
		}
	}
	// closing says that an asked agent may have called self_close: its asking stays, for what
	// follows the run.
	closing := func() bool {
		state, err := f.Wrapper.State(ctx, to)
		return err != nil || state.SelfClose != nil
	}
	// release types the all-clear until the run has it, then forgets that the Session was told.
	// An asked agent may have called self_close while the words were on their way.
	release := func(since metav1.Time, text string, asked bool) {
		if say(clearID(since), text) && (!asked || !closing()) {
			forget()
		}
	}
	// look acts on the usage as it is now and says whether the run is due to end once idle.
	look := func(s *v1alpha1.Session) (due bool) {
		wait = idleLook
		var pool v1alpha1.SessionPool
		// A pool that cannot be read says nothing: what was set stays.
		if err := f.client.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: string(s.Spec.PoolRef)}, &pool); err != nil {
			return
		}
		var (
			soft *v1alpha1.SoftPace
			end  *v1alpha1.SelfClosePace
			hard *v1alpha1.HardPace
		)
		t := pool.Spec.MaxUsageThreshold
		if t != nil && t.Enabled && t.Pace != nil {
			soft, hard = t.Pace.Soft, t.Pace.Hard
			// The API refuses selfClose without the two.
			if soft != nil && hard != nil {
				end = t.Pace.SelfClose
			}
		}
		c := meta.FindStatusCondition(s.Status.Conditions, controller.ConditionCloseAsked)
		told := meta.FindStatusCondition(s.Status.Conditions, controller.ConditionSlowAsked)
		if end == nil {
			if c != nil {
				// The asking of a Session that closes itself stays, for what follows.
				if closing() {
					return
				}
				// Set again, selfClose asks anew.
				err := f.condition(ctx, ref, func(s *v1alpha1.Session) bool {
					return meta.RemoveStatusCondition(&s.Status.Conditions, controller.ConditionCloseAsked)
				})
				if err != nil {
					failed("taking back the asking to end failed", err)
				}
				c = nil
			}
			if soft == nil {
				if told != nil {
					wait = 5 * time.Second
					release(told.LastTransitionTime, allClear, false)
				}
				return
			}
		}
		wait = 5 * time.Second
		if login == nil {
			var err error
			if login, err = f.loginOf(ctx, ref); err != nil {
				failed("reading the login of a run failed", err)
				return
			} else if login == nil {
				login = &metrics.Login{}
			}
		}
		if login.Auth == "" {
			return
		}
		used, cost, err := f.Queue.LoginUsage(ctx, ref.Namespace, *login)
		if err != nil {
			failed("reading the usage of the login of a run failed", err)
			return
		}
		now := time.Now().UTC()
		windows, _ := limitedWindows(t, login.Kind, used, cost, now)
		var (
			text   string
			asking []window // those above the line of selfClose
			beyond bool     // above hard
		)
		for _, w := range windows {
			if end == nil {
				break
			}
			hardLine, above := w.over(now, hard.Percent, hard.NotBelow)
			beyond = beyond || above
			line, ok := w.over(now, end.Percent, end.NotBelow)
			if !ok {
				continue
			}
			asking = append(asking, w)
			if text == "" {
				until := w.back(end.Percent)
				if w.used >= w.limit {
					until = w.end
				}
				// Nothing ends under notBelow, whatever the line says.
				hardLine = max(hardLine, w.limit*float64(ptr.Deref(hard.NotBelow, 0))/100)
				text = w.fill(end.Message, line, until, "{hard}", w.figure(hardLine))
			}
		}
		reason := controller.ReasonAboveSelfClose
		if beyond {
			reason = controller.ReasonAboveHard
		}
		var was []window
		if told != nil {
			was = slowed(told.Message)
		}
		above, held, cleared := softNow(t, windows, was, now)
		// A window that asks holds also under the line of soft.
		for _, w := range asking {
			if part := w.name + " until " + w.end.Format(time.RFC3339); !slices.Contains(held, part) {
				held = append(held, part)
			}
		}
		if len(held) == 0 {
			switch {
			case c == nil:
				if told != nil {
					release(told.LastTransitionTime, cleared, false)
				}
			case told != nil:
				if !closing() {
					release(told.LastTransitionTime, cleared, true)
				}
			case len(windows) > 0 && !closing():
				release(c.LastTransitionTime, cleared, true)
			}
			return
		}
		if over() {
			return
		}
		// The all-clear is on its way: what is above now is a new asking, told after it.
		if told != nil && len(above) > 0 {
			if _, typed := tries[clearID(told.LastTransitionTime)]; typed {
				if c == nil || !closing() {
					forget()
				}
				return
			}
		}
		message := strings.Join(held, ", ")
		asks := c == nil && text != ""
		if told == nil || told.Message != message || asks || c != nil && c.Reason != reason {
			err := f.condition(ctx, ref, func(s *v1alpha1.Session) bool {
				if s.Status.Phase != v1alpha1.PhaseRunning || stopped(s) {
					return false
				}
				changed := meta.SetStatusCondition(&s.Status.Conditions, metav1.Condition{
					Type: controller.ConditionSlowAsked, Status: metav1.ConditionTrue,
					Reason: "AbovePace", Message: message,
				})
				asked := meta.FindStatusCondition(s.Status.Conditions, controller.ConditionCloseAsked)
				if asked == nil && !asks {
					return changed
				}
				// The words and the time of the first asking stay.
				next := metav1.Condition{Type: controller.ConditionCloseAsked, Status: metav1.ConditionTrue, Reason: reason, Message: text}
				if asked != nil {
					next.Message = asked.Message
				}
				return meta.SetStatusCondition(&s.Status.Conditions, next) || changed
			})
			if err != nil {
				failed("noting what a run is to be told failed", err)
				return
			}
		}
		if told == nil || asks {
			wait = idleSoon // read back, then typed
			return
		}
		if c != nil {
			// The id names the time of the asking: a new one is typed again.
			return say(fmt.Sprintf("%d:close:%d", ref.Run, c.LastTransitionTime.Unix()), c.Message) && beyond
		}
		for _, w := range above {
			id := fmt.Sprintf("%d:usage:%s:%d:%d", ref.Run, w.name, now.UnixNano()/int64(soft.Every.Duration),
				told.LastTransitionTime.Unix())
			say(id, w.fill(soft.Message, w.line(now, soft.Percent), w.back(soft.Percent)))
		}
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = idleSoon
		s, _, ok := f.running(ctx, ref)
		if ok && stopped(&s) {
			return
		}
		passed := ok && look(&s)
		if !due.Swap(passed) && passed {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}
}
