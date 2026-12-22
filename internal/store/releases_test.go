package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProducts_setAndValidate(t *testing.T) {
	s, _ := newTestStore(t)
	if ps, _ := s.Products("w"); len(ps) != 0 {
		t.Fatalf("expected empty product list, got %+v", ps)
	}
	_, err := s.SetProducts("w", []Product{{ID: "agent-3.x", Label: "agent-3.x"}, {ID: "agent-4.x", Label: "agent-4.x"}})
	if err != nil {
		t.Fatalf("SetProducts: %v", err)
	}
	if !s.validProduct("w", "agent-3.x") || s.validProduct("w", "nope") {
		t.Fatal("validProduct disagrees with stored products")
	}
	if _, err := s.SetProducts("w", []Product{{ID: "Bad Id", Label: "x"}}); err == nil {
		t.Fatal("expected rejection of malformed product id")
	}
}

func TestRelease_createRules(t *testing.T) {
	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{{ID: "agent-3.x", Label: "agent-3.x"}})

	// unknown product line rejected
	if _, err := s.CreateRelease("w", Release{Product: "ghost", Version: "1.0", Status: "planned"}); err == nil {
		t.Fatal("expected rejection for unknown product line")
	}
	// valid create
	if _, err := s.CreateRelease("w", Release{Product: "agent-3.x", Version: "3.2.0.5", Status: "released", Date: "2026-09-10"}); err != nil {
		t.Fatalf("CreateRelease: %v", err)
	}
	// duplicate PK rejected
	if _, err := s.CreateRelease("w", Release{Product: "agent-3.x", Version: "3.2.0.5", Status: "planned"}); err == nil {
		t.Fatal("expected rejection for duplicate (product,version)")
	}
	// bad status rejected
	if _, err := s.CreateRelease("w", Release{Product: "agent-3.x", Version: "3.2.0.6", Status: "shipped"}); err == nil {
		t.Fatal("expected rejection for invalid status")
	}
}

func TestReleasesView_joinAndAlso(t *testing.T) {
	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{{ID: "agent-3.x", Label: "agent-3.x"}, {ID: "agent-4.x", Label: "agent-4.x"}})
	s.CreateRelease("w", Release{Product: "agent-3.x", Version: "3.2.0.5", Status: "released", Date: "2026-09-10"})
	s.CreateRelease("w", Release{Product: "agent-4.x", Version: "4.1.0.2", Status: "planned", Date: "2026-09-20"})

	f, _ := s.CreateFeature("w", "Heartbeat perf", "", "tester")
	tk, _ := s.Create(f.Slug, "proc scan", "needs-triage", "high", "tester")
	done := "done"
	// ship it in BOTH lines + mark done
	rels := []string{"agent-3.x@3.2.0.5", "agent-4.x@4.1.0.2"}
	if _, err := s.Update(f.Slug, tk.ID, tk.Version, Patch{Releases: &rels, Stage: &done}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	views, err := s.ReleasesView("w")
	if err != nil {
		t.Fatalf("ReleasesView: %v", err)
	}
	byKey := map[string]ReleaseView{}
	for _, v := range views {
		byKey[v.Product+"@"+v.Version] = v
	}
	v3 := byKey["agent-3.x@3.2.0.5"]
	if v3.Total != 1 || v3.Done != 1 {
		t.Fatalf("3.x release: want 1/1 done, got %d/%d", v3.Done, v3.Total)
	}
	if len(v3.Features) != 1 || v3.Features[0].Name != "Heartbeat perf" {
		t.Fatalf("3.x release features wrong: %+v", v3.Features)
	}
	also := v3.Features[0].Tickets[0].Also
	if len(also) != 1 || also[0] != "agent-4.x@4.1.0.2" {
		t.Fatalf("cross-line 'also' wrong: %+v", also)
	}

	// delete the 4.x release → the ticket's key is stripped, 3.x 'also' becomes empty
	if err := s.DeleteRelease("w", "agent-4.x", "4.1.0.2"); err != nil {
		t.Fatalf("DeleteRelease: %v", err)
	}
	after, _ := s.GetTicket(f.Slug, tk.ID)
	if contains(after.Releases, "agent-4.x@4.1.0.2") {
		t.Fatal("deleting a release did not strip its key from the ticket")
	}
	views, _ = s.ReleasesView("w")
	for _, v := range views {
		if v.Product == "agent-3.x" && len(v.Features) == 1 && len(v.Features[0].Tickets[0].Also) != 0 {
			t.Fatalf("stale 'also' after delete: %+v", v.Features[0].Tickets[0].Also)
		}
	}
}

