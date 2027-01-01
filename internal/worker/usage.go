package worker

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/damnedmaker/any-agents-session-operator/api/v1alpha1"
	"github.com/damnedmaker/any-agents-session-operator/internal/controller"
	"github.com/damnedmaker/any-agents-session-operator/internal/metrics"
	"github.com/damnedmaker/any-agents-session-operator/internal/render"
	"github.com/damnedmaker/any-agents-session-operator/internal/wrapperclient"
)

// limit is what the usage limit of a pool says now: the condition, nil without an enabled limit
// that can work, and whether the pool starts no new Session. usage is asked only for such a limit.
func (d *dispatcher) limit(ctx context.Context, p *v1alpha1.SessionPool,
	usage func() (metrics.Usage, error)) (*metav1.Condition, bool, error) {
	t := p.Spec.MaxUsageThreshold
	if t == nil || !t.Enabled {
		return nil, false, nil
	}
	var (
		agent v1alpha1.Agent
		auth  v1alpha1.AgentAuth
	)
	err := d.client.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: string(p.Spec.AgentRef)}, &agent)
	if err == nil {
		err = d.client.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: string(agent.Spec.AuthRef)}, &auth)
	}
	// Without its login the limit cannot be checked, so nothing starts.
	if err != nil {
		return nil, true, client.IgnoreNotFound(err)
	}
	if render.CheckUsageLimit(t, &auth) != nil {
		return nil, true, nil
	}
	login := render.UsageLogin(&auth)
	used, err := usage()
	if err != nil {
		return nil, false, err
	}
	cred := metrics.Credential{Namespace: p.Namespace, Secret: login.Secret, Key: login.Key}
	now := time.Now().UTC()
	windows, unknown := limitedWindows(t, login.Kind, used.Windows[cred], used.Cost[login.Auth], now)
	var reached, ahead []string
	for _, w := range windows {
		switch {
		case w.used >= w.limit && w.name == costWindow:
			reached = append(reached, fmt.Sprintf("cost %s this month, limit %s, starts again %s",
				w.figure(w.used), w.figure(w.limit), w.end.Format(time.RFC3339)))
		case w.used >= w.limit:
			reached = append(reached, fmt.Sprintf("%s %g%%, limit %g%%, resets %s",
				w.name, w.used, w.limit, w.end.Format(time.RFC3339)))
		// The time it is back under, not the line: that one moves with every pass.
		case t.Pace != nil && t.Pace.Hard != nil && w.used > w.line(now, t.Pace.Hard.Percent):
			ahead = append(ahead, fmt.Sprintf("%s %s, above its pace, back under %s",
				w.name, w.figure(w.used), w.back(t.Pace.Hard.Percent).Format(time.RFC3339)))
		}
	}
	c := &metav1.Condition{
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
	return c, c.Status == metav1.ConditionFalse, nil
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

// closes is the line of close for the window, and whether a run is to hand over: at the limit,
// or above that line unless used is under notBelow percent of the limit.
func (w window) closes(now time.Time, c *v1alpha1.ClosePace) (float64, bool) {
	line := min(w.line(now, c.Percent), w.limit)
	return line, w.used >= w.limit || w.used > line && w.used*100 >= w.limit*float64(*c.NotBelow)
}

// fill writes the message of a pace for the window.
func (w window) fill(message string, line float64, until time.Time, more ...string) string {
	return strings.NewReplacer(append(more, "{window}", w.name, "{used}", w.figure(w.used), "{line}", w.figure(line),
		"{until}", until.Format(time.RFC3339))...).Replace(message)
}

// watchPace tells the agent of a run while its login is above the soft line of its pool: once per
// window in each period of every, past the queue like a warning of runMax. The id of the text
// names the run, the window and the period, so an operator that takes over does not say it again.
//
// Above the close line it asks the agent once to hand over. The condition CloseAsked holds since
// when and with what words, so an operator that takes over goes on. While wait has passed since,
// due is set, for watchIdle to end the run when idle; at latest it has the pod stopped. A pool
// without close takes both back.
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
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = idleSoon
		s, _, ok := f.running(ctx, ref)
		if !ok {
			continue
		}
		if stopped(&s) {
			return
		}
		wait = idleLook
		var pool v1alpha1.SessionPool
		// A pool that cannot be read says nothing: what was set stays.
		if err := f.client.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: string(s.Spec.PoolRef)}, &pool); err != nil {
			continue
		}
		var (
			soft *v1alpha1.SoftPace
			end  *v1alpha1.ClosePace
		)
		t := pool.Spec.MaxUsageThreshold
		if t != nil && t.Enabled && t.Pace != nil {
			soft, end = t.Pace.Soft, t.Pace.Close
		}
		c := meta.FindStatusCondition(s.Status.Conditions, controller.ConditionCloseAsked)
		if end == nil {
			due.Store(false)
			if c != nil {
				// Set again, close asks anew.
				err := f.condition(ctx, ref, func(s *v1alpha1.Session) bool {
					return meta.RemoveStatusCondition(&s.Status.Conditions, controller.ConditionCloseAsked)
				})
				if err != nil {
					failed("taking back the asking to end failed", err)
				}
			}
			if soft == nil {
				continue
			}
		}
		wait = 5 * time.Second
		// Asked: it ends whatever the usage is now, and is not told of the soft line any more.
		if c != nil && end != nil {
			since := time.Since(c.LastTransitionTime.Time)
			if end.Latest != nil && since >= end.Latest.Duration {
				err := f.stopAtLimit(ctx, ref, controller.StoppedByUsage, "closed at the usage limit of its pool")
				if err != nil {
					failed("stopping a run at the usage limit failed", err)
				}
				continue
			}
			// The id names the time of the asking: a new one is typed again.
			passed := say(fmt.Sprintf("%d:close:%d", ref.Run, c.LastTransitionTime.Unix()), c.Message) && since >= end.Wait.Duration
			if !due.Swap(passed) && passed {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
			continue
		}
		if login == nil {
			var err error
			if login, err = f.loginOf(ctx, ref); err != nil {
				failed("reading the login of a run failed", err)
				continue
			} else if login == nil {
				login = &metrics.Login{}
			}
		}
		if login.Auth == "" {
			continue
		}
		used, cost, err := f.Queue.LoginUsage(ctx, ref.Namespace, *login)
		if err != nil {
			failed("reading the usage of the login of a run failed", err)
			continue
		}
		now := time.Now().UTC()
		windows, _ := limitedWindows(t, login.Kind, used, cost, now)
		text := ""
		for _, w := range windows {
			if end == nil {
				break
			}
			if line, ok := w.closes(now, end); ok {
				until := w.back(end.Percent)
				if w.used >= w.limit {
					until = w.end
				}
				text = w.fill(end.Message, line, until, "{wait}", end.Wait.Duration.String())
				break
			}
		}
		if text != "" {
			if over() {
				continue
			}
			err := f.condition(ctx, ref, func(s *v1alpha1.Session) bool {
				// Once: the time of the first asking counts.
				return s.Status.Phase == v1alpha1.PhaseRunning && !stopped(s) &&
					meta.FindStatusCondition(s.Status.Conditions, controller.ConditionCloseAsked) == nil &&
					meta.SetStatusCondition(&s.Status.Conditions, metav1.Condition{
						Type: controller.ConditionCloseAsked, Status: metav1.ConditionTrue,
						Reason: controller.StoppedByUsage, Message: text,
					})
			})
			if err != nil {
				failed("asking a run to end at the usage limit failed", err)
			}
			wait = idleSoon // read back, then typed
			continue
		}
		if soft == nil {
			continue
		}
		for _, w := range windows {
			if line := w.line(now, soft.Percent); w.used > line {
				id := fmt.Sprintf("%d:usage:%s:%d", ref.Run, w.name, now.UnixNano()/int64(soft.Every.Duration))
				say(id, w.fill(soft.Message, line, w.back(soft.Percent)))
			}
		}
	}
}
