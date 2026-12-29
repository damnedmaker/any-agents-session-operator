package webhook

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/sync/semaphore"
	"k8s.io/utils/ptr"

	"github.com/szymonrychu/any-agents-session-operator/api/v1alpha1"
	"github.com/szymonrychu/any-agents-session-operator/internal/prompt"
	"github.com/szymonrychu/any-agents-session-operator/internal/queue"
)

const (
	// maxBody is GitHub's own limit.
	maxBody = 25 << 20
	// arriveBudget is what the bytes of the bodies one copy holds may take together.
	arriveBudget = 128 << 20
	// bodyBudget is what the bodies one copy parses and stores may hold together. A parsed body
	// takes many times its size, its bytes about their own.
	bodyBudget = 32 << 20
	bodyWait   = 5 * time.Second
	// storeTimeout answers a sender before it gives up.
	storeTimeout = 10 * time.Second
	// refusedEvery spaces the log lines of wrong logins of one Webhook.
	refusedEvery = 10 * time.Second
	defaultHours = 72
)

// Handler serves POST /hooks/{path}. No answer and no log line quotes the event, a header or a
// secret.
func (h *Hooks) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hooks/{path}", h.receive)
	return mux
}

func (h *Hooks) receive(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	hook, err := h.owner(ctx, r.PathValue("path"))
	if err != nil {
		unavailable(w, "a Webhook cannot be read", "err", err)
		return
	}
	if hook == nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	about := []any{"namespace", hook.Namespace, "webhook", hook.Name}
	rules, generation, err := h.check(ctx, hook)
	var secret string
	if err == nil && login(hook.Spec.Auth) != nil {
		secret, err = h.secret(ctx, hook)
	}
	if err != nil {
		var no *refusal
		if errors.As(err, &no) {
			http.Error(w, "the Webhook is not accepted", http.StatusServiceUnavailable)
			return
		}
		unavailable(w, "a Webhook cannot be checked", append(about, "err", err)...)
		return
	}
	// Before the body is read: a token is checked, and a signature, which needs the body, has to
	// look like one.
	signed := hook.Spec.Auth != nil && hook.Spec.Auth.HMAC != nil
	if signed && signature(hook.Spec.Auth, r.Header) == nil || !signed && !Authorized(hook.Spec.Auth, secret, r.Header, nil) {
		h.unauthorized(w, hook)
		return
	}
	if r.ContentLength > maxBody {
		http.Error(w, "the body is over 25 MB", http.StatusRequestEntityTooLarge)
		return
	}
	in := &metered{ctx: ctx, hooks: h, body: http.MaxBytesReader(w, r.Body, maxBody)}
	defer func() { h.arriving.Release(in.taken) }()
	raw, err := io.ReadAll(in)
	if err != nil {
		var large *http.MaxBytesError
		switch {
		case errors.Is(err, errBusy):
			http.Error(w, "busy", http.StatusServiceUnavailable)
		case errors.As(err, &large):
			http.Error(w, "the body is over 25 MB", http.StatusRequestEntityTooLarge)
		default:
			http.Error(w, "the body cannot be read", http.StatusBadRequest)
		}
		return
	}
	if signed && !Authorized(hook.Spec.Auth, secret, r.Header, raw) {
		h.unauthorized(w, hook)
		return
	}
	// In one piece, so that no body holds a part while it waits for the rest, and only for a
	// sender that has logged in.
	size := int64(len(raw))
	if !h.acquire(ctx, h.bodies, size) {
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	defer h.bodies.Release(size)
	body, err := ParseBody(raw)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	trigger, name, err := h.take(ctx, hook, rules, generation, headers(r.Header, hook.Spec.Auth), body, raw)
	switch {
	case errors.Is(err, errNoName):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case errors.Is(err, errGone):
		http.Error(w, err.Error(), http.StatusGone)
		return
	case err != nil:
		// The database's message may quote the event; its code does not.
		var refused *pgconn.PgError
		if errors.As(err, &refused) {
			about = append(about, "sqlstate", refused.Code)
		}
		unavailable(w, "an event cannot be stored", about...)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	answer := map[string]string{"trigger": trigger}
	if name != "" {
		answer["session"] = name
	}
	_ = json.NewEncoder(w).Encode(answer)
}

var (
	errBusy = errors.New("the bodies that arrive fill their budget")
	errGone = errors.New("the session has ended")
)

func (h *Hooks) acquire(ctx context.Context, budget *semaphore.Weighted, n int64) bool {
	ctx, cancel := context.WithTimeout(ctx, h.bodyWait)
	defer cancel()
	return budget.Acquire(ctx, n) == nil
}

// metered charges the arriving budget for the bytes of a body as they arrive, so that a sender
// that stalls holds next to nothing.
type metered struct {
	ctx   context.Context
	hooks *Hooks
	body  io.Reader
	taken int64
}

func (m *metered) Read(p []byte) (int, error) {
	n, err := m.body.Read(p)
	if n > 0 {
		if !m.hooks.acquire(m.ctx, m.hooks.arriving, int64(n)) {
			return 0, errBusy
		}
		m.taken += int64(n)
	}
	return n, err
}

// take filters the event, makes its prompts and stores it. It returns the id of the log entry,
// empty when none is kept, and the name of the Session that took the event, empty when none did.
func (h *Hooks) take(ctx context.Context, hook *v1alpha1.Webhook, rules *Rules, generation int64, header map[string]string, body any, raw []byte) (string, string, error) {
	id := uuid.New()
	trigger := queue.Trigger{Kind: "webhook", Name: hook.Name, ID: id.String(), At: h.now()}
	entry := queue.Log{ID: id, Hours: ptr.Deref(hook.Spec.HistoryHours, defaultHours), Headers: header, Body: raw}
	pool := queue.PoolRef{Namespace: hook.Namespace, Name: string(hook.Spec.PoolRef)}

	ok, why := rules.Match(ctx, body, header)
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	// logged writes the entry of an event that went nowhere.
	logged := func(outcome queue.Outcome, reason string) (string, error) {
		err := h.Queue.LogTrigger(ctx, queue.TriggerEntry{
			Trigger: trigger, Namespace: pool.Namespace, Pool: pool.Name, Outcome: outcome, Reason: reason,
		}, entry)
		if entry.Hours <= 0 {
			return "", err
		}
		return id.String(), err
	}
	if !ok {
		entryID, err := logged(queue.OutcomeFiltered, why)
		return entryID, "", err
	}
	start, followup, startErr, followupErr := rules.Prompts(body, header)
	name, dedupID, key, err := rules.Names(body, header)
	if errors.Is(err, prompt.ErrNoMatch) {
		entryID, err := logged(queue.OutcomeFiltered, "a name template found no match")
		return entryID, "", err
	}
	if err != nil {
		return "", "", err
	}
	if limit := hook.Spec.RateLimit; limit != nil {
		taken, err := h.Queue.TakeHit(ctx, hook.Namespace, hook.Name, key, dedupID, limit.PerHour)
		if err != nil {
			return "", "", err
		}
		if !taken {
			// The key is text of the sender: it is not quoted.
			slog.Warn("webhook: event dropped, over the rate limit",
				"namespace", hook.Namespace, "webhook", hook.Name, "perHour", limit.PerHour)
			entryID, err := logged(queue.OutcomeFailed, "rate_limited")
			return entryID, "", err
		}
	}
	if hook.Spec.Session != "" {
		// followup is the followupPrompt, else the startPrompt.
		if reason := prompt.Unfit(followup, followupErr); reason != "" {
			entryID, err := logged(queue.OutcomeFailed, reason)
			return entryID, "", err
		}
		to := queue.SessionRef{Namespace: hook.Namespace, Name: name}
		stored, err := h.Queue.AddMessage(ctx, to, dedupID, followup, queue.LaneRegular, trigger, entry)
		if errors.Is(err, queue.ErrNotFound) {
			if _, err := logged(queue.OutcomeFailed, "session_ended"); err != nil {
				return "", "", err
			}
			return "", "", errGone
		}
		if err != nil {
			return "", "", err
		}
		return entryID(stored.Log), name, nil
	}
	event := queue.Event{
		Pool: pool, DedupID: dedupID, PoolGeneration: generation, Trigger: trigger, Log: entry,
		Prompt: start, PromptReason: prompt.Unfit(start, startErr),
		Followup: followup, FollowupReason: prompt.Unfit(followup, followupErr),
		Key: string(hook.Spec.Key),
	}
	if hook.Spec.Reuse {
		event.Key = "webhook/" + hook.Name
	}
	stored, err := h.Queue.Store(ctx, event)
	// A sender that repeats an event may have lost the name, also of a forgotten Session.
	return entryID(stored.Log), cmp.Or(stored.Session.Name, stored.Forgotten), err
}

// entryID is empty when no entry is kept.
func entryID(log uuid.UUID) string {
	if log == uuid.Nil {
		return ""
	}
	return log.String()
}

// headers is what the filter, the prompts and the log see: names in lower case, several values
// joined, without the header that carries the login.
func headers(h http.Header, auth *v1alpha1.WebhookAuth) map[string]string {
	out := make(map[string]string, len(h))
	for name, values := range h {
		// A header may hold bytes that the database takes in no text.
		out[strings.ToLower(name)] = strings.ToValidUTF8(strings.Join(values, ", "), "\uFFFD")
	}
	delete(out, strings.ToLower(loginHeader(auth)))
	return out
}

func (h *Hooks) unauthorized(w http.ResponseWriter, hook *v1alpha1.Webhook) {
	h.mu.Lock()
	say := h.now().Sub(h.refused[hook.UID]) >= refusedEvery
	if say {
		h.refused[hook.UID] = h.now()
	}
	h.mu.Unlock()
	if say {
		slog.Warn("webhook: wrong or missing login", "namespace", hook.Namespace, "webhook", hook.Name)
	}
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func unavailable(w http.ResponseWriter, what string, about ...any) {
	slog.Error("webhook: "+what, about...)
	http.Error(w, "unavailable", http.StatusServiceUnavailable)
}
