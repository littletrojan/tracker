package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFleetPerf(t *testing.T, root, body string) {
	t.Helper()
	dir := filepath.Join(root, ".scratch", ".fleet")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "perf.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeFleetPerfHistory(t *testing.T, root, date, body string) {
	t.Helper()
	dir := filepath.Join(root, ".scratch", ".fleet", "perf-history")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, date+".json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// One group with the three kinds of nothing in it, so a reader of this file can
// see what the page has to tell apart.
const fleetPerfFixture = `{
 "schema": "fleet-perf/1",
 "capturedAt": "2026-12-16T08:23:13Z",
 "source": "portal list (API token, all orgs)",
 "statsOver": "non-zero reported values",
 "population": {"endpoints": 59306, "linux": 2405, "alive": 2317,
                "aliveWindowDays": 7, "groupMinEndpoints": 5, "inSmallGroups": 30},
 "caveats": ["CPU is a lifetime average since the process started."],
 "groups": [
  {"agentVersion": "3.3.0.9", "sensorVersion": "3.3.0.1", "sensorKind": "probe (eBPF)",
   "endpoints": 10, "orgs": 2,
   "metrics": [{"name": "agent_cpu", "unit": "%", "reported": 10, "notReported": 0, "zero": 0,
                "median": 0.04, "p90": 0.2, "p99": 0.5, "max": 1.0}]},
  {"agentVersion": "3.3.0.10", "sensorVersion": "3.3.0.1", "sensorKind": "probe (eBPF)",
   "endpoints": 5, "orgs": 1,
   "metrics": [{"name": "agent_cpu", "unit": "%", "reported": 5, "notReported": 0, "zero": 5,
                "median": null, "p90": null, "p99": null, "max": null}]},
  {"agentVersion": "2.0.1.0", "sensorVersion": "8.17.0", "sensorKind": "collector",
   "endpoints": 97, "orgs": 14,
   "metrics": [{"name": "agent_cpu", "unit": "%", "reported": 0, "notReported": 97, "zero": 0,
                "median": null, "p90": null, "p99": null, "max": null}]}
 ]
}`

// Absence is the normal state of every board that has not run a capture. It must
// not be an error, and it must stay distinguishable from a capture that found
// nothing — a page that renders 0 % because nobody looked is lying with more
// confidence than one that says it does not know.
func TestFleetPerf_absentIsNotAnError(t *testing.T) {
	s, _ := newTestStore(t)
	perf, err := s.FleetPerf("w")
	if err != nil {
		t.Fatalf("absent capture should not error: %v", err)
	}
	if perf.Present {
		t.Fatal("Present should be false when there is no perf.json")
	}
	if perf.Groups == nil || len(perf.Groups) != 0 {
		t.Fatalf("absent capture should carry an empty group list, got %v", perf.Groups)
	}
	if perf.HistoryDates == nil || perf.History == nil {
		t.Fatal("absent capture must still carry empty history slices, not nil")
	}
}

// A broken record is not a missing one. Reporting "no field capture" for a corrupt
// file would hide the corruption behind the words a board with no capture uses.
func TestFleetPerf_corruptIsAnError(t *testing.T) {
	s, root := newTestStore(t)
	writeFleetPerf(t, root, "{not json")
	if _, err := s.FleetPerf("w"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("corrupt perf.json should be ErrInvalid, got %v", err)
	}
}

// Present is DERIVED. A writer that omits it, or sets it false, must not be able
// to make a real capture invisible.
func TestFleetPerf_presentIsNotTrustedFromTheFile(t *testing.T) {
	s, root := newTestStore(t)
	writeFleetPerf(t, root, `{"present": false, "schema": "fleet-perf/1", "groups": []}`)
	perf, err := s.FleetPerf("w")
	if err != nil {
		t.Fatal(err)
	}
	if !perf.Present {
		t.Fatal("a capture on disk is present whatever the file says")
	}
}

// The counts are what tell a cheap version from one that does not report its cost,
// and the statistics are null rather than 0 when no non-zero value existed. Both
// have to survive the round trip through this struct intact.
func TestFleetPerf_countsAndNullStatsSurvive(t *testing.T) {
	s, root := newTestStore(t)
	writeFleetPerf(t, root, fleetPerfFixture)
	perf, err := s.FleetPerf("w")
	if err != nil {
		t.Fatal(err)
	}
	if perf.Population.Alive != 2317 || perf.Population.InSmallGroups != 30 {
		t.Fatalf("population not carried through: %+v", perf.Population)
	}
	if len(perf.Caveats) != 1 {
		t.Fatalf("caveats must travel with the numbers, got %v", perf.Caveats)
	}
	byAgent := map[string]FleetPerfGroup{}
	for _, g := range perf.Groups {
		byAgent[g.AgentVersion] = g
	}
	allZero := byAgent["3.3.0.10"].Metrics[0]
	if allZero.Reported != 5 || allZero.Zero != 5 {
		t.Fatalf("all-zero counts lost: %+v", allZero)
	}
	if allZero.Median != nil {
		t.Fatalf("median must stay null, never 0: %v", *allZero.Median)
	}
	none := byAgent["2.0.1.0"].Metrics[0]
	if none.Reported != 0 || none.NotReported != 97 {
		t.Fatalf("not-reported counts lost: %+v", none)
	}
	// The distinction the page turns on: both have a null median, and they are
	// not the same statement. One version sends a zero, the other sends nothing.
	if allZero.Zero == none.Zero {
		t.Fatal("all-zero and not-reported must stay distinguishable in the counts")
	}
	measured := byAgent["3.3.0.9"].Metrics[0]
	if measured.Median == nil || *measured.Median != 0.04 {
		t.Fatalf("a real median must come through: %+v", measured)
	}
}

// A string sort puts 3.3.0.10 before 3.3.0.9. On this page that silently misorders
// every version list, so the board's one version comparison is used instead.
func TestFleetPerf_groupsSortByVersionNotString(t *testing.T) {
	s, root := newTestStore(t)
	writeFleetPerf(t, root, fleetPerfFixture)
	perf, err := s.FleetPerf("w")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"3.3.0.10", "3.3.0.9", "2.0.1.0"}
	for i, w := range want {
		if perf.Groups[i].AgentVersion != w {
			got := []string{}
			for _, g := range perf.Groups {
				got = append(got, g.AgentVersion)
			}
			t.Fatalf("groups out of order: got %v, want %v", got, want)
		}
	}
}

