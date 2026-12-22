// Field performance: what each version costs on every endpoint in the field (F28-04).
//
// WHAT IT IS. A dated, pre-aggregated record at
// <workspace-root>/.scratch/.fleet/perf.json, with earlier captures kept beside it
// in .fleet/perf-history/<YYYY-MM-DD>.json. Written by example-project's
// scripts/fleet-snapshot.py from every agent's heartbeat; the tracker only READS
// it, exactly like .fleet/snapshot.json and .fields/. This process binds 0.0.0.0,
// has no authentication and is published to a read-only mirror, so it never calls
// the portal and has no access to the raw per-endpoint rows.
//
// WHY IT IS AGGREGATED BEFORE IT GETS HERE. The raw heartbeat rows carry hostnames,
// IPs, MACs and endpoint uuids over 59,000 endpoints of customer data. The writer
// groups by (agent version, sensor version) and runs the same scrub_check as the
// snapshot, so there is nothing sensitive for a later UI change to expose and
// nothing sensitive on the mirror.
//
// WHY THIS IS NOT THE PERFORMANCE RECORD (perf.go). A PerfRecord is one run we made
// on a known host with a known method, and the reference series compares like with
// like. This is 2,317 machines we do not control, each reporting a lifetime average
// since its own process started. The two must never be joined, and they are not
// joined anywhere: this file shares no type with perf.go on purpose.
//
// THREE KINDS OF NOTHING, and keeping them apart is most of this file's job:
//
//	no perf.json              nobody has captured the field yet
//	reported == 0             not one endpoint in the group sent the field
//	zero == reported          every endpoint sent 0 — the version does not send it
//
// The third is the one that bites. Agent 2.0.x, 3.1.0.18 and 3.2.0.4 report
// agent_cpu as 0 on every endpoint, which is not an agent that costs nothing: it is
// an agent that does not report its cost. Rendering 0 % there would be the page's
// most confident lie, so the classification is made once, in frontend/lib/fleetperf.js,
// under test. This file's duty is to carry the counts through intact — which is why
// Median, P90, P99 and Max are pointers and are serialized even when null.
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// historyDateRe is the shape a capture file in perf-history/ must have. The real
// guard is that the name came from the directory listing; this keeps a traversal
// attempt from reaching the filesystem at all, as lineNameRe does for .fields/.
var historyDateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// isCaptureDate also requires a REAL calendar date, not merely the shape of one.
// The shape alone admits 2026-13-99, which then sorts as the newest capture on the
// board and leads a trend — the dates are the trend's x-axis, so a name that
// cannot be a day must not become a point on it.
func isCaptureDate(name string) bool {
	if !historyDateRe.MatchString(name) {
		return false
	}
	d, err := time.Parse("2006-01-02", name)
	// Parse accepts 2026-02-31 and normalises it to 2026-03-03, so the result is
	// compared back against what was written.
	return err == nil && d.Format("2006-01-02") == name
}

// fleetPerfHistoryParsed caps how many dated captures are parsed for a trend. The
// listing is always complete (HistoryDates), so the page can say "the most recent
// 30 of altogether N" rather than pretending the older ones are not there. Without
// a cap a year of daily captures would make this a 6 MB response.
const fleetPerfHistoryParsed = 30

// FleetPerfMetric is one metric for one version group.
//
// Reported, NotReported and Zero are counts of ENDPOINTS, and they are what
// distinguishes a cheap version from one that does not report its cost. The four
// statistics are pointers because the producer computes them over non-zero values
// only: no non-zero value means null, which is not 0 and must never render as 0.
// None of these carry omitempty — an omitted count would read as a zero, and a
// zero is a measurement here.
type FleetPerfMetric struct {
	Name string `json:"name"`
	Unit string `json:"unit,omitempty"`

	Reported    int `json:"reported"`
	NotReported int `json:"notReported"`
	Zero        int `json:"zero"`

	Median *float64 `json:"median"`
	P90    *float64 `json:"p90"`
	P99    *float64 `json:"p99"`
	Max    *float64 `json:"max"`
}

