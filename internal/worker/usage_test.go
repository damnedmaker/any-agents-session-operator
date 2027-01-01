package worker_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/damnedmaker/any-agents-session-operator/api/v1alpha1"
	"github.com/damnedmaker/any-agents-session-operator/internal/controller"
	"github.com/damnedmaker/any-agents-session-operator/internal/metrics"
	"github.com/damnedmaker/any-agents-session-operator/internal/queue"
	"github.com/damnedmaker/any-agents-session-operator/internal/worker"
	"github.com/damnedmaker/any-agents-session-operator/internal/wrapperclient"
)

// monitored switches monitorUsage of the AgentAuth on.
func (w *world) monitored() {
	w.t.Helper()
	var auth v1alpha1.AgentAuth
	must(w.t, w.get("auth", &auth))
	auth.Spec.MonitorUsage = true
	must(w.t, k8s.Update(context.Background(), &auth))
}

// used reports a percentage of the week, and ends the turn so that it is counted at once.
func (p *pod) used(percent float64) {
	p.say("usage.reported", map[string]any{"windows": map[string]any{
		"weekly": map[string]any{"percent": percent, "resets_at": time.Now().Add(time.Hour).Unix()}}})
	p.say("turn.completed", nil)
}

// weekly is what is stored of a Secret of the world, -1 if nothing.
func (w *world) weekly(secret string) float64 {
	w.t.Helper()
	usage, err := w.queue.Usage(context.Background())
	must(w.t, err)
	if x, ok := usage.Windows[metrics.Credential{Namespace: w.ns, Secret: secret, Key: "token"}]["weekly"]; ok {
		return x.Percent
	}
	return -1
}

func TestARunReportsForItsLogin(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	stop := w.operate()
	_, p := w.running("p")
	p.used(40)
	w.eventually("counted", func() bool { return w.weekly("claude") == 40 })

	var auth v1alpha1.AgentAuth
	must(t, w.get("auth", &auth))
	auth.Spec.Subscription.SecretKeyRef.Name = "another"
	must(t, k8s.Update(context.Background(), &auth))
	stop()
	w.operate()
	p.used(50)
	w.eventually("the old login", func() bool { return w.weekly("claude") == 50 })
	if got := w.weekly("another"); got != -1 {
		t.Errorf("the new login has %v", got)
	}
	p.exit()
	w.eventually("the end", func() bool { return w.totals()["aaso_runs_total p a idle"] == 1 })
	w.clean()
}

// limited gives a pool an enabled limit.
func limited(t v1alpha1.UsageThreshold) func(*v1alpha1.SessionPool) {
	t.Enabled = true
	return func(p *v1alpha1.SessionPool) { p.Spec.MaxUsageThreshold = &t }
}

// within reports that the pool says so of its usage limit.
func (w *world) within(pool string, status metav1.ConditionStatus, message string) {
	w.t.Helper()
	var got *metav1.Condition
	w.eventually(fmt.Sprintf("WithinUsageLimit %s %q", status, message), func() bool {
		var p v1alpha1.SessionPool
		must(w.t, w.get(pool, &p))
		got = meta.FindStatusCondition(p.Status.Conditions, v1alpha1.ConditionWithinUsageLimit)
		return got != nil && got.Status == status && got.Message == message
	})
}

// held reports that the item waits and has no Session.
func (w *world) held(i queue.Item) {
	w.t.Helper()
	time.Sleep(3 * 200 * time.Millisecond) // some passes of the dispatcher
	got, err := w.queue.Get(context.Background(), i.ID)
	must(w.t, err)
	if got.State != queue.StateQueued || !w.gone(name(i)) {
		w.t.Errorf("the item of a held pool is %s", got.State)
	}
}

func (w *world) answered(session, text string) {
	w.t.Helper()
	w.eventually(text, func() bool { return slices.Contains(w.done(session), text) })
}

