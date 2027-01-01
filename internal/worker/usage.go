package worker

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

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

// watchPace tells the agent of a run while its login is above the soft line of its pool: once per
// window in each period of every, past the queue like a warning of runMax. The id of the text
// names the run, the window and the period, so an operator that takes over does not say it again.
func (f *follower) watchPace(ctx context.Context, ref controller.SessionRef, to wrapperclient.Target) {
	failed := func(what string, err error) {
		slog.Warn(what, "namespace", ref.Namespace, "session", ref.Name, "run", ref.Run, "err", err)
	}
	var (
		wait  time.Duration
		login *metrics.Login     // of the run, once read; empty for one that is not monitored
		tries = map[string]int{} // by id of a text; -1 once the agent has it
	)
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
		err := f.client.Get(ctx, types.NamespacedName{Namespace: ref.Namespace, Name: string(s.Spec.PoolRef)}, &pool)
		t := pool.Spec.MaxUsageThreshold
		if err != nil || t == nil || !t.Enabled || t.Pace == nil || t.Pace.Soft == nil {
			continue
		}
		soft := t.Pace.Soft
		wait = 5 * time.Second
		if login == nil {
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
		for _, w := range windows {
			line := w.line(now, soft.Percent)
			id := fmt.Sprintf("%d:usage:%s:%d", ref.Run, w.name, now.UnixNano()/int64(soft.Every.Duration))
			try := tries[id]
			if w.used <= line || try < 0 {
				continue
			}
			// A Session whose end is agreed is not told: a busy pod would take that end back.
			if _, _, ended, err := (slots{queue: f.Queue}).Ended(ctx, ref); err != nil || ended {
				break
			}
			text := strings.NewReplacer("{window}", w.name, "{used}", w.figure(w.used), "{line}", w.figure(line),
				"{until}", w.back(soft.Percent).Format(time.RFC3339)).Replace(soft.Message)
			confirmed, err := f.warn(ctx, to, messageTimeout, id, &try, text)
			switch {
			case err != nil:
				failed("the usage notice was not typed", err)
			case confirmed:
				try = -1
			}
			tries[id] = try
		}
	}
}
