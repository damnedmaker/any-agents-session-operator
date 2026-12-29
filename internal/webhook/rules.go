package webhook

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"text/template"
	tmpl "text/template/parse"
	"time"

	"cel.dev/cel-go/cel"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/szymonrychu/any-agents-session-operator/api/v1alpha1"
	"github.com/szymonrychu/any-agents-session-operator/internal/prompt"
	"github.com/szymonrychu/any-agents-session-operator/internal/session"
)

const filterTimeout = 5 * time.Second

var errNoName = errors.New("the event names no session or id")

// Rules are the compiled filter and templates of one Webhook.
type Rules struct {
	filter          cel.Program // nil: every event passes
	start, followup *template.Template
	session, id     *template.Template // nil: the Webhook has none
	limitKey        *template.Template // nil: the limit, if any, is of all events
}

// Compile returns an error that names the field, for the status of the Webhook.
func Compile(s v1alpha1.WebhookSpec) (*Rules, error) {
	r := &Rules{}
	var err error
	if s.Filter != "" {
		if r.filter, err = compileFilter(s.Filter); err != nil {
			return nil, fmt.Errorf("filter: %w", err)
		}
	}
	if r.start, err = prompt.Compile("startPrompt", s.StartPrompt); err != nil {
		return nil, fmt.Errorf("startPrompt: %w", err)
	}
	r.followup = r.start
	if s.FollowupPrompt != "" {
		if r.followup, err = prompt.Compile("followupPrompt", s.FollowupPrompt); err != nil {
			return nil, fmt.Errorf("followupPrompt: %w", err)
		}
	}
	if r.session, err = compileName("session", s.Session); err != nil {
		return nil, fmt.Errorf("session: %w", err)
	}
	if r.id, err = compileName("id", s.ID); err != nil {
		return nil, fmt.Errorf("id: %w", err)
	}
	if s.RateLimit != nil {
		if r.limitKey, err = compileName("rateLimit.key", s.RateLimit.Key); err != nil {
			return nil, fmt.Errorf("rateLimit.key: %w", err)
		}
	}
	return r, nil
}

var errNoValue = errors.New("the event lacks a value of the name")

// compileName compiles a template whose result names something, so what the event lacks is an
// error and never text: a missing field or index key, and an inserted value that is null or
// empty. An empty template is nil.
func compileName(field, text string) (*template.Template, error) {
	if text == "" {
		return nil, nil
	}
	// Filled here and only read once events are served.
	literal := map[string]*regexp.Regexp{}
	t, err := prompt.Compile(field, text, template.FuncMap{"find": finder(literal)})
	if err != nil {
		return nil, err
	}
	for _, d := range t.Templates() {
		if err := literalPatterns(d.Root, literal); err != nil {
			return nil, err
		}
		requireValues(d.Root)
	}
	return t.Funcs(template.FuncMap{"index": strictIndex, "_value": value}).Option("missingkey=error"), nil
}

// finder makes find: the first match of pattern in text, its first group if it has one, and
// prompt.ErrNoMatch when there is none. The sender writes text; RE2 takes linear time over it.
// A pattern that is not in literal is one the template computes.
func finder(literal map[string]*regexp.Regexp) func(pattern, text string) (string, error) {
	return func(pattern, text string) (string, error) {
		re := literal[pattern]
		if re == nil {
			var err error
			if re, err = regexp.Compile(pattern); err != nil {
				return "", err
			}
		}
		m := re.FindStringSubmatch(text)
		if len(m) > 1 {
			m = m[1:]
		}
		if len(m) == 0 || m[0] == "" {
			return "", prompt.ErrNoMatch
		}
		return m[0], nil
	}
}

// literalPatterns compiles into out every pattern of find that the template writes as a string,
// so that a bad one fails the Webhook and not its events.
func literalPatterns(node tmpl.Node, out map[string]*regexp.Regexp) error {
	var below []tmpl.Node
	switch n := node.(type) {
	case *tmpl.ListNode:
		if n != nil {
			below = n.Nodes
		}
	case *tmpl.ActionNode:
		below = []tmpl.Node{n.Pipe}
	case *tmpl.IfNode:
		below = []tmpl.Node{n.Pipe, n.List, n.ElseList}
	case *tmpl.RangeNode:
		below = []tmpl.Node{n.Pipe, n.List, n.ElseList}
	case *tmpl.WithNode:
		below = []tmpl.Node{n.Pipe, n.List, n.ElseList}
	case *tmpl.TemplateNode:
		below = []tmpl.Node{n.Pipe}
	case *tmpl.PipeNode:
		if n != nil {
			for _, c := range n.Cmds {
				below = append(below, c)
			}
		}
	case *tmpl.ChainNode:
		below = []tmpl.Node{n.Node}
	case *tmpl.CommandNode:
		below = n.Args
		if len(n.Args) < 2 {
			break
		}
		name, isName := n.Args[0].(*tmpl.IdentifierNode)
		pattern, isString := n.Args[1].(*tmpl.StringNode)
		if isName && isString && name.Ident == "find" {
			re, err := regexp.Compile(pattern.Text)
			if err != nil {
				return fmt.Errorf("find: %w", err)
			}
			out[pattern.Text] = re
		}
	}
	for _, c := range below {
		if err := literalPatterns(c, out); err != nil {
			return err
		}
	}
	return nil
}

