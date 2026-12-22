package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tracker/internal/store"
)

// findingsFixture is one ticket with one failing review already recorded.
func findingsFixture(t *testing.T) (http.Handler, *store.Store, string, string) {
	t.Helper()
	root := t.TempDir()
	slug := "feat"
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := store.New([]store.Root{{Name: "ws", Path: root}})
	if _, err := st.Create(slug, "a ticket", "ready-for-agent", "medium", "tester"); err != nil {
		t.Fatal(err)
	}
	h := New(st, nil)
	w := postReview(h, slug, "01", "127.0.0.1:1", map[string]any{
		"sha": "b59fc8a7ce32", "verdict": "fail", "by": "agent",
		"findings": []map[string]any{
			{"severity": "high", "file": "src/tamper/tamper.bpf.c", "line": 137,
				"issue": "write-open detection hooks only sys_enter_open", "confidence": 0.9},
			{"severity": "medium", "file": "src/tamper/tamper.bpf.c", "line": 22,
				"issue": "the ring buffer holds about 1,200 events", "confidence": 0.6},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("seed review: %d %s", w.Code, w.Body.String())
	}
	return h, st, root, slug
}

func callJSON(t *testing.T, h http.Handler, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var r *http.Request
	if body != nil {
		b, _ := json.Marshal(body)
		r = newReq(method, path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = newReq(method, path, nil)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestFindings_overHTTP(t *testing.T) {
	h, _, _, slug := findingsFixture(t)

	code, doc := callJSON(t, h, "GET", "/api/features/"+slug+"/tickets/01/findings", nil)
	if code != 200 {
		t.Fatalf("GET findings: %d", code)
	}
	fs, _ := doc["findings"].([]any)
	if len(fs) != 2 {
		t.Fatalf("findings = %d, want 2", len(fs))
	}
	if doc["gateStored"] != "fail" || doc["gateDerived"] != "fail" {
		t.Fatalf("gates stored=%v derived=%v, want both fail", doc["gateStored"], doc["gateDerived"])
	}
	if doc["blockingOpen"].(float64) != 1 {
		t.Fatalf("blockingOpen = %v, want 1", doc["blockingOpen"])
	}

	first := fs[0].(map[string]any)
	fid, _ := first["id"].(string)
	if fid == "" {
		t.Fatal("a finding has no id")
	}

	// The guardrails are enforced by the API, not only by the page: 422, and the
	// finding is untouched.
	for _, bad := range []map[string]any{
		{"state": "fixed"},
		{"state": "accepted", "by": "alice"},
		{"state": "false-positive", "reason": "nope"},
	} {
		code, doc := callJSON(t, h, "POST", "/api/features/"+slug+"/tickets/01/findings/"+fid+"/state", bad)
		if code != http.StatusUnprocessableEntity {
			t.Fatalf("%v: status %d, want 422 (%v)", bad, code, doc["error"])
		}
	}
	// A state nobody defined is a malformed request, not a policy refusal.
	if code, _ := callJSON(t, h, "POST", "/api/features/"+slug+"/tickets/01/findings/"+fid+"/state",
		map[string]any{"state": "wontfix"}); code != http.StatusBadRequest {
		t.Fatalf("unknown state: status %d, want 400", code)
	}

	code, doc = callJSON(t, h, "POST", "/api/features/"+slug+"/tickets/01/findings/"+fid+"/state",
		map[string]any{"state": "accepted", "reason": "a known limit of the PoC", "by": "alice"})
	if code != 200 {
		t.Fatalf("accept: %d %v", code, doc["error"])
	}
	if doc["gateDerived"] != "pass" {
		t.Fatalf("gateDerived = %v, want pass once the blocking finding is accepted", doc["gateDerived"])
	}
	if doc["blockingOpen"].(float64) != 0 {
		t.Fatalf("blockingOpen = %v, want 0", doc["blockingOpen"])
	}

	// The board-wide table sees it too, with the ticket attached.
	code, doc = callJSON(t, h, "GET", "/api/review-findings?workspace=ws", nil)
	if code != 200 {
		t.Fatalf("GET review-findings: %d", code)
	}
	rows, _ := doc["findings"].([]any)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	row := rows[0].(map[string]any)
	if row["ticket"] != "01" || row["ticketTitle"] != "a ticket" {
		t.Fatalf("row is not joined to its ticket: %v", row)
	}
	// Open work sorts first: the medium one is still open, the high is accepted.
	if row["state"] != "open" {
		t.Fatalf("first row state = %v, want the open one first", row["state"])
	}
}

// A ticket nobody reviewed: empty, and reading it creates nothing.
func TestFindings_unreviewedTicketIsEmptyNotMissing(t *testing.T) {
	root := t.TempDir()
	slug := "feat"
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := store.New([]store.Root{{Name: "ws", Path: root}})
	if _, err := st.Create(slug, "a ticket", "ready-for-agent", "medium", "tester"); err != nil {
		t.Fatal(err)
	}
	h := New(st, nil)
	code, doc := callJSON(t, h, "GET", "/api/features/"+slug+"/tickets/01/findings", nil)
	if code != 200 {
		t.Fatalf("status %d, want 200", code)
	}
	if n := len(doc["findings"].([]any)); n != 0 {
		t.Fatalf("findings = %d, want 0", n)
	}
	if doc["gateDerived"] != "" {
		t.Fatalf("gateDerived = %v, want \"\" — never pass by default", doc["gateDerived"])
	}
	if _, err := os.Stat(filepath.Join(root, ".scratch", slug, "reviews")); !os.IsNotExist(err) {
		t.Fatal("a read created the reviews directory")
	}
}

// The mirror shows the findings and refuses every decision — the same rule as
// every other write, enforced by method before routing.
func TestFindings_mirrorServesButRefusesToResolve(t *testing.T) {
	h, _, root, slug := findingsFixture(t)
	code, doc := callJSON(t, h, "GET", "/api/features/"+slug+"/tickets/01/findings", nil)
	if code != 200 {
		t.Fatal(code)
	}
	fid := doc["findings"].([]any)[0].(map[string]any)["id"].(string)

	ro := mirrorOver(t, root)
	resp, body := do(t, "GET", ro.URL+"/api/review-findings?workspace=demo", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("mirror GET: %d %s", resp.StatusCode, body)
	}
	resp, body = do(t, "POST", ro.URL+"/api/features/"+slug+"/tickets/01/findings/"+fid+"/state",
		map[string]any{"state": "accepted", "reason": "x", "by": "someone"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("mirror POST: %d %s, want 403", resp.StatusCode, body)
	}
}

// Over HTTP: the refusal is a 422 that names what to do instead, and the
// ticket is unchanged. The dropdown being hidden in the drawer is not the
// check — this is.
func TestDerivedGate_handSetIsRefusedOverHTTP(t *testing.T) {
	h, st, _, slug := findingsFixture(t) // seeded with a failing review

	tk, _ := st.GetTicket(slug, "01")
	code, doc := callJSON(t, h, "PATCH", "/api/features/"+slug+"/tickets/01", map[string]any{
		"version": tk.Version,
		"gate":    map[string]any{"name": "code-review", "state": "pass", "by": "human"},
	})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d, want 422 (%v)", code, doc["error"])
	}
	msg, _ := doc["error"].(string)
	for _, want := range []string{"derived", "resolve the findings"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("the refusal should say what to do instead; got %q", msg)
		}
	}
	after, _ := st.GetTicket(slug, "01")
	for _, g := range after.Gates {
		if g.Name == "code-review" && g.State != "fail" {
			t.Fatalf("a refused edit changed the gate to %q", g.State)
		}
	}

	// Another gate on the same ticket still works.
	after, _ = st.GetTicket(slug, "01")
	code, doc = callJSON(t, h, "PATCH", "/api/features/"+slug+"/tickets/01", map[string]any{
		"version": after.Version,
		"gate":    map[string]any{"name": "threat-model", "state": "pass", "by": "human"},
	})
	if code != 200 {
		t.Fatalf("another gate: %d %v", code, doc["error"])
	}
}
