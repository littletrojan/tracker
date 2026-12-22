package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tracker/internal/store"
)

// mirrorOver serves the SAME files read-only, the way the intranet mirror does.
func mirrorOver(t *testing.T, root string) *httptest.Server {
	t.Helper()
	ro := httptest.NewServer(NewWithOptions(store.New([]store.Root{{Name: "demo", Path: root}}), nil, true))
	t.Cleanup(ro.Close)
	return ro
}

// phaseServer is the demo workspace with one product line and one planned
// release, with the fixture's two tickets in its scope.
func phaseServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	srv, root := newTestServer(t)
	if resp, body := do(t, "PUT", srv.URL+"/api/products?workspace=demo", map[string]any{
		"products": []map[string]string{{"id": "build-box", "label": "build-box"}},
	}); resp.StatusCode != 200 {
		t.Fatalf("seed products: %d %s", resp.StatusCode, body)
	}
	if resp, body := do(t, "POST", srv.URL+"/api/releases?workspace=demo", map[string]any{
		"product": "build-box", "version": "2026.11", "status": "planned", "date": "2026-11-13",
	}); resp.StatusCode != 201 {
		t.Fatalf("seed release: %d %s", resp.StatusCode, body)
	}
	for _, id := range []string{"01", "02"} {
		tk := getTicket(t, srv, id)
		if resp, body := do(t, "PATCH", srv.URL+"/api/features/demo/tickets/"+id, map[string]any{
			"version":  tk["version"],
			"releases": []string{"build-box@2026.11"},
		}); resp.StatusCode != 200 {
			t.Fatalf("scope %s: %d %s", id, resp.StatusCode, body)
		}
	}
	return srv, root
}

func getTicket(t *testing.T, srv *httptest.Server, id string) map[string]any {
	t.Helper()
	_, body := do(t, "GET", srv.URL+"/api/features/demo/tickets/"+id, nil)
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("ticket %s: %v (%s)", id, err, body)
	}
	return out
}

type phaseRow struct {
	Name     string `json:"name"`
	Unphased bool   `json:"unphased"`
	Done     int    `json:"done"`
	Total    int    `json:"total"`
	Tickets  []struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Priority string `json:"priority"`
		Status   string `json:"status"`
		Scope    string `json:"scope"`
	} `json:"tickets"`
}

func releasePhases(t *testing.T, srv *httptest.Server) []phaseRow {
	t.Helper()
	_, body := do(t, "GET", srv.URL+"/api/releases?workspace=demo", nil)
	var views []struct {
		Phases   []phaseRow `json:"phases"`
		Features []struct {
			Tickets []struct {
				ID       string `json:"id"`
				Priority string `json:"priority"`
			} `json:"tickets"`
		} `json:"features"`
	}
	if err := json.Unmarshal(body, &views); err != nil {
		t.Fatalf("decode releases: %v (%s)", err, body)
	}
	if len(views) != 1 {
		t.Fatalf("expected one release, got %d", len(views))
	}
	// Feature grouping must keep working for every client that ignores phases.
	if len(views[0].Features) == 0 || views[0].Features[0].Tickets[0].Priority == "" {
		t.Errorf("priority missing from the feature grouping: %s", body)
	}
	return views[0].Phases
}