func TestAPoolHoldsAtItsLimit(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	w.options = func(o *worker.Options) { o.ContinueBackoff = 100 * time.Millisecond }
	p := w.pool("p", 2, limited(v1alpha1.UsageThreshold{Weekly: ptr.To[int32](80)}))
	other := w.pool("q", 2)
	small := w.pool("r", 1, limited(v1alpha1.UsageThreshold{Weekly: ptr.To[int32](80)}), warmed(1))
	w.operate()
	w.warm("r", 1)
	kept := w.warmOnes("r")

	one := w.enqueue(p, "one")
	w.answered(name(one), "one")
	w.within("p", metav1.ConditionUnknown, "no figure yet: weekly")

	reset := time.Now().Add(time.Hour).Truncate(time.Second)
	w.pod(name(one)).say("usage.reported", map[string]any{"windows": map[string]any{
		"weekly": map[string]any{"percent": 83, "resets_at": reset.Unix()}}})
	w.pod(name(one)).say("turn.completed", nil)
	w.within("p", metav1.ConditionFalse, "weekly 83%, limit 80%, resets "+reset.UTC().Format(time.RFC3339))
	w.within("r", metav1.ConditionFalse, "weekly 83%, limit 80%, resets "+reset.UTC().Format(time.RFC3339))
	two := w.enqueue(p, "two")
	waits := w.event(small, "three").Item
	free := w.enqueue(other, "free")
	w.answered(name(free), "free")
	w.held(two)
	w.held(waits)
	if got := w.warmOnes("r"); !slices.Equal(got, kept) {
		t.Errorf("the warm ones of the held pool: %v, before %v", got, kept)
	}

	w.send(name(one), "m1", "again")
	w.answered(name(one), "again")
	w.pod(name(one)).crash()
	w.eventually("continued", func() bool {
		unread, err := w.queue.Unread(context.Background(), queue.SessionRef{Namespace: w.ns, Name: name(one)})
		must(t, err)
		return w.session(name(one)).Run == 2 && w.session(name(one)).Phase == v1alpha1.PhaseRunning && unread == 0
	})

	w.pod(name(one)).exit()
	w.eventually("over", func() bool { return w.over(name(one)) })
	w.held(two)

	db, err := pgx.Connect(context.Background(), dsn)
	must(t, err)
	defer func() { _ = db.Close(context.Background()) }()
	_, err = db.Exec(context.Background(), `UPDATE "`+w.schema+`".usage_windows SET resets_at = now() - interval '1 second'`)
	must(t, err)
	w.answered(name(two), "two")
	w.answered(name(waits), "three")
	w.within("p", metav1.ConditionUnknown, "no figure yet: weekly")
	w.clean()
}

func TestAPoolHoldsAtItsCost(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	var auth v1alpha1.AgentAuth
	must(t, w.get("auth", &auth))
	auth.Spec = v1alpha1.AgentAuthSpec{APIKey: auth.Spec.Subscription, MonitorUsage: true}
	must(t, k8s.Update(context.Background(), &auth))
	p := w.pool("p", 3, limited(v1alpha1.UsageThreshold{Cost: ptr.To(1.0)}))
	w.operate()

	for _, prompt := range []string{"one", "two"} {
		item := w.enqueue(p, prompt)
		w.answered(name(item), prompt)
		w.pod(name(item)).say("usage.reported", map[string]any{"cost_usd": 0.6})
		w.pod(name(item)).say("turn.completed", nil)
	}
	now := time.Now().UTC()
	next := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	w.within("p", metav1.ConditionFalse, "cost $1.20 this month, limit $1.00, starts again "+next)
	three := w.enqueue(p, "three")
	w.held(three)

	w.eventually("raised", func() bool {
		var pool v1alpha1.SessionPool
		must(t, w.get("p", &pool))
		pool.Spec.MaxUsageThreshold.Cost = ptr.To(5.0)
		return k8s.Update(context.Background(), &pool) == nil
	})
	w.answered(name(three), "three")
	w.within("p", metav1.ConditionTrue, "")
	w.clean()
}

// nudged gives the Agent a nudge that goes by its login.
func (w *world) nudged(n v1alpha1.Nudge) {
	w.t.Helper()
	var a v1alpha1.Agent
	must(w.t, w.get("a", &a))
	n.Name, n.Text = "login", "Costly."
	a.Spec.Nudges = []v1alpha1.Nudge{n}
	must(w.t, k8s.Update(context.Background(), &a))
}

// allTold waits until the pods of both sessions know the same of their login.
func (w *world) allTold(what string, sessions []string, want wrapperclient.Usage) {
	w.t.Helper()
	for _, s := range sessions {
		w.eventually(what+" in "+s, func() bool {
			last, n := w.told(s)
			last.SessionTokens = 0
			return n > 0 && last == want
		})
	}
}

