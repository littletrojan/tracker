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

func reviewFixture(t *testing.T) (http.Handler, *store.Store, string) {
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
	return New(st, nil), st, slug
}

func postReview(h http.Handler, slug, id, from string, payload any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(payload)
	r := newReq("POST", "/api/features/"+slug+"/tickets/"+id+"/review", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.RemoteAddr = from
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestReviewAcceptsALoopbackVerdict(t *testing.T) {
	h, st, slug := reviewFixture(t)
	w := postReview(h, slug, "01", "127.0.0.1:50512", map[string]any{
		"sha":     "abc123def456789",
		"verdict": "fail",
		"by":      "agent",
		"findings": []map[string]any{
			{"severity": "high", "file": "agent/config.go", "line": 42,
				"issue": "unchecked error on reload", "suggestion": "return it", "confidence": 0.9},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body.String())
	}
	tk, err := st.GetTicket(slug, "01")
	if err != nil {
		t.Fatal(err)
	}
	if len(tk.Gates) != 1 || tk.Gates[0].Name != "code-review" || tk.Gates[0].State != "fail" {
		t.Fatalf("gate not set from the verdict: %+v", tk.Gates)
	}
	if tk.Gates[0].By != "agent" {
		t.Fatalf("by = %q, want agent", tk.Gates[0].By)
	}
	// The COMMENT is a one-line summary that links to the report; the finding
	// text itself lives in the attachment, because a comment cannot hold it.
	if !strings.Contains(tk.Body, "1 finding(s)") {
		t.Fatalf("the comment should summarise the findings:\n%s", tk.Body)
	}
	if !strings.Contains(tk.Body, "[Full report](/api/features/") {
		t.Fatalf("the comment should link to the attached report:\n%s", tk.Body)
	}
	if strings.Contains(tk.Body, "unchecked error on reload") {
		t.Fatal("the full finding text belongs in the attachment, not crammed into the comment")
	}
}

// The detail the comment cannot hold is attached to the ticket, where it is
// backed up with the board and reaches the read-only mirror like any other
// ticket data.
func TestReviewAttachesTheFullReport(t *testing.T) {
	h, st, slug := reviewFixture(t)
	w := postReview(h, slug, "01", "127.0.0.1:1", map[string]any{
		"sha":     "abc123def456789",
		"verdict": "fail",
		"findings": []map[string]any{
			{"severity": "critical", "file": "a.go", "line": 7,
				"issue": "auth bypass on the second path", "suggestion": "check it there too", "confidence": 0.95},
			{"severity": "low", "file": "b.go", "issue": "naming", "confidence": 0.2},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body.String())
	}
	atts, err := st.ListAttachments(slug, "01")
	if err != nil || len(atts) != 1 {
		t.Fatalf("want exactly one attachment, got %v (%v)", atts, err)
	}
	f, err := st.OpenAttachment(slug, "01", atts[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	buf := make([]byte, 8192)
	n, _ := f.Read(buf)
	report := string(buf[:n])

	for _, want := range []string{"auth bypass on the second path", "check it there too",
		"CRITICAL", "a.go:7", "Confidence 0.95"} {
		if !strings.Contains(report, want) {
			t.Errorf("report is missing %q:\n%s", want, report)
		}
	}
	// Re-running the same sha must overwrite, not accumulate — that is what
	// makes commit-review-ctl retry safe.
	postReview(h, slug, "01", "127.0.0.1:1", map[string]any{
		"sha": "abc123def456789", "verdict": "pass", "findings": []map[string]any{}})
	again, _ := st.ListAttachments(slug, "01")
	if len(again) != 1 {
		t.Fatalf("re-running the same sha should overwrite its report, got %d attachments", len(again))
	}
}

// The whole point of the loopback decision.
func TestReviewRefusesANonLoopbackPeer(t *testing.T) {
	h, st, slug := reviewFixture(t)
	before, _ := st.GetTicket(slug, "01")

	for _, peer := range []string{"203.0.113.1:4444", "198.51.100.7:80", "[fd17::1]:9000"} {
		w := postReview(h, slug, "01", peer, map[string]any{"verdict": "pass"})
		if w.Code != http.StatusForbidden {
			t.Fatalf("peer %s got %d, want 403", peer, w.Code)
		}
	}
	after, _ := st.GetTicket(slug, "01")
	if after.Version != before.Version {
		t.Fatal("a refused review still wrote to the ticket")
	}
}

// A spoofed forwarding header must not get anyone past the check.
func TestReviewIgnoresForwardedHeaders(t *testing.T) {
	h, _, slug := reviewFixture(t)
	body, _ := json.Marshal(map[string]any{"verdict": "pass"})
	r := newReq("POST", "/api/features/"+slug+"/tickets/01/review", bytes.NewReader(body))
	// A NON-loopback peer (RFC 5737 documentation range) claiming loopback in
	// headers. If this is ever "simplified" to 127.0.0.1 the test passes for
	// the wrong reason and stops guarding anything.
	r.RemoteAddr = "203.0.113.10:4444"
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	r.Header.Set("X-Real-IP", "127.0.0.1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("got %d — a client-supplied header must not satisfy the loopback check", w.Code)
	}
}

// Rejected whole, or not at all: no half-set gate, no orphan comment.
func TestReviewRejectsABadPayloadWithoutWriting(t *testing.T) {
	h, st, slug := reviewFixture(t)
	before, _ := st.GetTicket(slug, "01")

	for name, payload := range map[string]any{
		"bad verdict":    map[string]any{"verdict": "maybe"},
		"bad severity":   map[string]any{"verdict": "fail", "findings": []map[string]any{{"severity": "spicy", "issue": "x"}}},
		"empty issue":    map[string]any{"verdict": "fail", "findings": []map[string]any{{"severity": "high", "issue": "  "}}},
		"bad confidence": map[string]any{"verdict": "fail", "findings": []map[string]any{{"severity": "high", "issue": "x", "confidence": 4}}},
		"negative line":  map[string]any{"verdict": "fail", "findings": []map[string]any{{"severity": "high", "issue": "x", "line": -3}}},
		"unknown by":     map[string]any{"verdict": "pass", "by": "robot"},
	} {
		w := postReview(h, slug, "01", "127.0.0.1:1", payload)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400 (%s)", name, w.Code, w.Body.String())
		}
	}
	after, _ := st.GetTicket(slug, "01")
	if after.Version != before.Version {
		t.Fatal("a rejected payload still changed the ticket")
	}
	if len(after.Gates) != 0 {
		t.Fatalf("a rejected payload left a gate behind: %+v", after.Gates)
	}
}

// parseComments keeps only lines starting with "- ", so a multi-line comment
// loses everything after the first line — and a later body edit would make that
// loss permanent. The rendered verdict must stay on one line whatever the
// reviewer sends.
func TestReviewCommentStaysOnOneLine(t *testing.T) {
	h, st, slug := reviewFixture(t)
	w := postReview(h, slug, "01", "127.0.0.1:1", map[string]any{
		"verdict": "fail",
		"findings": []map[string]any{
			{"severity": "high", "file": "a.go\nb.go", "line": 1, "issue": "line one\nline two", "suggestion": "do\nthis"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body.String())
	}
	tk, _ := st.GetTicket(slug, "01")
	section := tk.Body[strings.Index(tk.Body, "## Comments"):]
	for _, line := range strings.Split(strings.TrimSpace(section), "\n")[1:] {
		if line != "" && !strings.HasPrefix(line, "- ") {
			t.Fatalf("a comment continuation line would be lost by parseComments: %q", line)
		}
	}
}

// A passing verdict should let the ticket close; a failing one should not. This
// is the join between this endpoint and the Done block.
func TestReviewVerdictDrivesTheDoneBlock(t *testing.T) {
	h, st, slug := reviewFixture(t)

	if w := postReview(h, slug, "01", "127.0.0.1:1", map[string]any{"verdict": "fail"}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	cur, _ := st.GetTicket(slug, "01")
	done := "done"
	if _, err := st.Update(slug, "01", cur.Version, store.Patch{Stage: &done}); err == nil {
		t.Fatal("a failing review must block Done")
	}

	if w := postReview(h, slug, "01", "127.0.0.1:1", map[string]any{"verdict": "pass"}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	cur, _ = st.GetTicket(slug, "01")
	if _, err := st.Update(slug, "01", cur.Version, store.Patch{Stage: &done}); err != nil {
		t.Fatalf("a passing review should let the ticket close: %v", err)
	}
}

// A mirror must refuse a verdict before the loopback check is even reached —
// otherwise a reviewer running on the mirror box itself would be able to write.
func TestMirrorRefusesAReviewEvenFromLoopback(t *testing.T) {
	root := t.TempDir()
	slug := "feat"
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := store.New([]store.Root{{Name: "ws", Path: root}})
	if _, err := st.Create(slug, "a ticket", "ready-for-agent", "medium", "tester"); err != nil {
		t.Fatal(err)
	}
	ro := NewWithOptions(st, nil, true)
	w := postReview(ro, slug, "01", "127.0.0.1:1", map[string]any{"verdict": "pass"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("read-only server accepted a review: %d %s", w.Code, w.Body.String())
	}
}

// rv.SHA is the one field in this payload that becomes a filename. Every other
// field was validated and this one was not — flagged by the reviewer on the very
// commit that introduced it.
func TestReviewRejectsABadSHA(t *testing.T) {
	h, st, slug := reviewFixture(t)
	before, _ := st.GetTicket(slug, "01")

	for _, bad := range []string{
		"../../../etc/passwd",
		"abc/def",
		"zzzz",                  // not hex
		"ab",                    // too short
		strings.Repeat("a", 65), // too long
		"abc123 def456",
	} {
		w := postReview(h, slug, "01", "127.0.0.1:1", map[string]any{
			"sha": bad, "verdict": "pass", "findings": []map[string]any{}})
		if w.Code != http.StatusBadRequest {
			t.Errorf("sha %q: got %d, want 400", bad, w.Code)
		}
	}
	after, _ := st.GetTicket(slug, "01")
	if after.Version != before.Version {
		t.Fatal("a rejected sha still changed the ticket")
	}
	if atts, _ := st.ListAttachments(slug, "01"); len(atts) != 0 {
		t.Fatalf("a rejected sha still wrote an attachment: %v", atts)
	}
	// an empty sha is still allowed — it just means no report is attached
	if w := postReview(h, slug, "01", "127.0.0.1:1", map[string]any{
		"verdict": "pass", "findings": []map[string]any{}}); w.Code != http.StatusOK {
		t.Fatalf("an absent sha should be accepted, got %d", w.Code)
	}
}
