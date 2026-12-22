package store

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The release file is hand-edited, so the first thing to pin is that reading and
// rewriting one does not change it. Phases are the only multi-line key in the
// format and the parser is hand-written, which is exactly the combination that
// has lost data here twice before.
func TestPhases_roundTripIsByteIdentical(t *testing.T) {
	for name, body := range map[string]string{
		"without phases": `---
product: build-box
version: 2026.11
status: planned
date: 2026-11-13
---

Notes.
`,
		"with phases": `---
product: build-box
version: 2026.11
status: planned
date: 2026-11-13
phases:
  - name: P1 correctness
    tickets: [165, 164, 166, 167, 168]
  - name: P2 size
    tickets: [169]
  - name: P3 security
    tickets: [170, 171]
---

Notes.
`,
	} {
		t.Run(name, func(t *testing.T) {
			r := parseRelease([]byte(body))
			path := t.TempDir() + "/r.md"
			if err := writeRelease(path, r); err != nil {
				t.Fatalf("writeRelease: %v", err)
			}
			out, _ := os.ReadFile(path)
			if string(out) != body {
				t.Errorf("round trip changed the file.\n--- before ---\n%s\n--- after ---\n%s", body, out)
			}
		})
	}
}

// Absence must not read as a deliberate value: a release with no `phases:` key
// has no plan, which is not the same as a plan containing nothing.
func TestPhases_absenceIsNotAnEmptyPlan(t *testing.T) {
	r := parseRelease([]byte("---\nproduct: p\nversion: 1\nstatus: planned\n---\n\nx\n"))
	if r.Phases != nil {
		t.Fatalf("expected nil phases for a file without the key, got %#v", r.Phases)
	}
	if views := phaseViews(r, map[string]ReleaseTicket{}, map[string][]string{}, map[string]int{}, func(string) bool { return false }, noRes); views != nil {
		t.Fatalf("no plan must produce no phase groups, got %#v", views)
	}
}

// Both orders are the data: the order of the phases, and the order inside each
// one. Re-sorting either would throw away the only thing the field records.
func TestPhases_bothOrdersSurvive(t *testing.T) {
	r := parseRelease([]byte(`---
product: p
version: 1
status: planned
phases:
  - name: P1 correctness
    tickets: [165, 164, 166]
  - name: P2 size
    tickets: [169]
---

x
`))
	if len(r.Phases) != 2 || r.Phases[0].Name != "P1 correctness" || r.Phases[1].Name != "P2 size" {
		t.Fatalf("phase order lost: %#v", r.Phases)
	}
	if got := r.Phases[0].Tickets; !reflect.DeepEqual(got, []string{"165", "164", "166"}) {
		t.Fatalf("within-phase order lost: %#v", got)
	}
}

// A hand-edited file is allowed to be sloppy, and a malformed plan must not take
// the release's other fields down with it.
func TestPhases_malformedBlockKeepsTheRestOfTheFile(t *testing.T) {
	r := parseRelease([]byte(`---
product: build-box
version: 2026.11
status: released
phases:
  - P1 correctness
    tickets: [#165, 164]
  - name: P2
  something: else
commit: abc1234
tag: v1
---

x
`))
	if r.Commit != "abc1234" || r.Tag != "v1" {
		t.Fatalf("keys after a malformed phase block were swallowed: commit=%q tag=%q", r.Commit, r.Tag)
	}
	if len(r.Phases) != 2 {
		t.Fatalf("expected the two readable phases, got %#v", r.Phases)
	}
	// "- P1 correctness" without `name:` means one thing only, so it is read.
	if r.Phases[0].Name != "P1 correctness" {
		t.Errorf("abbreviated phase name not read: %q", r.Phases[0].Name)
	}
	// "#165" is what a human writes; it must land as the id the board uses.
	if !reflect.DeepEqual(r.Phases[0].Tickets, []string{"165", "164"}) {
		t.Errorf("ticket refs not normalised: %#v", r.Phases[0].Tickets)
	}
}

