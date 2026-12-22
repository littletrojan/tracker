// The fleet TREND: the same aggregates, one record per capture date.
//
// WHY IT IS SEPARATE FROM snapshot.json. The snapshot answers "what is out there
// now", and it is Linux-only. The dated files under .fleet/history/ carry BOTH
// platforms, and the Windows fleet is 58,064 endpoints against Linux's 2,337 --
// so a page built only on the snapshot cannot say what our customers run, nor
// what changed since the last capture. That was the state of the Fleet page
// until 2026-12-21.
//
// WHAT IS SERVED, AND WHAT IS NOT. Totals, the OS family rollup and the
// agent-version spread, per capture. Deliberately NOT distribution, byOrg or sensorConfig: those are 135
// to 158 rows each, and ten captures of them is a multi-megabyte response for a
// trend nobody reads row by row. The latest capture already carries the detail.
//
// ABSENCE, twice over. No history directory means "no trend recorded"; and
// within a capture, an absent PLATFORM means that capture did not record it --
// never zero endpoints. The writer says so itself in each file's notes. Both are
// pointers here for that reason: a zero-valued struct would read as a fleet that
// vanished.
package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// fleetHistoryParsed caps how many dated captures are parsed, for the same
// reason as the perf history: the listing stays complete, so the page can say
// "the most recent N of M" rather than pretend the older ones are absent.
const fleetHistoryParsed = 30

// FleetPlatformTotals is one platform's headline counts in one capture.
//
// Customer* excludes our own orgs. Both are kept: "how big is the fleet" and
// "how big is the CUSTOMER fleet" are different questions, and the second is the
// one that belongs in a report.
type FleetPlatformTotals struct {
	Endpoints         int `json:"endpoints"`
	Orgs              int `json:"orgs"`
	Alive             int `json:"alive"`
	CustomerEndpoints int `json:"customerEndpoints"`
	CustomerOrgs      int `json:"customerOrgs"`
	CustomerOrgsAlive int `json:"customerOrgsAlive"`
}

// FleetPlatform is one platform within one capture.
type FleetPlatform struct {
	Totals FleetPlatformTotals `json:"totals"`
	// Family answers "what do our customers run" in the handful of rows a
	// person can actually hold -- Ubuntu, RHEL-family, SUSE -- where
	// `distribution` spends 135 rows on the same question. Six values, so it
	// costs nothing to carry per capture.
	Family []FleetTally `json:"family,omitempty"`
	// AgentVersion is the spread: how far each release has reached. It is the
	// one breakdown a trend needs, and the reason this endpoint exists.
	AgentVersion []FleetTally `json:"agentVersion,omitempty"`
}

// FleetCapture is one dated capture. A nil platform means THIS CAPTURE DID NOT
// RECORD IT, which is not zero — see the package comment.
type FleetCapture struct {
	Date    string         `json:"date"`
	Windows *FleetPlatform `json:"windows,omitempty"`
	Linux   *FleetPlatform `json:"linux,omitempty"`
}

// FleetHistory is the trend, oldest capture first.
type FleetHistory struct {
	Present bool `json:"present"`
	// Dates lists every capture on disk, including ones beyond the parse cap, so
	// the page can be honest about what it is not showing.
	Dates    []string       `json:"dates"`
	Captures []FleetCapture `json:"captures"`
}

// fleetHistoryDoc is the on-disk shape. Only the parts used here are named;
// everything else in the file is ignored rather than mirrored.
type fleetHistoryDoc struct {
	Platforms map[string]FleetPlatform `json:"platforms"`
}

// FleetHistory reads the dated captures for a workspace.
//
// Absent is not an error, exactly as with the snapshot: a board with no capture
// recorded is a normal board. A dated file that will not parse is SKIPPED rather
// than failed — it is listed in Dates and missing from Captures, so the trend is
// visibly short instead of quietly wrong.
func (s *Store) FleetHistory(ws string) (FleetHistory, error) {
	out := FleetHistory{Dates: []string{}, Captures: []FleetCapture{}}
	base, err := s.fleetPath(ws)
	if err != nil {
		return out, err
	}
	dir := filepath.Join(filepath.Dir(base), "history")

	entries, rerr := os.ReadDir(dir)
	if rerr != nil {
		return out, nil // no history recorded
	}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || !isCaptureDate(name) {
			continue
		}
		out.Dates = append(out.Dates, name)
	}
	if len(out.Dates) == 0 {
		return out, nil
	}
	out.Present = true

	// Newest first, so the cap keeps the most recent captures. ISO dates sort
	// lexically, which is the one thing they are for.
	sort.Sort(sort.Reverse(sort.StringSlice(out.Dates)))

	for _, d := range out.Dates {
		if len(out.Captures) >= fleetHistoryParsed {
			break
		}
		body, ferr := os.ReadFile(filepath.Join(dir, d+".json"))
		if ferr != nil {
			continue
		}
		var doc fleetHistoryDoc
		if jerr := json.Unmarshal(body, &doc); jerr != nil {
			continue
		}
		c := FleetCapture{Date: d} // the FILENAME is the date, never what the body claims
		if p, ok := doc.Platforms["windows"]; ok {
			c.Windows = &p
		}
		if p, ok := doc.Platforms["linux"]; ok {
			c.Linux = &p
		}
		out.Captures = append(out.Captures, c)
	}
	// Oldest first: a trend reads left to right.
	for i, j := 0, len(out.Captures)-1; i < j; i, j = i+1, j-1 {
		out.Captures[i], out.Captures[j] = out.Captures[j], out.Captures[i]
	}
	// Dates are served oldest-first too, so the two agree.
	sort.Strings(out.Dates)
	return out, nil
}