// The page reads top to bottom as a timeline: the plan first, then what shipped,
// newest first. The next version used to land in the LAST row because it has no
// date yet and an empty date sank — which is the one thing the ordering must not do.
func TestReleasesOrderPutsThePlanOnTop(t *testing.T) {
	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{{ID: "agent-3.x", Label: "agent-3.x"}, {ID: "agent-4.x", Label: "agent-4.x"}})

	for _, r := range []Release{
		{Product: "agent-3.x", Version: "3.2.0.9", Status: StatusReleased, Date: "2026-09-15"},
		{Product: "agent-3.x", Version: "3.2.0.10", Status: StatusReleased, Date: "2026-09-16"},
		{Product: "agent-3.x", Version: "3.3.0.6", Status: StatusPlanned},
		{Product: "agent-3.x", Version: "3.3.0.7", Status: StatusPlanned},
		{Product: "agent-4.x", Version: "4.1.0.2", Status: StatusPlanned},
		// a plan whose provisional date has already passed is still a plan
		{Product: "agent-4.x", Version: "4.1.0.3", Status: StatusPlanned, Date: "2026-01-01"},
	} {
		if _, err := s.CreateRelease("w", r); err != nil {
			t.Fatalf("CreateRelease %s: %v", r.Key(), err)
		}
	}

	got, err := s.Releases("w")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"agent-4.x@4.1.0.3", // dated plan first within the unreleased group
		"agent-3.x@3.3.0.7", // then undated, per line, version descending
		"agent-3.x@3.3.0.6",
		"agent-4.x@4.1.0.2",
		"agent-3.x@3.2.0.10", // then shipped, newest date first
		"agent-3.x@3.2.0.9",
	}
	for i, k := range want {
		if i >= len(got) {
			t.Fatalf("row %d missing, want %s", i, k)
		}
		if got[i].Key() != k {
			t.Fatalf("row %d = %s, want %s\nfull order: %s", i, got[i].Key(), k, keysOf(got))
		}
	}

	// The view is built from this list and must not reorder it.
	views, verr := s.ReleasesView("w")
	if verr != nil {
		t.Fatal(verr)
	}
	for i := range views {
		if views[i].Product+"@"+views[i].Version != want[i] {
			t.Fatalf("ReleasesView row %d = %s@%s, want %s — the view reordered the list",
				i, views[i].Product, views[i].Version, want[i])
		}
	}
}

func keysOf(rs []Release) string {
	out := ""
	for _, r := range rs {
		out += r.Key() + " "
	}
	return out
}

// A string compare is wrong for exactly the versions this project ships.
func TestCompareVersionsIsNumericPerSegment(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"3.2.0.10", "3.2.0.9", 1}, // the one a string compare gets backwards
		{"3.2.0.9", "3.2.0.10", -1},
		{"3.3.0.1", "3.2.0.12", 1},
		{"1.0", "1.0", 0},
		{"1.0.1", "1.0", 1},
		{"1.2", "1.10", -1},
	}
	for _, c := range cases {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// A retired version is history, not a plan: it is accepted, and it sorts
// with the shipped group, below every open plan — never at the top where the
// page puts "what is next".
func TestReleaseRetiredIsAcceptedAndSortsWithHistory(t *testing.T) {
	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{{ID: "sensor-3.x", Label: "sensor-3.x"}})
	for _, r := range []Release{
		{Product: "sensor-3.x", Version: "3.3.0.5", Status: "planned", Date: "2026-11-16"},
		{Product: "sensor-3.x", Version: "3.3.0.4", Status: "retired", Date: "2026-11-14"},
		{Product: "sensor-3.x", Version: "3.3.0.2", Status: "released", Date: "2026-11-01"},
	} {
		if _, err := s.CreateRelease("w", r); err != nil {
			t.Fatalf("CreateRelease %s: %v", r.Version, err)
		}
	}
	views, err := s.ReleasesView("w")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range views {
		got = append(got, v.Version+":"+v.Status)
	}
	want := []string{"3.3.0.5:planned", "3.3.0.4:retired", "3.3.0.2:released"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

// A release record has to answer "when was this last worked on", which `date:`
// (the ship or target date) does not. Tickets and features have carried
// `updated:` since the board existed; releases were the only record type
// without it, which is why "which of these have I already revisited" could not
// be answered. See Release.Updated.
func TestReleaseUpdatedIsStampedOnEveryWrite(t *testing.T) {
	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{{ID: "agent-3.x", Label: "agent-3.x"}})

	// Stubbed rather than compared against today, so the assertion is exact and
	// the test cannot pass by accident on the day it is written.
	orig := now
	defer func() { now = orig }()

	now = func() string { return "2026-03-04" }
	r, err := s.CreateRelease("w", Release{Product: "agent-3.x", Version: "3.2.0.5",
		Status: "released", Date: "2026-09-10"})
	if err != nil {
		t.Fatalf("CreateRelease: %v", err)
	}
	if r.Updated != "2026-03-04" {
		t.Fatalf("create did not stamp updated: got %q", r.Updated)
	}
	// The stamp has to reach the FILE, not just the returned value — the file is
	// the record, and it is what the next read and the backup see.
	path, _ := s.releaseFile("w", "agent-3.x", "3.2.0.5")
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "updated: 2026-03-04\n") {
		t.Fatalf("updated: missing from the file:\n%s", raw)
	}
	// The ship date is NOT the last-changed date. Nothing may conflate them.
	if !strings.Contains(string(raw), "date: 2026-09-10\n") {
		t.Fatalf("the ship date was disturbed:\n%s", raw)
	}

	// An edit that says nothing about the date still re-stamps: the record
	// changed, so the record's own timestamp moves.
	now = func() string { return "2026-03-09" }
	notes := "revisited the support claims"
	r2, err := s.UpdateRelease("w", "agent-3.x", "3.2.0.5", ReleasePatch{Notes: &notes})
	if err != nil {
		t.Fatalf("UpdateRelease: %v", err)
	}
	if r2.Updated != "2026-03-09" {
		t.Fatalf("patch did not re-stamp updated: got %q", r2.Updated)
	}
	if r2.Date != "2026-09-10" {
		t.Fatalf("patch moved the ship date: got %q", r2.Date)
	}
}

