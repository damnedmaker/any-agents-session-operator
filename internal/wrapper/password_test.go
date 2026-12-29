package wrapper

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/szymonrychu/any-agents-session-operator/internal/wrapperclient"
)

func TestOnlyTheRunsPasswordOpensTheAPI(t *testing.T) {
	password := wrapperclient.Password([]byte(strings.Repeat("k", 32)), "uid/1")
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	g := newRig(t, "", func(c *Config) { c.PasswordHash = wrapperclient.PasswordHash(password) })

	body := "{}"
	call := func(method, path, authorization string) (int, string) {
		req, err := http.NewRequest(method, g.url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		head, _ := json.Marshal(res.Header)
		return res.StatusCode, string(head) + string(body)
	}

	for _, route := range []string{
		"PUT /v1/transcript", "GET /v1/transcript", "POST /v1/start", "POST /v1/messages", "GET /v1/messages/a",
		"POST /v1/interrupt", "POST /v1/saved", "POST /v1/usage", "POST /v1/close", "GET /v1/events", "GET /v1/subagents", "GET /v1/state",
	} {
		method, path, _ := strings.Cut(route, " ")
		for _, authorization := range []string{"", password, "Bearer x", "Bearer " + wrapperclient.PasswordHash(password)} {
			if code, _ := call(method, path, authorization); code != http.StatusUnauthorized {
				t.Errorf("%s with %q: %d", route, authorization, code)
			}
		}
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		if code, _ := call(http.MethodGet, path, ""); code != http.StatusOK {
			t.Errorf("%s: %d", path, code)
		}
	}
	// A whole turn with the password, then everything that is kept of it.
	open := "Bearer " + password
	until := func(method, path, want string) string {
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			code, answer := call(method, path, open)
			if code < 300 && strings.Contains(answer, want) {
				return answer
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s %s: %d %s", method, path, code, answer)
			}
		}
	}
	until(http.MethodPost, "/v1/start", "claude_session_id")
	state := until(http.MethodGet, "/v1/state", `"ready_once":true`)
	body = `{"id":"m","text":"go"}`
	sent := until(http.MethodPost, "/v1/messages", "turn_id")
	transcript := until(http.MethodGet, "/v1/transcript", "go")
	var events strings.Builder
	for deadline := time.Now().Add(15 * time.Second); !strings.Contains(events.String(), "turn.completed"); time.Sleep(20 * time.Millisecond) {
		events.Reset()
		items, _, _, _ := g.runtime.broker.after(0)
		for _, it := range items {
			events.Write(it.data)
		}
		if time.Now().After(deadline) {
			t.Fatalf("no turn.completed: %s", events.String())
		}
	}
	// Only after the run is nothing writing the log any more.
	g.cancel()
	<-g.exit
	for name, kept := range map[string]string{
		"an answer": state + sent, "the transcript": transcript, "an event": events.String(), "the log": logged.String(),
	} {
		if strings.Contains(kept, password) {
			t.Errorf("%s holds the password", name)
		}
	}
}
