package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"tracker/internal/store"
)

// readOnlyServer wraps the shared fixture in mirror mode, over the SAME files, so
// a test can prove a refused write really left the disk alone.
func readOnlyServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	rw, root := newTestServer(t)
	rw.Close() // the fixture's writable server is not what we are testing
	ro := httptest.NewServer(NewWithOptions(store.New([]store.Root{{Name: "demo", Path: root}}), nil, true))
	t.Cleanup(ro.Close)
	return ro, root
}

// Every mutating verb is refused, including on routes that do not exist — the
// gate runs before routing, so a new endpoint cannot be added that forgets it.
func TestMirrorRefusesEveryMutatingMethod(t *testing.T) {
	srv, _ := readOnlyServer(t)
	cases := []struct{ method, path string }{
		{"PATCH", "/api/features/demo/tickets/01"},
		{"POST", "/api/features/demo/tickets"},
		{"POST", "/api/features/demo/tickets/01/comments"},
		{"POST", "/api/features/demo/reorder"},
		{"PUT", "/api/columns?workspace=demo"},
		{"PUT", "/api/tags?workspace=demo"},
		{"PUT", "/api/products?workspace=demo"},
		{"POST", "/api/releases?workspace=demo"},
		{"PATCH", "/api/releases?workspace=demo"},
		{"DELETE", "/api/releases?workspace=demo&product=p&version=1"},
		{"POST", "/api/features"},
		{"POST", "/api/no/such/route"},
	}
	for _, c := range cases {
		resp, body := do(t, c.method, srv.URL+c.path, map[string]any{"status": "wontfix"})
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s: got %d, want 403 — body %s", c.method, c.path, resp.StatusCode, body)
		}
	}
}

// Reading must still work in full, or the mirror is useless for the one job it has.
func TestMirrorStillServesReads(t *testing.T) {
	srv, _ := readOnlyServer(t)
	for _, path := range []string{
		"/api/health", "/api/config", "/api/workspaces", "/api/features",
		"/api/features/demo", "/api/features/demo/tickets", "/api/features/demo/tickets/01",
		"/api/columns?workspace=demo", "/api/tags?workspace=demo", "/api/releases?workspace=demo",
	} {
		resp, body := do(t, "GET", srv.URL+path, nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s: got %d, want 200 — body %s", path, resp.StatusCode, body)
		}
	}
}

// The refusal must not be cosmetic: the ticket on disk is byte-identical after it.
func TestRefusedWriteLeavesDiskUntouched(t *testing.T) {
	srv, root := readOnlyServer(t)
	path := filepath.Join(root, ".scratch", "demo", "issues", "01-first.md")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	do(t, "PATCH", srv.URL+"/api/features/demo/tickets/01", map[string]any{"status": "wontfix"})
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("a refused PATCH modified the ticket on disk")
	}
}