func TestEveryPodIsToldTheWindowsOfItsLogin(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	w.nudged(v1alpha1.Nudge{AuthTokenUsage: 80, Window: wrapperclient.WindowSevenDay})
	p := w.pool("p", 2)
	both := []string{name(w.enqueue(p, "one")), name(w.enqueue(p, "two"))}
	w.operate()
	w.answered(both[0], "one")
	w.answered(both[1], "two")
	w.allTold("nothing yet", both, wrapperclient.Usage{})
	w.pod(both[0]).used(83)
	w.allTold("the figure of the first", both, wrapperclient.Usage{SevenDayPercent: 83})

	db, err := pgx.Connect(context.Background(), dsn)
	must(t, err)
	defer func() { _ = db.Close(context.Background()) }()
	_, err = db.Exec(context.Background(), `UPDATE "`+w.schema+`".usage_windows SET resets_at = now() - interval '1 second'`)
	must(t, err)
	w.allTold("the reset", both, wrapperclient.Usage{})
}

func TestEveryPodIsToldTheCostOfItsLogin(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	var auth v1alpha1.AgentAuth
	must(t, w.get("auth", &auth))
	auth.Spec = v1alpha1.AgentAuthSpec{APIKey: auth.Spec.Subscription, MonitorUsage: true}
	must(t, k8s.Update(context.Background(), &auth))
	w.nudged(v1alpha1.Nudge{AuthMonthlyCost: ptr.To(1.0)})
	p := w.pool("p", 2)
	both := []string{name(w.enqueue(p, "one")), name(w.enqueue(p, "two"))}
	w.operate()
	w.answered(both[0], "one")
	w.answered(both[1], "two")
	for _, s := range both {
		w.pod(s).say("usage.reported", map[string]any{"cost_usd": 0.5})
		w.pod(s).say("turn.completed", nil)
	}
	w.allTold("the sum", both, wrapperclient.Usage{MonthlyCostUSD: 1})
}

// halfway reports a percentage of a week that is half over and returns when it resets.
func (p *pod) halfway(percent float64) time.Time {
	reset := time.Now().Add(84 * time.Hour).Truncate(time.Second)
	p.say("usage.reported", map[string]any{"windows": map[string]any{
		"weekly": map[string]any{"percent": percent, "resets_at": reset.Unix()}}})
	p.say("turn.completed", nil)
	return reset
}

// paced gives a pool a weekly limit of 50 percent with a pace.
func paced(pace v1alpha1.Pace) func(*v1alpha1.SessionPool) {
	return limited(v1alpha1.UsageThreshold{Weekly: ptr.To[int32](50), Pace: &pace})
}

// notices are the usage notices a session got.
func (w *world) notices(session string) []string {
	return slices.DeleteFunc(w.done(session), func(text string) bool { return !strings.Contains(text, "usage") })
}

func TestAPoolHoldsAboveItsPace(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	p := w.pool("p", 3, paced(v1alpha1.Pace{Hard: &v1alpha1.HardPace{}}))
	w.operate()
	one := name(w.enqueue(p, "one"))
	w.answered(one, "one")

	// The line is 27.5 now, half of 50 and a tenth more; 44 is reached at 80 percent of the week.
	reset := w.pod(one).halfway(44)
	w.within("p", metav1.ConditionFalse, "weekly 44%, above its pace, back under "+
		reset.Add(-33*time.Hour-36*time.Minute).UTC().Format(time.RFC3339))
	two := w.enqueue(p, "two")
	w.held(two)
	w.send(one, "m1", "again")
	w.answered(one, "again")

	w.eventually("raised", func() bool {
		var pool v1alpha1.SessionPool
		must(t, w.get("p", &pool))
		pool.Spec.MaxUsageThreshold.Pace.Hard.Percent = 200
		return k8s.Update(context.Background(), &pool) == nil
	})
	w.answered(name(two), "two")
	w.within("p", metav1.ConditionTrue, "")
	if got := w.notices(one); len(got) != 0 {
		t.Errorf("told without soft: %q", got)
	}
	w.clean()
}

