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
	if got := w.notices(one); len(got) != 0 || w.row0(one).Ended {
		t.Errorf("told without soft: %q, ended %v", got, w.row0(one).Ended)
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

// closedByUsage waits until the only run of a session has ended for good at the usage limit.
func (w *world) closedByUsage(session string) {
	w.t.Helper()
	w.eventually("closed", func() bool { return w.over(session) })
	if runs := w.runsOf(session); len(runs) != 1 || runs[0].Reason != queue.ReasonUsageLimit || w.asked(session) != nil {
		w.t.Errorf("%+v, %+v", runs, w.asked(session))
	}
}

// selfClosing asks with the message; the lines of selfClose and hard are 25 and 27.5 halfway.
func selfClosing(message string) func(*v1alpha1.SessionPool) {
	return paced(v1alpha1.Pace{Soft: &v1alpha1.SoftPace{}, SelfClose: &v1alpha1.SelfClosePace{Message: message},
		Hard: &v1alpha1.HardPace{}})
}

// typed are the notices the pod got, answered or not.
func (p *pod) typed() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(p.texts), func(text string) bool { return !strings.Contains(text, "usage") })
}

// rests ends every turn and background task of the pod.
func (p *pod) rests() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.busy, p.last = 0, time.Now()
}

func TestAnAskedRunEndsAboveHardOnceIdle(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	// A text that starts like "slow" is busy and not confirmed until the pod writes it down.
	p := w.pool("p", 1, selfClosing("slow usage {used} of {line}, hard {hard}"))
	stop := w.operate()
	one := name(w.enqueue(p, "one"))
	w.answered(one, "one")
	pod := w.pod(one)
	reason := func(want string) {
		t.Helper()
		w.eventually(want, func() bool { c := w.asked(one); return c != nil && c.Reason == want })
	}
	lives := func(why string) {
		t.Helper()
		time.Sleep(7 * time.Second)
		if w.row0(one).Ended {
			t.Fatal("ended " + why)
		}
	}

	pod.halfway(26)
	want := []string{"slow usage 26% of 25%, hard 27.5%"}
	w.eventually("the asking", func() bool { return slices.Equal(pod.typed(), want) })
	reason(controller.ReasonAboveSelfClose)
	pod.halfway(44)
	reason(controller.ReasonAboveHard)
	pod.rests()
	lives("before the notice was confirmed")

	w.send(one, "m1", "long work")
	w.eventually("at work", func() bool { return pod.lastText() == "long work" })
	pod.write()
	// The next operator goes on: it neither asks again nor ends a busy run.
	stop()
	w.operate()
	lives("while busy")
	pod.halfway(26)
	reason(controller.ReasonAboveSelfClose)
	pod.rests()
	lives("under hard again")
	if got := pod.typed(); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	pod.halfway(44)
	w.closedByUsage(one)
	// Nothing follows a Session that was ended.
	w.queued(p, 0)
	w.clean()
}

func TestAnAskedRunGetsTheAllClearUnlessItClosesItself(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	p := w.pool("p", 1, selfClosing("usage ask {used}"))
	stop := w.operate()
	one := name(w.enqueue(p, "one"))
	w.answered(one, "one")
	pod := w.pod(one)
	got := func(n int, part string) {
		t.Helper()
		w.eventually(part, func() bool {
			all := pod.typed()
			return len(all) == n && strings.Contains(all[n-1], part)
		})
	}

	pod.halfway(26)
	got(1, "usage ask 26%")
	stop()
	w.operate()
	// Between the lines of soft nothing is said, and the asking stays.
	pod.halfway(24)
	time.Sleep(7 * time.Second)
	got(1, "usage ask")
	if w.asked(one) == nil {
		t.Fatal("no longer asked")
	}
	pod.halfway(20)
	got(2, "no longer holds")
	w.eventually("forgotten", func() bool {
		return w.asked(one) == nil && meta.FindStatusCondition(w.session(one).Conditions, controller.ConditionSlowAsked) == nil
	})
	pod.halfway(26)
	got(3, "usage ask 26%")

	w.send(one, "m1", "long work")
	w.eventually("at work", func() bool { return pod.lastText() == "long work" })
	pod.selfClose("done")
	pod.halfway(20)
	time.Sleep(7 * time.Second)
	if got := pod.typed(); len(got) != 3 || w.asked(one) == nil {
		t.Fatalf("all-clear after self_close: %q, %+v", got, w.asked(one))
	}
	pod.rests()
	// Under the line of soft again, so what follows starts at once.
	w.eventually("followed", func() bool { return w.over(one) && len(w.followers()) == 1 })
	w.clean()
}