// The frontend decides what to render from this, so it has to say so plainly.
func TestConfigReportsMirrorMode(t *testing.T) {
	srv, root := readOnlyServer(t)
	stamp := `{"pushedAt":"2026-10-06T09:00:00Z","source":"workstation","note":"manual"}`
	os.WriteFile(filepath.Join(root, ".scratch", ".mirror.json"), []byte(stamp), 0o644)

	// re-open so the stamp is picked up at construction, as it is in main()
	srv2 := httptest.NewServer(NewWithOptions(store.New([]store.Root{{Name: "demo", Path: root}}), nil, true))
	defer srv2.Close()

	_, body := do(t, "GET", srv2.URL+"/api/config", nil)
	var got struct {
		ReadOnly bool             `json:"readOnly"`
		Mirror   store.MirrorInfo `json:"mirror"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if !got.ReadOnly {
		t.Error("readOnly should be true")
	}
	if got.Mirror.PushedAt != "2026-10-06T09:00:00Z" || got.Mirror.Source != "workstation" {
		t.Errorf("stamp not reported: %+v", got.Mirror)
	}
	_ = srv
}

// A writable server must be unaffected by any of this.
func TestWritableServerStillWrites(t *testing.T) {
	srv, _ := newTestServer(t)
	resp, body := do(t, "PATCH", srv.URL+"/api/features/demo/tickets/01", map[string]any{"status": "wontfix"})
	if resp.StatusCode == http.StatusForbidden {
		t.Fatalf("writable server refused a write: %s", body)
	}
}

// writeStamp puts a .mirror.json in the tree the server is already serving.
func writeStamp(t *testing.T, root, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, ".scratch", ".mirror.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func configMirror(t *testing.T, srv *httptest.Server) map[string]any {
	t.Helper()
	resp, err := http.Get(srv.URL + "/api/config")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got struct {
		ReadOnly bool           `json:"readOnly"`
		Mirror   map[string]any `json:"mirror"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	return got.Mirror
}

// The stamp must be read PER REQUEST, because the thing that updates it does
// not restart the server.
//
// `push-mirror.sh --data-only` rewrites .scratch/.mirror.json over rsync and
// cannot restart the unit (that needs sudo on the box, which only alice has).
// The handler used to cache the stamp at construction, so the mirror served
// fresh data under the previous FULL push's time -- observed 2026-12-17, when
// the board carried that day's fleet capture stamped 2026-12-16.
func TestMirrorStampIsReadPerRequestNotCachedAtStartup(t *testing.T) {
	srv, root := readOnlyServer(t)

	writeStamp(t, root, `{"pushedAt":"2026-12-16T13:04:27Z","source":"old","note":"manual push"}`)
	if got := configMirror(t, srv)["pushedAt"]; got != "2026-12-16T13:04:27Z" {
		t.Fatalf("first read: pushedAt = %v", got)
	}

	// Exactly what a --data-only push does: the file changes, the service does not.
	writeStamp(t, root, `{"pushedAt":"2026-12-17T14:06:24Z","source":"new","note":"manual push"}`)
	got := configMirror(t, srv)
	if got["pushedAt"] != "2026-12-17T14:06:24Z" {
		t.Errorf("the board still reports %v after a push wrote 2026-12-17T14:06:24Z — "+
			"colleagues would read current data under a stale time", got["pushedAt"])
	}
	if got["source"] != "new" {
		t.Errorf("source = %v, want the stamp the push wrote", got["source"])
	}
}

// Absence must still read as unknown, never as a time. The live read made it
// easy to leak a stale value here: returning the last good stamp when the file
// goes missing would be inventing freshness.
func TestMirrorStampAbsentOrMalformedReadsAsUnknown(t *testing.T) {
	srv, root := readOnlyServer(t)

	writeStamp(t, root, `{"pushedAt":"2026-12-17T14:06:24Z","source":"new"}`)
	if got := configMirror(t, srv)["pushedAt"]; got != "2026-12-17T14:06:24Z" {
		t.Fatalf("setup: pushedAt = %v", got)
	}

	for _, tc := range []struct{ name, body string }{
		{"malformed", `{"pushedAt": not json`},
		{"empty object", `{}`},
	} {
		writeStamp(t, root, tc.body)
		if got := configMirror(t, srv)["pushedAt"]; got != nil {
			t.Errorf("%s: pushedAt = %v, want unknown", tc.name, got)
		}
	}

	if err := os.Remove(filepath.Join(root, ".scratch", ".mirror.json")); err != nil {
		t.Fatal(err)
	}
	if got := configMirror(t, srv)["pushedAt"]; got != nil {
		t.Errorf("after the stamp was deleted: pushedAt = %v, want unknown", got)
	}
}

// A board that is NOT a mirror reports no push time, even with a stray
// .mirror.json in its tree. The live read must not turn a leftover file on
// alice's own board into a freshness claim.
func TestANonMirrorReportsNoStampEvenWithAStrayFile(t *testing.T) {
	srv, root := newTestServer(t)
	writeStamp(t, root, `{"pushedAt":"2026-12-17T14:06:24Z","source":"stray"}`)
	if got := configMirror(t, srv)["pushedAt"]; got != nil {
		t.Errorf("a writable board reported pushedAt = %v", got)
	}
}
