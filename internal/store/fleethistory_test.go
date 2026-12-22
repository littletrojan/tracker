package store

import (
	"os"
	"path/filepath"
	"testing"
)

func historyFixture(t *testing.T, files map[string]string) *Store {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, ".scratch", ".fleet", "history")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return New([]Root{{Name: "w", Path: root}})
}

const capture = `{"platforms":{
 "windows":{"totals":{"endpoints":58102,"customerEndpoints":58064,"customerOrgs":495},
            "agentVersion":[{"value":"2.0.0.9","endpoints":40000,"orgs":300,"alive":39000}]},
 "linux":{"totals":{"endpoints":2432,"customerEndpoints":2337,"customerOrgs":153},
          "agentVersion":[{"value":"2.1.0.0","endpoints":876,"orgs":61,"alive":839}]}}}`

// No history directory is "no trend recorded", not an error and not an empty
// fleet. Same rule as the snapshot's.
func TestFleetHistoryAbsentIsNotAnError(t *testing.T) {
	s := New([]Root{{Name: "w", Path: t.TempDir()}})
	h, err := s.FleetHistory("w")
	if err != nil {
		t.Fatalf("absent history was an error: %v", err)
	}
	if h.Present || len(h.Captures) != 0 {
		t.Errorf("absent history reported Present=%v captures=%d", h.Present, len(h.Captures))
	}
}

// A trend reads left to right.
func TestFleetHistoryIsOldestFirst(t *testing.T) {
	s := historyFixture(t, map[string]string{
		"2026-12-21.json": capture, "2026-12-01.json": capture, "2026-12-14.json": capture,
	})
	h, err := s.FleetHistory("w")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"2026-12-01", "2026-12-14", "2026-12-21"}
	for i, d := range want {
		if h.Captures[i].Date != d {
			t.Errorf("capture %d = %s, want %s", i, h.Captures[i].Date, d)
		}
		if h.Dates[i] != d {
			t.Errorf("date %d = %s, want %s", i, h.Dates[i], d)
		}
	}
}

// BOTH platforms, which is the reason this exists: the snapshot is Linux-only
// and Windows is 25x the size of the Linux fleet.
func TestFleetHistoryCarriesBothPlatforms(t *testing.T) {
	s := historyFixture(t, map[string]string{"2026-12-21.json": capture})
	h, _ := s.FleetHistory("w")
	c := h.Captures[0]
	if c.Windows == nil || c.Linux == nil {
		t.Fatal("a capture lost a platform")
	}
	if c.Windows.Totals.CustomerEndpoints != 58064 {
		t.Errorf("windows customerEndpoints = %d", c.Windows.Totals.CustomerEndpoints)
	}
	if c.Linux.Totals.CustomerEndpoints != 2337 {
		t.Errorf("linux customerEndpoints = %d", c.Linux.Totals.CustomerEndpoints)
	}
	if len(c.Linux.AgentVersion) != 1 || c.Linux.AgentVersion[0].Value != "2.1.0.0" {
		t.Errorf("the version spread did not survive: %+v", c.Linux.AgentVersion)
	}
}

// An absent platform means THIS CAPTURE DID NOT RECORD IT. A zero-valued struct
// would render as a fleet that vanished overnight, which is the exact lie the
// absence rule exists to prevent.
func TestAnAbsentPlatformIsNilAndNeverZero(t *testing.T) {
	s := historyFixture(t, map[string]string{
		"2026-12-21.json": `{"platforms":{"linux":{"totals":{"endpoints":2432}}}}`,
	})
	h, _ := s.FleetHistory("w")
	c := h.Captures[0]
	if c.Windows != nil {
		t.Errorf("an unrecorded platform came back as %+v, want nil", c.Windows)
	}
	if c.Linux == nil || c.Linux.Totals.Endpoints != 2432 {
		t.Error("the recorded platform did not survive")
	}
}

// A corrupt dated file is skipped, not fatal: it stays in Dates and is missing
// from Captures, so the trend is visibly short rather than quietly wrong.
func TestACorruptCaptureIsListedButNotParsed(t *testing.T) {
	s := historyFixture(t, map[string]string{
		"2026-12-20.json": `{"platforms":`, "2026-12-21.json": capture,
	})
	h, err := s.FleetHistory("w")
	if err != nil {
		t.Fatalf("a corrupt capture failed the whole read: %v", err)
	}
	if len(h.Dates) != 2 {
		t.Errorf("dates = %v, want both listed", h.Dates)
	}
	if len(h.Captures) != 1 || h.Captures[0].Date != "2026-12-21" {
		t.Errorf("captures = %+v, want only the readable one", h.Captures)
	}
}

// The date comes from the FILENAME. A body claiming another day must not move a
// point on the trend's x-axis.
func TestTheFilenameIsTheDate(t *testing.T) {
	s := historyFixture(t, map[string]string{
		"2026-12-21.json": `{"date":"1999-01-01","platforms":{"linux":{"totals":{"endpoints":1}}}}`,
	})
	h, _ := s.FleetHistory("w")
	if h.Captures[0].Date != "2026-12-21" {
		t.Errorf("date = %s, want the filename's", h.Captures[0].Date)
	}
}

// Anything that is not a real calendar day is not a point on a trend.
func TestNonDateFilesAreIgnored(t *testing.T) {
	s := historyFixture(t, map[string]string{
		"2026-12-21.json": capture, "latest.json": capture, "2026-02-31.json": capture,
	})
	h, _ := s.FleetHistory("w")
	if len(h.Dates) != 1 || h.Dates[0] != "2026-12-21" {
		t.Errorf("dates = %v, want only the real day", h.Dates)
	}
}

// The family rollup is what answers "what do our customers run" in rows a
// person can hold; `distribution` spends 135 rows on the same question.
func TestFleetHistoryCarriesTheFamilyRollup(t *testing.T) {
	s := historyFixture(t, map[string]string{
		"2026-12-21.json": `{"platforms":{"linux":{"totals":{"endpoints":2432},
		  "family":[{"value":"Ubuntu","endpoints":1440,"orgs":119,"alive":1393}]}}}`,
	})
	h, _ := s.FleetHistory("w")
	fam := h.Captures[0].Linux.Family
	if len(fam) != 1 || fam[0].Value != "Ubuntu" || fam[0].Endpoints != 1440 {
		t.Errorf("family = %+v", fam)
	}
}
