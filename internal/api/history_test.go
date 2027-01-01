package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/damnedmaker/any-agents-session-operator/api/v1alpha1"
	"github.com/damnedmaker/any-agents-session-operator/internal/archive"
	"github.com/damnedmaker/any-agents-session-operator/internal/queue"
)

// record puts run of a Session into the history, with two events in the log.
func (h *harness) record(r queue.Run) string {
	h.t.Helper()
	if r.Namespace == "" {
		r.Namespace = "team"
	}
	check(h.t, h.queue.RecordRun(h.t.Context(), r, 1))
	h.archive.add(archive.SessionKey{Namespace: r.Namespace, Name: r.Session, UID: r.UID}, int(r.Run), 1, 2)
	return fmt.Sprintf("/v1/history/%s/%d", r.UID, r.Run)
}

var goneRun = queue.Run{UID: "uid-gone", Session: "gone", Run: 1, Agent: "agent", Reason: "idle"}

// get answers the status and the body as it was sent.
func (h *harness) get(token, path string) (int, string) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(h.t.Context(), http.MethodGet, h.url+path, nil)
	check(h.t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	check(h.t, err)
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	check(h.t, err)
	return res.StatusCode, string(body)
}

func TestHistoryNeedsALogin(t *testing.T) {
	h := newHarness(t)
	run := h.record(goneRun)
	reads := []string{"/v1/history", run, run + "/1"}
	for _, path := range reads {
		h.want(401, "", "GET", path, nil)
		h.want(401, "made-up", "GET", path, nil)
		h.want(200, adminToken, "GET", path, nil)
	}
	for _, route := range []string{
		"POST /v1/messages",
		"GET " + eventsURL,
		"GET /v1/pools/team/a/queue",
		"GET /v1/queue/x",
		"PATCH /v1/queue/x",
		"DELETE /v1/queue/x",
		"GET /v1/sessions",
		"GET /v1/sessions/team/s-a",
		"DELETE /v1/sessions/team/s-a",
		"GET /v1/sessions/team/s-a/messages",
		"GET /v1/sessions/team/s-a/transcript",
		"POST /v1/sessions/team/s-a/interrupt",
		"POST /v1/sessions/team/s-a/stop",
		"DELETE " + run,
	} {
		method, path, _ := strings.Cut(route, " ")
		h.want(401, "", method, path, nil)
	}
	for _, token := range []string{"pool-a", v1alpha1.HashToken(adminToken), "made-up"} {
		if out := h.want(403, token, "DELETE", run, nil); out["error"] != "admin_only" {
			t.Errorf("%v", out)
		}
	}
	h.want(200, adminToken, "GET", run+"/1", nil)
	h.want(204, adminToken, "DELETE", run, nil)
	h.want(404, adminToken, "GET", run, nil)
	h.want(404, adminToken, "GET", run+"/1", nil)
	if out := h.want(200, adminToken, "GET", "/v1/history", nil); len(out["runs"].([]any)) != 0 {
		t.Errorf("still listed: %v", out)
	}
}

func TestAPoolTokenReadsItsOwnRunsOnly(t *testing.T) {
	h := newHarness(t)
	own := h.record(queue.Run{UID: "uid-own", Session: "own", Run: 1, Pool: "a"})
	other := h.record(queue.Run{UID: "uid-b", Session: "b", Run: 1, Pool: "b"})
	none := h.record(goneRun)
	elsewhere := h.record(queue.Run{UID: "uid-far", Namespace: "far", Session: "far", Run: 1, Pool: "a"})
	uids := func(token, query string) (out []string) {
		t.Helper()
		for _, run := range h.want(200, token, "GET", "/v1/history?"+query, nil)["runs"].([]any) {
			out = append(out, run.(map[string]any)["uid"].(string))
		}
		slices.Sort(out)
		return out
	}
	if got := uids("pool-a", ""); !slices.Equal(got, []string{"uid-own"}) {
		t.Errorf("own pool: %v", got)
	}
	if got := uids("pool-a", "pool=b"); len(got) != 0 {
		t.Errorf("wrong pool: %v", got)
	}
	if got := uids(adminToken, ""); !slices.Equal(got, []string{"uid-b", "uid-far", "uid-gone", "uid-own"}) {
		t.Errorf("admin: %v", got)
	}
	for _, suffix := range []string{"", "/1"} {
		h.want(200, "pool-a", "GET", own+suffix, nil)
		for _, run := range []string{other, none, elsewhere} {
			h.want(404, "pool-a", "GET", run+suffix, nil)
			h.want(200, adminToken, "GET", run+suffix, nil)
		}
	}
}

