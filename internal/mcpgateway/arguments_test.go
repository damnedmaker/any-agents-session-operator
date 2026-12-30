package mcpgateway

import (
	"net/http"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/damnedmaker/any-agents-session-operator/api/v1alpha1"
)

// repoRules limit the calls to two repositories; "search" may name none.
func repoRules() []v1alpha1.McpArgumentRule {
	return []v1alpha1.McpArgumentRule{
		{
			Arguments:   []v1alpha1.ArgumentName{"owner", "repo"},
			Values:      []v1alpha1.ArgumentValues{{"example-org", "app"}, {"other-org", "docs"}},
			OptionalFor: []v1alpha1.ToolName{"search"},
		},
		{Arguments: []v1alpha1.ArgumentName{"target_repo"}, OptionalFor: []v1alpha1.ToolName{"*"}},
	}
}

const listed = `"owner":"example-org","repo":"app"`

func TestCheckArguments(t *testing.T) {
	for name, c := range map[string]struct {
		tool, params string // tool is "read" when empty
		want         string // part of the error, "" when allowed
	}{
		"listed":                     {params: `{"arguments":{` + listed + `,"title":"any","inputs":{"repo":"x"}}}`},
		"second entry":               {params: `{"arguments":{"owner":"other-org","repo":"docs"}}`},
		"of two entries":             {params: `{"arguments":{"owner":"example-org","repo":"docs"}}`, want: "not allowed"},
		"one missing":                {params: `{"arguments":{"owner":"example-org"}}`, want: "needs the arguments owner, repo"},
		"no arguments":               {params: `{}`, want: "needs the arguments owner, repo"},
		"null":                       {params: `{"arguments":{"owner":"example-org","repo":null}}`, want: "must be strings"},
		"number":                     {params: `{"arguments":{"owner":"example-org","repo":1}}`, want: "must be strings"},
		"list":                       {params: `{"arguments":{"owner":"example-org","repo":["app"]}}`, want: "must be strings"},
		"other case":                 {params: `{"arguments":{"owner":"Example-Org","repo":"app"}}`, want: "not allowed"},
		"space":                      {params: `{"arguments":{"owner":"example-org","repo":"app "}}`, want: "not allowed"},
		"escaped slash":              {params: `{"arguments":{"owner":"example-org%2Fapp","repo":"app"}}`, want: "not allowed"},
		"Owner":                      {params: `{"arguments":{` + listed + `,"Owner":"x"}}`, want: `"Owner"`},
		"repository":                 {params: `{"arguments":{` + listed + `,"repository":"x"}}`, want: `"repository"`},
		"parent_repo":                {params: `{"arguments":{` + listed + `,"parent_repo":"x"}}`, want: `"parent_repo"`},
		"split name":                 {params: `{"arguments":{` + listed + `,"re-po\u0000":"x"}}`, want: `"re-po\x00"`},
		"spelling in optional tool":  {tool: "search", params: `{"arguments":{"targetRepo":"x"}}`, want: `"targetRepo"`},
		"not ASCII":                  {params: `{"arguments":{` + listed + `,"\u017fide":"x"}}`, want: "unexpected argument"},
		"optional, without":          {tool: "search", params: `{"arguments":{"query":"repo:x/y"}}`},
		"optional, no arguments":     {tool: "search", params: `{}`},
		"optional, listed":           {tool: "search", params: `{"arguments":{` + listed + `}}`},
		"optional, not listed":       {tool: "search", params: `{"arguments":{"owner":"x","repo":"app"}}`, want: "not allowed"},
		"optional, half":             {tool: "search", params: `{"arguments":{"repo":"app"}}`, want: "needs the arguments"},
		"optional, null":             {tool: "search", params: `{"arguments":{"owner":null,"repo":null}}`, want: "must be strings"},
		"optional, other case":       {tool: "Search", params: `{}`, want: "needs the arguments"},
		"no values":                  {params: `{"arguments":{` + listed + `,"target_repo":"app"}}`, want: "value of target_repo is not allowed"},
		"arguments null":             {tool: "search", params: `{"arguments":null}`, want: "must be an object"},
		"arguments a list":           {tool: "search", params: `{"arguments":[]}`, want: "must be an object"},
		"arguments a string of JSON": {params: `{"arguments":"{}"}`, want: "must be an object"},
	} {
		t.Run(name, func(t *testing.T) {
			params, err := decode([]byte(c.params))
			if err != nil {
				t.Fatal(err)
			}
			if c.tool == "" {
				c.tool = "read"
			}
			err = checkArguments(repoRules(), c.tool, params, nil)
			if (err == nil) != (c.want == "") || (err != nil && !strings.Contains(err.Error(), c.want)) {
				t.Errorf("%v, want %q", err, c.want)
			}
		})
	}
}

