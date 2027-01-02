// Package metrics holds the business metrics of the operator and what the events of a run add to
// them. The pod writes the events, so every label and number of them is bounded here.
package metrics

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/damnedmaker/any-agents-session-operator/internal/events"
)

// Metric names, with their labels in the order of Sample.Labels.
const (
	QueueItems      = "aaso_queue_items"               // pool, state
	QueueOldestWait = "aaso_queue_oldest_wait_seconds" // pool
	QueueWait       = "aaso_queue_wait_seconds"        // histogram: pool, kind
	Sessions        = "aaso_sessions"                  // pool, phase
	AboveHard       = "aaso_sessions_above_hard"       // pool
	Runs            = "aaso_runs_total"                // pool, agent, reason
	OldestTurn      = "aaso_oldest_turn_seconds"       // pool, agent
	Turns           = "aaso_turns_total"               // pool, agent, result
	TurnDuration    = "aaso_turn_duration_seconds"     // histogram: agent
	Tokens          = "aaso_tokens_total"              // agent, model, type, subagent_type
	ToolCalls       = "aaso_tool_calls_total"          // agent, tool, result
	UsagePercent    = "aaso_usage_percent"             // auth, window
	UsageReset      = "aaso_usage_reset_timestamp_seconds"
	Cost            = "aaso_cost_usd_total"        // auth, agent
	Nudges          = "aaso_nudges_total"          // pool, agent, nudge
	Compactions     = "aaso_compactions_total"     // agent, kind
	ContextTokens   = "aaso_context_tokens"        // pool, agent, session, subagent, type, model
	ContextWindow   = "aaso_context_window_tokens" // pool, agent, session, subagent, type, model
	ContextPeak     = "aaso_context_peak_tokens"   // histogram: agent, kind
	AgentInfo       = "aaso_agent_info"            // agent, project
)

// Other stands for every name outside the set of a label; Main for the main agent.
const Other, Main = "other", "main"

// Bucket bounds of the histograms.
var (
	WaitBuckets = []float64{1, 5, 15, 60, 300, 900, 3600, 14400}
	TurnBuckets = []float64{5, 15, 60, 300, 900, 3600, 14400}
	// ContextBuckets are tokens.
	ContextBuckets = []float64{25e3, 50e3, 100e3, 150e3, 200e3, 300e3, 400e3, 600e3, 1e6}
)

const (
	// MaxSeconds is the longest wait or turn that counts.
	MaxSeconds = 30 * 24 * 3600
	maxTokens  = 100_000_000 // of one message, far above any context
	// maxRunModels bounds the models of one run: the pod names them.
	maxRunModels  = 16
	maxBackground = 10 // unfinished work kept of a turn's end
)

// Run names a run and the labels of its metrics. Pool and Agent are "namespace/name"; a session
// without a pool has the pool "none".
type Run struct {
	UID                             string
	Run                             int32
	Namespace, Session, Pool, Agent string
	Login                           *Login // nil: the usage of the run is not counted
	// Nudges are the names the Agent configures: no other one becomes a label.
	Nudges []string
}

// RunState is what the events of a run said so far.
type RunState struct {
	Seen      bool // any event
	Turns     bool // any event of a turn
	Completed bool // a turn completed before the run was closing
	Open      bool // a turn or its message is left unfinished
	Closing   bool
	OpenSince time.Time // zero unless a turn runs
	ExitCode  *int
	Windows   map[string]Window // the windows the run reported, by name
	// Tokens is what the messages of all agents of the run used, of every kind.
	Tokens int64 `json:"tokens,omitempty"`
	// Models is the same by model and kind, at most maxRunModels of them beside Other.
	Models  map[string]ModelTokens `json:"models,omitempty"`
	Context *Context               `json:"context,omitempty"`
	Agents  map[string]*Track      `json:"agents,omitempty"`
	// Types are those of the subagents that have no entry of their own.
	Types map[string]string `json:"types,omitempty"`
	// Background is the work that had not finished when the last turn ended.
	Background []string `json:"background,omitempty"`
}

