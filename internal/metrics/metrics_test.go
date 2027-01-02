package metrics

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/damnedmaker/any-agents-session-operator/internal/events"
	"github.com/damnedmaker/any-agents-session-operator/internal/transcript"
)

var run = Run{UID: "u", Run: 1, Pool: "ns/p", Agent: "ns/a"}

// The cases of TestReportOfAClosingRun in internal/worker.
func TestFoldOfAClosingRun(t *testing.T) {
	var (
		started = events.Event{Type: events.TurnStarted, Time: "2026-12-23T18:00:00.000Z"}
		done    = events.Event{Type: events.TurnCompleted}
		closing = events.Event{Type: events.RunClosing}
		stopped = events.Event{Type: events.TurnFailed, Reason: "session_stopped"}
		ended   = func(code int) events.Event { return events.Event{Type: events.RunEnded, ExitCode: &code} }
	)
	for name, c := range map[string]struct {
		events          []events.Event
		completed, open bool
		code, turns     int
		openSince       bool
	}{
		"idle, handover cut at its deadline":    {events: []events.Event{started, done, closing, started, stopped, ended(0)}, completed: true, turns: 2},
		"idle, pod killed during the handover":  {events: []events.Event{started, done, closing, started}, completed: true, code: -1, turns: 1, openSince: true},
		"turn cut by the signal":                {events: []events.Event{started, closing, stopped, ended(5)}, open: true, code: 5, turns: 1},
		"handover completes after the cut turn": {events: []events.Event{started, closing, stopped, started, done, ended(5)}, code: 5, turns: 2},
	} {
		var (
			s     RunState
			turns int
		)
		for _, e := range c.events {
			for _, x := range Fold(&s, run, nil, nil, e) {
				if x.Name == Turns {
					turns += int(x.Value)
				}
			}
		}
		code := -1
		if s.ExitCode != nil {
			code = *s.ExitCode
		}
		if !s.Seen || !s.Turns || s.Completed != c.completed || s.Open != c.open || code != c.code ||
			s.OpenSince.IsZero() == c.openSince || turns != c.turns {
			t.Errorf("%s: %+v code %d turns %d", name, s, code, turns)
		}
	}
}

func TestFoldBoundsWhatThePodNames(t *testing.T) {
	var s RunState
	labels := func(e events.Event) (out [][]string, values []float64) {
		for _, x := range Fold(&s, run, []string{"git.lab", "git.lab__x"}, []string{"team/large"}, e) {
			out, values = append(out, x.Labels), append(values, x.Value)
		}
		return
	}
	for tool, want := range map[string]string{
		"Bash": "Bash", "mcp__git_lab__list": "mcp:git.lab", "mcp__git_lab__x__list": "mcp:git.lab__x",
		"mcp__other__list": "other", "mcp__git_lab": "other", "Invented": "other", "": "other",
	} {
		got, _ := labels(events.Event{Type: events.AgentToolResult, Name: tool, IsError: true})
		if len(got) != 1 || !slices.Equal(got[0], []string{"ns/a", want, "error"}) {
			t.Errorf("%q: %v", tool, got)
		}
	}
	got, values := labels(events.Event{Type: events.AgentUsage, Model: "claude-x\x00", AgentID: "sub",
		Usage: &transcript.TokenUsage{InputTokens: 1 << 60, OutputTokens: -5}})
	if len(got) != 1 || !slices.Equal(got[0], []string{"ns/a", "other", "input", Other}) || values[0] != maxTokens {
		t.Errorf("usage: %v %v", got, values)
	}
	for model, want := range map[string]string{"team/large": "team/large", "team/other": "other", "claude-a-1": "claude-a-1"} {
		got, _ := labels(events.Event{Type: events.AgentUsage, Model: model, Usage: &transcript.TokenUsage{InputTokens: 1}})
		if len(got) != 1 || !slices.Equal(got[0], []string{"ns/a", want, "input", Main}) {
			t.Errorf("model %q: %v", model, got)
		}
	}
	for ms, want := range map[int64]float64{-1000: 0, 1 << 62: MaxSeconds, 1500: 1.5} {
		var sum float64 = -1
		for _, x := range Fold(&s, run, nil, nil, events.Event{Type: events.TurnCompleted, DurationMS: &ms}) {
			if x.Name == TurnDuration+"_sum" {
				sum = x.Value
			}
		}
		if sum != want {
			t.Errorf("duration %d: %v", ms, sum)
		}
	}
	Fold(&s, run, nil, nil, events.Event{Type: events.TurnCompleted,
		Background: append([]string{"shell a\x00\n," + strings.Repeat("x", 100)}, make([]string, 20)...)})
	if len(s.Background) != maxBackground || s.Background[0] != "shell a___"+strings.Repeat("x", maxName-10) {
		t.Errorf("background %d %q", len(s.Background), s.Background)
	}
	Fold(&s, run, nil, nil, events.Event{Type: events.TurnCompleted})
	if s.Background != nil {
		t.Errorf("background left %q", s.Background)
	}
}

