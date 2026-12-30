package wrapper

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/damnedmaker/any-agents-session-operator/internal/wrapperclient"
)

var configured = []wrapperclient.Nudge{
	{Name: "idle", Text: "rest", ContextLimit: 200_000, InactivityTime: 15 * time.Minute},
	{Name: "size", Text: "big", ContextLimit: 400_000},
	{Name: "away", Text: "away", InactivityTime: time.Hour},
	{Name: "wait", Text: "slow", ContextLimit: 100, ToolWaitTime: 10 * time.Minute},
	{Name: "spent", Text: "costly", SessionTokenUsage: 5_000_000},
	{Name: "both", Text: "costly and big", ContextLimit: 300_000, SessionTokenUsage: 5_000_000},
}

func names(due []wrapperclient.Nudge) (out []string) {
	for _, n := range due {
		out = append(out, n.Name)
	}
	return out
}

func TestEveryConditionOfANudgeHasToHold(t *testing.T) {
	for _, c := range []struct {
		tokens, minutes, waiting int
		used                     int64
		want                     []string
	}{
		{200_000, 15, 0, 0, nil},
		{200_001, 14, 0, 0, nil},
		{200_001, 15, 0, 0, []string{"idle"}},
		{400_001, 0, 0, 0, []string{"size"}},
		{0, 60, 0, 0, []string{"away"}},
		{400_001, 60, 0, 0, []string{"idle", "size", "away"}},
		{101, 0, 10, 0, []string{"wait"}},
		{101, 0, 9, 0, nil},
		{100, 0, 10, 0, nil},
		{0, 0, 0, 4_999_999, nil},
		{300_000, 0, 0, 5_000_000, []string{"spent"}},
		{300_001, 0, 0, 5_000_000, []string{"spent", "both"}},
	} {
		due, _ := decide(configured, facts{c.tokens, time.Duration(c.minutes) * time.Minute,
			time.Duration(c.waiting) * time.Minute, wrapperclient.Usage{SessionTokens: c.used}}, nil)
		if got := names(due); !slices.Equal(got, c.want) {
			t.Errorf("%d tokens, %d min, %d used: %q, want %q", c.tokens, c.minutes, c.used, got, c.want)
		}
	}
}

func TestANudgeIsSaidAgainOnlyAfterItStoppedHolding(t *testing.T) {
	said := map[string]bool{"size": true}
	due, still := decide(configured, facts{tokens: 900_000}, said)
	if len(due) != 0 || !maps.Equal(still, said) {
		t.Errorf("with more context: %q %v", names(due), still)
	}
	due, still = decide(configured, facts{tokens: 400_000}, said)
	if len(due) != 0 || len(still) != 0 {
		t.Errorf("at the limit: %q %v", names(due), still)
	}
}

func withNudges(nudges ...wrapperclient.Nudge) func(*Config) {
	return func(c *Config) {
		c.NudgeEvery = 50 * time.Millisecond
		c.SelfCompaction = true
		c.Nudges = nudges
	}
}

func idleNudge(after time.Duration) wrapperclient.Nudge {
	return wrapperclient.Nudge{Name: "idle", Text: "Rest now, $(HOME).", ContextLimit: 1000, InactivityTime: after}
}

func sizeNudge(limit int) wrapperclient.Nudge {
	return wrapperclient.Nudge{Name: "size", Text: "Compact now.", ContextLimit: limit}
}

