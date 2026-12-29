package worker_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/szymonrychu/any-agents-session-operator/api/v1alpha1"
	"github.com/szymonrychu/any-agents-session-operator/internal/worker"
)

func (w *world) runMax(d time.Duration) {
	w.t.Helper()
	var a v1alpha1.Agent
	must(w.t, w.get("a", &a))
	a.Spec.RunMax = metav1.Duration{Duration: d}
	must(w.t, k8s.Update(context.Background(), &a))
}

// ranFor makes the run of a session older.
func (w *world) ranFor(session string, d time.Duration) {
	w.t.Helper()
	var s v1alpha1.Session
	must(w.t, w.get(session, &s))
	before := s.DeepCopy()
	s.Status.RunningSince = &metav1.Time{Time: time.Now().Add(-d)}
	must(w.t, k8s.Status().Patch(context.Background(), &s, client.MergeFrom(before)))
}

// warnings are the texts a session got before its runMax.
func (w *world) warnings(session string) int {
	n := 0
	for _, text := range w.done(session) {
		if strings.Contains(text, "may run without a pause") {
			n++
		}
	}
	return n
}

func (w *world) paused(session string) bool {
	s := w.session(session)
	return s.Phase == v1alpha1.PhaseFinished && strings.HasPrefix(s.Message, "stopped after")
}

func TestRunMaxIsOffByDefault(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	first := name(w.enqueue(w.pool("p", 1), "one"))
	w.operate()
	w.first(first)
	w.ranFor(first, 1000*time.Hour)
	time.Sleep(3 * time.Second)
	if got := w.session(first); got.Phase != v1alpha1.PhaseRunning || w.warnings(first) != 0 {
		t.Errorf("%+v, processed %v", got, w.done(first))
	}
}

func TestRunMaxWarnsStopsAndContinues(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.runMax(10 * time.Second)
	p := w.pool("p", 1)
	first, second := name(w.enqueue(p, "one")), name(w.enqueue(p, "two"))
	stop := w.operate()
	w.first(first)
	w.eventually("the warning", func() bool { return w.warnings(first) == 1 })
	if got := w.session(first); got.Phase != v1alpha1.PhaseRunning || got.RunningSince == nil {
		t.Fatalf("stopped before the warning: %+v", got)
	}
	// Another operator takes over: it neither warns again nor starts the count anew.
	since := w.session(first).RunningSince
	stop()
	w.operate()
	w.eventually("the stop", func() bool { return w.paused(first) })
	if ran := w.session(first).LastActivity.Sub(since.Time); ran < 9*time.Second || ran > 40*time.Second {
		t.Errorf("stopped after %s", ran)
	}
	if n := w.warnings(first); n != 1 {
		t.Errorf("%d warnings", n)
	}
	if got := w.runsOf(first); len(got) != 1 || got[0].Reason != "run_max" {
		t.Errorf("%+v", got)
	}
	// Its slot is free, and it stays as it is until a message comes.
	w.eventually("the second", func() bool { return slices.Contains(w.done(second), "two") })
	if got := w.session(first); got.Run != 1 || w.row0(first).Ended {
		t.Errorf("%+v, %+v", got, w.row0(first))
	}
	must(t, w.add(first, "m", "go on"))
	w.eventually("the next run", func() bool { return slices.Contains(w.done(first), "go on") })
	if got := w.session(first); got.Run != 2 || got.RunTime != nil || got.RunningSince == nil || !got.RunningSince.After(since.Time) {
		t.Errorf("%+v", got)
	}
	// The resumed conversation knows the warning of the run before, and is warned all the same.
	p2 := w.pod(first)
	p2.mu.Lock()
	known := p2.stateOf("aaso:runmax:1:10s:0")
	p2.mu.Unlock()
	if known != "confirmed" {
		t.Errorf("the first warning is %s to the resumed run", known)
	}
	w.eventually("the warning of the new count", func() bool { return w.warnings(first) == 2 })
}

func TestACrashKeepsTheCountOfRunMax(t *testing.T) {
	w := newWorld(t)
	w.options = func(o *worker.Options) { o.ContinueBackoff = 100 * time.Millisecond }
	w.idle(0)
	w.runMax(time.Hour)
	first := name(w.enqueue(w.pool("p", 1), "one"))
	w.operate()
	w.first(first)
	w.ranFor(first, 30*time.Minute)
	w.pod(first).crash()
	w.eventually("the continuation", func() bool { s := w.session(first); return s.Run == 2 && s.Phase == v1alpha1.PhaseRunning })
	if got := w.session(first).RunTime; got == nil || got.Duration < 29*time.Minute || got.Duration > 32*time.Minute {
		t.Errorf("counted %v", got)
	}
}

func TestAPausedSessionEndsWhenIdle(t *testing.T) {
	w := newWorld(t)
	w.idle(0)
	w.runMax(3 * time.Second)
	first := name(w.enqueue(w.pool("p", 1), "one"))
	w.operate()
	uid := w.first(first)
	w.eventually("the stop", func() bool { return w.paused(first) })
	time.Sleep(time.Second)
	if w.over(first) {
		t.Fatal("ended with idleTimeout 0")
	}
	w.idle(time.Second)
	w.eventually("the end", func() bool { return w.over(first) })
	w.nothingLeft(first, uid)
}