func TestCheckParamHeaders(t *testing.T) {
	params := map[string]any{"arguments": map[string]any{
		"owner": "example-org", "repo": "app", "title": "zażółć", "count": true, "deep": map[string]any{"key": "v"}, "a": "x", "A": "y",
	}}
	for name, c := range map[string]struct {
		key    string
		values []string
		ok     bool
	}{
		"same":                 {"Mcp-Param-Owner", []string{"example-org"}, true},
		"base64":               {"Mcp-Param-Title", []string{headerValue("zażółć")}, true},
		"another header":       {"X-Repo", []string{"secret"}, true},
		"other value":          {"Mcp-Param-Repo", []string{"secret"}, false},
		"base64 of another":    {"Mcp-Param-Repo", []string{"=?base64?c2VjcmV0?="}, false},
		"twice":                {"Mcp-Param-Repo", []string{"app", "app"}, false},
		"no such argument":     {"Mcp-Param-Repository", []string{"app"}, false},
		"nested argument":      {"Mcp-Param-Key", []string{"v"}, false},
		"not a string":         {"Mcp-Param-Count", []string{"true"}, false},
		"two such arguments":   {"Mcp-Param-A", []string{"x"}, false},
		"and the other one":    {"Mcp-Param-A", []string{"y"}, false},
		"the prefix by itself": {"Mcp-Param-", []string{""}, false},
	} {
		err := checkArguments(repoRules(), "read", params, http.Header{c.key: c.values})
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: the error quotes the value: %v", name, err)
		}
	}
}

func TestArgumentRules(t *testing.T) {
	call := func(tool, args string) string { return rawCall(`{"name":"` + tool + `","arguments":{` + args + `}}`) }
	method := func(name string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"` + name + `","params":{"name":"n","uri":"u"}}`
	}
	const secret = `"owner":"example-org","repo":"secret"`
	for name, c := range map[string]struct {
		body   string
		header []string
		want   string // part of the refusal, "" when the request reaches the server
		// open tells that the same request passes without rules.
		open bool
	}{
		"listed":                    {body: call("list_notes", listed), header: []string{"Mcp-Param-owner", "example-org"}},
		"renamed, optional":         {body: call("items", "")},
		"not listed":                {body: call("list_notes", secret), want: "tool list_notes: the value of owner, repo is not allowed", open: true},
		"renamed, not listed":       {body: call("items", secret), want: "tool items: the value of owner, repo", open: true},
		"missing":                   {body: call("list_notes", ""), want: "needs the arguments owner, repo", open: true},
		"header":                    {body: call("list_notes", listed), header: []string{"Mcp-Param-repo", "secret"}, want: "header Mcp-Param-Repo", open: true},
		"tools/list":                {body: `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`},
		"tasks/get":                 {body: method("tasks/get")},
		"ping":                      {body: method("ping")},
		"notification":              {body: `{"jsonrpc":"2.0","method":"notifications/initialized"}`},
		"resources/list":            {body: method("resources/list"), want: "this method is refused", open: true},
		"resources/templates/list":  {body: method("resources/templates/list"), want: "this method is refused", open: true},
		"resources/read":            {body: method("resources/read"), want: "this method is refused", open: true},
		"resources/subscribe":       {body: method("resources/subscribe"), want: "this method is refused", open: true},
		"resources/unsubscribe":     {body: method("resources/unsubscribe"), want: "this method is refused", open: true},
		"subscriptions/listen":      {body: method("subscriptions/listen"), want: "this method is refused", open: true},
		"prompts/list":              {body: method("prompts/list"), want: "this method is refused", open: true},
		"prompts/get":               {body: method("prompts/get"), want: "this method is refused", open: true},
		"completion/complete":       {body: method("completion/complete"), want: "this method is refused", open: true},
		"a method nobody knows yet": {body: method("resources/write"), want: "does not forward"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			if c.open {
				if res := h.post(c.body, c.header...); len(h.requests()) != 1 {
					t.Fatalf("without rules: %+v", res)
				}
			}
			before := len(h.requests())
			h.update("helper", &v1alpha1.Agent{}, func(o client.Object) {
				rules := repoRules()
				rules[0].OptionalFor = []v1alpha1.ToolName{"list_items"}
				o.(*v1alpha1.Agent).Spec.McpServerRefs[0].ArgumentRules = rules
			}, false)
			res := h.post(c.body, c.header...)
			got := h.requests()[before:]
			if c.want != "" {
				if len(got) != 0 || !strings.Contains(res.body, c.want) || strings.Contains(res.body, "secret") {
					t.Errorf("%d requests, %s", len(got), res.body)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("%d requests, %s", len(got), res.body)
			}
			if name == "listed" && (!strings.Contains(string(got[0].body), `"arguments":{`+listed+`}`) || got[0].header.Get("Mcp-Param-Owner") != "example-org") {
				t.Errorf("sent %s %v", got[0].body, got[0].header)
			}
		})
	}
}