// FleetPerfGroup is one (agent version, sensor version) pair as it runs in the
// field. Orgs travels with Endpoints everywhere, because a p90 over 59 endpoints
// in 4 orgs may be one busy customer rather than the release.
type FleetPerfGroup struct {
	AgentVersion  string `json:"agentVersion"`
	SensorVersion string `json:"sensorVersion"`
	SensorKind    string `json:"sensorKind,omitempty"`

	Endpoints int `json:"endpoints"`
	Orgs      int `json:"orgs"`

	Metrics []FleetPerfMetric `json:"metrics"`
}

// FleetPerfPopulation is what the capture was drawn from. InSmallGroups is the
// endpoints held back because their group was under GroupMinEndpoints — counted
// here so they are visibly excluded rather than silently missing.
type FleetPerfPopulation struct {
	Endpoints       int `json:"endpoints"`
	Linux           int `json:"linux"`
	Alive           int `json:"alive"`
	AliveWindowDays int `json:"aliveWindowDays"`

	// OurOrgsExcluded is our own endpoints, dropped from the groups so our test
	// machines do not get read as a customer's cost. Counted rather than merely
	// removed, because Alive still includes them: the page reconciles
	//
	//	alive - ourOrgsExcluded - inSmallGroups == the endpoints in groups
	//
	// and a number that does not add up is how a reader finds out the page is
	// summarising something other than what it claims.
	OurOrgsExcluded int `json:"ourOrgsExcluded"`

	GroupMinEndpoints int `json:"groupMinEndpoints"`
	InSmallGroups     int `json:"inSmallGroups"`
}

// FleetPerfCapture is one dated capture: the document as written, minus the prose
// that only the latest one needs.
type FleetPerfCapture struct {
	Date       string              `json:"date"`
	CapturedAt string              `json:"capturedAt,omitempty"`
	Population FleetPerfPopulation `json:"population"`
	Groups     []FleetPerfGroup    `json:"groups"`
}

// FleetPerf is the answer to "what does each version cost in the field".
//
// Present is what distinguishes "no field capture" from a capture that found
// nothing, and every consumer must branch on it before reading a number.
type FleetPerf struct {
	Present bool `json:"present"`

	Schema     string `json:"schema,omitempty"`
	CapturedAt string `json:"capturedAt,omitempty"`
	BuiltAt    string `json:"builtAt,omitempty"`
	Source     string `json:"source,omitempty"`
	StatsOver  string `json:"statsOver,omitempty"`

	Population FleetPerfPopulation `json:"population"`

	// Caveats are the producer's own words about how these numbers may be
	// misread, and the page shows them BESIDE the table rather than behind a
	// click — the same rule a performance record's `limits` follow.
	Caveats []string `json:"caveats,omitempty"`

	Groups []FleetPerfGroup `json:"groups"`

	// HistoryDates lists every dated capture on disk, newest first, even the ones
	// beyond the parse cap. History carries the parsed ones.
	HistoryDates []string           `json:"historyDates"`
	History      []FleetPerfCapture `json:"history"`
}

// fleetPerfDir is the sidecar's fixed location in a workspace. It is never taken
// from a request — a client-named path would turn this into an arbitrary-file read.
func (s *Store) fleetPerfDir(ws string) (string, error) {
	r, err := s.rootFor(ws)
	if err != nil {
		return "", err
	}
	return filepath.Join(r.Path, ".scratch", ".fleet"), nil
}