func TestDeleteOfARunWhoseSessionExists(t *testing.T) {
	h := newHarness(t)
	run := h.record(queue.Run{UID: "uid-a", Session: "s-a", Run: 1})
	if out := h.want(409, adminToken, "DELETE", run, nil); out["error"] != "session_exists" {
		t.Errorf("%v", out)
	}
	if out := h.want(200, adminToken, "GET", run, nil); len(out["events"].([]any)) != 2 {
		t.Errorf("erased: %v", out)
	}
	// The name is taken by another Session now.
	old := h.record(queue.Run{UID: "uid-old", Session: "s-a", Run: 1})
	h.want(204, adminToken, "DELETE", old, nil)
	h.want(404, adminToken, "GET", old, nil)
}

// listed answers the UIDs of a list and its next.
func (h *harness) listed(query string) ([]string, string) {
	h.t.Helper()
	out := h.want(200, adminToken, "GET", "/v1/history?"+query, nil)
	uids := []string{}
	for _, r := range out["runs"].([]any) {
		uids = append(uids, r.(map[string]any)["uid"].(string))
	}
	next, _ := out["next"].(string)
	return uids, next
}

func TestListOverHTTP(t *testing.T) {
	h := newHarness(t)
	for i := range 5 {
		r := queue.Run{UID: fmt.Sprintf("u%d", i), Session: "s", Run: 1, Agent: "agent"}
		if i == 1 {
			r.Agent, r.Pool, r.Labels = "other", "a", map[string]string{"a": "b", "c": "d=e"}
		}
		if i == 2 {
			r.Namespace, r.Labels = "lab", map[string]string{"a": "b"}
		}
		h.record(r)
	}
	var got []string
	for after, pages := "", 0; ; pages++ {
		uids, next := h.listed("limit=2&after=" + url.QueryEscape(after))
		got = append(got, uids...)
		if after = next; next == "" || pages > 5 {
			break
		}
	}
	if want := []string{"u4", "u3", "u2", "u1", "u0"}; !slices.Equal(got, want) {
		t.Errorf("pages %v, want %v", got, want)
	}
	out := h.want(200, adminToken, "GET", "/v1/history?agent=other", nil)
	entry := out["runs"].([]any)[0].(map[string]any)
	ended := entry["endedAt"].(string)
	for _, field := range []string{
		"uid", "namespace", "session", "run", "agent", "pool", "labels", "prompt", "reason", "startedAt", "endedAt", "eraseAt",
	} {
		if _, ok := entry[field]; !ok {
			t.Errorf("no %s in %v", field, entry)
		}
	}
	for query, want := range map[string][]string{
		"label=a=b":             {"u2", "u1"},
		"label=a=b&label=c=d=e": {"u1"},
		"label=a=b&label=a=b":   {"u2", "u1"},
		"since=" + ended:        {"u4", "u3", "u2", "u1"},
		"until=" + ended:        {"u0"},
		"agent=other":           {"u1"},
		"pool=a":                {"u1"},
		"namespace=lab":         {"u2"},
		"namespace=none":        {},
	} {
		if uids, _ := h.listed(query); !slices.Equal(uids, want) {
			t.Errorf("%s: %v, want %v", query, uids, want)
		}
	}
	for _, query := range []string{
		"limit=0", "limit=201", "limit=x", "since=yesterday", "until=1", "after=x", "after=1..1", "after=1.u.x",
		"after=9223372036854775807.u.1", "omitSubagents=x", "label=a", "label=a=b&label=a=c", "agent=%00", "label=a=%ff",
		// What cannot be parsed must not list unfiltered: Go takes at most 10000 parameters.
		"label=a=50%", "limit=1;limit=9999", strings.Repeat("label=a=b&", 10000) + "label=a=b",
	} {
		h.want(400, adminToken, "GET", "/v1/history?"+query, nil)
	}
	h.server.Namespaces = []string{"lab"}
	if uids, _ := h.listed(""); !slices.Equal(uids, []string{"u2"}) {
		t.Errorf("served lab only: %v", uids)
	}
	if uids, _ := h.listed("namespace=team"); len(uids) != 0 {
		t.Errorf("not served: %v", uids)
	}
	h.want(404, adminToken, "GET", "/v1/history/u0/1", nil)
	h.want(404, adminToken, "GET", "/v1/history/u0/1/1", nil)
	h.want(404, adminToken, "DELETE", "/v1/history/u0/1", nil)
}