func TestTokensCarryTheSubagentType(t *testing.T) {
	var s RunState
	for i := range maxTypes + 1 {
		fold(&s, events.Event{Type: events.SubagentStarted, AgentID: strconv.Itoa(i), AgentType: "Explore"},
			events.Event{Type: events.SubagentStarted, AgentID: strconv.Itoa(i), AgentType: "Plan"}) // the first one stays
	}
	for id, want := range map[string]string{
		"": Main, "0": "Explore", strconv.Itoa(maxSubagents): "Explore", strconv.Itoa(maxTypes - 1): "Explore",
		strconv.Itoa(maxTypes): Other, "never-started": Other,
	} {
		got := fold(&s, used(id, 1, 0))
		if len(got) != 1 || got[0].Labels[3] != want {
			t.Errorf("subagent %q: %v", id, got)
		}
	}
	// A type does not give an entry.
	if len(s.Agents) != maxSubagents+1 || len(s.Types) != maxTypes-maxSubagents { // one track is of the main agent
		t.Errorf("%d tracks, %d types", len(s.Agents), len(s.Types))
	}
}

func TestFoldCountsTokensOfAllKinds(t *testing.T) {
	var s RunState
	e := events.Event{Type: events.AgentUsage, Usage: &transcript.TokenUsage{
		InputTokens: 1, OutputTokens: 20, CacheReadTokens: 300, CacheCreationTokens: 4000,
	}}
	Fold(&s, run, nil, nil, e)
	e.AgentID = "sub"
	Fold(&s, run, nil, nil, e)
	if s.Tokens != 8642 {
		t.Errorf("tokens %d", s.Tokens)
	}
	if want := (ModelTokens{Input: 2, Output: 40, CacheRead: 600, CacheCreation: 8000}); len(s.Models) != 1 || s.Models[Other] != want {
		t.Errorf("models %+v", s.Models)
	}
	// The pod names the models: a run keeps only so many.
	for i := range 2 * maxRunModels {
		e.Model = fmt.Sprintf("claude-m%d", i)
		Fold(&s, run, nil, nil, e)
	}
	if len(s.Models) != maxRunModels+1 || s.Models[Other].Input != int64(2+maxRunModels) {
		t.Errorf("%d models, other %+v", len(s.Models), s.Models[Other])
	}
}

// Only a configured name becomes a label: the pod writes the event.
func TestANudgeIsCountedByItsName(t *testing.T) {
	var s RunState
	for name, want := range map[string]string{"idle": "idle", "made-up": Other} {
		out := Fold(&s, Run{Pool: "p", Agent: "a", Nudges: []string{"idle"}}, nil, nil,
			events.Event{Type: events.SessionNudged, Name: name})
		if len(out) != 1 || out[0].Name != Nudges || !slices.Equal(out[0].Labels, []string{"p", "a", want}) {
			t.Errorf("%s: %v", name, out)
		}
	}
}
