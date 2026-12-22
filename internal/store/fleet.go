// The fleet inventory snapshot: what our customers' Linux machines actually run.
//
// WHAT IT IS. A single dated, pre-aggregated record at
// <workspace-root>/.scratch/.fleet/snapshot.json, written by
// example-project/scripts/fleet-snapshot.py. The tracker only READS it. It never
// calls the portal: this process binds 0.0.0.0, has no authentication and is
// published to a read-only mirror, so portal credentials must not live anywhere near
// it. The dot-prefixed directory keeps it out of the feature-board scan, exactly like
// .releases/.
//
// WHY IT IS AGGREGATED ON DISK rather than here. The raw portal rows carry hostnames,
// IPs, MACs and endpoint uuids, and the source is customer data. The writer aggregates
// before anything is stored, so there is nothing sensitive for a later UI change to
// expose and nothing sensitive on the mirror. This file deliberately has no access to
// the raw rows.
//
// ABSENCE. No file means "no scan recorded" — NOT "no endpoints", and never a zero.
// That distinction is the whole point: a page that renders 0 endpoints because nobody
// has run a capture is lying with more confidence than one that says it does not know.
// Absence is therefore not an error; a file that exists but cannot be parsed IS one,
// because that is a broken record rather than a missing one.
//
// STALENESS IS NOT COMPUTED HERE. The snapshot carries CapturedAt and the page derives
// its own age from it (frontend/lib/fleet.js). Keeping the rule in one place means the
// badge and the muting cannot disagree, and the mirror — which may serve a snapshot
// pushed days earlier — ages it against the reader's clock rather than the writer's.
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// FleetTally is one row of a count-by-value breakdown: how many endpoints report
// this value, across how many orgs, and how many of them were alive at capture.
type FleetTally struct {
	Value     string `json:"value"`
	Endpoints int    `json:"endpoints"`
	Orgs      int    `json:"orgs"`
	Alive     int    `json:"alive"`
}

// FleetOrg is one customer organisation's endpoint count.
type FleetOrg struct {
	OrganizationID   string `json:"organizationId"`
	OrganizationName string `json:"organizationName"`
	Endpoints        int    `json:"endpoints"`
	Alive            int    `json:"alive"`
}

// FleetTotals is the headline count.
type FleetTotals struct {
	Endpoints int `json:"endpoints"`
	Orgs      int `json:"orgs"`
	Alive     int `json:"alive"`
}

// FleetSnapshot mirrors the on-disk document. Present is what distinguishes
// "no scan recorded" from a scan that found nothing; every consumer must branch on
// it before reading a count.
type FleetSnapshot struct {
	Present bool `json:"present"`

	Schema     string `json:"schema,omitempty"`
	CapturedAt string `json:"capturedAt,omitempty"`
	BuiltAt    string `json:"builtAt,omitempty"`
	Source     string `json:"source,omitempty"`

	AliveWindowDays int    `json:"aliveWindowDays,omitempty"`
	AliveMeans      string `json:"aliveMeans,omitempty"`

	// NotReported names the fields the fleet CANNOT answer and says why, so an
	// absent kernel or glibc figure reads as "the agent does not send it" and
	// never as "unknown, probably fine". See backlog #190.
	NotReported map[string]string `json:"notReported,omitempty"`

	Totals FleetTotals `json:"totals"`

	Distribution   []FleetTally `json:"distribution,omitempty"`
	Architecture   []FleetTally `json:"architecture,omitempty"`
	AgentVersion   []FleetTally `json:"agentVersion,omitempty"`
	SensorVersion  []FleetTally `json:"sensorVersion,omitempty"`
	SensorKind     []FleetTally `json:"sensorKind,omitempty"`
	ShipperVersion []FleetTally `json:"shipperVersion,omitempty"`
	SensorConfig   []FleetTally `json:"sensorConfig,omitempty"`
	State          []FleetTally `json:"state,omitempty"`

	ByOrg []FleetOrg `json:"byOrg,omitempty"`
}

// fleetPath is the snapshot's fixed location in a workspace. It is never taken
// from a request — a client-named path would turn this into an arbitrary-file read.
func (s *Store) fleetPath(ws string) (string, error) {
	r, err := s.rootFor(ws)
	if err != nil {
		return "", err
	}
	return filepath.Join(r.Path, ".scratch", ".fleet", "snapshot.json"), nil
}

// Fleet returns the workspace's fleet snapshot.
//
// A missing file is the normal answer on most boards and is NOT an error: the
// result has Present false and nothing else. A file that exists but will not parse
// is an error, because silently reporting "no scan recorded" for a corrupt record
// would hide the corruption behind the same words as a board that simply has none.
func (s *Store) Fleet(ws string) (FleetSnapshot, error) {
	path, err := s.fleetPath(ws)
	if err != nil {
		return FleetSnapshot{}, err
	}
	data, err := os.ReadFile(path)
	if notExist(path, err) {
		return FleetSnapshot{Present: false}, nil
	}
	if err != nil {
		return FleetSnapshot{}, fmt.Errorf("fleet snapshot %s: %w", path, err)
	}
	var snap FleetSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return FleetSnapshot{}, fmt.Errorf("%w: fleet snapshot %s is not valid JSON: %v",
			ErrInvalid, filepath.Base(path), err)
	}
	// Present is derived, never trusted from the file: a writer that omitted it, or
	// set it false, must not be able to make a real snapshot invisible.
	snap.Present = true
	return snap, nil
}