func TestContentOverHTTP(t *testing.T) {
	h := newHarness(t)
	k := keyA
	h.record(queue.Run{UID: k.UID, Session: k.Name, Run: 1})
	text := func(n int64) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"seq":%d,"type":"user.message","text":"<b> & %d"}`, n, n))
	}
	// The stream says that 3 and 4 are missing, the history does not.
	h.archive.put(k, 1, 1, 2, text)
	h.archive.add(k, 1, 5, 6)
	h.archive.complete(k, 1)
	h.status("s-a", v1alpha1.PhaseFinished, 1, "")
	code, stream := h.get("pool-a", eventsURL+"&follow=false")
	if code != http.StatusOK {
		t.Fatalf("events: %d %s", code, stream)
	}
	var want []string
	kind := ""
	for lines := bufio.NewScanner(strings.NewReader(stream)); lines.Scan(); {
		if value, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
			kind = value
		}
		if value, ok := strings.CutPrefix(lines.Text(), "data: "); ok && kind != "gap" {
			want = append(want, value)
		}
	}
	run := "/v1/history/" + k.UID + "/1"
	page := func(query string) []string {
		t.Helper()
		code, body := h.get(adminToken, run+"?"+query)
		var out struct {
			Events []json.RawMessage `json:"events"`
		}
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", query, code, body)
		}
		check(t, json.Unmarshal([]byte(body), &out))
		got := []string{}
		for _, e := range out.Events {
			got = append(got, string(e))
		}
		return got
	}
	full := page("view=full")
	if len(want) != 5 || !slices.Equal(full, want) {
		t.Errorf("full %v, stream %v", full, want)
	}
	if got := page("view=full&after=2"); !slices.Equal(got, full[2:]) {
		t.Errorf("after 2: %v", got)
	}
	if got := page("view=full&type=user.message"); !slices.Equal(got, full[:2]) {
		t.Errorf("one type: %v", got)
	}
	if got := page("view=full&type=user.message&type=agent.message"); !slices.Equal(got, full[:4]) {
		t.Errorf("two types: %v", got)
	}
	if got := page(""); !slices.Equal(got, page("view=short")) || len(got) != 4 || slices.Equal(got, full[:4]) {
		t.Errorf("short: %v", got)
	}
	for _, query := range []string{"view=x", "after=x", "after=-1", "view=full;after=1"} {
		h.want(400, adminToken, "GET", run+"?"+query, nil)
	}
	if code, body := h.get(adminToken, run+"/2"); code != http.StatusOK || strings.TrimSpace(body) != full[1] {
		t.Errorf("one event: %d %s", code, body)
	}
	for _, path := range []string{run + "/3", run + "/x", "/v1/history/" + k.UID + "/x", "/v1/history/%00/1"} {
		h.want(404, adminToken, "GET", path, nil)
	}
}

// held keeps every reader of a run until it is let go.
type held struct {
	archive.Archive
	entered, release chan struct{}
}

func (a held) RunEvents(ctx context.Context, k archive.SessionKey, run int, after int64) iter.Seq2[archive.Event, error] {
	a.entered <- struct{}{}
	<-a.release
	return a.Archive.RunEvents(ctx, k, run, after)
}

func TestHistoryPlaces(t *testing.T) {
	h := newHarness(t)
	run := h.record(goneRun)
	other := h.record(queue.Run{UID: "uid-other", Session: "other", Run: 1})
	a := held{Archive: h.archive, entered: make(chan struct{}, 16), release: make(chan struct{})}
	h.server.Archive = a
	defer close(a.release)
	wait := func(c <-chan struct{}) {
		t.Helper()
		select {
		case <-c:
		case <-time.After(time.Minute):
			t.Fatal("reader did not arrive")
		}
	}
	for range 8 {
		go func() {
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, h.url+run, nil)
			req.Header.Set("Authorization", "Bearer "+adminToken)
			if res, err := http.DefaultClient.Do(req); err == nil {
				_ = res.Body.Close()
			}
		}()
		wait(a.entered)
	}
	for _, path := range []string{"/v1/history", run, run + "/1"} {
		if out := h.want(503, adminToken, "GET", path, nil); out["error"] != "too_many_requests" {
			t.Errorf("%v", out)
		}
	}
	h.want(200, adminToken, "GET", "/v1/sessions", nil)
	h.follow("", "")
	h.want(204, adminToken, "DELETE", other, nil)
	a.release <- struct{}{}
	for end := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		code, _ := h.get(adminToken, "/v1/history")
		if code == http.StatusOK {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("no place: %d", code)
		}
	}
}