// ModelTokens are the tokens one model used.
type ModelTokens struct {
	Input         int64 `json:"input"`
	Output        int64 `json:"output"`
	CacheRead     int64 `json:"cacheRead"`
	CacheCreation int64 `json:"cacheCreation"`
}

// spent adds the token samples of one message to the run.
func (s *RunState) spent(samples []Sample) {
	for _, x := range samples {
		n := int64(x.Value)
		s.Tokens += n
		model := x.Labels[1]
		if _, ok := s.Models[model]; !ok {
			named := len(s.Models)
			if _, ok := s.Models[Other]; ok {
				named--
			}
			if named >= maxRunModels {
				model = Other
			}
		}
		if s.Models == nil {
			s.Models = map[string]ModelTokens{}
		}
		m := s.Models[model]
		switch x.Labels[2] {
		case "input":
			m.Input += n
		case "output":
			m.Output += n
		case "cache_read":
			m.CacheRead += n
		case "cache_creation":
			m.CacheCreation += n
		}
		s.Models[model] = m
	}
}

// Sample adds Value to one series. A histogram is kept as the series name_bucket (the last label
// is the bound; each counts all observations up to it, so a missing one is zero), name_sum and
// name_count.
type Sample struct {
	Name   string
	Labels []string
	Value  float64
	Seq    uint64 // of the event it comes from; zero if of none
}

// Gauges are the values the database gives at a scrape, as samples of their metrics.
type Gauges struct {
	Items, OldestWait, OldestTurn []Sample
}

// Observe is one observation of a histogram of seconds.
func Observe(name string, labels []string, seconds float64, buckets []float64) []Sample {
	return observation(name, labels, min(max(seconds, 0), MaxSeconds), buckets)
}

func observation(name string, labels []string, value float64, buckets []float64) []Sample {
	out := []Sample{{Name: name + "_sum", Labels: labels, Value: value}, {Name: name + "_count", Labels: labels, Value: 1}}
	for _, b := range buckets {
		if value <= b {
			le := strconv.FormatFloat(b, 'f', -1, 64)
			out = append(out, Sample{Name: name + "_bucket", Labels: append(slices.Clone(labels), le), Value: 1})
		}
	}
	return out
}

// Fold takes one event of a run into s and returns what it adds to the counters. e.Seq is the
// seq under which the event is stored. mcpServers are the servers the Agent links, models the own
// models of its login.
func Fold(s *RunState, run Run, mcpServers, models []string, e events.Event) []Sample {
	s.Seen = true
	var out []Sample
	switch e.Type {
	case events.TurnStarted, events.TurnCompleted, events.TurnFailed, events.TurnInterrupted:
		if e.AgentID == "" {
			out = s.turn(run, e)
		}
	case events.RunClosing:
		s.Closing = true
	case events.RunEnded:
		s.ExitCode, s.OpenSince = e.ExitCode, time.Time{}
	case events.AgentUsage:
		out = tokens(run, models, s.subagentType(e.AgentID), e)
		s.spent(out)
		s.used(models, e)
	case events.SubagentStarted:
		s.started(e)
	case events.SessionCompacted:
		out = s.compacted(run, e)
	case events.UsageReported:
		out = s.usage(run, e)
	case events.SessionNudged:
		name := e.Name
		if !slices.Contains(run.Nudges, name) {
			name = Other
		}
		out = []Sample{{Name: Nudges, Labels: []string{run.Pool, run.Agent, name}, Value: 1}}
	case events.AgentToolResult:
		s.toolResult(e)
		result := "ok"
		if e.IsError {
			result = "error"
		}
		out = []Sample{{Name: ToolCalls, Labels: []string{run.Agent, tool(e.Name, mcpServers), result}, Value: 1}}
	}
	for i := range out {
		out[i].Seq = e.Seq
	}
	return out
}