// Every release file written before `updated:` existed has no such key, and 28
// live records on the example board are in that state. Absence must stay
// absence: the serializer may not invent the key, or the round-trip audit
// reports value loss on every one of them.
func TestReleaseWithoutUpdatedRoundTripsByteIdentically(t *testing.T) {
	legacy := "---\n" +
		"product: agent-3.x\n" +
		"version: 3.3.0.6\n" +
		"status: released\n" +
		"date: 2026-11-12\n" +
		"commit: a92e6e5\n" +
		"---\n\nShipped.\n"

	first := parseRelease([]byte(legacy))
	if first.Updated != "" {
		t.Fatalf("a file with no updated: key parsed as %q — absence must not become a date", first.Updated)
	}
	// Mtime is a property of the FILE, so parsing bytes must not invent one.
	// The audit compares parsed values, and a non-zero mtime here would make
	// every real record look like it had lost a value.
	if first.Mtime != 0 {
		t.Fatalf("parseRelease set Mtime to %d from bytes alone", first.Mtime)
	}

	path := filepath.Join(t.TempDir(), "agent-3.x@3.3.0.6.md")
	if err := writeRelease(path, first); err != nil {
		t.Fatalf("writeRelease: %v", err)
	}
	rewritten, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(rewritten) != legacy {
		t.Fatalf("round trip changed the bytes:\n--- before ---\n%s\n--- after ---\n%s", legacy, rewritten)
	}

	// And a file that DOES carry the key keeps it, through the same path.
	withKey := strings.Replace(legacy, "date: 2026-11-12\n", "date: 2026-11-12\nupdated: 2026-11-18\n", 1)
	got := parseRelease([]byte(withKey))
	if got.Updated != "2026-11-18" {
		t.Fatalf("updated: not parsed: got %q", got.Updated)
	}
	p2 := filepath.Join(t.TempDir(), "withkey.md")
	if err := writeRelease(p2, got); err != nil {
		t.Fatalf("writeRelease: %v", err)
	}
	back, _ := os.ReadFile(p2)
	if string(back) != withKey {
		t.Fatalf("round trip changed the bytes:\n--- before ---\n%s\n--- after ---\n%s", withKey, back)
	}
}

// writeRelease must NOT stamp. It is the pure serializer, and the round-trip
// audit re-serializes all 28 live records through it to prove nothing is lost —
// a stamp in there would add a key the original never had and report value loss
// on every file. See touch().
func TestWriteReleaseDoesNotStampOnItsOwn(t *testing.T) {
	orig := now
	defer func() { now = orig }()
	now = func() string { return "2026-03-04" }

	r := Release{Product: "agent-3.x", Version: "3.3.0.6", Status: "released", Date: "2026-11-12"}
	path := filepath.Join(t.TempDir(), "r.md")
	if err := writeRelease(path, r); err != nil {
		t.Fatalf("writeRelease: %v", err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "updated:") {
		t.Fatalf("the serializer stamped a date by itself:\n%s", raw)
	}
}

// The file's own timestamp, for the records that predate `updated:`. It comes
// from the scan, never from the bytes, and is the weaker of the two facts the
// page shows.
func TestReleasesScanCarriesTheFileMtime(t *testing.T) {
	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{{ID: "agent-3.x", Label: "agent-3.x"}})
	if _, err := s.CreateRelease("w", Release{Product: "agent-3.x", Version: "3.2.0.5",
		Status: "released", Date: "2026-09-10"}); err != nil {
		t.Fatalf("CreateRelease: %v", err)
	}
	rs, err := s.Releases("w")
	if err != nil || len(rs) != 1 {
		t.Fatalf("Releases: %v (%d)", err, len(rs))
	}
	if rs[0].Mtime == 0 {
		t.Fatal("Releases() did not carry the file mtime")
	}
}