// selfCommand is off in these: the nudged /compact goes through all the same.
func TestAnIdleSessionIsNudgedAndCompacts(t *testing.T) {
	g := newRig(t, scripted(t,
		turnOf("^go", map[string]any{"context": 5000}, map[string]any{"text": "worked"}),
		turnOf("^Rest", call("self_command", map[string]any{"command": "/compact keep 7"}), map[string]any{"text": "will do"})),
		withNudges(idleNudge(time.Second)))
	ev := g.events("")
	g.start("go")
	worked := ev.wait(t, "worked", textIs("worked"))
	ev.wait(t, "the work over", completes(worked.Data["turn_id"]))
	rested := time.Now()
	nudged := ev.wait(t, "nudged", typed("session.nudged"))
	if nudged.Data["name"] != "idle" || nudged.Data["context_tokens"] != float64(5005) {
		t.Errorf("session.nudged = %v", nudged.Data)
	}
	ev.wait(t, "the nudge in the history", func(e sse) bool {
		text, _ := e.Data["text"].(string)
		return e.Type == "user.message" && e.Data["source"] == "nudge" && text == "Rest now, $(HOME)."
	})
	ev.wait(t, "compacted", typed("session.compacted"))
	time.Sleep(time.Second)
	_, out := g.do("GET", "/v1/state", "")
	if idle, _ := out["idle_ms"].(float64); idle < float64(time.Since(rested).Milliseconds()-200) {
		t.Errorf("idle_ms = %v, %v after the work", idle, time.Since(rested))
	}
	if turns := g.turns(); len(turns) != 2 {
		t.Errorf("turns = %q", turns)
	}
	if n := ev.count("session.nudged"); n != 1 {
		t.Errorf("%d nudges", n)
	}
}

func TestARunningTurnIsNudgedAndGoesOn(t *testing.T) {
	g := newRig(t, scripted(t, turnOf("^go",
		map[string]any{"context": 5000}, map[string]any{"tool": "Bash", "result": "ok"}, map[string]any{"await_input": true},
		call("self_command", map[string]any{"command": "/compact keep 7"}), map[string]any{"text": "noted"})),
		withNudges(idleNudge(time.Hour), sizeNudge(2000)))
	ev := g.events("")
	g.start("go")
	if e := ev.wait(t, "nudged", typed("session.nudged")); e.Data["name"] != "size" {
		t.Errorf("session.nudged = %v", e.Data)
	}
	ev.wait(t, "going on", textIs("echo: The command ran. Go on with your task."))
}

// With selfCommand off, compaction allows /compact with a text and nothing else.
func TestCompactionAllowsNoOtherCommand(t *testing.T) {
	g := newRig(t, scripted(t, turnOf("^go",
		call("self_command", map[string]any{"command": "/reload-skills"}),
		call("self_command", map[string]any{"command": "/compact"}),
		call("self_close", map[string]any{"explanation": "done"}),
		map[string]any{"text": "tried"})),
		withNudges(sizeNudge(1_000_000)))
	ev := g.events("")
	g.start("go")
	tried := ev.wait(t, "tried", textIs("tried"))
	ev.wait(t, "completed", completes(tried.Data["turn_id"]))
	var refused []string
	for _, e := range ev.all() {
		if e.Type == "agent.tool_result" && e.Data["is_error"] == true {
			text, _ := e.Data["text"].(string)
			refused = append(refused, text)
		}
	}
	if len(refused) != 3 || !strings.Contains(refused[0], "allowed: /compact <text>") {
		t.Errorf("refused = %q", refused)
	}
	time.Sleep(500 * time.Millisecond)
	if turns := g.turns(); len(turns) != 1 {
		t.Errorf("turns = %q", turns)
	}
}

// Claude reads a nudge typed during its last answer only after that turn, as one of its own:
// nothing is typed after its compaction either.
func TestANudgeReadAfterTheTurnIsFollowedByNothing(t *testing.T) {
	g := newRig(t, scripted(t,
		turnOf("^go", map[string]any{"context": 5000}, map[string]any{"text": "working"}, map[string]any{"sleep": 2},
			map[string]any{"text": "worked"}),
		turnOf("^Compact", call("self_command", map[string]any{"command": "/compact keep 7"}), map[string]any{"text": "will do"})),
		withNudges(sizeNudge(2000)))
	ev := g.events("")
	g.start("go")
	ev.wait(t, "compacted", typed("session.compacted"))
	time.Sleep(time.Second)
	if turns := g.turns(); len(turns) != 2 {
		t.Errorf("turns = %q", turns)
	}
}

