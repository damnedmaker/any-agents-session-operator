package webhook

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/template"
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
	return r, nil
}

// compileName compiles a template whose result names something, so a missing field is an error
// and never text. An empty one is nil.
func compileName(field, text string) (*template.Template, error) {
	if text == "" {
		return nil, nil
	}
	t, err := prompt.Compile(field, text)
	if err != nil {
		return nil, err
	}
	return t.Option("missingkey=error"), nil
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

// Names fills session and id, each empty when the Webhook has none, or returns errNoName. A null
// field counts as a missing one only after Prompts, which drops the nulls.
func (r *Rules) Names(body any, header map[string]string) (name, id string, err error) {
	data := templateData(body, header)
	fill := func(t *template.Template, valid func(string) bool) string {
		if t == nil {
			return ""
		}
		out, fillErr := prompt.Fill(t, data)
		out = strings.TrimSpace(out)
		if fillErr != nil || !valid(out) {
			err = errNoName
		}
		return out
	}
	name = fill(r.session, func(s string) bool { return len(validation.IsDNS1123Subdomain(s)) == 0 })
	// The operator's own ids begin with "aaso:".
	id = fill(r.id, func(s string) bool { return session.ValidRef(s) && !strings.HasPrefix(s, "aaso:") })
	if err != nil {
		return "", "", err
	}
	return name, id, nil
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