func TestPhases_validation(t *testing.T) {
	cases := map[string][]Phase{
		"empty name":           {{Name: "  ", Tickets: []string{"1"}}},
		"duplicate phase name": {{Name: "P1"}, {Name: "P1"}},
		"ticket in two phases": {{Name: "P1", Tickets: []string{"164"}}, {Name: "P2", Tickets: []string{"164"}}},
		"not a ticket id":      {{Name: "P1", Tickets: []string{"the build one"}}},
		"newline in name":      {{Name: "P1\nstatus: released", Tickets: []string{"1"}}},
	}
	for name, ps := range cases {
		if err := validatePhases(ps); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
	// The real plan must pass.
	ok := []Phase{
		{Name: "P1 correctness", Tickets: []string{"165", "164", "166", "167", "168"}},
		{Name: "P2 size", Tickets: []string{"169"}},
		{Name: "P3 security", Tickets: []string{"#170", " 171 "}},
	}
	if err := validatePhases(ok); err != nil {
		t.Fatalf("the real plan was rejected: %v", err)
	}
}

// A phase orders the scope; it never defines it. The scope is the ticket's own
// `releases:` field, so a phase naming anything else is a disagreement to show,
// not a membership to grant.
func TestPhases_outOfScopeIsFlaggedNotAdmitted(t *testing.T) {
	r := Release{Product: "p", Version: "1", Phases: []Phase{
		{Name: "P1", Tickets: []string{"164", "999"}},
	}}
	scope := map[string]ReleaseTicket{
		scopeKey("f", "164"): {ID: "164", Feature: "f", Title: "in scope", Stage: "done"},
		scopeKey("f", "165"): {ID: "165", Feature: "f", Title: "forgotten by the plan", Stage: "todo"},
	}
	byID := map[string][]string{"164": {scopeKey("f", "164")}, "165": {scopeKey("f", "165")}}
	views := phaseViews(r, scope, byID, map[string]int{}, func(stage string) bool { return stage == "done" }, noRes)
	if len(views) != 2 {
		t.Fatalf("expected P1 plus the unphased group, got %d: %#v", len(views), views)
	}
	p1 := views[0]
	if p1.Total != 1 || p1.Done != 1 {
		t.Errorf("out-of-scope row must not count: total=%d done=%d", p1.Total, p1.Done)
	}
	ghost := p1.Tickets[1]
	if ghost.Scope != ScopeNotInScope {
		t.Errorf("expected %q, got %q", ScopeNotInScope, ghost.Scope)
	}
	if ghost.Title != "" {
		t.Errorf("a bare id is ambiguous across the workspace; it must not be resolved: %q", ghost.Title)
	}
	// Anything the plan forgot becomes MORE visible, not less.
	un := views[1]
	if !un.Unphased || len(un.Tickets) != 1 || un.Tickets[0].ID != "165" {
		t.Errorf("in-scope ticket missing from the plan was not surfaced: %#v", un)
	}
	if un.Total != 1 || un.Done != 0 {
		t.Errorf("unphased progress wrong: total=%d done=%d", un.Total, un.Done)
	}
}

// An unset priority is not "medium". The board defaults a NEW ticket to medium,
// so an empty field means the file carries none at all, and showing it as
// medium would invent a judgement nobody made.
func TestPriority_unsetSortsLastAndIsNotMedium(t *testing.T) {
	if priorityRank("") <= priorityRank("low") {
		t.Fatal("unset priority must sort after low")
	}
	if priorityRank("") == priorityRank("medium") {
		t.Fatal("unset priority must not rank as medium")
	}
	if priorityRank("critical") >= priorityRank("high") {
		t.Fatal("critical must outrank high")
	}
	ts := []ReleaseTicket{
		{ID: "03", Priority: ""},
		{ID: "02", Priority: "low"},
		{ID: "01", Priority: "high"},
		{ID: "05", Priority: "medium"},
		{ID: "04", Priority: "critical"},
	}
	sortReleaseTickets(ts, map[string]int{})
	var got []string
	for _, x := range ts {
		got = append(got, x.ID)
	}
	if !reflect.DeepEqual(got, []string{"04", "01", "05", "02", "03"}) {
		t.Fatalf("severity order wrong: %v", got)
	}
}

// End to end over a real store: the plan's order reaches the view, and severity
// orders the feature grouping.
func TestReleasesView_carriesPriorityAndPhases(t *testing.T) {
	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{{ID: "build-box", Label: "build-box"}})
	s.CreateRelease("w", Release{Product: "build-box", Version: "2026.11", Status: "planned", Date: "2026-11-13"})

	f, _ := s.CreateFeature("w", "Build machine", "", "tester")
	rels := []string{"build-box@2026.11"}
	ids := map[string]string{}
	for _, spec := range []struct{ title, priority string }{
		{"correctness A", "medium"}, // created first, lower severity
		{"security J", "high"},
	} {
		tk, err := s.Create(f.Slug, spec.title, "ready-for-agent", spec.priority, "tester")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if _, err := s.Update(f.Slug, tk.ID, tk.Version, Patch{Releases: &rels}); err != nil {
			t.Fatalf("Update: %v", err)
		}
		ids[spec.title] = tk.ID
	}
	low, high := ids["correctness A"], ids["security J"]

	views, _ := s.ReleasesView("w")
	if len(views) != 1 {
		t.Fatalf("expected one release, got %d", len(views))
	}
	// No plan yet: grouped by feature, severity first.
	if views[0].Phases != nil {
		t.Errorf("a release with no plan must report no phases, got %#v", views[0].Phases)
	}
	got := views[0].Features[0].Tickets
	if got[0].ID != high {
		t.Errorf("feature group not severity-ordered: %#v", got)
	}
	if got[0].Priority != "high" || got[0].Status != "ready-for-agent" {
		t.Errorf("priority/status not carried onto the row: %+v", got[0])
	}

	// Now record a plan that deliberately puts the HIGH-severity ticket last —
	// the whole point of the field, and the case that made F11 necessary.
	plan := []Phase{
		{Name: "P1 correctness", Tickets: []string{low}},
		{Name: "P3 security", Tickets: []string{high}},
	}
	if _, err := s.UpdateRelease("w", "build-box", "2026.11", ReleasePatch{Phases: &plan}); err != nil {
		t.Fatalf("UpdateRelease: %v", err)
	}
	views, _ = s.ReleasesView("w")
	ph := views[0].Phases
	if len(ph) != 2 {
		t.Fatalf("expected two phases, got %#v", ph)
	}
	if ph[0].Name != "P1 correctness" || ph[0].Tickets[0].ID != low {
		t.Errorf("phase 1 wrong: %#v", ph[0])
	}
	if ph[1].Name != "P3 security" || ph[1].Tickets[0].ID != high {
		t.Errorf("the plan's order must survive severity: %#v", ph[1])
	}
	if ph[0].Total != 1 || ph[0].Done != 0 {
		t.Errorf("per-phase progress wrong: %+v", ph[0])
	}
	// Feature grouping is still there for every client that ignores phases.
	if len(views[0].Features) != 1 || views[0].Total != 2 {
		t.Errorf("feature grouping or scope count changed: %+v", views[0])
	}

	// An empty list is how "no plan" is said deliberately, and it must remove
	// the key rather than leave an empty block behind.
	none := []Phase{}
	s.UpdateRelease("w", "build-box", "2026.11", ReleasePatch{Phases: &none})
	path, _ := s.releaseFile("w", "build-box", "2026.11")
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "phases:") {
		t.Errorf("clearing the plan left the key behind:\n%s", data)
	}
}