// Also with self-compaction off. Both become due in one check: one message, two events, once.
func TestNudgesDueTogetherAreOneMessage(t *testing.T) {
	g := newRig(t, scripted(t,
		turnOf("^go", map[string]any{"text": "worked"}),
		turnOf("^One", map[string]any{"text": "heard"})),
		withNudges(wrapperclient.Nudge{Name: "a", Text: "One.", InactivityTime: time.Second},
			wrapperclient.Nudge{Name: "b", Text: "/two is no command here.", InactivityTime: time.Second}),
		func(c *Config) { c.SelfCompaction = false })
	ev := g.events("")
	g.start("go")
	ev.wait(t, "both in one message", func(e sse) bool {
		return e.Type == "user.message" && e.Data["text"] == "One.\n\n/two is no command here."
	})
	ev.wait(t, "heard", textIs("heard"))
	time.Sleep(2 * time.Second)
	if n := ev.count("session.nudged"); n != 2 {
		t.Errorf("%d events", n)
	}
	if turns := g.turns(); len(turns) != 2 {
		t.Errorf("turns = %q", turns)
	}
}

// A background task does not make the nudge's own turn work: it is not said again.
func TestANudgeDuringABackgroundTaskIsSaidOnce(t *testing.T) {
	g := newRig(t, scripted(t,
		turnOf("^go", map[string]any{"tool": "Bash", "background": 60}, map[string]any{"text": "launched"}),
		turnOf("^Away", map[string]any{"sleep": 1.5}, map[string]any{"text": "heard"})),
		withNudges(wrapperclient.Nudge{Name: "away", Text: "Away.", InactivityTime: time.Second}))
	ev := g.events("")
	g.start("go")
	heard := ev.wait(t, "heard", textIs("heard"))
	ev.wait(t, "completed", completes(heard.Data["turn_id"]))
	time.Sleep(2 * time.Second)
	if n := ev.count("session.nudged"); n != 1 {
		t.Errorf("%d nudges", n)
	}
}

// Work that began and ended between two checks still counts: the nudge is said again.
func TestWorkBetweenTwoChecksMakesANudgeDueAgain(t *testing.T) {
	g := newRig(t, scripted(t,
		turnOf("^go", map[string]any{"text": "worked"}),
		turnOf("^Away", map[string]any{"text": "heard"}),
		turnOf("^more", map[string]any{"text": "did more"})),
		withNudges(wrapperclient.Nudge{Name: "away", Text: "Away.", InactivityTime: 10 * time.Millisecond}),
		func(c *Config) { c.NudgeEvery = time.Second })
	ev := g.events("")
	g.start("go")
	heard := ev.wait(t, "heard", textIs("heard"))
	ev.wait(t, "completed", completes(heard.Data["turn_id"]))
	g.do("POST", "/v1/messages", `{"id":"m1","text":"more"}`)
	ev.wait(t, "did more", textIs("did more"))
	time.Sleep(2500 * time.Millisecond)
	if n := ev.count("session.nudged"); n != 2 {
		t.Errorf("%d nudges", n)
	}
}

// Each long foreground call of the main agent is said once, also the second of two in a row that
// no check saw ending; a background call returns at once and never counts.
func TestEachLongToolCallIsNudgedOnce(t *testing.T) {
	g := newRig(t, scripted(t, turnOf("^go",
		map[string]any{"tool": "Bash", "background": 60},
		map[string]any{"tool": "Bash", "sleep": 2.5, "result": "ok"},
		map[string]any{"tool": "Agent", "sleep": 2.5, "result": "ok"},
		map[string]any{"text": "worked"}, map[string]any{"sleep": 1.5})),
		withNudges(wrapperclient.Nudge{Name: "wait", Text: "Slow.", ToolWaitTime: time.Millisecond}),
		func(c *Config) { c.NudgeEvery = time.Second })
	ev := g.events("")
	g.start("go")
	worked := ev.wait(t, "worked", textIs("worked"))
	ev.wait(t, "completed", completes(worked.Data["turn_id"]))
	if n := ev.count("session.nudged"); n != 2 {
		t.Errorf("%d nudges", n)
	}
	if turns := g.turns(); len(turns) != 1 {
		t.Errorf("turns = %q", turns)
	}
}