// turn follows the report of a run: a turn that starts after run.closing is the handover, which
// opens nothing and whose end is no work done. The metrics count it like any turn.
func (s *RunState) turn(run Run, e events.Event) []Sample {
	s.Turns = true
	var result string
	switch e.Type {
	case events.TurnStarted:
		s.Open = s.Open || !s.Closing
		// A time that does not parse leaves the turn out of the oldest one.
		s.OpenSince, _ = time.Parse(time.RFC3339Nano, e.Time)
		return nil
	case events.TurnCompleted:
		result = "completed"
		s.Completed, s.Open = s.Completed || !s.Closing, false
	case events.TurnInterrupted:
		result = "interrupted"
		s.Open = false
	default:
		result = "failed"
		// The wrapper fails the turn it cuts itself; claude is then not there for another.
		if !s.Closing {
			s.Open = e.Reason == "session_stopped" || e.Reason == "claude_exited"
		}
	}
	s.OpenSince, s.Background = time.Time{}, nil
	for _, label := range e.Background[:min(len(e.Background), maxBackground)] {
		s.Background = append(s.Background, clip(label))
	}
	out := []Sample{{Name: Turns, Labels: []string{run.Pool, run.Agent, result}, Value: 1}}
	if e.DurationMS != nil {
		out = append(out, Observe(TurnDuration, []string{run.Agent}, float64(*e.DurationMS)/1000, TurnBuckets)...)
	}
	return out
}

// modelName limits what may become a label; how many per agent is up to the store.
var modelName = regexp.MustCompile(`^claude-[a-z0-9.-]{1,60}$`)

// model is the name as a label and a context entry take it.
func model(name string, models []string) string {
	if !modelName.MatchString(name) && !slices.Contains(models, name) {
		return Other
	}
	return name
}

func tokens(run Run, models []string, subagent string, e events.Event) []Sample {
	if e.Usage == nil {
		return nil
	}
	model := model(e.Model, models)
	var out []Sample
	for _, t := range []struct {
		kind string
		n    int
	}{
		{"input", e.Usage.InputTokens}, {"output", e.Usage.OutputTokens},
		{"cache_read", e.Usage.CacheReadTokens}, {"cache_creation", e.Usage.CacheCreationTokens},
	} {
		if t.n > 0 {
			out = append(out, Sample{Name: Tokens, Labels: []string{run.Agent, model, t.kind, subagent}, Value: float64(min(t.n, maxTokens))})
		}
	}
	return out
}

// claudeTools are the tools Claude Code brings itself.
var claudeTools = []string{
	"Agent", "AskUserQuestion", "Bash", "BashOutput", "CronCreate", "CronDelete", "CronList", "Edit",
	"EnterPlanMode", "EnterWorktree", "ExitPlanMode", "ExitWorktree", "Glob", "Grep", "KillBash",
	"KillShell", "LS", "LSP", "ListMcpResourcesTool", "Monitor", "MultiEdit", "NotebookEdit",
	"NotebookRead", "Read", "ReadMcpResourceTool", "SendMessage", "Skill", "SlashCommand",
	"StructuredOutput", "Task", "TaskCreate", "TaskGet", "TaskList", "TaskOutput", "TaskStop",
	"TaskUpdate", "TodoWrite", "ToolSearch", "WebFetch", "WebSearch", "Write",
}

// unsafeInToolName is what claude replaces in the server part of a tool name.
var unsafeInToolName = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func tool(name string, mcpServers []string) string {
	if slices.Contains(claudeTools, name) {
		return name
	}
	// The longest match, as a server name may hold "__" itself.
	found, length := Other, 0
	for _, s := range mcpServers {
		prefix := "mcp__" + unsafeInToolName.ReplaceAllString(s, "_") + "__"
		if len(prefix) > length && strings.HasPrefix(name, prefix) {
			found, length = "mcp:"+s, len(prefix)
		}
	}
	return found
}