// A bare id is unique only within a feature. Two features in one release can
// each hold a #01, and the first version of this indexed the scope by id alone:
// the second ticket vanished from the page entirely — not in a phase, not in
// "unphased", not anywhere. A plan must never be able to hide scope.
func TestPhases_sameIdInTwoFeatures(t *testing.T) {
	r := Release{Product: "p", Version: "1", Phases: []Phase{
		{Name: "P1", Tickets: []string{"01", "02"}},
	}}
	scope := map[string]ReleaseTicket{
		scopeKey("alpha", "01"): {ID: "01", Feature: "alpha", Title: "alpha one", Stage: "todo"},
		scopeKey("beta", "01"):  {ID: "01", Feature: "beta", Title: "beta one", Stage: "todo"},
		scopeKey("beta", "02"):  {ID: "02", Feature: "beta", Title: "beta two", Stage: "done"},
	}
	byID := map[string][]string{
		"01": {scopeKey("alpha", "01"), scopeKey("beta", "01")},
		"02": {scopeKey("beta", "02")},
	}
	views := phaseViews(r, scope, byID, map[string]int{}, func(stage string) bool { return stage == "done" }, noRes)
	if len(views) != 2 {
		t.Fatalf("expected P1 plus the unphased group, got %#v", views)
	}
	// #01 matches two tickets, so it is called ambiguous rather than guessed at.
	if got := views[0].Tickets[0]; got.Scope != ScopeAmbiguous {
		t.Errorf("expected %q for an id two tickets answer to, got %q", ScopeAmbiguous, got.Scope)
	}
	if views[0].Total != 1 || views[0].Done != 1 {
		t.Errorf("only the resolved ticket counts: %+v", views[0])
	}
	// Both #01s are still ON THE PAGE, under unphased. Neither may disappear.
	un := views[1]
	if !un.Unphased || len(un.Tickets) != 2 {
		t.Fatalf("both same-numbered tickets must survive: %#v", un)
	}
	seen := map[string]bool{}
	for _, row := range un.Tickets {
		seen[row.Feature] = true
	}
	if !seen["alpha"] || !seen["beta"] {
		t.Errorf("a same-numbered ticket was dropped: %#v", un.Tickets)
	}
}

