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

func TestWhenASlowedSessionIsAllClear(t *testing.T) {
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	end := start.Add(7 * 24 * time.Hour)
	now := start.Add(84 * time.Hour) // the line is 40 of 80, and back under it 36
	until := "weekly until " + end.Format(time.RFC3339)
	limit := &v1alpha1.UsageThreshold{Weekly: ptr.To[int32](80), Pace: &v1alpha1.Pace{Soft: &v1alpha1.SoftPace{
		Percent: 100, NotBelow: ptr.To[int32](10), Back: v1alpha1.SoftBack{Message: "{window} {used} {line}"}}}}
	week := func(used float64) []window { return []window{{metrics.WindowWeekly, used, 80, start, end}} }
	told := []window{{name: metrics.WindowWeekly, end: end}}
	over := []window{{name: metrics.WindowWeekly, end: now}} // it has reset
	for name, c := range map[string]struct {
		windows, told []window
		above         int
		held          []string
		text          string
	}{
		"never told":                     {week(39), nil, 0, nil, allClear},
		"under notBelow":                 {[]window{{metrics.WindowWeekly, 7, 80, now, end}}, nil, 0, nil, allClear},
		"above":                          {week(41), told, 1, []string{until}, ""},
		"between the lines":              {week(37), told, 0, []string{until}, ""},
		"at the back line":               {week(36), told, 0, nil, "weekly 36% 36%"},
		"reset, no figure":               {nil, over, 0, nil, "weekly 0% 8%"},
		"reset, between the lines":       {week(37), over, 0, nil, "weekly 37% 40%"},
		"reset, above again":             {week(41), over, 1, []string{until}, ""},
		"no figure yet":                  {nil, told, 0, []string{until}, ""},
		"a window no more limited":       {nil, []window{{name: metrics.WindowFiveHour, end: end}}, 0, nil, allClear},
		"one of two windows still holds": {week(37), append(over, told...), 0, []string{until}, ""},
	} {
		above, held, text := softNow(limit, c.windows, c.told, now)
		if len(above) != c.above || !slices.Equal(held, c.held) || text != c.text {
			t.Errorf("%s: %v %q %q", name, above, held, text)
		}
	}
	limit.Pace.Soft.Back.Percent = 50
	if _, held, _ := softNow(limit, week(21), told, now); !slices.Equal(held, []string{until}) {
		t.Errorf("above an own back line: %q", held)
	}
	if got := slowed(until); !slices.Equal(got, told) {
		t.Errorf("%v", got)
	}
}
