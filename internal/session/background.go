package session

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/damnedmaker/any-agents-session-operator/internal/hooks"
)

// Claude's background work (shells, subagents, monitors, scheduled wakeups) outlives its turns.
// The Stop hook lists what is unfinished. A turn that is interrupted or fails runs no Stop, so
// the starts seen by PostToolUse and the ends reported by task notifications fill the gap.

var (
	taskID     = regexp.MustCompile(`<task-id>([^<]+)</task-id>`)
	taskStatus = regexp.MustCompile(`<status>[^<]+</status>`) // absent from a monitor's progress
)

// Bounds of the names of the unfinished work, so that an event stays small.
const maxLabels, maxLabel = 20, 200

// task is one unfinished piece of background work. A scheduled wakeup has no label.
type task struct {
	since time.Time // first seen
	label string    // type and description, not redacted
}

// label names a task by its type and description. Claude Code describes a shell that was given no
// description by its command line, which may hold a secret: such a description is left out.
func label(kind, description, command string) string {
	head := func(v string) string { // without the mark of a clipped value, "… [+N chars]"
		v, _, _ = strings.Cut(strings.TrimSpace(v), "…")
		return v
	}
	if d, c := head(description), head(command); c != "" && (strings.HasPrefix(c, d) || strings.HasPrefix(d, c)) {
		description = ""
	}
	return strings.TrimSpace(kind + " " + description)
}

// unfinishedLocked names the background work that has not finished. A label is redacted before it
// is cut, as a cut secret is not recognised.
func (s *Session) unfinishedLocked() (out []string) {
	for _, t := range s.background {
		if t.label != "" {
			label := s.cfg.Redactor.Redact(t.label)
			out = append(out, strings.ToValidUTF8(label[:min(len(label), maxLabel)], ""))
		}
	}
	slices.Sort(out)
	return out[:min(len(out), maxLabels)]
}

// Background counts the unfinished background tasks first seen less than max ago; 0 is no limit.
func (s *Session) Background(max time.Duration) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, t := range s.background {
		if max <= 0 || time.Since(t.since) < max {
			n++
		}
	}
	return n
}

// listedLocked replaces the tasks with the Stop hook's list.
func (s *Session) listedLocked(p hooks.Payload) {
	if p.BackgroundTasks == nil {
		return
	}
	listed := map[string]task{}
	for i, t := range append(p.BackgroundTasks, p.SessionCrons...) {
		known, ok := s.background[t.ID]
		if !ok {
			known.since = time.Now()
		}
		if i < len(p.BackgroundTasks) {
			known.label = label(t.Type, t.Description, t.Command)
		}
		listed[t.ID] = known
	}
	s.background = listed
}

func (s *Session) startedLocked(p hooks.Payload) {
	var r struct {
		BackgroundTaskID string `json:"backgroundTaskId"`
		AgentID          string `json:"agentId"`
		IsAsync          bool   `json:"isAsync"`
		TaskID           string `json:"taskId"`
		ID               string `json:"id"`
	}
	if json.Unmarshal(p.ToolResponse, &r) != nil {
		return
	}
	var in struct {
		Description string `json:"description"`
	}
	_ = json.Unmarshal(p.ToolInput, &in) // without one the type alone names it
	id, kind := r.BackgroundTaskID, "shell"
	switch {
	case r.IsAsync:
		id, kind = r.AgentID, "subagent"
	case p.ToolName == "Monitor":
		id, kind = r.TaskID, "monitor"
	case p.ToolName == "CronCreate":
		id, kind = r.ID, ""
	}
	if _, known := s.background[id]; id != "" && !known {
		// The input of CronCreate has no description: a wakeup gets no label.
		s.background[id] = task{since: time.Now(), label: strings.TrimSpace(kind + " " + in.Description)}
	}
}

func (s *Session) reportedLocked(prompt string) {
	if !strings.HasPrefix(strings.TrimSpace(prompt), "<task-notification>") || !taskStatus.MatchString(prompt) {
		return
	}
	if m := taskID.FindStringSubmatch(prompt); m != nil {
		delete(s.background, m[1])
	}
}