// The whole feature over HTTP: no phases is no phases, a plan is returned in its
// own order, and the release's tickets carry priority.
func TestPhases_overHTTP(t *testing.T) {
	srv, root := phaseServer(t)

	if ph := releasePhases(t, srv); ph != nil {
		t.Fatalf("a release with no plan must return no phases, got %#v", ph)
	}

	resp, body := do(t, "PATCH", srv.URL+"/api/releases?workspace=demo", map[string]any{
		"product": "build-box", "version": "2026.11",
		"phasesPatch": []map[string]any{
			{"name": "P3 security", "tickets": []string{"02"}},
			{"name": "P1 correctness", "tickets": []string{"#01"}},
		},
	})
	if resp.StatusCode != 200 {
		t.Fatalf("set phases: %d %s", resp.StatusCode, body)
	}

	ph := releasePhases(t, srv)
	if len(ph) != 2 {
		t.Fatalf("expected two phases, got %#v", ph)
	}
	// The plan's order is returned as written, NOT sorted by name or severity.
	if ph[0].Name != "P3 security" || ph[1].Name != "P1 correctness" {
		t.Errorf("phase order rewritten: %q then %q", ph[0].Name, ph[1].Name)
	}
	if ph[0].Tickets[0].ID != "02" || ph[0].Tickets[0].Title == "" {
		t.Errorf("phase ticket not resolved: %+v", ph[0].Tickets[0])
	}
	if ph[0].Total != 1 {
		t.Errorf("per-phase progress missing: %+v", ph[0])
	}

	// On disk, in the canonical block form a human can hand-edit.
	data, err := os.ReadFile(filepath.Join(root, ".scratch", ".releases", "build-box@2026.11.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "phases:\n  - name: P3 security\n    tickets: [02]\n") {
		t.Errorf("unexpected on-disk form:\n%s", data)
	}

	// An invalid plan is refused, and refused BEFORE it is written.
	resp, _ = do(t, "PATCH", srv.URL+"/api/releases?workspace=demo", map[string]any{
		"product": "build-box", "version": "2026.11",
		"phasesPatch": []map[string]any{
			{"name": "P1", "tickets": []string{"01"}},
			{"name": "P2", "tickets": []string{"01"}},
		},
	})
	if resp.StatusCode != 400 {
		t.Errorf("one ticket in two phases should be a 400, got %d", resp.StatusCode)
	}
	if ph := releasePhases(t, srv); len(ph) != 2 || ph[0].Name != "P3 security" {
		t.Errorf("a rejected plan must leave the stored one alone: %#v", ph)
	}
}

// A phase naming a ticket outside the release's scope is shown as a warning and
// admitted to nothing — the `releases:` field stays the only scope.
func TestPhases_outOfScopeOverHTTP(t *testing.T) {
	srv, _ := phaseServer(t)
	// Take #02 out of scope, then leave the plan naming it.
	tk := getTicket(t, srv, "02")
	do(t, "PATCH", srv.URL+"/api/features/demo/tickets/02", map[string]any{
		"version": tk["version"], "releases": []string{},
	})
	do(t, "PATCH", srv.URL+"/api/releases?workspace=demo", map[string]any{
		"product": "build-box", "version": "2026.11",
		"phasesPatch": []map[string]any{{"name": "P1", "tickets": []string{"01", "02"}}},
	})

	ph := releasePhases(t, srv)
	if len(ph) != 1 || len(ph[0].Tickets) != 2 {
		t.Fatalf("expected one phase with both rows shown, got %#v", ph)
	}
	ghost := ph[0].Tickets[1]
	if ghost.Scope != "not-in-scope" {
		t.Errorf("expected the row flagged not-in-scope, got %q", ghost.Scope)
	}
	if ph[0].Total != 1 {
		t.Errorf("an out-of-scope row must not count towards the phase: %+v", ph[0])
	}
	if ghost.Title != "" {
		t.Errorf("a bare id must not be resolved outside the scope: %q", ghost.Title)
	}
}

// The mirror is where CI/CD and ops read this, so it must serve phases and must
// still refuse to change them.
func TestPhases_mirrorServesButRefusesToWrite(t *testing.T) {
	rw, root := phaseServer(t)
	do(t, "PATCH", rw.URL+"/api/releases?workspace=demo", map[string]any{
		"product": "build-box", "version": "2026.11",
		"phasesPatch": []map[string]any{{"name": "P1 correctness", "tickets": []string{"01"}}},
	})
	ro := mirrorOver(t, root)

	_, body := do(t, "GET", ro.URL+"/api/releases?workspace=demo", nil)
	if !strings.Contains(string(body), "P1 correctness") {
		t.Errorf("the mirror does not serve the plan: %s", body)
	}
	resp, _ := do(t, "PATCH", ro.URL+"/api/releases?workspace=demo", map[string]any{
		"product": "build-box", "version": "2026.11",
		"phasesPatch": []map[string]any{{"name": "rewritten", "tickets": []string{"01"}}},
	})
	if resp.StatusCode != 403 {
		t.Errorf("the mirror must refuse a plan rewrite, got %d", resp.StatusCode)
	}
}