// queued waits until n items of the pool wait.
func (w *world) queued(p queue.PoolRef, n int) {
	w.t.Helper()
	w.eventually(fmt.Sprintf("%d queued", n), func() bool {
		items, err := w.queue.List(context.Background(), p)
		must(w.t, err)
		return len(slices.DeleteFunc(items, func(i queue.Item) bool { return i.State != queue.StateQueued })) == n
	})
}

// followers are the sessions whose claude got a handoff.
func (w *world) followers() (out []string) {
	w.cluster.mu.Lock()
	defer w.cluster.mu.Unlock()
	for session, texts := range w.cluster.processed {
		if slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(text, "This is its handoff.") }) {
			out = append(out, session)
		}
	}
	return out
}

func TestAHandoffWaitsAndStartsOneSessionOfItsKey(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.monitored()
	p := w.pool("p", 3, selfClosing("usage ask {used}"))
	w.operate()
	store := func(prompt, key string) queue.Stored {
		t.Helper()
		stored, err := w.queue.Store(context.Background(), queue.Event{Pool: p, Prompt: prompt, Followup: prompt,
			DedupID: prompt, Key: key, Priority: 3, Labels: map[string]string{"team": "a"}})
		must(t, err)
		return stored
	}
	one, blank := store("one", "k").Session.Name, store("blank", "").Session.Name
	w.answered(one, "one")
	w.answered(blank, "blank")
	w.pod(one).halfway(26)
	w.eventually("asked", func() bool { return w.asked(one) != nil && w.asked(blank) != nil })

	w.pod(blank).selfClose(" ")
	w.eventually("closed", func() bool { return w.over(blank) })
	w.queued(p, 0)
	w.pod(one).selfClose("left: the rest")
	w.eventually("closed", func() bool { return w.over(one) })
	w.queued(p, 1)
	// 26 is above the line of soft and under hard: other new Sessions start, the handoff waits.
	two := store("two", "").Session.Name
	w.answered(two, "two")
	time.Sleep(3 * time.Second)
	w.queued(p, 1)

	// Above the limit the pool holds; after the reset there is no figure, and the handoff starts.
	w.pod(two).say("usage.reported", map[string]any{"windows": map[string]any{
		"weekly": map[string]any{"percent": 60, "resets_at": time.Now().Add(15 * time.Second).Unix()}}})
	w.pod(two).say("turn.completed", nil)
	w.eventually("the follower", func() bool { return len(w.followers()) == 1 })
	next := w.followers()[0]
	want := fmt.Sprintf("Session %s closed itself at the usage limit of its pool. You continue its work with an empty "+
		"context: its conversation and its unpushed files are gone. This is its handoff. Check what it says before "+
		"you repeat a step. If nothing is left to do, say so and end.\n\nleft: the rest", one)
	var s v1alpha1.Session
	must(t, w.get(next, &s))
	if got := w.done(next)[0]; got != want || s.Spec.Priority != 3 || s.Spec.Labels["team"] != "a" {
		t.Errorf("%q, %d, %v", got, s.Spec.Priority, s.Spec.Labels)
	}
	if trigger := w.row0(next).Trigger; trigger == nil || trigger.Kind != "handoff" || trigger.From != one {
		t.Errorf("%+v", trigger)
	}
	if again := store("more", "k"); again.Outcome != queue.OutcomeSent || again.Session.Name != next {
		t.Errorf("the key: %+v", again)
	}
	// It was not asked, so its own self_close starts nothing.
	w.pod(next).selfClose("more")
	w.eventually("closed", func() bool { return w.over(next) })
	w.queued(p, 0)
	if got := w.followers(); len(got) > 1 {
		t.Errorf("%v", got)
	}
	w.clean()
}