// requireValues ends every pipeline that inserts into the result with _value.
func requireValues(node tmpl.Node) {
	switch n := node.(type) {
	case *tmpl.ListNode:
		if n != nil {
			for _, c := range n.Nodes {
				requireValues(c)
			}
		}
	case *tmpl.ActionNode:
		if len(n.Pipe.Decl) == 0 {
			n.Pipe.Cmds = append(n.Pipe.Cmds, &tmpl.CommandNode{
				NodeType: tmpl.NodeCommand, Args: []tmpl.Node{tmpl.NewIdentifier("_value")},
			})
		}
	case *tmpl.IfNode:
		requireValues(n.List)
		requireValues(n.ElseList)
	case *tmpl.RangeNode:
		requireValues(n.List)
		requireValues(n.ElseList)
	case *tmpl.WithNode:
		requireValues(n.List)
		requireValues(n.ElseList)
	}
}

func value(v any) (any, error) {
	if v == nil || strings.TrimSpace(fmt.Sprint(v)) == "" {
		return nil, errNoValue
	}
	return v, nil
}

// strictIndex is index without its zero value for what is not there.
func strictIndex(item any, keys ...any) (any, error) {
	for _, key := range keys {
		var found any
		switch c := item.(type) {
		case map[string]any:
			k, _ := key.(string)
			found = c[k]
		case map[string]string:
			k, _ := key.(string)
			if v, ok := c[k]; ok {
				found = v
			}
		case []any:
			if i, ok := key.(int); ok && i >= 0 && i < len(c) {
				found = c[i]
			}
		}
		if found == nil {
			return nil, errNoValue
		}
		item = found
	}
	return item, nil
}

func compileFilter(expression string) (cel.Program, error) {
	env, err := cel.NewEnv(
		cel.Variable("body", cel.DynType),
		cel.Variable("header", cel.MapType(cel.StringType, cel.StringType)),
		cel.CrossTypeNumericComparisons(true),
	)
	if err != nil {
		return nil, err
	}
	ast, issues := env.Compile(expression)
	if issues.Err() != nil {
		return nil, issues.Err()
	}
	// What a field of the body holds is known only with the event.
	if t := ast.OutputType(); !t.IsExactType(cel.BoolType) && !t.IsExactType(cel.DynType) {
		return nil, fmt.Errorf("gives %s, not true or false", t)
	}
	return env.Program(ast, cel.InterruptCheckFrequency(100))
}

// Match says whether the filter lets the event pass. why is empty when the filter said no,
// and names the trouble when it could not say.
func (r *Rules) Match(ctx context.Context, body any, header map[string]string) (ok bool, why string) {
	if r.filter == nil {
		return true, ""
	}
	ctx, cancel := context.WithTimeout(ctx, filterTimeout)
	defer cancel()
	out, _, err := r.filter.ContextEval(ctx, map[string]any{"body": body, "header": header})
	switch {
	case ctx.Err() != nil:
		return false, "the filter was stopped before it was done"
	case err != nil:
		// The text of CEL's error may quote the event.
		return false, "the filter could not be evaluated: a field is missing or of another type"
	}
	ok, isBool := out.Value().(bool)
	if !isBool {
		return false, "the filter did not give true or false"
	}
	return ok, ""
}

// Prompts fills both templates, each with its own error, as only the one that is used may fail
// the event. They see the body without its null fields, so that a field below a null prints as a
// missing one does. The nulls are dropped from body itself, so Match comes first.
func (r *Rules) Prompts(body any, header map[string]string) (start, followup string, startErr, followupErr error) {
	if body != nil {
		dropNulls(body)
	}
	data := templateData(body, header)
	start, startErr = prompt.Fill(r.start, data)
	if r.followup == r.start {
		return start, start, startErr, startErr
	}
	followup, followupErr = prompt.Fill(r.followup, data)
	return start, followup, startErr, followupErr
}

func templateData(body any, header map[string]string) map[string]any {
	data := map[string]any{"header": header}
	if body != nil {
		data["body"] = body
	}
	return data
}

// Names fills session, id and the key of the rate limit, each empty when the Webhook has none,
// or returns errNoName, or prompt.ErrNoMatch when find found nothing. A null field counts as a
// missing one only after Prompts, which drops the nulls.
func (r *Rules) Names(body any, header map[string]string) (name, id, key string, err error) {
	data := templateData(body, header)
	fill := func(t *template.Template, valid func(string) bool) string {
		if t == nil {
			return ""
		}
		out, fillErr := prompt.Fill(t, data)
		out = strings.TrimSpace(out)
		switch {
		case errors.Is(fillErr, prompt.ErrNoMatch):
			err = prompt.ErrNoMatch
		case (fillErr != nil || !valid(out)) && err == nil:
			err = errNoName
		}
		return out
	}
	name = fill(r.session, func(s string) bool { return len(validation.IsDNS1123Subdomain(s)) == 0 })
	// The operator's own ids begin with "aaso:".
	id = fill(r.id, func(s string) bool { return session.ValidRef(s) && !strings.HasPrefix(s, "aaso:") })
	key = fill(r.limitKey, func(s string) bool { return s != "" })
	if err != nil {
		return "", "", "", err
	}
	return name, id, key, nil
}

// dropNulls removes the null fields in place: a copy of a large body costs too much memory.
func dropNulls(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			if e == nil {
				delete(t, k)
			} else {
				dropNulls(e)
			}
		}
	case []any:
		for _, e := range t {
			dropNulls(e)
		}
	}
}
