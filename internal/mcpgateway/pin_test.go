package mcpgateway

import (
	"net/http"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/szymonrychu/any-agents-session-operator/api/v1alpha1"
)

// pinRules pin every call but those of "search" and list_items to one repository.
func pinRules() []v1alpha1.McpArgumentRule {
	return []v1alpha1.McpArgumentRule{{
		Arguments:   []v1alpha1.ArgumentName{"owner", "repo"},
		Values:      []v1alpha1.ArgumentValues{{"example-org", "app"}},
		OptionalFor: []v1alpha1.ToolName{"search", "list_items"},
		Pin:         true,
	}}
}

func TestPinArguments(t *testing.T) {
	other := v1alpha1.McpArgumentRule{
		Arguments: []v1alpha1.ArgumentName{"repo"}, Values: []v1alpha1.ArgumentValues{{"docs"}}, Pin: true,
	}
	broken := pinRules()
	broken[0].Values = append(broken[0].Values, v1alpha1.ArgumentValues{"other-org", "docs"})
	for name, c := range map[string]struct {
		rules        []v1alpha1.McpArgumentRule // pinRules when nil
		tool, params string                     // tool is "read" when empty
		header       http.Header
		want         string // the arguments sent, or part of the error
		refused      bool
		unfilled     bool // no header is added
	}{
		"no arguments": {params: `{}`, want: `{"arguments":{"owner":"example-org","repo":"app"}}`},
		"one given":    {params: `{"arguments":{"repo":"app","n":1}}`, want: `{"arguments":{"n":1,"owner":"example-org","repo":"app"}}`},
		"header of a filled argument": {params: `{}`, header: http.Header{"Mcp-Param-Owner": {"example-org"}},
			want: `{"arguments":{"owner":"example-org","repo":"app"}}`},
		"optional":                 {tool: "search", params: `{}`, want: `{}`, unfilled: true},
		"optional, listed":         {tool: "search", params: `{"arguments":{` + listed + `}}`, want: `{"arguments":{` + listed + `}}`, unfilled: true},
		"other value":              {params: `{"arguments":{"repo":"secret"}}`, want: "value of owner, repo is not allowed", refused: true},
		"null":                     {params: `{"arguments":{"repo":null}}`, want: "must be strings", refused: true},
		"arguments null":           {params: `{"arguments":null}`, want: "must be an object", refused: true},
		"other spelling":           {params: `{"arguments":{"Repo":"app"}}`, want: `"Repo"`, refused: true},
		"other header":             {params: `{}`, header: http.Header{"Mcp-Param-Repo": {"secret"}}, want: "header Mcp-Param-Repo", refused: true},
		"conflicting pins":         {rules: append(pinRules(), other), params: `{}`, want: "value of repo is not allowed", refused: true},
		"conflicting pins, turned": {rules: append([]v1alpha1.McpArgumentRule{other}, pinRules()...), params: `{}`, want: "not allowed", refused: true},
		"two values":               {rules: broken, params: `{}`, want: "cannot be pinned", refused: true},
		"names differing in case": {rules: append(pinRules(), v1alpha1.McpArgumentRule{
			Arguments: []v1alpha1.ArgumentName{"Repo"}, Values: []v1alpha1.ArgumentValues{{"docs"}}, Pin: true,
		}), params: `{}`, want: "header Mcp-Param-Repo", refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			params, err := decode([]byte(c.params))
			if err != nil {
				t.Fatal(err)
			}
			if c.tool == "" {
				c.tool = "read"
			}
			if c.rules == nil {
				c.rules = pinRules()
			}
			header := c.header.Clone()
			if header == nil {
				header = http.Header{}
			}
			err = checkArguments(c.rules, c.tool, params, header)
			if c.refused {
				if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "secret") {
					t.Errorf("%v, want %q", err, c.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := encode(params)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("sent %s, want %s", got, c.want)
			}
			if c.unfilled != (header.Get("Mcp-Param-Owner") == "") || c.unfilled != (header.Get("Mcp-Param-Repo") == "") {
				t.Errorf("headers %v", header)
			}
		})
	}
}

func TestPinnedThroughGateway(t *testing.T) {
	h := newHarness(t)
	h.update("helper", &v1alpha1.Agent{}, func(o client.Object) {
		o.(*v1alpha1.Agent).Spec.McpServerRefs[0].ArgumentRules = pinRules()
	}, false)

	h.post(rawCall(`{"name":"list_notes"}`))
	got := h.requests()
	if len(got) != 1 || !strings.Contains(string(got[0].body), `"arguments":{"owner":"example-org","repo":"app"}`) ||
		got[0].header.Get("Mcp-Param-Owner") != "example-org" || got[0].header.Get("Mcp-Param-Repo") != "app" {
		t.Fatalf("sent %+v", got)
	}

	// items is list_items, which optionalFor names by the server's name.
	const schema = `"inputSchema":{"type":"object","properties":{"owner":{},"repo":{},"q":{}},"required":["owner","q","repo"]}`
	h.answer("application/json", `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"list_notes",`+schema+
		`},{"name":"list_items",`+schema+`},{"name":"bare","inputSchema":{"type":"object"}},{"name":"none"}]}}`)
	res := h.post(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for _, want := range []string{
		`{"description":"Lists the notes.","inputSchema":{"properties":{"q":{}},"required":["q"],"type":"object"},"name":"list_notes"}`,
		`{"inputSchema":{"properties":{"owner":{},"q":{},"repo":{}},"required":["owner","q","repo"],"type":"object"},"name":"items"}`,
		`{"inputSchema":{"type":"object"},"name":"bare"}`,
		`{"name":"none"}`,
	} {
		if !strings.Contains(res.body, want) {
			t.Errorf("%s not in %s", want, res.body)
		}
	}
}
