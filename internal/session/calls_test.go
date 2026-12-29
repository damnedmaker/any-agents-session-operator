package session

import (
	"context"
	"testing"
	"time"

	"github.com/szymonrychu/any-agents-session-operator/internal/hooks"
	"github.com/szymonrychu/any-agents-session-operator/internal/transcript"
)

func (h *harness) calling() time.Time {
	_, _, _, calling, _ := h.sess.NudgeState()
	return calling
}

func (h *harness) waitCalling() {
	h.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); h.calling().IsZero(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			h.t.Fatalf("no call is open; events: %v", h.events.types())
		}
	}
}

func (h *harness) record(line string) {
	h.sess.onTranscript(transcript.ParseLine([]byte(line), nil))
}

func callRecord(message, id string) string {
	return `{"type":"assistant","message":{"id":"` + message + `","content":[{"type":"tool_use","id":"` + id + `","name":"Bash"}]}}`
}

func TestOnlyStartedCallsOfTheMainAgentAreTimed(t *testing.T) {
	h := newHarness(t, scenario("", turnOf("slow", false, 0, `{"sleep": 30}`)))
	h.start()
	h.submit("slow one")
	h.wait("turn started", ofType("turn.started"))
	ctx := context.Background()

	// A subagent's own long call.
	_ = h.sess.onToolStart(ctx, hooks.Payload{AgentID: "a", ToolUseID: "sub"})
	h.record(`{"type":"assistant","isSidechain":true,"agentId":"a","message":{"id":"s1","content":[{"type":"tool_use","id":"sub","name":"Bash"}]}}`)
	if c := h.calling(); !c.IsZero() {
		t.Fatalf("a subagent's call is timed: %v", c)
	}

	// Two calls of one message, run one after the other.
	h.record(callRecord("m1", "t1"))
	h.record(callRecord("m1", "t2"))
	if c := h.calling(); !c.IsZero() {
		t.Fatalf("a call that did not start is timed: %v", c)
	}
	_ = h.sess.onToolStart(ctx, hooks.Payload{ToolUseID: "t1"})
	first := h.calling()
	h.record(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`)
	if c := h.calling(); !c.IsZero() {
		t.Fatalf("the second call is timed before its start: %v", c)
	}
	_ = h.sess.onToolStart(ctx, hooks.Payload{ToolUseID: "t2"})
	if c := h.calling(); !c.After(first) {
		t.Fatalf("the second call began %v, the first %v", c, first)
	}

	// Claude discarded m1: t2 gets no result.
	h.record(callRecord("m2", "t3"))
	if c := h.calling(); !c.IsZero() {
		t.Fatalf("a call of an earlier message is timed: %v", c)
	}
}

func TestASubagentsCallClosesNoDialogOfAMainCall(t *testing.T) {
	h := newHarness(t, scenario("", turnOf("slow", false, 0, `{"sleep": 30}`)))
	h.start()
	h.submit("slow one")
	h.wait("turn started", ofType("turn.started"))
	ctx := context.Background()
	open := func() {
		h.sess.mu.Lock()
		defer h.sess.mu.Unlock()
		h.sess.dialogOpen = true
	}

	open() // no call of the main agent: the subagent's own dialog
	_ = h.sess.onToolDone(ctx, hooks.Payload{AgentID: "a", ToolUseID: "sub"})
	if h.dialogOpen() {
		t.Fatal("the subagent's dialog stays open")
	}
	_ = h.sess.onToolStart(ctx, hooks.Payload{ToolUseID: "t1"})
	open()
	_ = h.sess.onToolDone(ctx, hooks.Payload{AgentID: "a", ToolUseID: "sub"})
	if !h.dialogOpen() {
		t.Fatal("a subagent closed the dialog of a main call")
	}
	_ = h.sess.onToolDone(ctx, hooks.Payload{ToolUseID: "t1"})
	if h.dialogOpen() {
		t.Fatal("the dialog stays open after the main call")
	}

	// A foreground subagent: the Agent call only waits, and the next call has not started.
	h.record(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`)
	for _, tool := range []string{"Agent", "Task"} {
		_ = h.sess.onToolStart(ctx, hooks.Payload{ToolUseID: tool, ToolName: tool})
		h.record(callRecord("m1", "later"))
		open()
		_ = h.sess.onToolDone(ctx, hooks.Payload{AgentID: "a", ToolUseID: "sub"})
		if h.dialogOpen() {
			t.Fatalf("the subagent's dialog stays open during %s", tool)
		}
	}
}

func TestAnInterruptedCallIsNotTimedInTheNextTurn(t *testing.T) {
	h := newHarness(t, scenario("",
		turnOf("long", false, 0, `{"tool": "Bash", "sleep": 30}`),
		turnOf("next", false, 0, `{"sleep": 30}`)))
	h.start()
	h.submit("long one")
	h.waitCalling()
	if err := h.sess.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.wait("interrupted", ofType("turn.interrupted"))
	h.waitState(StateReady)
	// The hook of a call can arrive after the interrupt ended its turn.
	_ = h.sess.onToolStart(context.Background(), hooks.Payload{ToolUseID: "late"})
	h.submit("next one")
	if c := h.calling(); !c.IsZero() {
		t.Fatalf("the interrupted call is still timed: %v", c)
	}
}