// The history is dated by its FILENAME and read oldest-first, so a trend reads
// left to right like perf.go's series.
func TestFleetPerf_historyIsDatedByFilenameAndOldestFirst(t *testing.T) {
	s, root := newTestStore(t)
	writeFleetPerf(t, root, fleetPerfFixture)
	writeFleetPerfHistory(t, root, "2026-12-14", `{"capturedAt":"x","date":"LIES","groups":[]}`)
	writeFleetPerfHistory(t, root, "2026-12-15", `{"capturedAt":"y","groups":[]}`)
	perf, err := s.FleetPerf("w")
	if err != nil {
		t.Fatal(err)
	}
	if len(perf.History) != 2 {
		t.Fatalf("want 2 captures, got %d", len(perf.History))
	}
	if perf.History[0].Date != "2026-12-14" || perf.History[1].Date != "2026-12-15" {
		t.Fatalf("history not oldest-first by filename: %v %v",
			perf.History[0].Date, perf.History[1].Date)
	}
	// HistoryDates is newest-first: it is a listing, not a trend.
	if perf.HistoryDates[0] != "2026-12-15" {
		t.Fatalf("HistoryDates should be newest first, got %v", perf.HistoryDates)
	}
}

// A corrupt dated capture must not take the page down with it. The latest capture
// answers the page's main question; losing it because an old file went bad would be
// the sidecar taking the page out, which is what the release sidecar rule forbids.
func TestFleetPerf_corruptHistoryLeavesTheCaptureStanding(t *testing.T) {
	s, root := newTestStore(t)
	writeFleetPerf(t, root, fleetPerfFixture)
	writeFleetPerfHistory(t, root, "2026-12-15", "{broken")
	perf, err := s.FleetPerf("w")
	if err != nil {
		t.Fatalf("a corrupt dated capture must not fail the request: %v", err)
	}
	if !perf.Present || len(perf.Groups) != 3 {
		t.Fatal("the latest capture must still be served in full")
	}
	// Listed, so the gap is visible; absent from the trend, so it is short rather
	// than wrong.
	if len(perf.HistoryDates) != 1 || perf.HistoryDates[0] != "2026-12-15" {
		t.Fatalf("the bad date should still be listed: %v", perf.HistoryDates)
	}
	if len(perf.History) != 0 {
		t.Fatalf("a capture that will not parse must not enter the trend: %v", perf.History)
	}
}

