package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeFleet(t *testing.T, root, body string) {
	t.Helper()
	dir := filepath.Join(root, ".scratch", ".fleet")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Absence is the normal state of most boards and must not be an error — and it
// must stay distinguishable from a scan that counted zero.
func TestFleet_absentIsNotAnError(t *testing.T) {
	s, _ := newTestStore(t)
	snap, err := s.Fleet("w")
	if err != nil {
		t.Fatalf("absent snapshot should not error: %v", err)
	}
	if snap.Present {
		t.Fatal("Present should be false when there is no snapshot")
	}
	if snap.Totals.Endpoints != 0 || snap.CapturedAt != "" {
		t.Fatalf("absent snapshot should carry nothing, got %+v", snap)
	}
}

func TestFleet_readsSnapshot(t *testing.T) {
	s, root := newTestStore(t)
	writeFleet(t, root, `{
      "schema": "fleet-snapshot/1",
      "capturedAt": "2026-11-15T02:05:49Z",
      "aliveWindowDays": 7,
      "notReported": {"kernel": "the agent does not send it"},
      "totals": {"endpoints": 2334, "orgs": 136, "alive": 2211},
      "distribution": [{"value": "linux ubuntu 24.04", "endpoints": 555, "orgs": 65, "alive": 530}],
      "architecture": [{"value": "x86_64", "endpoints": 2334, "orgs": 136, "alive": 2211}],
      "byOrg": [{"organizationId": "750", "organizationName": "Kun Peng", "endpoints": 186, "alive": 186}]
    }`)
	snap, err := s.Fleet("w")
	if err != nil {
		t.Fatalf("Fleet: %v", err)
	}
	if !snap.Present {
		t.Fatal("Present should be true for a snapshot that exists")
	}
	if snap.CapturedAt != "2026-11-15T02:05:49Z" || snap.Totals.Endpoints != 2334 {
		t.Fatalf("header not parsed: %+v", snap)
	}
	if len(snap.Distribution) != 1 || snap.Distribution[0].Value != "linux ubuntu 24.04" ||
		snap.Distribution[0].Endpoints != 555 {
		t.Fatalf("distribution not parsed: %+v", snap.Distribution)
	}
	if snap.NotReported["kernel"] == "" {
		t.Fatal("notReported must survive: an empty kernel figure needs its reason")
	}
	if len(snap.ByOrg) != 1 || snap.ByOrg[0].OrganizationName != "Kun Peng" {
		t.Fatalf("byOrg not parsed: %+v", snap.ByOrg)
	}
}

// A snapshot that counted zero endpoints is a REAL answer and must stay
// distinguishable from no snapshot at all.
func TestFleet_emptyScanIsNotAbsence(t *testing.T) {
	s, root := newTestStore(t)
	writeFleet(t, root, `{"capturedAt":"2026-11-15T00:00:00Z","totals":{"endpoints":0,"orgs":0,"alive":0}}`)
	snap, err := s.Fleet("w")
	if err != nil {
		t.Fatalf("Fleet: %v", err)
	}
	if !snap.Present {
		t.Fatal("a scan that found zero endpoints is still a scan")
	}
	if snap.Totals.Endpoints != 0 {
		t.Fatalf("expected zero endpoints, got %d", snap.Totals.Endpoints)
	}
}

// Present is derived from the file existing, never read from it: a writer that
// omitted the key, or set it false, must not be able to hide a real snapshot.
func TestFleet_presentIsNotTakenFromTheFile(t *testing.T) {
	s, root := newTestStore(t)
	writeFleet(t, root, `{"present": false, "capturedAt": "2026-11-15T00:00:00Z",
	                      "totals": {"endpoints": 7, "orgs": 1, "alive": 7}}`)
	snap, err := s.Fleet("w")
	if err != nil {
		t.Fatalf("Fleet: %v", err)
	}
	if !snap.Present {
		t.Fatal(`a file claiming "present": false must still read as present`)
	}
}

// A broken record is not a missing one. Reporting "no scan recorded" for corrupt
// JSON would hide the corruption behind the same words as an empty board.
func TestFleet_malformedIsAnError(t *testing.T) {
	s, root := newTestStore(t)
	writeFleet(t, root, `{"totals": {"endpoints": `)
	_, err := s.Fleet("w")
	if err == nil {
		t.Fatal("a malformed snapshot must be an error, not silent absence")
	}
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid so the API answers 4xx, got %v", err)
	}
}

func TestFleet_unknownWorkspace(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Fleet("nope"); err == nil {
		t.Fatal("expected an error for an unknown workspace")
	}
}