func TestARunIsToldOfTheSoftPaceOnce(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	plain := w.pool("p", 1, paced(v1alpha1.Pace{Soft: &v1alpha1.SoftPace{}}))
	own := w.pool("q", 1, paced(v1alpha1.Pace{Soft: &v1alpha1.SoftPace{Percent: 50, Message: "usage {window} {used} of {line}"}}))
	stop := w.operate()
	one, two := name(w.enqueue(plain, "one")), name(w.enqueue(own, "two"))
	w.answered(one, "one")
	w.answered(two, "two")

	reset := w.pod(one).halfway(44)
	want := []string{"Usage notice: the weekly usage of your login is 44%, above the 25% allowed by now. It is back under at " +
		reset.Add(-20*time.Hour-9*time.Minute-36*time.Second).UTC().Format(time.RFC3339) + ". Lower your use as your rules say."}
	w.eventually("the notice", func() bool { return slices.Equal(w.notices(one), want) })
	w.eventually("the own text", func() bool { return slices.Equal(w.notices(two), []string{"usage weekly 44% of 12.5%"}) })
	// Neither this operator nor the next says it again.
	stop()
	w.operate()
	time.Sleep(7 * time.Second)
	if a, b := w.notices(one), w.notices(two); len(a) != 1 || len(b) != 1 {
		t.Errorf("%q, %q", a, b)
	}
	w.clean()
}

