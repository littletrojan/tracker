package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tracker/internal/store"
)

// newTestServer stands up the API over a throwaway workspace seeded with one
// feature ("demo") holding two tickets. This is the single seam: real HTTP in,
// files on disk out.
func newTestServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	issues := filepath.Join(root, ".scratch", "demo", "issues")
	if err := os.MkdirAll(issues, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(issues, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("01-first.md", `---
id: 01
title: First ticket
status: ready-for-agent
stage: todo
priority: high
tags: [infra, setup]
blocked_by: []
created: 2026-07-28
updated: 2026-07-28
---

## What to build
The first thing.

## Comments
- 2026-07-28 claude: created
`)
	write("02-second.md", `---
id: 02
title: Second ticket
status: needs-triage
stage: doing
priority: low
tags: []
blocked_by: [01]
created: 2026-07-28
updated: 2026-07-28
---

## What to build
The second thing.
`)
	os.WriteFile(filepath.Join(root, ".scratch", "demo", "spec.md"), []byte("# Demo Feature\n"), 0o644)

	srv := httptest.NewServer(New(store.New([]store.Root{{Name: "demo", Path: root}}), nil))
	t.Cleanup(srv.Close)
	return srv, root
}

func do(t *testing.T, method, url string, body any) (*http.Response, []byte) {
	t.Helper()
	var r *http.Request
	var err error
	if body != nil {
		b, _ := json.Marshal(body)
		r, err = http.NewRequest(method, url, bytes.NewReader(b))
	} else {
		r, err = http.NewRequest(method, url, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		// Every real JSON caller labels its body (F27-01 made it required).
		r.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	buf.ReadFrom(resp.Body)
	return resp, buf.Bytes()
}

func TestHealth(t *testing.T) {
	srv, _ := newTestServer(t)
	resp, body := do(t, "GET", srv.URL+"/api/health", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
}

func TestListFeatures(t *testing.T) {
	srv, _ := newTestServer(t)
	_, body := do(t, "GET", srv.URL+"/api/features", nil)
	var feats []store.Feature
	json.Unmarshal(body, &feats)
	if len(feats) != 1 || feats[0].Slug != "demo" {
		t.Fatalf("features=%+v", feats)
	}
	if feats[0].Title != "Demo Feature" {
		t.Errorf("title from spec.md = %q", feats[0].Title)
	}
	if feats[0].Counts["todo"] != 1 || feats[0].Counts["doing"] != 1 {
		t.Errorf("counts=%+v", feats[0].Counts)
	}
}

func TestListAndGetTickets(t *testing.T) {
	srv, _ := newTestServer(t)
	_, body := do(t, "GET", srv.URL+"/api/features/demo/tickets", nil)
	var ts []store.Ticket
	json.Unmarshal(body, &ts)
	if len(ts) != 2 {
		t.Fatalf("want 2 tickets, got %d", len(ts))
	}
	if ts[0].Tags[0] != "infra" || ts[1].BlockedBy[0] != "01" {
		t.Errorf("parsed lists wrong: %+v / %+v", ts[0].Tags, ts[1].BlockedBy)
	}
	_, body = do(t, "GET", srv.URL+"/api/features/demo/tickets/01", nil)
	var one store.Ticket
	json.Unmarshal(body, &one)
	if one.Title != "First ticket" || one.Version == "" {
		t.Errorf("get ticket wrong: %+v", one)
	}
}

func TestPatchStage(t *testing.T) {
	srv, _ := newTestServer(t)
	_, body := do(t, "GET", srv.URL+"/api/features/demo/tickets/01", nil)
	var t1 store.Ticket
	json.Unmarshal(body, &t1)

	resp, body := do(t, "PATCH", srv.URL+"/api/features/demo/tickets/01",
		map[string]any{"version": t1.Version, "stage": "done"})
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var updated store.Ticket
	json.Unmarshal(body, &updated)
	if updated.Stage != "done" {
		t.Errorf("stage=%q", updated.Stage)
	}
	if updated.Version == t1.Version {
		t.Errorf("version should have changed after a content edit")
	}
}

func TestPatchConflict(t *testing.T) {
	srv, root := newTestServer(t)
	_, body := do(t, "GET", srv.URL+"/api/features/demo/tickets/01", nil)
	var t1 store.Ticket
	json.Unmarshal(body, &t1)

	// Simulate Claude editing the file from the terminal: change its content
	// (which changes its hash), out of band.
	p := filepath.Join(root, ".scratch", "demo", "issues", "01-first.md")
	cur, _ := os.ReadFile(p)
	if err := os.WriteFile(p, append(cur, []byte("\nedited on disk\n")...), 0o644); err != nil {
		t.Fatal(err)
	}

	resp, body := do(t, "PATCH", srv.URL+"/api/features/demo/tickets/01",
		map[string]any{"version": t1.Version, "stage": "done"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("want 409, got %d body=%s", resp.StatusCode, body)
	}
	// The conflict response carries the current server-side ticket.
	var got map[string]any
	json.Unmarshal(body, &got)
	if got["current"] == nil {
		t.Errorf("409 body should include current ticket: %s", body)
	}
}

func TestPatchInvalidStatus(t *testing.T) {
	srv, _ := newTestServer(t)
	_, body := do(t, "GET", srv.URL+"/api/features/demo/tickets/01", nil)
	var t1 store.Ticket
	json.Unmarshal(body, &t1)
	resp, _ := do(t, "PATCH", srv.URL+"/api/features/demo/tickets/01",
		map[string]any{"version": t1.Version, "status": "bogus"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid status should be 400, got %d", resp.StatusCode)
	}
}

func TestCreateTicket(t *testing.T) {
	srv, _ := newTestServer(t)
	resp, body := do(t, "POST", srv.URL+"/api/features/demo/tickets",
		map[string]any{"title": "A brand new thing", "priority": "high"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var created store.Ticket
	json.Unmarshal(body, &created)
	if created.ID != "03" { // highest existing (02) + 1
		t.Errorf("id=%q want 03", created.ID)
	}
	if created.Stage != "todo" || created.Status != "needs-triage" {
		t.Errorf("defaults wrong: %+v", created)
	}
}

func TestAddComment(t *testing.T) {
	srv, _ := newTestServer(t)
	// ticket 02 has no ## Comments section — exercise creation.
	resp, body := do(t, "POST", srv.URL+"/api/features/demo/tickets/02/comments",
		map[string]any{"who": "alice", "text": "do this first"})
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var got store.Ticket
	json.Unmarshal(body, &got)
	if !bytes.Contains([]byte(got.Body), []byte("## Comments")) ||
		!bytes.Contains([]byte(got.Body), []byte("alice: do this first")) {
		t.Errorf("comment not appended / section not created:\n%s", got.Body)
	}
}

func TestBodyEditPreservesFrontmatter(t *testing.T) {
	srv, _ := newTestServer(t)
	_, body := do(t, "GET", srv.URL+"/api/features/demo/tickets/01", nil)
	var t1 store.Ticket
	json.Unmarshal(body, &t1)
	newBody := "## What to build\nRewritten body.\n\n## Comments\n- 2026-07-28 claude: created\n"
	resp, body := do(t, "PATCH", srv.URL+"/api/features/demo/tickets/01",
		map[string]any{"version": t1.Version, "body": newBody})
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var updated store.Ticket
	json.Unmarshal(body, &updated)
	if updated.Title != "First ticket" || updated.Status != "ready-for-agent" {
		t.Errorf("frontmatter not preserved: %+v", updated)
	}
	if !bytes.Contains([]byte(updated.Body), []byte("Rewritten body")) {
		t.Errorf("body not updated: %s", updated.Body)
	}
}

func TestVersions(t *testing.T) {
	srv, _ := newTestServer(t)
	_, body := do(t, "GET", srv.URL+"/api/features/demo/versions", nil)
	var m map[string]string
	json.Unmarshal(body, &m)
	if m["01"] == "" || m["02"] == "" {
		t.Errorf("versions=%+v", m)
	}
}

func TestChangedSince(t *testing.T) {
	srv, root := newTestServer(t)
	var r struct {
		Now     int64          `json:"now"`
		Changed []store.Change `json:"changed"`
	}
	// since=0 -> every ticket counts as changed, plus the feature's own spec.md
	_, body := do(t, "GET", srv.URL+"/api/changes?since=0", nil)
	json.Unmarshal(body, &r)
	if len(r.Changed) != 3 {
		t.Fatalf("since=0 want 3 changed (2 tickets + 1 spec), got %d", len(r.Changed))
	}
	var tickets, features int
	for _, c := range r.Changed {
		switch c.Kind {
		case "ticket":
			tickets++
		case "feature":
			features++
			if c.ID != "spec" || c.Stage != "active" {
				t.Errorf("feature change = %+v, want id=spec stage=active", c)
			}
		default:
			t.Errorf("change with no kind: %+v", c)
		}
	}
	if tickets != 2 || features != 1 {
		t.Fatalf("got %d ticket + %d feature changes, want 2 + 1", tickets, features)
	}

	// simulate the human editing ticket 01 (bump its mtime into the future)
	p := filepath.Join(root, ".scratch", "demo", "issues", "01-first.md")
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}

	// since=now -> only ticket 01 (its mtime is in the future) is reported
	since := time.Now().UnixNano()
	_, body = do(t, "GET", srv.URL+fmt.Sprintf("/api/changes?since=%d", since), nil)
	json.Unmarshal(body, &r)
	if len(r.Changed) != 1 || r.Changed[0].ID != "01" || r.Changed[0].Feature != "demo" {
		t.Fatalf("since=now want just #01, got %+v", r.Changed)
	}
}

func TestListWorkspaces(t *testing.T) {
	srv, _ := newTestServer(t)
	_, body := do(t, "GET", srv.URL+"/api/workspaces", nil)
	var ws []string
	json.Unmarshal(body, &ws)
	if len(ws) != 1 || ws[0] != "demo" {
		t.Fatalf("workspaces=%+v", ws)
	}
}

func TestReorder(t *testing.T) {
	srv, _ := newTestServer(t)
	// Move 02 into todo above 01, and put 01 second: todo order [02, 01].
	resp, body := do(t, "POST", srv.URL+"/api/features/demo/reorder",
		map[string]any{"columns": map[string][]string{"todo": {"02", "01"}, "doing": {}, "done": {}}})
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var ts []store.Ticket
	json.Unmarshal(body, &ts)
	// Returned list is sorted by (rank, id); both are now in todo with 02 first.
	if len(ts) != 2 || ts[0].ID != "02" || ts[0].Stage != "todo" || ts[0].Rank != 0 {
		t.Fatalf("reorder result wrong: %+v", ts)
	}
	if ts[1].ID != "01" || ts[1].Rank != 1 {
		t.Errorf("second ticket wrong: %+v", ts[1])
	}
}

// --- feature lifecycle ---

func TestFeatureLifecycle(t *testing.T) {
	srv, root := newTestServer(t)

	// The seeded feature has tickets but no state: in the frontmatter, so it
	// resolves to `active` — legacy specs light up correctly with no migration.
	var f store.Feature
	_, body := do(t, "GET", srv.URL+"/api/features/demo", nil)
	json.Unmarshal(body, &f)
	if f.State != "active" || f.Status != "needs-triage" {
		t.Fatalf("legacy spec resolved to state=%q status=%q", f.State, f.Status)
	}
	if f.Body == "" || f.Version == "" {
		t.Fatalf("GET feature should carry body+version: %+v", f)
	}

	// Move it through the gate and confirm it lands in spec.md frontmatter.
	resp, body := do(t, "PATCH", srv.URL+"/api/features/demo",
		map[string]any{"version": f.Version, "state": "shipped", "status": "ready-for-human"})
	if resp.StatusCode != 200 {
		t.Fatalf("patch status=%d body=%s", resp.StatusCode, body)
	}
	json.Unmarshal(body, &f)
	if f.State != "shipped" || f.Status != "ready-for-human" {
		t.Fatalf("after patch: state=%q status=%q", f.State, f.Status)
	}
	raw, _ := os.ReadFile(filepath.Join(root, ".scratch", "demo", "spec.md"))
	if !bytes.Contains(raw, []byte("state: shipped")) {
		t.Errorf("spec.md missing state frontmatter:\n%s", raw)
	}
	// The title still comes from the body heading, not a frontmatter field.
	if !bytes.Contains(raw, []byte("# Demo Feature")) || bytes.Contains(raw, []byte("title:")) {
		t.Errorf("title should stay a body heading only:\n%s", raw)
	}

	// A stale version must be rejected, same as for a ticket.
	resp, _ = do(t, "PATCH", srv.URL+"/api/features/demo",
		map[string]any{"version": "stale", "state": "declined"})
	if resp.StatusCode != 409 {
		t.Fatalf("stale patch status=%d, want 409", resp.StatusCode)
	}

	// An unknown state is a 400, not a silently accepted column.
	resp, _ = do(t, "PATCH", srv.URL+"/api/features/demo",
		map[string]any{"version": f.Version, "state": "maybe-someday"})
	if resp.StatusCode != 400 {
		t.Fatalf("bad state status=%d, want 400", resp.StatusCode)
	}

	// Comments append to the spec's ## Comments section.
	_, body = do(t, "POST", srv.URL+"/api/features/demo/comments",
		map[string]any{"who": "alice", "text": "shipped it"})
	json.Unmarshal(body, &f)
	if !strings.Contains(f.Body, "alice: shipped it") {
		t.Errorf("comment not appended:\n%s", f.Body)
	}
}

func TestCreateFeatureAndPromote(t *testing.T) {
	srv, root := newTestServer(t)

	var f store.Feature
	resp, body := do(t, "POST", srv.URL+"/api/features",
		map[string]any{"workspace": "demo", "title": "logserver HA", "pitch": "single point of failure"})
	if resp.StatusCode != 201 {
		t.Fatalf("create status=%d body=%s", resp.StatusCode, body)
	}
	json.Unmarshal(body, &f)
	if f.Slug != "logserver-ha" || f.State != "proposed" {
		t.Fatalf("created feature = %+v", f)
	}
	if !strings.Contains(f.Body, "single point of failure") {
		t.Errorf("pitch missing from body:\n%s", f.Body)
	}

	// A proposal is a spec.md with no issues/ — that absence is the signal that
	// nobody has committed to building it yet.
	dir := filepath.Join(root, ".scratch", "logserver-ha")
	if _, err := os.Stat(filepath.Join(dir, "issues")); !os.IsNotExist(err) {
		t.Errorf("proposed feature should have no issues/ dir yet")
	}
	// ...but it must still be listed and openable.
	var feats []store.Feature
	_, body = do(t, "GET", srv.URL+"/api/features", nil)
	json.Unmarshal(body, &feats)
	if len(feats) != 2 {
		t.Fatalf("want 2 features after create, got %d", len(feats))
	}
	_, body = do(t, "GET", srv.URL+"/api/features/logserver-ha/tickets", nil)
	var ts []store.Ticket
	if json.Unmarshal(body, &ts); len(ts) != 0 {
		t.Fatalf("proposed feature should have an empty board, got %+v", ts)
	}

	// Creating its first ticket is what makes it real: proposed -> active.
	resp, body = do(t, "POST", srv.URL+"/api/features/logserver-ha/tickets",
		map[string]any{"title": "Stand up the k8s manifest", "priority": "high"})
	if resp.StatusCode != 201 {
		t.Fatalf("create ticket status=%d body=%s", resp.StatusCode, body)
	}
	_, body = do(t, "GET", srv.URL+"/api/features/logserver-ha", nil)
	json.Unmarshal(body, &f)
	if f.State != "active" {
		t.Fatalf("first ticket should promote proposed -> active, got %q", f.State)
	}

	// Duplicate slugs are refused rather than merged into the existing dir.
	resp, _ = do(t, "POST", srv.URL+"/api/features",
		map[string]any{"workspace": "demo", "title": "logserver HA"})
	if resp.StatusCode != 400 {
		t.Fatalf("duplicate create status=%d, want 400", resp.StatusCode)
	}
}

// A feature the user drags back from Active to Accepted must stay there: state
// is stored, never re-derived from ticket counts on read.
func TestFeatureStateIsNotReDerived(t *testing.T) {
	srv, _ := newTestServer(t)
	var f store.Feature
	_, body := do(t, "GET", srv.URL+"/api/features/demo", nil)
	json.Unmarshal(body, &f)

	_, body = do(t, "PATCH", srv.URL+"/api/features/demo",
		map[string]any{"version": f.Version, "state": "accepted"})
	json.Unmarshal(body, &f)

	_, body = do(t, "GET", srv.URL+"/api/features/demo", nil)
	json.Unmarshal(body, &f)
	if f.State != "accepted" {
		t.Fatalf("state snapped back to %q; a stored state must win over ticket counts", f.State)
	}
}
