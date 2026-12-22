package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"tracker/internal/store"
)

func fleetHandler(t *testing.T, snapshot string) http.Handler {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if snapshot != "" {
		dir := filepath.Join(root, ".scratch", ".fleet")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), []byte(snapshot), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return New(store.New([]store.Root{{Name: "ws", Path: root}}), nil)
}

const fleetDoc = `{
  "capturedAt": "2026-11-15T02:05:49Z",
  "totals": {"endpoints": 2334, "orgs": 136, "alive": 2211},
  "distribution": [{"value": "linux ubuntu 24.04", "endpoints": 555, "orgs": 65, "alive": 526}],
  "notReported": {"glibc": "the agent does not send it"}
}`

// Absence answers 200 with present:false, NOT 404. "No scan recorded" is a normal
// state of this board; a 404 would push the page into its error path and report a
// problem where there is none.
func TestFleet_absentIs200NotFound(t *testing.T) {
	h := fleetHandler(t, "")
	code, doc := callJSON(t, h, "GET", "/api/fleet?workspace=ws", nil)
	if code != http.StatusOK {
		t.Fatalf("want 200 for an absent snapshot, got %d", code)
	}
	if doc["present"] != false {
		t.Fatalf("want present=false, got %v", doc["present"])
	}
}

func TestFleet_servesTheSnapshot(t *testing.T) {
	h := fleetHandler(t, fleetDoc)
	code, doc := callJSON(t, h, "GET", "/api/fleet?workspace=ws", nil)
	if code != http.StatusOK {
		t.Fatalf("want 200, got %d", code)
	}
	if doc["present"] != true {
		t.Fatalf("want present=true, got %v", doc["present"])
	}
	if doc["capturedAt"] != "2026-11-15T02:05:49Z" {
		t.Fatalf("capturedAt missing: %v", doc["capturedAt"])
	}
	totals, _ := doc["totals"].(map[string]any)
	if totals == nil || totals["endpoints"].(float64) != 2334 {
		t.Fatalf("totals wrong: %v", doc["totals"])
	}
	// The reason an empty glibc figure is empty has to survive to the page, or the
	// blank reads as "fine" instead of "not reported".
	nr, _ := doc["notReported"].(map[string]any)
	if nr == nil || nr["glibc"] == "" {
		t.Fatalf("notReported dropped: %v", doc["notReported"])
	}
}

// A broken record is not a missing one, and must not be served as "no scan".
func TestFleet_malformedIsRefused(t *testing.T) {
	h := fleetHandler(t, `{"totals": {`)
	code, _ := callJSON(t, h, "GET", "/api/fleet?workspace=ws", nil)
	if code == http.StatusOK {
		t.Fatal("a corrupt snapshot must not be served as a successful answer")
	}
}

func TestFleet_unknownWorkspace(t *testing.T) {
	h := fleetHandler(t, fleetDoc)
	code, _ := callJSON(t, h, "GET", "/api/fleet?workspace=nope", nil)
	if code == http.StatusOK {
		t.Fatalf("want an error for an unknown workspace, got %d", code)
	}
}

// The page must work on the mirror — that is the reason the snapshot is a file in
// the workspace rather than a live portal call.
func TestFleet_readableOnTheReadOnlyMirror(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".scratch", ".fleet")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), []byte(fleetDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	h := NewWithOptions(store.New([]store.Root{{Name: "ws", Path: root}}), nil, true)
	code, doc := callJSON(t, h, "GET", "/api/fleet?workspace=ws", nil)
	if code != http.StatusOK || doc["present"] != true {
		t.Fatalf("the mirror must serve the fleet snapshot: %d %v", code, doc["present"])
	}
}