func TestAnEndingSessionIsNotToldOfTheSoftPace(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	p := w.pool("p", 1, paced(v1alpha1.Pace{Soft: &v1alpha1.SoftPace{}}))
	w.operate()
	one := name(w.enqueue(p, "one"))
	w.first(one)
	pod := w.pod(one)
	pod.mu.Lock()
	pod.noClose = true
	pod.mu.Unlock()
	w.idle(time.Second)
	w.eventually("the mark", func() bool { return w.row0(one).Ended })
	pod.halfway(44)
	time.Sleep(7 * time.Second)
	if got := w.notices(one); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

func TestARunThatWasToldGetsTheAllClear(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	w.options = func(o *worker.Options) { o.ContinueBackoff = 100 * time.Millisecond }
	p := w.pool("p", 1, paced(v1alpha1.Pace{Soft: &v1alpha1.SoftPace{}}))
	stop := w.operate()
	one := name(w.enqueue(p, "one"))
	w.answered(one, "one")
	got := func(n int, part string) {
		t.Helper()
		w.eventually(part, func() bool {
			all := w.notices(one)
			return len(all) == n && strings.Contains(all[n-1], part)
		})
	}
	released := func() {
		t.Helper()
		w.eventually("forgotten", func() bool {
			return meta.FindStatusCondition(w.session(one).Conditions, controller.ConditionSlowAsked) == nil
		})
	}

	w.pod(one).halfway(44)
	got(1, "is 44%, above the 25% allowed")
	// Between the lines nothing is said, and the next run and operator know that it was told.
	w.pod(one).halfway(24)
	w.pod(one).crash()
	w.eventually("continued", func() bool {
		return w.session(one).Run == 2 && w.session(one).Phase == v1alpha1.PhaseRunning
	})
	stop()
	w.operate()
	time.Sleep(7 * time.Second)
	got(1, "above the")
	w.pod(one).halfway(20)
	got(2, "is 20%, back under the 22.5% allowed by now. The earlier usage notice no longer holds")
	released()
	w.pod(one).halfway(44)
	got(3, "above the")

	soft := func(s *v1alpha1.SoftPace) {
		t.Helper()
		w.eventually("the pool", func() bool {
			var pool v1alpha1.SessionPool
			must(t, w.get("p", &pool))
			pool.Spec.MaxUsageThreshold.Pace.Soft = s
			return k8s.Update(context.Background(), &pool) == nil
		})
	}
	soft(nil)
	got(4, "Usage notice: the earlier usage notice no longer holds")
	released()

	soft(&v1alpha1.SoftPace{})
	got(5, "above the")
	// A window that is about to reset, and has no figure after it.
	reset := time.Now().Add(20 * time.Second).Truncate(time.Second)
	w.pod(one).say("usage.reported", map[string]any{"windows": map[string]any{
		"weekly": map[string]any{"percent": 60, "resets_at": reset.Unix()}}})
	w.pod(one).say("turn.completed", nil)
	w.eventually("the new end", func() bool {
		c := meta.FindStatusCondition(w.session(one).Conditions, controller.ConditionSlowAsked)
		return c != nil && c.Message == "weekly until "+reset.UTC().Format(time.RFC3339)
	})
	got(6, "is 0%, back under the 5% allowed")
	released()
	w.clean()
}

// asked is the condition of a run that is to hand over.
func (w *world) asked(session string) *metav1.Condition {
	return meta.FindStatusCondition(w.session(session).Conditions, controller.ConditionCloseAsked)
}

// pausedByUsage waits until the only run of a session has ended at the usage limit and its
// Session lives on, to be continued.
func (w *world) pausedByUsage(session string) {
	w.t.Helper()
	w.eventually("paused", func() bool {
		got := w.session(session)
		return got.Phase == v1alpha1.PhaseFinished && got.Message == controller.UsageClosed && len(w.runsOf(session)) == 1
	})
	if runs := w.runsOf(session); runs[0].Reason != queue.ReasonUsageLimit || w.asked(session) != nil || w.row0(session).Ended {
		w.t.Errorf("%+v, %+v, %+v", runs, w.asked(session), w.row0(session))
	}
}

// newWindow lets every window of the login claude reset: without a figure it holds nothing.
func (w *world) newWindow() {
	w.t.Helper()
	db, err := pgx.Connect(context.Background(), dsn)
	must(w.t, err)
	defer func() { _ = db.Close(context.Background()) }()
	_, err = db.Exec(context.Background(), `UPDATE "`+w.schema+`".usage_windows SET resets_at = now() - interval '1 second'
		WHERE secret = 'claude'`)
	must(w.t, err)
}

// resumedWith waits until the second run of a session was told texts, in that order.
func (w *world) resumedWith(session string, texts ...string) {
	w.t.Helper()
	w.eventually("continued", func() bool {
		p := w.pod(session)
		p.mu.Lock()
		defer p.mu.Unlock()
		return strings.HasSuffix(p.run, "/2") && slices.Equal(p.texts, texts)
	})
}

const resumeText = "Usage is back under its pace. You were closed at the usage limit: read your handover and " +
	"continue the unfinished work. If nothing is left, say so and end."

func closing(c v1alpha1.ClosePace) func(*v1alpha1.SessionPool) {
	return paced(v1alpha1.Pace{Hard: &v1alpha1.HardPace{}, Close: &c})
}

func TestARunIsAskedToCloseAndPausesOnceIdleAfterTheWait(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	p := w.pool("p", 1, closing(v1alpha1.ClosePace{Wait: &metav1.Duration{Duration: 8 * time.Second}}))
	stop := w.operate()
	one := name(w.enqueue(p, "one"))
	w.answered(one, "one")

	pod := w.pod(one)
	pod.halfway(44)
	want := []string{"Usage limit: the weekly usage of your login is 44%, above 35%. Stop now: finish or park " +
		"your work and write a short handover. This session is closed in 8s and continued once usage is back under: " +
		"do not end it yourself."}
	w.eventually("the asking", func() bool { return slices.Equal(w.notices(one), want) })
	time.Sleep(2 * time.Second)
	if w.row0(one).Ended {
		t.Fatal("ended before the wait was over")
	}
	w.send(one, "m1", "long work")
	// The next operator goes on: it neither asks again nor ends a busy run.
	stop()
	w.operate()
	time.Sleep(12 * time.Second)
	if got := w.notices(one); w.row0(one).Ended || len(got) != 1 || w.asked(one) == nil {
		t.Fatalf("ended %v, %q", w.row0(one).Ended, got)
	}
	pod.mu.Lock()
	pod.busy, pod.last = 0, time.Now()
	pod.mu.Unlock()
	w.pausedByUsage(one)

	// A message waits while the pool holds, and no idle time ends the Session.
	w.idle(time.Second)
	w.send(one, "m2", "later")
	time.Sleep(3 * time.Second)
	if got := w.session(one); got.Run != 1 || got.Unread != 1 || w.row0(one).Ended {
		t.Fatalf("continued or ended while held: %+v", got)
	}
	w.idle(0)
	var s v1alpha1.Session
	must(t, w.get(one, &s))
	meta.SetStatusCondition(&s.Status.Conditions, metav1.Condition{
		Type: controller.ConditionSlowAsked, Status: metav1.ConditionTrue, Reason: "AbovePace", Message: "weekly",
	})
	must(t, k8s.Status().Update(context.Background(), &s))
	w.newWindow()
	w.resumedWith(one, resumeText, "later")
	if c := meta.FindStatusCondition(w.session(one).Conditions, controller.ConditionSlowAsked); c != nil {
		t.Errorf("still told to slow down: %+v", c)
	}
	w.clean()
}

func TestARunIsClosedAtLatestWhileBusy(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	d := &metav1.Duration{Duration: 3 * time.Second}
	p := w.pool("p", 1, closing(v1alpha1.ClosePace{Wait: d, Latest: d,
		Resume: v1alpha1.CloseResume{Message: "go on"}}))
	w.operate()
	one := name(w.enqueue(p, "one"))
	w.answered(one, "one")
	w.send(one, "m1", "long work")
	w.send(one, "m2", "slow kept") // typed, not recorded: it waits
	w.pod(one).halfway(44)
	w.pausedByUsage(one)
	if got := w.session(one).Unread; got != 1 {
		t.Errorf("%d messages wait", got)
	}
	// Without close the pool keeps no closed Session, also while it holds.
	w.closeOf(nil)
	w.resumedWith(one, resumeText, "slow kept")
	w.clean()
}

func TestAnIdleEndOfAnAskedRunPausesItUpToKeep(t *testing.T) {
	w := newWorld(t)
	w.idle(2 * time.Second)
	w.monitored()
	p := w.pool("p", 2, closing(v1alpha1.ClosePace{Wait: &metav1.Duration{Duration: time.Hour},
		Resume: v1alpha1.CloseResume{Keep: &metav1.Duration{Duration: 8 * time.Second}}}))
	w.operate()
	one, two := name(w.enqueue(p, "long one")), name(w.enqueue(p, "long two"))
	w.eventually("both", func() bool { return w.pod(one) != nil && w.pod(two) != nil && w.pod(one).heard() && w.pod(two).heard() })
	w.pod(one).halfway(44)
	w.eventually("asked", func() bool { return w.asked(one) != nil && w.asked(two) != nil })
	// The agent that closes itself stays over.
	w.pod(two).selfClose("done")
	w.pod(two).idle()
	w.pod(one).idle()
	w.pausedByUsage(one)
	w.eventually("closed by itself", func() bool { return w.over(two) })
	if runs := w.runsOf(two); runs[0].Reason != queue.ReasonSelfClosed {
		t.Errorf("%+v", runs)
	}
	w.eventually("kept no longer", func() bool { return w.over(one) })
	if runs := w.runsOf(one); len(runs) != 1 {
		t.Errorf("%+v", runs)
	}
	w.clean()
}

func TestAClosedSessionGoesByTheLoginOfItsOwnAgent(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	w.create(&v1alpha1.AgentAuth{ObjectMeta: w.meta("other"), Spec: v1alpha1.AgentAuthSpec{MonitorUsage: true,
		Subscription: &v1alpha1.AuthSecret{SecretKeyRef: v1alpha1.SecretKeyRef{Name: "another", Key: "token"}}}})
	w.create(&v1alpha1.Agent{ObjectMeta: w.meta("b"), Spec: v1alpha1.AgentSpec{
		AuthRef: "other", Harness: v1alpha1.Harness{Image: "img:1"}}})
	p := w.pool("p", 2, closing(v1alpha1.ClosePace{Wait: &metav1.Duration{Duration: time.Second}}))
	w.operate()
	one := name(w.enqueue(p, "one"))
	w.answered(one, "one")
	w.pod(one).halfway(44)
	w.pausedByUsage(one)

	w.eventually("another Agent", func() bool {
		var pool v1alpha1.SessionPool
		must(t, w.get("p", &pool))
		pool.Spec.AgentRef = "b"
		return k8s.Update(context.Background(), &pool) == nil
	})
	// The login of the pool has room now, that of the Session has none.
	time.Sleep(3 * time.Second)
	if got := w.session(one); got.Run != 1 || got.Phase != v1alpha1.PhaseFinished {
		t.Fatalf("continued by another login: %+v", got)
	}
	two := name(w.enqueue(p, "two"))
	w.answered(two, "two")
	w.pod(two).halfway(44)
	w.pausedByUsage(two)
	// And the other way round: the pool holds, the login of the first Session has room.
	w.newWindow()
	w.resumedWith(one, resumeText)
	if got := w.session(two); got.Run != 1 {
		t.Errorf("continued while its login holds: %+v", got)
	}
	w.clean()
}

func TestARunThatRunMaxStopsAfterTheAskingIsContinuedAsClosed(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	w.runMax(15 * time.Second)
	p := w.pool("p", 1, closing(v1alpha1.ClosePace{Wait: &metav1.Duration{Duration: time.Hour}}))
	w.operate()
	one := name(w.enqueue(p, "one"))
	w.answered(one, "one")
	w.pod(one).halfway(44)
	w.eventually("asked", func() bool { return w.asked(one) != nil })
	w.eventually("stopped", func() bool { return w.session(one).Message == controller.UsageClosed })
	// The history keeps the limit that stopped it.
	if runs := w.runsOf(one); len(runs) != 1 || runs[0].Reason != queue.ReasonRunMax {
		t.Errorf("%+v", runs)
	}
	w.send(one, "m1", "later")
	time.Sleep(2 * time.Second)
	if got := w.session(one); got.Run != 1 {
		t.Fatalf("continued while held: %+v", got)
	}
	w.runMax(0)
	w.newWindow()
	w.resumedWith(one, resumeText, "later")
	w.clean()
}

func TestAContinuationThatWaitsForASlotIsTakenBackWhenThePoolHoldsAgain(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	c := v1alpha1.ClosePace{Wait: &metav1.Duration{Duration: time.Second}}
	p := w.pool("p", 2, closing(c))
	w.operate()
	one, two := name(w.enqueue(p, "one")), name(w.enqueue(p, "two"))
	w.answered(one, "one")
	w.answered(two, "two")
	w.pod(one).halfway(44)
	w.pausedByUsage(one)
	w.pausedByUsage(two)

	w.eventually("one slot", func() bool {
		var pool v1alpha1.SessionPool
		must(t, w.get("p", &pool))
		pool.Spec.MaxSessions = 1
		return k8s.Update(context.Background(), &pool) == nil
	})
	w.newWindow()
	running, waits := one, two
	queued := func() (n int) {
		items, err := w.queue.Active(context.Background())
		must(t, err)
		for _, i := range items {
			if i.State == queue.StateQueued {
				running, waits = one, two
				if i.Session.Name == one {
					running, waits = two, one
				}
				n++
			}
		}
		return n
	}
	w.eventually("one runs, one waits", func() bool {
		return queued() == 1 && w.session(running).Run == 2 && w.session(running).Phase == v1alpha1.PhaseRunning
	})
	w.pod(running).halfway(44)
	w.eventually("taken back", func() bool { return queued() == 0 })
	w.eventually("paused again", func() bool { return w.session(running).Phase == v1alpha1.PhaseFinished })
	time.Sleep(time.Second)
	if got := w.session(waits); got.Run != 1 || w.row0(waits).Ended {
		t.Errorf("started while held: %+v", got)
	}
	// A stopped one stays over.
	w.stopSession(waits)
	w.eventually("stopped", func() bool { return w.over(waits) })
	w.clean()
}

// closeOf sets close of the pool p.
func (w *world) closeOf(c *v1alpha1.ClosePace) {
	w.t.Helper()
	w.eventually("the pool", func() bool {
		var pool v1alpha1.SessionPool
		must(w.t, w.get("p", &pool))
		pool.Spec.MaxUsageThreshold.Pace.Close = c
		return k8s.Update(context.Background(), &pool) == nil
	})
}

func TestARemovedCloseEndsNothingAndAsksAnewWhenSetAgain(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	c := v1alpha1.ClosePace{Wait: &metav1.Duration{Duration: 8 * time.Second}}
	p := w.pool("p", 1, closing(c))
	w.operate()
	one := name(w.enqueue(p, "one"))
	w.answered(one, "one")
	w.send(one, "m1", "long work")
	pod := w.pod(one)
	pod.halfway(44)
	w.eventually("the asking", func() bool { return len(w.notices(one)) == 1 })
	time.Sleep(15 * time.Second) // past the wait, and busy

	w.closeOf(nil)
	w.eventually("taken back", func() bool { return w.asked(one) == nil })
	pod.mu.Lock()
	pod.busy, pod.last = 0, time.Now()
	pod.mu.Unlock()
	time.Sleep(3 * time.Second)
	if w.row0(one).Ended {
		t.Fatal("ended without close")
	}

	w.closeOf(&c)
	w.eventually("asked again", func() bool { return len(w.notices(one)) == 2 })
	if w.session(one).Phase != v1alpha1.PhaseRunning {
		t.Fatal("ended before the new wait was over")
	}
	w.pausedByUsage(one)
	w.clean()
}
