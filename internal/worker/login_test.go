package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/szymonrychu/any-agents-session-operator/internal/metrics"
)

// stored answers the reads of one login with the percentage and reset it holds.
type stored struct {
	Queue
	percent float64
	reset   time.Time // zero: the window has reset
	err     error
}

func (s *stored) LoginUsage(context.Context, string, metrics.Login) (map[string]metrics.Window, float64, error) {
	out := map[string]metrics.Window{}
	if !s.reset.IsZero() {
		out[metrics.WindowWeekly] = metrics.Window{Percent: s.percent, ResetsAt: s.reset}
	}
	return out, 0, s.err
}

func TestAWindowNeverGoesDownBeforeItResets(t *testing.T) {
	q := &stored{}
	f := &follower{Options: Options{Queue: q}}
	var of loginFigures
	first := time.Unix(1798282800, 0)
	for i, step := range []struct {
		percent float64
		reset   time.Time
		err     error
		want    float64
	}{
		{80, first, nil, 80},
		{79, first, nil, 80},
		{80, first, nil, 80},
		{0, time.Time{}, errors.New("no database"), 80}, // the last known
		{0, time.Time{}, nil, 0},                        // reset
		{5, first.Add(time.Hour), nil, 5},
		{3, first.Add(2 * time.Hour), nil, 3}, // the next window at once
	} {
		q.percent, q.reset, q.err = step.percent, step.reset, step.err
		if err := f.loginUsage(t.Context(), "ns", metrics.Login{}, &of); !errors.Is(err, step.err) {
			t.Fatal(err)
		}
		if got := of.told.SevenDayPercent; got != step.want {
			t.Errorf("step %d: told %v, want %v", i, got, step.want)
		}
	}
}