// A login nudge goes by its own window, ends with its figure and is then said again.
func TestTheUsageOfTheLoginIsNudgedOncePerWindow(t *testing.T) {
	list := []wrapperclient.Nudge{
		{Name: "hours", AuthTokenUsage: 80, Window: wrapperclient.WindowFiveHour},
		{Name: "week", AuthTokenUsage: 80, Window: wrapperclient.WindowSevenDay},
		{Name: "bill", AuthMonthlyCost: 25.5},
		{Name: "large", AuthTokenUsage: 80, Window: wrapperclient.WindowFiveHour, ContextLimit: 100},
	}
	said := map[string]bool{}
	for i, c := range []struct {
		tokens int
		told   wrapperclient.Usage
		want   []string
	}{
		{0, wrapperclient.Usage{}, nil},
		{0, wrapperclient.Usage{FiveHourPercent: 79.9, SevenDayPercent: 79.9, MonthlyCostUSD: 25.4}, nil},
		{0, wrapperclient.Usage{FiveHourPercent: 80}, []string{"hours"}},
		{101, wrapperclient.Usage{FiveHourPercent: 95}, []string{"large"}},
		{101, wrapperclient.Usage{SevenDayPercent: 80}, []string{"week"}}, // the five hours reset
		{101, wrapperclient.Usage{FiveHourPercent: 81, SevenDayPercent: 90}, []string{"hours", "large"}},
		{0, wrapperclient.Usage{MonthlyCostUSD: 25.5}, []string{"bill"}},
		{0, wrapperclient.Usage{MonthlyCostUSD: 30}, nil},
		{0, wrapperclient.Usage{}, nil}, // the next month
		{0, wrapperclient.Usage{MonthlyCostUSD: 26}, []string{"bill"}},
	} {
		due, still := decide(list, facts{tokens: c.tokens, told: c.told}, said)
		if got := names(due); !slices.Equal(got, c.want) {
			t.Errorf("step %d: %q, want %q", i, got, c.want)
		}
		for _, n := range due {
			still[n.Name] = true
		}
		said = still
	}
}

// The figure comes from the operator, also during a turn: until it is there nothing is said, and
// more use does not say it again.
func TestTheTokensOfTheSessionAreToldAndNudgedOnce(t *testing.T) {
	g := newRig(t, scripted(t, turnOf("^go",
		map[string]any{"text": "working"}, map[string]any{"await_input": true}, map[string]any{"tool": "Bash", "result": "ok"},
		map[string]any{"text": "heard"}, map[string]any{"sleep": 1})),
		withNudges(wrapperclient.Nudge{Name: "spent", Text: "Costly.", SessionTokenUsage: 1000}))
	ev := g.events("")
	g.start("go")
	ev.wait(t, "working", textIs("working"))
	tell := func(body string, want int) {
		if code, out := g.do("POST", "/v1/usage", body); code != want {
			t.Errorf("%s: %d %v", body, code, out)
		}
		time.Sleep(300 * time.Millisecond)
	}
	tell(`{"session_tokens":999}`, 200)
	tell(`{`, 400)
	if n := ev.count("session.nudged"); n != 0 {
		t.Errorf("%d nudges below the limit", n)
	}
	tell(`{"session_tokens":1000}`, 200)
	if e := ev.wait(t, "nudged", typed("session.nudged")); e.Data["name"] != "spent" {
		t.Errorf("session.nudged = %v", e.Data)
	}
	tell(`{"session_tokens":2000}`, 200)
	heard := ev.wait(t, "heard", textIs("heard"))
	ev.wait(t, "completed", completes(heard.Data["turn_id"]))
	if n := ev.count("session.nudged"); n != 1 {
		t.Errorf("%d nudges", n)
	}
	if n := ev.count("turn.started"); n != 1 {
		t.Errorf("%d turns", n)
	}
}
