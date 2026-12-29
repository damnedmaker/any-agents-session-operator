package webhook

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/szymonrychu/any-agents-session-operator/api/v1alpha1"
	"github.com/szymonrychu/any-agents-session-operator/internal/prompt"
)

func compile(t *testing.T, s v1alpha1.WebhookSpec) *Rules {
	t.Helper()
	if s.StartPrompt == "" {
		s.StartPrompt = "go"
	}
	r, err := Compile(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func parse(t *testing.T, raw string) any {
	t.Helper()
	body, err := ParseBody([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func example(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestFilters(t *testing.T) {
	const githubIssue = `header["x-github-event"] == "issues" && body.action == "opened"
&& body.issue.labels.exists(l, l.name == "agent")`
	issues := map[string]string{"x-github-event": "issues"}
	for _, c := range []struct {
		data, filter string
		header       map[string]string
		from, to     string // makes the event one the filter refuses
	}{
		{"github-issue", githubIssue, issues, `"opened"`, `"closed"`},
		{"github-issue", githubIssue, issues, `"agent"`, `"other"`},
		{"github-pull-request", `header["x-github-event"] == "pull_request" && body.action in ["opened", "synchronize"]`,
			map[string]string{"x-github-event": "pull_request"}, `"opened"`, `"closed"`},
		{"gitlab-issue", `body.object_kind == "issue" && body.object_attributes.action == "open"`, nil, `"open"`, `"close"`},
		{"gitlab-merge-request", `body.object_kind == "merge_request" && body.object_attributes.action == "open"`, nil, `"open"`, `"merge"`},
		{"grafana", `body.status == "firing"`, nil, `"status":"firing"`, `"status":"resolved"`},
		{"trading", `body.tier == 1`, nil, `"tier":1`, `"tier":2`},
		{"trading", `body.tier == 1`, nil, `"tier":1`, `"tier":1.5`},
	} {
		r := compile(t, v1alpha1.WebhookSpec{Filter: c.filter})
		raw := example(t, c.data)
		if ok, why := r.Match(t.Context(), parse(t, raw), c.header); !ok {
			t.Errorf("%s: no: %q", c.data, why)
		}
		if ok, _ := r.Match(t.Context(), parse(t, strings.ReplaceAll(raw, c.from, c.to)), c.header); ok {
			t.Errorf("%s with %s: yes", c.data, c.to)
		}
	}

	if ok, why := compile(t, v1alpha1.WebhookSpec{Filter: `body.tier == 1`}).Match(t.Context(), parse(t, `{"tier":1.0}`), nil); !ok {
		t.Errorf("1.0: no: %q", why)
	}

	const private = "value-of-the-event"
	event := parse(t, `{"name":"`+private+`"}`)
	for _, filter := range []string{`body.gone == 1`, `body[body.name] == 1`, `body.name`, `int(body.name) == 1`} {
		ok, why := compile(t, v1alpha1.WebhookSpec{Filter: filter}).Match(t.Context(), event, nil)
		if ok || why == "" || strings.Contains(why, private) {
			t.Errorf("%s: %v, %q", filter, ok, why)
		}
	}

	if ok, why := compile(t, v1alpha1.WebhookSpec{}).Match(t.Context(), event, nil); !ok {
		t.Errorf("without a filter: no: %q", why)
	}
}

func TestPrompts(t *testing.T) {
	prompts := func(start, followup, raw string) (string, string, error) {
		s, f, startErr, followupErr := compile(t, v1alpha1.WebhookSpec{StartPrompt: start, FollowupPrompt: followup}).
			Prompts(parse(t, raw), map[string]string{"x-github-event": "issues"})
		return s, f, errors.Join(startErr, followupErr)
	}

	start, followup, err := prompts(`Issue #{{ .body.issue.number }} in {{ .body.repository.full_name }} was opened.
{{ .body.issue.title }}
{{ .body.issue.body }}
`, `Another issue: #{{ .body.issue.number }} {{ .body.issue.title }}`, example(t, "github-issue"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "Issue #1 in Codertocat/Hello-World was opened.\nSpelling error in the README file\n" +
		"It looks like you accidently spelled 'commit' with two 't's.\n"; start != want {
		t.Errorf("start %q", start)
	}
	if want := "Another issue: #1 Spelling error in the README file"; followup != want {
		t.Errorf("followup %q", followup)
	}

	for _, c := range []struct{ template, raw, want string }{
		{`{{ .body.a.b }}`, `{}`, "<no value>"},
		{`{{ .body.a.b }}`, `{"a":null}`, "<no value>"},
		{`{{ .body.a.b }}`, `null`, "<no value>"},
		{`{{ range .body.l }}{{ .a.b }}{{ end }}`, `{"l":[{"a":null}]}`, "<no value>"},
		{`{{ .body.id }}`, `{"id":444500041}`, "444500041"},
		{`{{ .body.id }}`, `{"id":18446744073709551615}`, "18446744073709551615"},
		{`{{ json .body }}`, `{"id":444500041,"gone":null,"t":"a<b"}`, `{"id":444500041,"t":"a<b"}`},
		{`{{ index .header "x-github-event" }}`, `{}`, "issues"},
	} {
		start, followup, err := prompts(c.template, "", c.raw)
		if err != nil || start != c.want || followup != c.want {
			t.Errorf("%s of %s: %q, %q, %v", c.template, c.raw, start, followup, err)
		}
	}

	// Go's own message would quote the event.
	_, _, err = prompts(`{{ .body.action.name }}`, "", `{"action":"opened"}`)
	if !errors.Is(err, prompt.ErrTemplate) || strings.Contains(err.Error(), "opened") {
		t.Errorf("a field of a text: %v", err)
	}
	if _, _, err := prompts("ok", `{{ .body.action.name }}`, `{"action":"opened"}`); !errors.Is(err, prompt.ErrTemplate) {
		t.Errorf("a followup that fails: %v", err)
	}

	// 2^40 rounds of 1 KiB end only if the writer stops them.
	long := `{"l":[` + strings.Repeat("1,", 1023) + `1],"t":"` + strings.Repeat("x", 1024) + `"}`
	loop := `{{ range .body.l }}{{ range $.body.l }}{{ range $.body.l }}{{ range $.body.l }}` +
		`{{ $.body.t }}{{ end }}{{ end }}{{ end }}{{ end }}`
	if _, _, err := prompts(loop, "", long); !errors.Is(err, prompt.ErrTooLarge) {
		t.Errorf("a loop: %v", err)
	}
	full := strings.Repeat("x", 256<<10)
	if start, _, err := prompts(full, "", `{}`); err != nil || start != full {
		t.Errorf("256 KiB: %d, %v", len(start), err)
	}
}

func TestNames(t *testing.T) {
	r, err := Compile(v1alpha1.WebhookSpec{StartPrompt: "x",
		Session: "{{ .body.session }}\n", ID: `{{ index .header "x-id" }}`})
	if err != nil {
		t.Fatal(err)
	}
	header := map[string]string{"x-id": "a.b:1"}
	session, id, _, err := r.Names(map[string]any{"session": "session-1"}, header)
	if err != nil || session != "session-1" || id != "a.b:1" {
		t.Errorf("%q %q %v", session, id, err)
	}
	for name, c := range map[string]struct {
		body   any
		header map[string]string
	}{
		"no body":    {nil, header},
		"no field":   {map[string]any{}, header},
		"not a name": {map[string]any{"session": "A_b"}, header},
		"an object":  {map[string]any{"session": map[string]any{}}, header},
		"no header":  {map[string]any{"session": "s"}, map[string]string{}},
		"our own id": {map[string]any{"session": "s"}, map[string]string{"x-id": "aaso:prompt"}},
		"long id":    {map[string]any{"session": "s"}, map[string]string{"x-id": strings.Repeat("a", 129)}},
	} {
		if _, _, _, err := r.Names(c.body, c.header); !errors.Is(err, errNoName) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, spec := range []v1alpha1.WebhookSpec{{StartPrompt: "x", Session: "{{"}, {StartPrompt: "x", ID: "{{"}} {
		if _, err := Compile(spec); err == nil {
			t.Errorf("%+v compiled", spec)
		}
	}
}

func TestNamesTakenOutOfABranch(t *testing.T) {
	r := compile(t, v1alpha1.WebhookSpec{
		Session:   `{{ find "^agent/([a-z0-9-]+)/" .body.branch }}`,
		RateLimit: &v1alpha1.WebhookRateLimit{Key: "{{ .body.branch }}", PerHour: 5},
	})
	name, _, key, err := r.Names(map[string]any{"branch": "agent/dev-a1b2c3d4e5/fix"}, nil)
	if err != nil || name != "dev-a1b2c3d4e5" || key != "agent/dev-a1b2c3d4e5/fix" {
		t.Errorf("%q %q %v", name, key, err)
	}
	for _, branch := range []string{"main", "agent//x", "feat/agent/dev/x", "agent/Dev/x"} {
		if _, _, _, err := r.Names(map[string]any{"branch": branch}, nil); !errors.Is(err, prompt.ErrNoMatch) {
			t.Errorf("%q: %v", branch, err)
		}
	}
	for what, body := range map[string]any{"no branch": map[string]any{}, "no text": map[string]any{"branch": 1.5}} {
		if _, _, _, err := r.Names(body, nil); !errors.Is(err, errNoName) {
			t.Errorf("%s: %v", what, err)
		}
	}
	// A pattern of the event is known only with it.
	computed := compile(t, v1alpha1.WebhookSpec{Session: `{{ find .body.pattern .body.branch }}`})
	if _, _, _, err := computed.Names(map[string]any{"pattern": "(", "branch": "x"}, nil); !errors.Is(err, errNoName) {
		t.Errorf("a bad computed pattern: %v", err)
	}
}

func TestCompileRefusesABadPatternOfFind(t *testing.T) {
	const bad = `{{ find "(" .body.x }}`
	for field, spec := range map[string]v1alpha1.WebhookSpec{
		"session":       {Session: bad},
		"id":            {ID: `{{ .body.x | find "(" }}`},
		"rateLimit.key": {RateLimit: &v1alpha1.WebhookRateLimit{Key: bad, PerHour: 1}},
	} {
		spec.StartPrompt = "x"
		if _, err := Compile(spec); err == nil || !strings.HasPrefix(err.Error(), field+": find: ") {
			t.Errorf("%s: %v", field, err)
		}
	}
	for _, template := range []string{
		`{{ if .body.x }}{{ else }}` + bad + `{{ end }}`,
		`{{ with find "(" .body.x }}{{ end }}`,
		`{{ $v := printf "%s" (find "(" .body.x) }}{{ $v }}`,
		`{{ define "d" }}` + bad + `{{ end }}{{ template "d" . }}`,
	} {
		if _, err := Compile(v1alpha1.WebhookSpec{StartPrompt: "x", Session: template}); err == nil {
			t.Errorf("%s compiled", template)
		}
	}
}

// A name template never renders around what the event lacks: "gh:" would look like a repeat.
func TestNamesOfAnEventThatLacksAValue(t *testing.T) {
	header := map[string]string{"x-id": "1", "empty": ""}
	const raw = `{"a":"","b":" ","n":null,"l":[null,""],"o":{"k":"v"},"t":"x","z":0,"f":false}`
	names := func(template, raw string) (string, error) {
		r := compile(t, v1alpha1.WebhookSpec{ID: template})
		body := parse(t, raw)
		_, _, _, _ = r.Prompts(body, header) // drops the nulls, as for a real event
		_, id, _, err := r.Names(body, header)
		return id, err
	}

	for _, template := range []string{
		`gh:{{ index .header "gone" }}`,
		`gh:{{ index .header "empty" }}`,
		`gh:{{ index .header "gone" | print "x" }}`,
		`gh:{{ index .body "gone" }}`,
		`gh:{{ index .body "n" }}`,
		`gh:{{ index .body "o" "gone" }}`,
		`gh:{{ index .body "l" 0 }}`,
		`gh:{{ index .body "l" 2 }}`,
		`gh:{{ json (index .body "l" 0) }}`,
		`gh:{{ .body.a }}`,
		`gh:{{ .body.b }}`,
		`gh:{{ .body.n }}`,
		`gh:{{ .body.gone }}`,
		`gh:{{ range .body.l }}{{ . }}{{ end }}`,
		`gh:{{ if .body.t }}{{ .body.a }}{{ end }}`,
		`gh:{{ with .body.t }}{{ $.body.a }}{{ end }}`,
		`gh:{{ define "d" }}{{ .body.a }}{{ end }}{{ template "d" . }}`,
	} {
		if id, err := names(template, raw); !errors.Is(err, errNoName) {
			t.Errorf("%s: %q, %v", template, id, err)
		}
	}
	for _, template := range []string{`gh:{{ .body.a }}`, `{{ index .body "a" }}`} {
		for _, raw := range []string{`null`, `{}`} {
			if id, err := names(template, raw); !errors.Is(err, errNoName) {
				t.Errorf("%s of %s: %q, %v", template, raw, id, err)
			}
		}
	}

	for template, want := range map[string]string{
		`gh:{{ index .header "x-id" }}`:                        "gh:1",
		`gh:{{ index .body "o" "k" }}`:                         "gh:v",
		`gh:{{ .body.z }}.{{ .body.f }}`:                       "gh:0.false",
		`gh:{{ $v := .body.t }}{{ $v }}`:                       "gh:x",
		`gh:{{ if .body.a }}{{ .body.a }}{{ else }}0{{ end }}`: "gh:0",
	} {
		if id, err := names(template, raw); err != nil || id != want {
			t.Errorf("%s: %q, %v", template, id, err)
		}
	}
}
