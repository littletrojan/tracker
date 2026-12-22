package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// ccRecordFile writes one commit-review record the way the worker does.
func ccRecordFile(t *testing.T, dir, sha, ws, id string, findings []map[string]any, gate string) {
	t.Helper()
	rec := map[string]any{
		"schema": "commit-review/1", "sha": sha, "repo": "demo", "workspace": ws,
		"ticket":  map[string]any{"id": id, "feature_ref": nil, "workspace": ws},
		"outcome": "reviewed", "gate_would_be": gate,
		"review": map[string]any{"verdict": "needs_changes", "summary": "x", "findings": findings},
	}
	b, _ := json.MarshalIndent(rec, "", " ")
	if err := os.WriteFile(filepath.Join(dir, sha+".json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// The import brings the reviewer's own history onto the board. It must report
// before it writes, write the same thing twice without doubling it, and never
// guess which feature a bare ticket id belongs to.
func TestImport_dryRunWritesNothingThenAppliesIdempotently(t *testing.T) {
	st, slug, id := findingsFixture(t)
	recs := t.TempDir()
	ccRecordFile(t, recs, "aaaaaaa1111", "ws", id, []map[string]any{
		{"severity": "major", "confidence": "high", "category": "correctness",
			"file": "a.c", "line": 7, "issue": "a blocking problem", "suggestion": "fix it"},
		{"severity": "nit", "confidence": "low", "category": "style",
			"file": "a.c", "line": 9, "issue": "a nit"},
	}, "fail")
	// A record for a board that is not loaded must be skipped quietly, not
	// reported as a problem: the reviewer covers every repo on the machine.
	ccRecordFile(t, recs, "bbbbbbb2222", "someone-else", "99", nil, "pass")

	rep, err := st.ImportReviewRecords(recs, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Scanned != 2 || rep.Imported != 1 || rep.Skipped != 1 {
		t.Fatalf("scanned=%d imported=%d skipped=%d, want 2/1/1", rep.Scanned, rep.Imported, rep.Skipped)
	}
	if len(rep.Problems) != 0 {
		t.Fatalf("a record for another board is not a problem: %v", rep.Problems)
	}
	if len(rep.Tickets) != 1 || rep.Tickets[0].Findings != 2 || rep.Tickets[0].GateDerived != "fail" {
		t.Fatalf("report row = %+v", rep.Tickets)
	}
	if path, _ := st.findingsPath(slug, id); func() bool { _, err := os.Stat(path); return err == nil }() {
		t.Fatal("a dry run wrote the sidecar")
	}

	if _, err := st.ImportReviewRecords(recs, true); err != nil {
		t.Fatal(err)
	}
	fs, _ := st.Findings(slug, id)
	if len(fs.Findings) != 2 || len(fs.Reviews) != 1 {
		t.Fatalf("after apply: %d findings, %d reviews; want 2/1", len(fs.Findings), len(fs.Reviews))
	}
	// The reviewer's vocabulary is mapped exactly once, the same way the poster
	// maps it: major -> high at 0.9, nit -> low at 0.3.
	if fs.Findings[0].Severity != "high" || fs.Findings[0].Confidence != 0.9 {
		t.Fatalf("mapping: %+v", fs.Findings[0])
	}
	if fs.OpenBlocking() != 1 {
		t.Fatalf("open blocking = %d, want 1", fs.OpenBlocking())
	}

	if _, err := st.ImportReviewRecords(recs, true); err != nil {
		t.Fatal(err)
	}
	fs, _ = st.Findings(slug, id)
	if len(fs.Findings) != 2 || len(fs.Reviews) != 1 {
		t.Fatalf("re-import doubled the records: %d findings, %d reviews", len(fs.Findings), len(fs.Reviews))
	}
}

// The gate migration reports before it switches, and never invents a gate for a
// ticket nobody reviewed.
func TestGateMigration_reportsBeforeItSwitches(t *testing.T) {
	st, slug, id := findingsFixture(t)
	recs := t.TempDir()
	ccRecordFile(t, recs, "ccccccc3333", "ws", id, []map[string]any{
		{"severity": "critical", "confidence": "high", "category": "security",
			"file": "a.c", "line": 1, "issue": "a serious one"},
	}, "fail")
	if _, err := st.ImportReviewRecords(recs, true); err != nil {
		t.Fatal(err)
	}

	changes, err := st.GateMigration("", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Stored != "" || changes[0].Derived != "fail" {
		t.Fatalf("changes = %+v, want one (none -> fail)", changes)
	}
	tk, _ := st.GetTicket(slug, id)
	if gateState(tk, "code-review") != "" {
		t.Fatal("a report must not write the gate")
	}

	if _, err := st.GateMigration("", true, false); err != nil {
		t.Fatal(err)
	}
	tk, _ = st.GetTicket(slug, id)
	if gateState(tk, "code-review") != "fail" {
		t.Fatalf("gate = %q after applying, want fail", gateState(tk, "code-review"))
	}
	// Applied twice, nothing left to change.
	changes, _ = st.GateMigration("", false, false)
	if len(changes) != 0 {
		t.Fatalf("still reporting changes after applying: %+v", changes)
	}
}

// Importing history onto work that ALREADY SHIPPED is the example #48 case:
// its blocking finding was fixed six weeks earlier, the imported record knew
// nothing about that, and "no fix recorded = open" turned into a failing gate
// on code customers were already running.
//
// The finding still imports, still reads open and still counts as blocking —
// inferring a fix from "the ticket looks finished" is the fabrication the gate
// rules forbid. What changes is that the run SAYS so, and the bulk gate write
// is held until a human has looked.
func TestImport_findingsOnShippedWorkAreFlaggedAndTheGateIsHeld(t *testing.T) {
	st, slug, id := findingsFixture(t)
	root := st.roots[0].Path

	// The ticket ships in a released release — the signal that caught #48,
	// whose own stage (migrate4x) is neither terminal nor complete.
	if err := os.MkdirAll(filepath.Join(root, ".scratch", ".releases"), 0o755); err != nil {
		t.Fatal(err)
	}
	rel := "---\nproduct: thing\nversion: 1.0.0\nstatus: released\ndate: 2026-10-01\n---\n\nShipped.\n"
	if err := os.WriteFile(filepath.Join(root, ".scratch", ".releases", "thing@1.0.0.md"), []byte(rel), 0o644); err != nil {
		t.Fatal(err)
	}
	cur, _ := st.GetTicket(slug, id)
	rels := []string{"thing@1.0.0"}
	if _, err := st.Update(slug, id, cur.Version, Patch{Releases: &rels}); err != nil {
		t.Fatal(err)
	}

	recs := t.TempDir()
	ccRecordFile(t, recs, "ddddddd4444", "ws", id, []map[string]any{
		{"severity": "major", "confidence": "high", "category": "correctness",
			"file": "a.c", "line": 1, "issue": "fixed long ago, but nobody recorded it"},
	}, "fail")

	rep, err := st.ImportReviewRecords(recs, true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.OnShipped != 1 || len(rep.Tickets) != 1 || !rep.Tickets[0].Shipped {
		t.Fatalf("the import did not flag shipped work: onShipped=%d tickets=%+v", rep.OnShipped, rep.Tickets)
	}
	// Still open, still blocking: the default does not change.
	fs, _ := st.Findings(slug, id)
	if fs.OpenBlocking() != 1 || fs.DerivedGate() != "fail" {
		t.Fatalf("a shipped ticket's finding must still read open and blocking: %d / %q",
			fs.OpenBlocking(), fs.DerivedGate())
	}

	changes, err := st.GateMigration("", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || !changes[0].Shipped || !changes[0].Held {
		t.Fatalf("the change should be reported and held: %+v", changes)
	}
	tk, _ := st.GetTicket(slug, id)
	if g := gateState(tk, "code-review"); g != "" {
		t.Fatalf("gate = %q — a held row must not be written", g)
	}

	// With the human's say-so it applies.
	if _, err := st.GateMigration("", true, true); err != nil {
		t.Fatal(err)
	}
	tk, _ = st.GetTicket(slug, id)
	if g := gateState(tk, "code-review"); g != "fail" {
		t.Fatalf("gate = %q after -include-shipped, want fail", g)
	}
}

// A ticket that has not shipped is unaffected: same report, same gate write.
func TestImport_unshippedWorkIsUnchanged(t *testing.T) {
	st, slug, id := findingsFixture(t)
	recs := t.TempDir()
	ccRecordFile(t, recs, "eeeeeee5555", "ws", id, []map[string]any{
		{"severity": "critical", "confidence": "high", "category": "security",
			"file": "a.c", "line": 2, "issue": "still open"},
	}, "fail")
	rep, err := st.ImportReviewRecords(recs, true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.OnShipped != 0 || rep.Tickets[0].Shipped {
		t.Fatalf("an unshipped ticket must not be flagged: %+v", rep.Tickets)
	}
	if _, err := st.GateMigration("", true, false); err != nil {
		t.Fatal(err)
	}
	tk, _ := st.GetTicket(slug, id)
	if g := gateState(tk, "code-review"); g != "fail" {
		t.Fatalf("gate = %q, want fail — unshipped work still migrates", g)
	}
}

// A failed read of the releases must not quietly mean "nothing is released".
// It did: `released` stayed empty, every ticket looked unshipped, and the hold
// that protects shipped work disappeared without a word.
func TestShipped_aFailedReleaseReadIsNotAnEmptyAnswer(t *testing.T) {
	st, slug, _ := findingsFixture(t)
	root := st.roots[0].Path
	// A .releases path that cannot be read as a directory: the release scan
	// fails, which is the case the old code treated as "no releases".
	relDir := filepath.Join(root, ".scratch", ".releases")
	if err := os.WriteFile(relDir, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.shippedIndex("ws"); err == nil {
		t.Fatal("a failed release read must be reported, not read as 'nothing is released'")
	}
	if _, err := st.WorkspaceFindings("ws"); err == nil {
		t.Fatal("the findings table must surface the same failure rather than mislabelling every row")
	}
	_ = slug
}

// Release keys are unique within a board, not across boards. Merging two
// workspaces' released keys marked a ticket shipped because the OTHER board
// had released a "product@version" of the same name.
func TestShipped_releaseKeysDoNotLeakBetweenWorkspaces(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, root := range []string{a, b} {
		if err := os.MkdirAll(filepath.Join(root, ".scratch", "feat", "issues"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, ".scratch", ".releases"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Workspace A releases thing@1.0.0; B only plans it.
	if err := os.WriteFile(filepath.Join(a, ".scratch", ".releases", "thing@1.0.0.md"),
		[]byte("---\nproduct: thing\nversion: 1.0.0\nstatus: released\ndate: 2026-10-01\n---\n\nOut.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b, ".scratch", ".releases", "thing@1.0.0.md"),
		[]byte("---\nproduct: thing\nversion: 1.0.0\nstatus: planned\n---\n\nNot out.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := New([]Root{{Name: "a", Path: a}, {Name: "b", Path: b}})
	for _, ws := range []string{"a", "b"} {
		_ = ws
	}
	tk, err := st.Create("feat", "a ticket", "ready-for-agent", "medium", "tester")
	if err != nil {
		t.Fatal(err)
	}
	// The ticket lives in workspace A's feature dir (resolveFeature takes the
	// first root), so put the B-side ticket in its own feature.
	cur, _ := st.GetTicket("feat", tk.ID)
	rels := []string{"thing@1.0.0"}
	if _, err := st.Update("feat", tk.ID, cur.Version, Patch{Releases: &rels}); err != nil {
		t.Fatal(err)
	}
	keysA, err := st.releasedKeys("a")
	if err != nil {
		t.Fatal(err)
	}
	keysB, err := st.releasedKeys("b")
	if err != nil {
		t.Fatal(err)
	}
	if !keysA["thing@1.0.0"] {
		t.Fatal("workspace a should have thing@1.0.0 released")
	}
	if keysB["thing@1.0.0"] {
		t.Fatal("workspace b has it PLANNED — it must not read as released")
	}
	got, _ := st.GetTicket("feat", tk.ID)
	if st.ticketHasShipped("b", got, keysB) {
		t.Fatal("a ticket must not count as shipped because another board released the same key")
	}
	if !st.ticketHasShipped("a", got, keysA) {
		t.Fatal("it should count as shipped on the board that released it")
	}
}
