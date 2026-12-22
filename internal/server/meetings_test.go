package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const minBase = "/api/meetings?workspace=demo"

func minURL(srv string, id string) string {
	return srv + "/api/meetings/" + id + "?workspace=demo"
}

func createMinuteFor(t *testing.T, srv string, body map[string]any) map[string]any {
	t.Helper()
	resp, b := do(t, "POST", srv+minBase, body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST: %d %s", resp.StatusCode, b)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("decode: %v (%s)", err, b)
	}
	return m
}

func TestMinutesAPI_createListReadRoundTrip(t *testing.T) {
	srv, root := newTestServer(t)
	m := createMinuteFor(t, srv.URL, map[string]any{
		"date": "2026-12-07", "title": "Tech meeting",
		"source": "notetaker", "sourceUrl": "https://notes.example.com/view/abc",
		"attendees": []string{"alice", "Dave"},
		"notes":     "## Decisions\n\n> something said\n",
	})
	id, _ := m["id"].(string)
	if id != "2026-12-07-tech-meeting" {
		t.Fatalf("id = %q", id)
	}
	if m["visibility"] != "private" {
		t.Fatalf("visibility = %v, want private by default", m["visibility"])
	}
	if m["confirmed"] != false {
		t.Fatalf("confirmed = %v, want false on a fresh record", m["confirmed"])
	}
	// On disk, under private/, which is the path the mirror excludes.
	if _, err := os.Stat(filepath.Join(root, ".scratch", ".meetings", "private", id+".md")); err != nil {
		t.Fatalf("not written under private/: %v", err)
	}

	// The LIST drops the body; the single read carries it.
	_, lb := do(t, "GET", srv.URL+minBase, nil)
	var list []map[string]any
	if err := json.Unmarshal(lb, &list); err != nil {
		t.Fatalf("decode list: %v (%s)", err, lb)
	}
	if len(list) != 1 {
		t.Fatalf("list has %d", len(list))
	}
	if _, ok := list[0]["notes"]; ok {
		t.Error("the list carries the body; it should not")
	}
	if list[0]["sourceUrl"] != "https://notes.example.com/view/abc" {
		t.Errorf("sourceUrl lost in the list: %v", list[0]["sourceUrl"])
	}

	_, gb := do(t, "GET", minURL(srv.URL, id), nil)
	var one map[string]any
	json.Unmarshal(gb, &one)
	if !strings.Contains(one["notes"].(string), "something said") {
		t.Errorf("the single read lost the body: %v", one["notes"])
	}
}

func TestMinutesAPI_emptyBoardListsNothingRatherThanErroring(t *testing.T) {
	srv, _ := newTestServer(t)
	resp, b := do(t, "GET", srv.URL+minBase, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET on a board with no minutes: %d %s", resp.StatusCode, b)
	}
	var list []map[string]any
	json.Unmarshal(b, &list)
	if len(list) != 0 {
		t.Fatalf("got %d minutes from an empty board", len(list))
	}
}

func TestMinutesAPI_badInputIs400AndDuplicateIs409(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, bad := range []map[string]any{
		{"title": "no date"},
		{"date": "2026-12-07"},
		{"date": "2026-13-09", "title": "month 13"},
		{"date": "2026-12-07", "title": "X", "visibility": "internal"},
	} {
		resp, b := do(t, "POST", srv.URL+minBase, bad)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("POST %v = %d %s, want 400", bad, resp.StatusCode, b)
		}
	}
	createMinuteFor(t, srv.URL, map[string]any{"date": "2026-12-07", "title": "Dup", "notes": "first"})
	// 409, not 500: this is "a write would have replaced something already
	// there", the same shape as an attachment name collision.
	resp, b := do(t, "POST", srv.URL+minBase, map[string]any{"date": "2026-12-07", "title": "Dup", "notes": "second"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate = %d %s, want 409", resp.StatusCode, b)
	}
	_, gb := do(t, "GET", minURL(srv.URL, "2026-12-07-dup"), nil)
	var one map[string]any
	json.Unmarshal(gb, &one)
	if one["notes"] != "first" {
		t.Fatalf("the original was overwritten: %v", one["notes"])
	}
}

func TestMinutesAPI_unknownIdIs404AndTraversalIs400(t *testing.T) {
	srv, _ := newTestServer(t)
	resp, _ := do(t, "GET", minURL(srv.URL, "2026-12-07-nothing-here"), nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown id = %d, want 404", resp.StatusCode)
	}
	resp, _ = do(t, "GET", srv.URL+"/api/meetings/not-an-id?workspace=demo", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("malformed id = %d, want 400", resp.StatusCode)
	}
}