// A hand-edited file bypasses validatePhases, so the reader must survive what
// the writer refuses: the same stray id twice, and a repeated phase name.
func TestPhases_handEditedDuplicatesDoNotRepeat(t *testing.T) {
	r := Release{Product: "p", Version: "1", Phases: []Phase{
		{Name: "P1", Tickets: []string{"999", "999"}},
		{Name: "P1", Tickets: []string{"999"}},
	}}
	views := phaseViews(r, map[string]ReleaseTicket{}, map[string][]string{}, map[string]int{},
		func(string) bool { return false }, noRes)
	n := 0
	for _, v := range views {
		n += len(v.Tickets)
	}
	if n != 1 {
		t.Errorf("a stray id must be reported once, not %d times", n)
	}
}

// A phase name that would break the FILE is refused at the door: `---` ends the
// frontmatter on the next read, and a quoted name comes back shorter.
func TestPhases_namesThatWouldBreakTheFile(t *testing.T) {
	for _, bad := range []string{"P1 --- done", `"P1"`, "'P1'"} {
		if err := validatePhases([]Phase{{Name: bad, Tickets: []string{"1"}}}); err == nil {
			t.Errorf("expected rejection of phase name %q", bad)
		}
	}
}

// A release page that says "nothing blocks Done" because a file could not be
// read is the lie this field prevents: an unreadable sidecar makes the counts
// UNKNOWN, never zero. Raised by the reviewer on 0767263.
func TestReleasesView_unreadableFindingsAreUnknownNotClean(t *testing.T) {
	root := t.TempDir()
	slug := "feat"
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".scratch", ".releases"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".scratch", ".releases", "p@1.0.md"),
		[]byte("---\nproduct: p\nversion: 1.0\nstatus: planned\n---\n\nx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := New([]Root{{Name: "ws", Path: root}})
	tk, err := st.Create(slug, "a ticket", "ready-for-agent", "high", "tester")
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := st.GetTicket(slug, tk.ID)
	rels := []string{"p@1.0"}
	if _, err := st.Update(slug, tk.ID, cur.Version, Patch{Releases: &rels}); err != nil {
		t.Fatal(err)
	}
	// A sidecar that exists and cannot be parsed.
	path, _ := st.findingsPath(slug, tk.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{ not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	views, err := st.ReleasesView("ws")
	if err != nil {
		t.Fatal(err)
	}
	var row ReleaseTicket
	for _, v := range views {
		for _, f := range v.Features {
			for _, r := range f.Tickets {
				row = r
			}
		}
	}
	if !row.FindingsUnknown {
		t.Fatalf("an unreadable sidecar must mark the row unknown: %+v", row)
	}
	if row.OpenFindings != 0 || row.BlockingOpen != 0 {
		t.Fatalf("unknown counts must not be invented: %+v", row)
	}
}

// noRes is a resolver for tests that use no resolution columns.
func noRes(string) string { return "" }