// FleetPerf returns the workspace's field-performance capture, with the dated
// history beside it.
//
// A missing perf.json is the normal answer on every board that has not run a
// capture and is NOT an error: the result has Present false and nothing else. A
// file that exists but will not parse IS an error, because reporting "no field
// capture" for a corrupt record would hide the corruption behind the same words a
// board with no capture uses.
//
// A corrupt file in perf-history/ does NOT take the endpoint down: the latest
// capture is the answer to the page's main question, and losing it because an old
// dated file went bad would be the sidecar taking the page with it. Such a date is
// listed in HistoryDates and left out of History, so the trend is visibly short
// rather than quietly wrong.
func (s *Store) FleetPerf(ws string) (FleetPerf, error) {
	dir, err := s.fleetPerfDir(ws)
	if err != nil {
		return FleetPerf{}, err
	}
	path := filepath.Join(dir, "perf.json")
	data, err := os.ReadFile(path)
	if notExist(path, err) {
		return FleetPerf{Present: false, Groups: []FleetPerfGroup{},
			HistoryDates: []string{}, History: []FleetPerfCapture{}}, nil
	}
	if err != nil {
		return FleetPerf{}, fmt.Errorf("fleet performance %s: %w", path, err)
	}
	var perf FleetPerf
	if err := json.Unmarshal(data, &perf); err != nil {
		return FleetPerf{}, fmt.Errorf("%w: fleet performance %s is not valid JSON: %v",
			ErrInvalid, filepath.Base(path), err)
	}
	// Present is derived, never trusted from the file: a writer that omitted it,
	// or set it false, must not be able to make a real capture invisible.
	perf.Present = true
	if perf.Groups == nil {
		perf.Groups = []FleetPerfGroup{}
	}
	sortFleetPerfGroups(perf.Groups)

	perf.HistoryDates, perf.History = s.fleetPerfHistory(dir)
	return perf, nil
}

// fleetPerfHistory reads perf-history/. The listing is complete; only the most
// recent fleetPerfHistoryParsed captures are parsed.
func (s *Store) fleetPerfHistory(dir string) ([]string, []FleetPerfCapture) {
	dates := []string{}
	captures := []FleetPerfCapture{}
	entries, err := os.ReadDir(filepath.Join(dir, "perf-history"))
	if err != nil {
		// Absent, or unreadable: either way there is no history to show, and the
		// latest capture still answers the page. Not an error for the same
		// reason a corrupt dated file is not.
		return dates, captures
	}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || !isCaptureDate(name) {
			continue
		}
		dates = append(dates, name)
	}
	// Newest first, so the cap keeps the most recent captures rather than the
	// oldest. ISO dates sort lexically, which is the one thing they are for.
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))

	for _, d := range dates {
		if len(captures) >= fleetPerfHistoryParsed {
			break
		}
		body, err := os.ReadFile(filepath.Join(dir, "perf-history", d+".json"))
		if err != nil {
			continue
		}
		var capture FleetPerfCapture
		if err := json.Unmarshal(body, &capture); err != nil {
			continue // listed above, absent from the trend — visibly short, never wrong
		}
		capture.Date = d // the FILENAME is the date, not whatever the body claims
		if capture.Groups == nil {
			capture.Groups = []FleetPerfGroup{}
		}
		sortFleetPerfGroups(capture.Groups)
		captures = append(captures, capture)
	}
	// Oldest first: a trend reads left to right, the same order perf.go's series
	// uses.
	for i, j := 0, len(captures)-1; i < j; i, j = i+1, j-1 {
		captures[i], captures[j] = captures[j], captures[i]
	}
	return dates, captures
}

// sortFleetPerfGroups orders groups the way a human reads a version list: newest
// agent first, then newest sensor. compareVersions is the board's one version
// comparison (releases.go) — a string sort puts 3.3.0.10 before 3.3.0.9, which on
// this page would silently misorder a trend.
func sortFleetPerfGroups(gs []FleetPerfGroup) {
	sort.SliceStable(gs, func(i, j int) bool {
		if c := compareVersions(gs[i].AgentVersion, gs[j].AgentVersion); c != 0 {
			return c > 0
		}
		if c := compareVersions(gs[i].SensorVersion, gs[j].SensorVersion); c != 0 {
			return c > 0
		}
		return gs[i].SensorKind < gs[j].SensorKind
	})
}
