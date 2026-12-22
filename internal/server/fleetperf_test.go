package server

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"tracker/internal/store"
)

func fleetPerfHandler(t *testing.T, perf string) http.Handler {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if perf != "" {
		dir := filepath.Join(root, ".scratch", ".fleet")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "perf.json"), []byte(perf), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return New(store.New([]store.Root{{Name: "ws", Path: root}}), nil)
}

const fleetPerfDoc = `{
 "schema": "fleet-perf/1",
 "capturedAt": "2026-12-16T08:32:24Z",
 "population": {"alive": 2317, "ourOrgsExcluded": 91, "inSmallGroups": 29},
 "caveats": ["CPU is a lifetime average since the process started."],
 "groups": [
  {"agentVersion": "3.2.0.4", "sensorVersion": "3.1.0.20", "sensorKind": "probe (eBPF)",
   "endpoints": 17, "orgs": 6,
   "metrics": [{"name": "agent_cpu", "unit": "%", "reported": 17, "notReported": 0,
                "zero": 17, "median": null, "p90": null, "p99": null, "max": null}]}
 ]
}`

// "No field capture" is the normal state of every board that has not run one. A
// 404 would push the page into its error path and report a missing capture as a
// broken one — the same reason /api/fleet and /api/fields answer 200.
func TestFleetPerf_absentIs200AndNotPresent(t *testing.T) {
	h := fleetPerfHandler(t, "")
	code, doc := callJSON(t, h, "GET", "/api/fleet/perf?workspace=ws", nil)
	if code != http.StatusOK {
		t.Fatalf("want 200 for an absent capture, got %d", code)
	}
	if doc["present"] != false {
		t.Fatalf("want present false, got %v", doc["present"])
	}
}

// The route must not be swallowed by GET /api/fleet, and must not come back as the
// snapshot: they are different files with different schemas.
func TestFleetPerf_servesTheCaptureNotTheSnapshot(t *testing.T) {
	h := fleetPerfHandler(t, fleetPerfDoc)
	code, doc := callJSON(t, h, "GET", "/api/fleet/perf?workspace=ws", nil)
	if code != http.StatusOK {
		t.Fatalf("want 200, got %d", code)
	}
	if doc["present"] != true || doc["schema"] != "fleet-perf/1" {
		t.Fatalf("want the perf capture, got %v", doc)
	}
	groups, ok := doc["groups"].([]any)
	if !ok || len(groups) != 1 {
		t.Fatalf("want one group, got %v", doc["groups"])
	}
	// The whole point of the endpoint, over the wire: a metric every endpoint
	// reports as 0 must arrive with its counts intact and a null median, so the
	// page can say "not reported by this version" instead of "0 %".
	m := groups[0].(map[string]any)["metrics"].([]any)[0].(map[string]any)
	if m["median"] != nil {
		t.Fatalf("a null median must stay null over the wire, got %v", m["median"])
	}
	if m["reported"].(float64) != 17 || m["zero"].(float64) != 17 {
		t.Fatalf("the counts that prove it is unreported were lost: %v", m)
	}
	if doc["caveats"] == nil {
		t.Fatal("the caveats must travel with the numbers")
	}
}

// Still a snapshot endpoint, unchanged: /api/fleet must not start answering with
// the perf capture.
func TestFleetPerf_doesNotShadowTheSnapshotRoute(t *testing.T) {
	h := fleetPerfHandler(t, fleetPerfDoc)
	code, doc := callJSON(t, h, "GET", "/api/fleet?workspace=ws", nil)
	if code != http.StatusOK {
		t.Fatalf("want 200, got %d", code)
	}
	if doc["present"] != false {
		t.Fatalf("there is no snapshot on this board; /api/fleet must say so, got %v", doc)
	}
}

// A corrupt capture is a broken record, not a missing one.
func TestFleetPerf_corruptIs400(t *testing.T) {
	h := fleetPerfHandler(t, `{"groups": [`)
	code, _ := callJSON(t, h, "GET", "/api/fleet/perf?workspace=ws", nil)
	if code != http.StatusBadRequest {
		t.Fatalf("want 400 for a corrupt capture, got %d", code)
	}
}

// An unknown workspace is a 404, as everywhere else on the API.
func TestFleetPerf_unknownWorkspace(t *testing.T) {
	h := fleetPerfHandler(t, fleetPerfDoc)
	code, _ := callJSON(t, h, "GET", "/api/fleet/perf?workspace=nope", nil)
	if code != http.StatusNotFound {
		t.Fatalf("want 404 for an unknown workspace, got %d", code)
	}
}