func TestMinutesAPI_patchEditsButCannotPublish(t *testing.T) {
	srv, root := newTestServer(t)
	m := createMinuteFor(t, srv.URL, map[string]any{"date": "2026-12-07", "title": "Tech meeting"})
	id := m["id"].(string)

	resp, b := do(t, "PATCH", minURL(srv.URL, id), map[string]any{
		"titlePatch": "Tech meeting (corrected)", "confirmedPatch": true,
		"notesPatch": "reviewed text",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH: %d %s", resp.StatusCode, b)
	}
	var got map[string]any
	json.Unmarshal(b, &got)
	if got["confirmed"] != true || got["title"] != "Tech meeting (corrected)" {
		t.Fatalf("patch did not apply: %v", got)
	}
	if got["visibility"] != "private" {
		t.Fatalf("visibility = %v after an edit, want private", got["visibility"])
	}
	// The id must not follow the title: it is in links.
	if got["id"] != id {
		t.Fatalf("id changed to %v on a retitle", got["id"])
	}
	if _, err := os.Stat(filepath.Join(root, ".scratch", ".meetings", "shared", id+".md")); err == nil {
		t.Fatal("editing the text published the record to shared/")
	}

	// There is no visibility field on the patch at all — DisallowUnknownFields
	// means an attempt to smuggle one in is refused rather than ignored.
	resp, _ = do(t, "PATCH", minURL(srv.URL, id), map[string]any{"visibility": "shared"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a patch naming visibility = %d, want 400", resp.StatusCode)
	}
}

func TestMinutesAPI_visibilityIsItsOwnTransition(t *testing.T) {
	srv, root := newTestServer(t)
	m := createMinuteFor(t, srv.URL, map[string]any{"date": "2026-12-07", "title": "Tech meeting", "notes": "text"})
	id := m["id"].(string)
	vis := srv.URL + "/api/meetings/" + id + "/visibility?workspace=demo"

	resp, b := do(t, "PUT", vis, map[string]any{"visibility": "shared"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish: %d %s", resp.StatusCode, b)
	}
	var got map[string]any
	json.Unmarshal(b, &got)
	if got["visibility"] != "shared" {
		t.Fatalf("visibility = %v, want shared", got["visibility"])
	}
	if _, err := os.Stat(filepath.Join(root, ".scratch", ".meetings", "shared", id+".md")); err != nil {
		t.Fatalf("not moved to shared/: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".scratch", ".meetings", "private", id+".md")); err == nil {
		t.Fatal("the private copy survived; the record is in two places")
	}

	// Idempotent: it names the target, so a retry is not a toggle.
	resp, _ = do(t, "PUT", vis, map[string]any{"visibility": "shared"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-publishing the same target = %d, want 200", resp.StatusCode)
	}
	_, gb := do(t, "GET", minURL(srv.URL, id), nil)
	json.Unmarshal(gb, &got)
	if got["visibility"] != "shared" {
		t.Fatalf("a repeat publish toggled it back to %v", got["visibility"])
	}

	// And back, because publishing by mistake must be undoable.
	resp, _ = do(t, "PUT", vis, map[string]any{"visibility": "private"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("un-publish: %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(root, ".scratch", ".meetings", "shared", id+".md")); err == nil {
		t.Fatal("the shared copy survived un-publishing")
	}

	resp, _ = do(t, "PUT", vis, map[string]any{"visibility": "internal"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("visibility 'internal' = %d, want 400", resp.StatusCode)
	}
}

func TestMinutesAPI_deleteRemovesIt(t *testing.T) {
	srv, _ := newTestServer(t)
	m := createMinuteFor(t, srv.URL, map[string]any{"date": "2026-12-07", "title": "Tech meeting"})
	id := m["id"].(string)
	resp, b := do(t, "DELETE", minURL(srv.URL, id), nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE: %d %s", resp.StatusCode, b)
	}
	resp, _ = do(t, "GET", minURL(srv.URL, id), nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("still readable: %d", resp.StatusCode)
	}
}

// The mirror must refuse every one of these. The gate runs before routing, so
// this should hold automatically — which is exactly why it is worth asserting:
// the value of the check is catching the day it stops holding.
func TestMirrorRefusesMinutesWrites(t *testing.T) {
	srv, root := readOnlyServer(t)
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/meetings?workspace=demo"},
		{"PATCH", "/api/meetings/2026-12-07-x?workspace=demo"},
		{"PUT", "/api/meetings/2026-12-07-x/visibility?workspace=demo"},
		{"DELETE", "/api/meetings/2026-12-07-x?workspace=demo"},
	} {
		resp, _ := do(t, c.method, srv.URL+c.path, map[string]any{"visibility": "shared"})
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s = %d, want 403", c.method, c.path, resp.StatusCode)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".scratch", ".meetings")); err == nil {
		t.Error("a refused write created the .meetings directory on the mirror")
	}
	// Reads still work.
	resp, _ := do(t, "GET", srv.URL+minBase, nil)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET on the mirror = %d, want 200", resp.StatusCode)
	}
}