// A file that is not a dated capture is not read at all — the listing is the guard,
// and the name pattern keeps a traversal attempt off the filesystem.
func TestFleetPerf_historyIgnoresNonDateFiles(t *testing.T) {
	s, root := newTestStore(t)
	writeFleetPerf(t, root, fleetPerfFixture)
	writeFleetPerfHistory(t, root, "notes", `{"groups":[]}`)
	writeFleetPerfHistory(t, root, "2026-13-99", `{"groups":[]}`) // shaped like a date, is not one
	writeFleetPerfHistory(t, root, "2026-02-31", `{"groups":[]}`) // a real month, not a real day
	writeFleetPerfHistory(t, root, "2026-12-15", `{"groups":[]}`)
	perf, err := s.FleetPerf("w")
	if err != nil {
		t.Fatal(err)
	}
	if len(perf.HistoryDates) != 1 || perf.HistoryDates[0] != "2026-12-15" {
		t.Fatalf("only dated captures count: %v", perf.HistoryDates)
	}
}

// contractDoc is every key the producer writes today (fleet-snapshot.py perf,
// schema fleet-perf/1), including the two it added after this struct was first
// written: population.ourOrgsExcluded and the top-level builtAt.
const contractDoc = `{
 "schema": "fleet-perf/1",
 "capturedAt": "2026-12-16T08:32:24Z",
 "builtAt": "2026-12-16T08:32:24Z",
 "source": "portal list (API token, all orgs)",
 "statsOver": "non-zero reported values",
 "population": {"endpoints": 59301, "linux": 2405, "alive": 2317, "aliveWindowDays": 7,
                "ourOrgsExcluded": 91, "groupMinEndpoints": 5, "inSmallGroups": 29},
 "caveats": ["CPU is a lifetime average."],
 "groups": [
  {"agentVersion": "3.3.0.6", "sensorVersion": "3.3.0.2", "sensorKind": "probe (eBPF)",
   "endpoints": 21, "orgs": 12,
   "metrics": [{"name": "sensor_cpu", "unit": "%", "reported": 21, "notReported": 0,
                "zero": 0, "median": 0.98, "p90": 4.2, "p99": null, "max": 9.1}]}
 ]
}`

// THE STRUCT MUST COVER THE WHOLE DOCUMENT.
//
// This file types the envelope, unlike .fields/, where the rows travel as
// json.RawMessage precisely so a growing schema cannot be silently truncated. The
// page needs these numbers typed, so that escape is not available — and the risk
// is real: the producer added ourOrgsExcluded and builtAt after this struct was
// written, and encoding/json drops an unknown key without a word.
//
// So the contract is asserted instead. A key the producer adds fails HERE, with a
// name, rather than going missing from a page that still renders confidently
// without it.
func TestFleetPerf_structCoversTheProducersDocument(t *testing.T) {
	dec := json.NewDecoder(strings.NewReader(contractDoc))
	dec.DisallowUnknownFields()
	var perf FleetPerf
	if err := dec.Decode(&perf); err != nil {
		t.Fatalf("the producer writes a key this struct does not carry: %v", err)
	}
	if perf.BuiltAt == "" || perf.Population.OurOrgsExcluded != 91 {
		t.Fatalf("a typed key did not arrive: builtAt=%q ourOrgsExcluded=%d",
			perf.BuiltAt, perf.Population.OurOrgsExcluded)
	}
	// p99 is null below 100 non-zero values. Null, not absent, and not 0.
	if m := perf.Groups[0].Metrics[0]; m.P99 != nil {
		t.Fatalf("a null percentile must stay null: %v", *m.P99)
	}
}
