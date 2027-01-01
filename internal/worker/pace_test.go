package worker

import (
	"slices"
	"testing"
	"time"

	"k8s.io/utils/ptr"

	"github.com/damnedmaker/any-agents-session-operator/api/v1alpha1"
	"github.com/damnedmaker/any-agents-session-operator/internal/metrics"
)

func TestTheLineOfAWindow(t *testing.T) {
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	w := window{metrics.WindowWeekly, 20, 80, start, start.Add(7 * 24 * time.Hour)}
	for name, c := range map[string]struct {
		at   time.Duration
		line float64
	}{
		"before": {-time.Hour, 0}, "start": {0, 0}, "middle": {84 * time.Hour, 44}, "end": {168 * time.Hour, 88},
		"after": {200 * time.Hour, 88},
	} {
		if got := w.line(start.Add(c.at), 110); got != c.line {
			t.Errorf("%s: %v, want %v", name, got, c.line)
		}
	}
	// 20 of 80 is reached after a quarter of the window, at half the pace after half of it.
	for percent, want := range map[int32]time.Duration{100: 42 * time.Hour, 50: 84 * time.Hour, 10: 168 * time.Hour} {
		if got := w.back(percent); !got.Equal(start.Add(want)) {
			t.Errorf("at %d percent back under at %s", percent, got)
		}
	}
}

func TestTheWindowsOfALimit(t *testing.T) {
	now := time.Date(2027, 2, 15, 0, 0, 0, 0, time.UTC)
	reset := now.Add(time.Hour)
	used := map[string]metrics.Window{metrics.WindowFiveHour: {Percent: 7, ResetsAt: reset}}
	limit := &v1alpha1.UsageThreshold{FiveHour: ptr.To[int32](80), Weekly: ptr.To[int32](90)}
	known, unknown := limitedWindows(limit, metrics.KindPercent, used, 0, now)
	if want := []window{{metrics.WindowFiveHour, 7, 80, reset.Add(-5 * time.Hour), reset}}; !slices.Equal(known, want) ||
		!slices.Equal(unknown, []string{"no figure yet: weekly"}) {
		t.Errorf("%v, %v", known, unknown)
	}
	known, unknown = limitedWindows(&v1alpha1.UsageThreshold{Cost: ptr.To(10.0)}, metrics.KindCost, nil, 3, now)
	month := window{costWindow, 3, 10, time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)}
	if !slices.Equal(known, []window{month}) || unknown != nil || month.line(now, 100) != 5 {
		t.Errorf("%v, %v, line %v", known, unknown, month.line(now, 100))
	}
}

func TestWhenACloseApplies(t *testing.T) {
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	end := &v1alpha1.ClosePace{Percent: 140, NotBelow: ptr.To[int32](50)}
	for name, c := range map[string]struct {
		used   float64
		at     time.Duration
		line   float64
		closes bool
	}{
		"under notBelow":  {39, 0, 0, false},
		"at notBelow":     {40, 0, 0, true},
		"under the line":  {56, 84 * time.Hour, 56, false},
		"above the line":  {57, 84 * time.Hour, 56, true},
		"at the limit":    {80, 160 * time.Hour, 80, true},
		"under the limit": {79, 160 * time.Hour, 80, false},
	} {
		w := window{metrics.WindowWeekly, c.used, 80, start, start.Add(7 * 24 * time.Hour)}
		if line, ok := w.closes(start.Add(c.at), end); line != c.line || ok != c.closes {
			t.Errorf("%s: %v %v", name, line, ok)
		}
	}
}
