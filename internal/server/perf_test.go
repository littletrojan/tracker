package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// perfServer: the demo workspace, one line, and two releases — 3.3.0.5
// released with a commit, 3.3.0.6 planned with NONE. The planned one is the
// case rule 3 is about and the one the first real record will be written against.
func perfServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv, _ := newTestServer(t)
	if resp, body := do(t, "PUT", srv.URL+"/api/products?workspace=demo", map[string]any{
		"products": []map[string]any{{"id": "sensor-3.x", "label": "Linux Sensor 3.x"}},
	}); resp.StatusCode != 200 {
		t.Fatalf("seed products: %d %s", resp.StatusCode, body)
	}
	for _, r := range []map[string]any{
		{"product": "sensor-3.x", "version": "3.3.0.5", "status": "released", "date": "2026-10-22", "commit": "0f49f83"},
		{"product": "sensor-3.x", "version": "3.3.0.6", "status": "planned"},
	} {
		if resp, body := do(t, "POST", srv.URL+"/api/releases?workspace=demo", r); resp.StatusCode != 201 {
			t.Fatalf("seed release %v: %d %s", r, resp.StatusCode, body)
		}
	}
	return srv
}

func perfURL(srv *httptest.Server, version string) string {
	return srv.URL + "/api/releases/perf?workspace=demo&product=sensor-3.x&version=" + version
}

func sampleRecord() map[string]any {
	return map[string]any{
		"measured": "2026-12-02",
		"build":    "sensor 0d68f81",
		"host":     "Ubuntu 20.04 box",
		"method":   "10 min idle + 10 min load; costrun/",
		"evidence": "example #180 attachment",
		"limits":   "file events not exercised (#225)",
		"metrics": []map[string]any{
			{"name": "sensor_cpu_mean", "unit": "% of one core", "phase": "load", "value": 21.57, "baseline": 21.25},
		},
	}
}

// A known release with no record is 200 + recorded:false; an unknown release is
// 404. Those are different answers and neither means the release is free.
func TestPerfAbsentIs200NotRecordedAndUnknownIs404(t *testing.T) {
	srv := perfServer(t)
	resp, body := do(t, "GET", perfURL(srv, "3.3.0.6"), nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, body)
	}
	var rep struct {
		Recorded bool `json:"recorded"`
	}
	if err := json.Unmarshal(body, &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Recorded {
		t.Error("recorded = true with nothing on disk")
	}
	if resp, _ := do(t, "GET", perfURL(srv, "9.9.9.9"), nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown release: status = %d, want 404", resp.StatusCode)
	}
}

// 422, NOT 400. The payload is well formed; the RECORD is declined because
// nobody could check it afterwards — the same answer as marking a finding fixed
// with no commit. A 400 would tell the caller it sent malformed JSON.
func TestRecordWithoutEvidenceIs422AndNamesTheField(t *testing.T) {
	srv := perfServer(t)
	for _, field := range []string{"method", "host", "build", "evidence"} {
		t.Run(field, func(t *testing.T) {
			rec := sampleRecord()
			delete(rec, field)
			resp, body := do(t, "PUT", perfURL(srv, "3.3.0.6"),
				map[string]any{"records": []map[string]any{rec}})
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422: %s", resp.StatusCode, body)
			}
			if !jsonErrContains(t, body, field) {
				t.Errorf("the 422 does not name %q: %s", field, body)
			}
		})
	}
}

func jsonErrContains(t *testing.T, body []byte, want string) bool {
	t.Helper()
	var e struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("error body is not JSON: %s", body)
	}
	return strings.Contains(e.Error, want)
}

// Rule 3 over HTTP: the planned release carries no commit, so the record must
// come back as "release build not recorded", never as a mismatch.
func TestPerfBuildStateOverHTTP(t *testing.T) {
	srv := perfServer(t)
	if resp, body := do(t, "PUT", perfURL(srv, "3.3.0.6"),
		map[string]any{"records": []map[string]any{sampleRecord()}}); resp.StatusCode != 200 {
		t.Fatalf("put: %d %s", resp.StatusCode, body)
	}
	_, body := do(t, "GET", perfURL(srv, "3.3.0.6"), nil)
	var rep struct {
		Records []struct {
			BuildState string `json:"buildState"`
		} `json:"records"`
	}
	if err := json.Unmarshal(body, &rep); err != nil {
		t.Fatal(err)
	}
	if got := rep.Records[0].BuildState; got != "release-build-not-recorded" {
		t.Fatalf("buildState = %q, want release-build-not-recorded", got)
	}
}

// Carry-over must answer 409 on a target that already has a record: replacing a
// real measurement with a borrowed one silently is what this refusal prevents.
func TestCarryOverPerfIs409WhenTheTargetAlreadyHasOne(t *testing.T) {
	srv := perfServer(t)
	if resp, body := do(t, "PUT", perfURL(srv, "3.3.0.5"),
		map[string]any{"records": []map[string]any{sampleRecord()}}); resp.StatusCode != 200 {
		t.Fatalf("put: %d %s", resp.StatusCode, body)
	}
	carry := srv.URL + "/api/releases/perf/carry-over?workspace=demo&product=sensor-3.x&version=3.3.0.6&from=3.3.0.5"
	if resp, body := do(t, "POST", carry, nil); resp.StatusCode != 200 {
		t.Fatalf("first carry-over: %d %s", resp.StatusCode, body)
	}
	if resp, body := do(t, "POST", carry, nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("second carry-over: status = %d, want 409: %s", resp.StatusCode, body)
	}
}

// The series includes releases nobody measured — that gap is one of the
// questions the page exists to answer.
func TestPerfSeriesIncludesUnmeasuredReleases(t *testing.T) {
	srv := perfServer(t)
	if resp, body := do(t, "PUT", perfURL(srv, "3.3.0.6"),
		map[string]any{"records": []map[string]any{sampleRecord()}}); resp.StatusCode != 200 {
		t.Fatalf("put: %d %s", resp.StatusCode, body)
	}
	resp, body := do(t, "GET", srv.URL+"/api/perf?workspace=demo&product=sensor-3.x", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d: %s", resp.StatusCode, body)
	}
	var series struct {
		Releases []struct {
			Version  string `json:"version"`
			Recorded bool   `json:"recorded"`
		} `json:"releases"`
	}
	if err := json.Unmarshal(body, &series); err != nil {
		t.Fatal(err)
	}
	if len(series.Releases) != 2 {
		t.Fatalf("releases = %+v, want both", series.Releases)
	}
	if series.Releases[0].Version != "3.3.0.5" || series.Releases[0].Recorded {
		t.Errorf("first = %+v, want 3.3.0.5 unrecorded (oldest first)", series.Releases[0])
	}
	if !series.Releases[1].Recorded {
		t.Error("3.3.0.6 has a record and reads as unrecorded")
	}
}

// A mirror refuses the write by METHOD, before routing — the read still works.
func TestPerfIsReadOnlyOnAMirror(t *testing.T) {
	srv, _ := readOnlyServer(t)
	resp, _ := do(t, "PUT", srv.URL+"/api/releases/perf?workspace=demo&product=sensor-3.x&version=3.3.0.6",
		map[string]any{"records": []map[string]any{sampleRecord()}})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 on a read-only mirror", resp.StatusCode)
	}
}
