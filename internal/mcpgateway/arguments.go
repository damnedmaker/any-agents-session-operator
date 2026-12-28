package mcpgateway

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/szymonrychu/any-agents-session-operator/api/v1alpha1"
)

const (
	// everyTool in optionalFor stands for all tools; no tool can have this name.
	everyTool = "*"
	// paramHeader starts the headers in which a client repeats arguments.
	paramHeader = "Mcp-Param-"
)

// checkArguments says why the rules refuse a call of the server tool, or nil. The errors name
// arguments and never quote a value.
func checkArguments(rules []v1alpha1.McpArgumentRule, tool string, params map[string]any, header http.Header) error {
	if len(rules) == 0 {
		return nil
	}
	raw, sent := params["arguments"]
	args, ok := raw.(map[string]any)
	if sent && !ok {
		return errors.New("arguments must be an object")
	}
	if err := checkSpelling(rules, args); err != nil {
		return err
	}
	for _, rule := range rules {
		if err := checkRule(rule, tool, args); err != nil {
			return err
		}
	}
	return checkParamHeaders(args, header)
}

// checkSpelling refuses an argument whose name holds that of a rule without being one: the server
// may read it as the same argument, or it names a second object of the same kind.
func checkSpelling(rules []v1alpha1.McpArgumentRule, args map[string]any) error {
	ruled := map[string]string{} // name to its plain form
	for _, rule := range rules {
		for _, name := range rule.Arguments {
			ruled[string(name)] = plainName(string(name))
		}
	}
	for key := range args {
		if _, ok := ruled[key]; ok {
			continue
		}
		if strings.ContainsFunc(key, func(r rune) bool { return r > 0x7e }) {
			return fmt.Errorf("unexpected argument %.128q: not ASCII", key)
		}
		plain := plainName(key)
		for name, part := range ruled {
			if strings.Contains(plain, part) {
				return fmt.Errorf("unexpected argument %.128q: too close to %s, which has a rule", key, name)
			}
		}
	}
	return nil
}

// plainName is an ASCII name in lower case with only its letters and digits.
func plainName(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, strings.ToLower(s))
}

func checkRule(rule v1alpha1.McpArgumentRule, tool string, args map[string]any) error {
	var names []string
	var values v1alpha1.ArgumentValues
	present := 0
	for _, a := range rule.Arguments {
		names = append(names, string(a))
		v, ok := args[string(a)]
		if ok {
			present++
		}
		if s, ok := v.(string); ok {
			values = append(values, s)
		}
	}
	all := strings.Join(names, ", ")
	optional := slices.Contains(rule.OptionalFor, everyTool) || slices.Contains(rule.OptionalFor, v1alpha1.ToolName(tool))
	switch {
	case present == 0 && optional:
		return nil
	case present < len(names):
		return fmt.Errorf("the call needs the arguments %s", all)
	case len(values) < len(names):
		return fmt.Errorf("the arguments %s must be strings", all)
	case !slices.ContainsFunc(rule.Values, func(v v1alpha1.ArgumentValues) bool { return slices.Equal(v, values) }):
		return fmt.Errorf("the value of %s is not allowed", all)
	}
	return nil
}

// checkParamHeaders refuses a header that does not repeat a top-level string argument exactly: the
// server, or a proxy before it, may go by the header.
func checkParamHeaders(args map[string]any, header http.Header) error {
	wrong := func(name string) error {
		return fmt.Errorf("the header %.128s does not repeat an argument", http.CanonicalHeaderKey(paramHeader+name))
	}
	repeated := map[string]string{} // by argument name in lower case
	for k, values := range header {
		name, ok := strings.CutPrefix(k, paramHeader)
		if !ok {
			continue
		}
		if name = strings.ToLower(name); len(values) != 1 {
			return wrong(name)
		}
		repeated[name] = values[0]
	}
	if len(repeated) == 0 {
		return nil
	}
	// Each argument is looked at once: there may be many of both. All that differ only in case have
	// to equal the header.
	found := map[string]bool{}
	for key, v := range args {
		name := strings.ToLower(key)
		value, ok := repeated[name]
		if !ok {
			continue
		}
		if s, ok := v.(string); !ok || headerValue(s) != value {
			return wrong(name)
		}
		found[name] = true
	}
	for name := range repeated {
		if !found[name] {
			return wrong(name)
		}
	}
	return nil
}
