package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/damnedmaker/any-agents-session-operator/internal/api"
	"github.com/damnedmaker/any-agents-session-operator/internal/queue"
)

type noRuns struct{ queue.Queue }

func (noRuns) ListRuns(context.Context, queue.RunFilter) ([]queue.Run, error) { return nil, nil }

// The history has few places, so a request that declares a body and stays
// silent must not hold one. drained is what waits for such a body.
func TestSilentBodiesHoldNoHistoryPlace(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(drained((&api.Server{Queue: noRuns{}, AdminTokenFile: token}).Handler()))
	defer srv.Close()
	for i := range 8 {
		conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		if err := conn.SetDeadline(time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		declared := "Content-Length: 100"
		if i%2 == 1 {
			declared = "Transfer-Encoding: chunked"
		}
		if _, err := io.WriteString(conn, "GET /v1/history HTTP/1.1\r\nHost: api\r\nAuthorization: Bearer placeholder\r\n"+declared+"\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil || res.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: %v %v", declared, res, err)
		}
	}
	client := &http.Client{Timeout: time.Minute}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/history", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer placeholder")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		t.Fatal(res.Status)
	}
}
