package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func findingsFixture(t *testing.T) (*Store, string, string) {
	t.Helper()
	root := t.TempDir()
	slug := "reviewed"
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := New([]Root{{Name: "ws", Path: root}})
	tk, err := st.Create(slug, "a ticket under review", "ready-for-agent", "high", "tester")
	if err != nil {
		t.Fatal(err)
	}
	return st, slug, tk.ID
}

// A blocking finding, as the reviewer posts one: major -> high, high -> 0.9.
func blocking(issue string) ReviewFinding {
	return ReviewFinding{Severity: "high", Confidence: 0.9, File: "src/a.c", Line: 10,
		Issue: issue, Suggestion: "do it the other way"}
}

func sidecarPath(t *testing.T, st *Store, slug, id string) string {
	t.Helper()
	p, err := st.findingsPath(slug, id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The whole point of the sidecar: a ticket nobody reviewed must not read as a
// ticket that was reviewed and came back clean. Absence is not a verdict.
func TestFindings_absenceIsNotCleanAndNotPass(t *testing.T) {
	st, slug, id := findingsFixture(t)

	fs, err := st.Findings(slug, id)
	if err != nil {
		t.Fatalf("reading findings for an unreviewed ticket should not error: %v", err)
	}
	if len(fs.Findings) != 0 || len(fs.Reviews) != 0 {
		t.Fatalf("expected an empty set, got %d findings / %d reviews", len(fs.Findings), len(fs.Reviews))
	}
	if g := fs.DerivedGate(); g != "" {
		t.Fatalf("derived gate with no reviews = %q, want \"\" — absence must never read as pass", g)
	}
	if _, err := os.Stat(sidecarPath(t, st, slug, id)); !os.IsNotExist(err) {
		t.Fatal("reading findings must not create the sidecar")
	}
}

// These files sit in git beside the tickets. Read-then-write must not rewrite
// them, or every review would show up as a diff on files nobody edited.
func TestFindings_roundTripIsByteIdentical(t *testing.T) {
	st, slug, id := findingsFixture(t)
	if _, err := st.RecordReview(slug, id, Review{
		SHA: "aaaaaaa1111111", Verdict: "fail", By: "agent",
		Findings: []ReviewFinding{blocking("a real problem"), {Severity: "low", Confidence: 0.3, Issue: "a nit"}},
	}); err != nil {
		t.Fatal(err)
	}
	path := sidecarPath(t, st, slug, id)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := readFindings(path, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFindingsLocked(path, fs); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Errorf("round trip changed the file.\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
}

// `commit-review-ctl retry` re-posts the same commit. That must replace the review
// rather than double every finding — and it must not quietly reopen a finding
// a human already accepted.
func TestFindings_rePostingTheSameShaReplacesAndKeepsDecisions(t *testing.T) {
	st, slug, id := findingsFixture(t)
	rv := Review{SHA: "bbbbbbb2222222", Verdict: "fail", By: "agent",
		Findings: []ReviewFinding{blocking("the same problem"), {Severity: "medium", Confidence: 0.6, Issue: "second"}}}
	if _, err := st.RecordReview(slug, id, rv); err != nil {
		t.Fatal(err)
	}
	fs, _ := st.Findings(slug, id)
	if len(fs.Findings) != 2 {
		t.Fatalf("findings = %d, want 2", len(fs.Findings))
	}
	first := fs.Findings[0].ID
	if _, _, err := st.SetFindingState(slug, id, first, FindingDecision{
		State: FindingAccepted, Reason: "a known limit of the PoC", By: "alice"}); err != nil {
		t.Fatal(err)
	}

	if _, err := st.RecordReview(slug, id, rv); err != nil {
		t.Fatal(err)
	}
	fs, _ = st.Findings(slug, id)
	if len(fs.Findings) != 2 {
		t.Fatalf("after a retry findings = %d, want 2 (the same review must not accumulate)", len(fs.Findings))
	}
	if len(fs.Reviews) != 1 {
		t.Fatalf("after a retry reviews = %d, want 1", len(fs.Reviews))
	}
	var seen *Finding
	for i := range fs.Findings {
		if fs.Findings[i].ID == first {
			seen = &fs.Findings[i]
		}
	}
	if seen == nil || seen.State != FindingAccepted {
		t.Fatalf("a retry reopened an accepted finding: %+v", seen)
	}
	if seen.Resolution == nil || seen.Resolution.Reason == "" {
		t.Fatal("the resolution was lost by the retry")
	}
}

// The same issue reported again on a later commit is LINKED, never merged: one
// row per report, with a pointer back. Merging would hide that the problem
// survived a commit.
func TestFindings_sameIssueOnALaterCommitLinksRatherThanMerges(t *testing.T) {
	st, slug, id := findingsFixture(t)
	f := blocking("the ring buffer is too small")
	if _, err := st.RecordReview(slug, id, Review{SHA: "1111111aaaa", Verdict: "fail", Findings: []ReviewFinding{f}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordReview(slug, id, Review{SHA: "2222222bbbb", Verdict: "fail", Findings: []ReviewFinding{f}}); err != nil {
		t.Fatal(err)
	}
	fs, _ := st.Findings(slug, id)
	if len(fs.Findings) != 2 {
		t.Fatalf("findings = %d, want 2 (one per commit)", len(fs.Findings))
	}
	later := fs.Findings[1]
	if later.PriorID != fs.Findings[0].ID {
		t.Fatalf("the later finding should point at the earlier one: priorId=%q want %q", later.PriorID, fs.Findings[0].ID)
	}
	if fs.Findings[0].ID == later.ID {
		t.Fatal("two reports of the same issue on different commits must have different ids")
	}
}

// THE BUG THE FEATURE EXISTS FOR — example #158. A failing review of the main
// commit, then a passing review of a small follow-up. The gate must not flip to
// pass while the first review's blocking finding is still open.
func TestFindings_aLaterPassDoesNotEraseAnEarlierFail(t *testing.T) {
	st, slug, id := findingsFixture(t)
	if _, err := st.RecordReview(slug, id, Review{
		SHA: "b59fc8a0000", Verdict: "fail", By: "agent",
		Findings: []ReviewFinding{blocking("write-open detection misses a path"),
			{Severity: "medium", Confidence: 0.6, Issue: "ring buffer sizing"}},
	}); err != nil {
		t.Fatal(err)
	}
	after, err := st.RecordReview(slug, id, Review{SHA: "1ad8be70000", Verdict: "pass", By: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if g := gateState(after, "code-review"); g != "fail" {
		t.Fatalf("gate = %q after a passing follow-up review, want fail — the #158 regression", g)
	}

	fs, _ := st.Findings(slug, id)
	var blockingID string
	for _, f := range fs.Findings {
		if f.Blocking() {
			blockingID = f.ID
		}
	}
	if blockingID == "" {
		t.Fatal("expected one blocking finding")
	}
	_, tk, err := st.SetFindingState(slug, id, blockingID, FindingDecision{
		State: FindingFixed, SHA: "ccccccc3333"})
	if err != nil {
		t.Fatal(err)
	}
	if g := gateState(tk, "code-review"); g != "pass" {
		t.Fatalf("gate = %q once the blocking finding is fixed, want pass", g)
	}
	// The medium finding is still open, and that is correct: it never blocked.
	fs, _ = st.Findings(slug, id)
	if fs.OpenBlocking() != 0 {
		t.Fatalf("open blocking = %d, want 0", fs.OpenBlocking())
	}
	open := 0
	for _, f := range fs.Findings {
		if !f.Resolved() {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("open findings = %d, want 1 (the medium one is untouched)", open)
	}
}

// Only a high-confidence critical/major finding can fail a gate. Inflating
// either dimension is how a reviewer becomes noise someone turns off.
func TestFindings_onlyHighConfidenceSeriousFindingsBlock(t *testing.T) {
	cases := []struct {
		name     string
		f        Finding
		blocking bool
	}{
		{"critical, high confidence", Finding{Severity: "critical", Confidence: 0.9}, true},
		{"high, high confidence", Finding{Severity: "high", Confidence: 0.9}, true},
		{"high, medium confidence", Finding{Severity: "high", Confidence: 0.6}, false},
		{"medium, high confidence", Finding{Severity: "medium", Confidence: 0.9}, false},
		{"low, high confidence", Finding{Severity: "low", Confidence: 0.9}, false},
		{"unknown severity", Finding{Severity: "catastrophic", Confidence: 1}, false},
	}
	for _, c := range cases {
		if got := c.f.Blocking(); got != c.blocking {
			t.Errorf("%s: Blocking() = %v, want %v", c.name, got, c.blocking)
		}
	}
}

// The guardrails are the feature. A resolved finding with no trace of why is
// indistinguishable from one nobody looked at, so the STORE refuses it — the
// page is not a check.
func TestFindingState_refusesAResolutionNobodyCouldCheck(t *testing.T) {
	st, slug, id := findingsFixture(t)
	if _, err := st.RecordReview(slug, id, Review{SHA: "ddddddd4444", Verdict: "fail",
		Findings: []ReviewFinding{blocking("something")}}); err != nil {
		t.Fatal(err)
	}
	fs, _ := st.Findings(slug, id)
	fid := fs.Findings[0].ID

	cases := []struct {
		name string
		d    FindingDecision
		want error
	}{
		{"fixed without a commit", FindingDecision{State: FindingFixed}, ErrRefused},
		{"accepted without a reason", FindingDecision{State: FindingAccepted, By: "alice"}, ErrRefused},
		{"accepted without a name", FindingDecision{State: FindingAccepted, Reason: "fine for now"}, ErrRefused},
		{"false-positive without a reason", FindingDecision{State: FindingFalsePositive, By: "alice"}, ErrRefused},
		{"a state nobody defined", FindingDecision{State: "wontfix"}, ErrInvalid},
		{"fixed with a non-sha", FindingDecision{State: FindingFixed, SHA: "the last one"}, ErrInvalid},
	}
	for _, c := range cases {
		if _, _, err := st.SetFindingState(slug, id, fid, c.d); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}

	// And nothing was written by any of the refusals.
	fs, _ = st.Findings(slug, id)
	if fs.Findings[0].State != FindingOpen || fs.Findings[0].Resolution != nil {
		t.Fatalf("a refused decision changed the finding: %+v", fs.Findings[0])
	}
}

// A decision to live with a finding has to be visible where people read, and it
// has to be ONE line — parseComments drops continuation lines, and a later body
// edit makes that loss permanent.
func TestFindingState_leavesOneLineOnTheTicket(t *testing.T) {
	st, slug, id := findingsFixture(t)
	if _, err := st.RecordReview(slug, id, Review{SHA: "eeeeeee5555", Verdict: "fail",
		Findings: []ReviewFinding{blocking("hooks only sys_enter_open\nand not openat")}}); err != nil {
		t.Fatal(err)
	}
	fs, _ := st.Findings(slug, id)
	_, tk, err := st.SetFindingState(slug, id, fs.Findings[0].ID, FindingDecision{
		State: FindingAccepted, Reason: "PoC scope — raised as its own ticket", By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	last := lastComment(t, tk.Body)
	if !strings.Contains(last, "accepted") || !strings.Contains(last, "PoC scope") {
		t.Fatalf("the decision is not in the ticket's comments: %q", last)
	}
	if strings.Contains(last, "\n") {
		t.Fatalf("the comment must be a single line: %q", last)
	}
	// Reopening clears the resolution and says so.
	fs, tk, err = st.SetFindingState(slug, id, fs.Findings[0].ID, FindingDecision{State: FindingOpen})
	if err != nil {
		t.Fatal(err)
	}
	if fs.Findings[0].Resolution != nil {
		t.Fatal("reopening must clear the resolution")
	}
	if gateState(tk, "code-review") != "fail" {
		t.Fatal("reopening a blocking finding must take the gate back to fail")
	}
}

// A sidecar is a plain file in the repo; someone will hand-edit one. Reading
// must not repair it silently — a normalized-on-read value becomes permanent at
// the next write, which is how data is lost quietly.
func TestFindings_handEditedStateIsKeptNotRepaired(t *testing.T) {
	st, slug, id := findingsFixture(t)
	if _, err := st.RecordReview(slug, id, Review{SHA: "fffffff6666", Verdict: "fail",
		Findings: []ReviewFinding{blocking("x")}}); err != nil {
		t.Fatal(err)
	}
	path := sidecarPath(t, st, slug, id)
	data, _ := os.ReadFile(path)
	edited := strings.Replace(string(data), `"state": "open"`, `"state": "probably fine"`, 1)
	if edited == string(data) {
		t.Fatal("fixture did not contain the state field")
	}
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	fs, err := st.Findings(slug, id)
	if err != nil {
		t.Fatalf("a hand edit must not break reading: %v", err)
	}
	if fs.Findings[0].State != "probably fine" {
		t.Fatalf("state = %q, want the hand-edited value kept verbatim", fs.Findings[0].State)
	}
	// AND it must not count as handled. A garbled state carries no resolution
	// and nobody decided anything, so treating it as resolved would let a typo
	// act as an approval and flip the gate to pass. Found by the reviewer on
	// the commit that introduced it — the first version of this test asserted
	// the unsafe direction.
	if fs.OpenBlocking() != 1 {
		t.Fatalf("open blocking = %d, want 1 — an unrecognised state must not retire a blocking finding", fs.OpenBlocking())
	}
	if fs.DerivedGate() != "fail" {
		t.Fatalf("derived gate = %q, want fail", fs.DerivedGate())
	}
}

// Bounds are enforced by dropping whole reviews, oldest first. Trimming
// findings alone would strand a failing review with nothing left to resolve,
// and DerivedGate reads that as a fail that stands forever.
func TestFindings_trimmingDropsWholeReviewsNotLooseFindings(t *testing.T) {
	st, slug, id := findingsFixture(t)
	path := sidecarPath(t, st, slug, id)
	fs := FindingSet{Ticket: id}
	// Evictable reviews: passing, and their findings never blocked. (A review
	// with an OPEN BLOCKING finding is never evicted — see the next test.)
	for i := 0; i < maxSidecarReviews+3; i++ {
		sha := fmt.Sprintf("%07x", i+1)
		fs = addReviewLocked(fs, Review{SHA: sha, Verdict: "pass", By: "agent",
			Findings: []ReviewFinding{{Severity: "medium", Confidence: 0.6,
				File: "a.c", Line: i, Issue: fmt.Sprintf("problem %d", i)}}}, "2026-11-14")
	}
	if len(fs.Reviews) > maxSidecarReviews {
		t.Fatalf("reviews = %d, want at most %d", len(fs.Reviews), maxSidecarReviews)
	}
	byReview := map[string]bool{}
	for _, r := range fs.Reviews {
		byReview[r.SHA] = true
	}
	for _, f := range fs.Findings {
		if !byReview[f.SHA] {
			t.Fatalf("finding %s survived without its review %s", f.ID, f.SHA)
		}
	}
	for _, r := range fs.Reviews {
		found := false
		for _, f := range fs.Findings {
			if f.SHA == r.SHA {
				found = true
			}
		}
		if !found {
			t.Fatalf("review %s kept but all its findings were trimmed — its fail could never be answered", r.SHA)
		}
	}
	if err := writeFindingsLocked(path, fs); err != nil {
		t.Fatal(err)
	}
}

// The trim must never clear a gate. An old failing review whose blocking
// finding is still open stays, even at the bound — a bigger file beats a gate
// that flipped to pass with nobody deciding anything.
func TestFindings_trimNeverEvictsAnUnresolvedFail(t *testing.T) {
	fs := FindingSet{Ticket: "01"}
	// The oldest review is a fail nobody has answered.
	fs = addReviewLocked(fs, Review{SHA: "0000001", Verdict: "fail", By: "agent",
		Findings: []ReviewFinding{blocking("the one that still matters")}}, "2026-11-01")
	for i := 0; i < maxSidecarReviews+5; i++ {
		fs = addReviewLocked(fs, Review{SHA: fmt.Sprintf("%07x", i+2), Verdict: "pass", By: "agent"}, "2026-11-14")
	}
	found := false
	for _, r := range fs.Reviews {
		if r.SHA == "0000001" {
			found = true
		}
	}
	if !found {
		t.Fatal("the unresolved failing review was evicted by the trim")
	}
	if fs.DerivedGate() != "fail" {
		t.Fatalf("derived gate = %q after trimming, want fail", fs.DerivedGate())
	}
}

// A FAIL that raised no blocking finding still holds the gate shut, so the
// bound must not evict it either. The first eviction guard only looked for
// open blocking findings and would have dropped this one — raised by the
// reviewer on 8c2c424.
func TestFindings_trimNeverEvictsAFailThatRaisedNothing(t *testing.T) {
	fs := FindingSet{Ticket: "01"}
	fs = addReviewLocked(fs, Review{SHA: "0000001", Verdict: "fail", By: "human"}, "2026-11-01")
	for i := 0; i < maxSidecarReviews+5; i++ {
		fs = addReviewLocked(fs, Review{SHA: fmt.Sprintf("%07x", i+2), Verdict: "pass", By: "agent"}, "2026-11-14")
	}
	found := false
	for _, r := range fs.Reviews {
		if r.SHA == "0000001" {
			found = true
		}
	}
	if !found {
		t.Fatal("a failing review that raised no findings was evicted — the gate would have flipped to pass")
	}
	if fs.DerivedGate() != "fail" {
		t.Fatalf("derived gate = %q, want fail", fs.DerivedGate())
	}
}

// A gate recomputed because a human resolved a finding is that human's.
func TestFindings_theGateRecordsWhoCausedIt(t *testing.T) {
	st, slug, id := findingsFixture(t)
	if _, err := st.RecordReview(slug, id, Review{SHA: "aaaaaaa8888", Verdict: "fail", By: "agent",
		Findings: []ReviewFinding{blocking("x")}}); err != nil {
		t.Fatal(err)
	}
	fs, _ := st.Findings(slug, id)
	_, tk, err := st.SetFindingState(slug, id, fs.Findings[0].ID, FindingDecision{
		State: FindingAccepted, Reason: "known limit", By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range tk.Gates {
		if g.Name == "code-review" && g.By != "alice" {
			t.Fatalf("gate by = %q, want alice — the human who resolved it", g.By)
		}
	}
}

// lastComment returns the final "- " line of the ticket's Comments section —
// the only lines the renderer keeps.
func lastComment(t *testing.T, body string) string {
	t.Helper()
	var last string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "- ") {
			last = line
		}
	}
	if last == "" {
		t.Fatalf("no comment line in body:\n%s", body)
	}
	return last
}

func gateState(t Ticket, name string) string {
	for _, g := range t.Gates {
		if g.Name == name {
			return g.State
		}
	}
	return ""
}

// The mirror image of the #158 bug, and the reason DerivedGate does not simply
// count open findings: a FAIL that recorded no blocking finding must not be
// argued away into a pass by the absence of evidence. Only a later review of
// the same commit can replace it.
func TestFindings_aFailWithNoFindingsIsNotArguedAway(t *testing.T) {
	st, slug, id := findingsFixture(t)
	tk, err := st.RecordReview(slug, id, Review{SHA: "aaaaaaa0001", Verdict: "fail", By: "human"})
	if err != nil {
		t.Fatal(err)
	}
	if g := gateState(tk, "code-review"); g != "fail" {
		t.Fatalf("gate = %q, want fail — a verdict with no findings still stands", g)
	}
	// A pass on a DIFFERENT commit does not clear it.
	tk, err = st.RecordReview(slug, id, Review{SHA: "bbbbbbb0002", Verdict: "pass", By: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if g := gateState(tk, "code-review"); g != "fail" {
		t.Fatalf("gate = %q after a pass on another commit, want fail", g)
	}
	// Re-reviewing the SAME commit replaces that verdict, and then it clears.
	tk, err = st.RecordReview(slug, id, Review{SHA: "aaaaaaa0001", Verdict: "pass", By: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if g := gateState(tk, "code-review"); g != "pass" {
		t.Fatalf("gate = %q after re-reviewing the same commit, want pass", g)
	}
}

// A fail whose blocking finding was raised, then resolved, is answered — but a
// medium finding left open does not keep the gate shut, because it never shut
// it in the first place.
func TestFindings_aResolvedBlockingFindingAnswersItsFailingReview(t *testing.T) {
	st, slug, id := findingsFixture(t)
	if _, err := st.RecordReview(slug, id, Review{SHA: "ccccccc0003", Verdict: "fail", By: "agent",
		Findings: []ReviewFinding{blocking("the real one"), {Severity: "medium", Confidence: 0.6, Issue: "a smaller one"}},
	}); err != nil {
		t.Fatal(err)
	}
	fs, _ := st.Findings(slug, id)
	var fid string
	for _, f := range fs.Findings {
		if f.Blocking() {
			fid = f.ID
		}
	}
	_, tk, err := st.SetFindingState(slug, id, fid, FindingDecision{
		State: FindingFalsePositive, Reason: "the path is unreachable on this platform", By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if g := gateState(tk, "code-review"); g != "pass" {
		t.Fatalf("gate = %q, want pass once the blocking finding is dismissed with a reason", g)
	}
}

// "#01", "01" and "1" are the same ticket everywhere else on this board, so
// they must be the same sidecar. Keying the file on the caller's spelling wrote
// reviews/1.json and then read reviews/01.json back as empty — found by the
// import, which normalizes ids before it writes.
func TestFindings_idSpellingResolvesToOneSidecar(t *testing.T) {
	st, slug, id := findingsFixture(t)
	if _, err := st.RecordReview(slug, id, Review{SHA: "aaaaaaa7777", Verdict: "fail",
		Findings: []ReviewFinding{blocking("x")}}); err != nil {
		t.Fatal(err)
	}
	for _, spelling := range []string{"01", "1", " 01 "} {
		fs, err := st.Findings(slug, spelling)
		if err != nil {
			t.Fatalf("Findings(%q): %v", spelling, err)
		}
		if len(fs.Findings) != 1 {
			t.Fatalf("Findings(%q) = %d findings, want 1", spelling, len(fs.Findings))
		}
	}
}

// The code-review gate has ONE owner. Once findings decide it, a hand-set
// value is refused by the STORE — the dropdown being hidden is not the check,
// because the API is reachable directly and the stored gate is what blocks
// Done.
func TestDerivedGate_cannotBeHandSetAgainstTheFindings(t *testing.T) {
	st, slug, id := findingsFixture(t)

	// No reviews yet: every gate is hand-set, exactly as before.
	cur, _ := st.GetTicket(slug, id)
	pass := Gate{Name: "code-review", State: "pass", By: "human"}
	if _, err := st.Update(slug, id, cur.Version, Patch{Gate: &pass}); err != nil {
		t.Fatalf("an unreviewed ticket must still accept a hand-set gate: %v", err)
	}

	// A failing review arrives: the findings now own it.
	if _, err := st.RecordReview(slug, id, Review{SHA: "aaaaaaa9999", Verdict: "fail", By: "agent",
		Findings: []ReviewFinding{blocking("the blocking one")}}); err != nil {
		t.Fatal(err)
	}
	cur, _ = st.GetTicket(slug, id)
	if gateState(cur, "code-review") != "fail" {
		t.Fatalf("gate = %q, want fail", gateState(cur, "code-review"))
	}

	for _, state := range []string{"pass", "pending", GateNA} {
		g := Gate{Name: "code-review", State: state, By: "human"}
		cur, _ = st.GetTicket(slug, id)
		_, err := st.Update(slug, id, cur.Version, Patch{Gate: &g})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("setting code-review to %q by hand: err = %v, want ErrRefused", state, err)
		}
		after, _ := st.GetTicket(slug, id)
		if gateState(after, "code-review") != "fail" {
			t.Fatalf("a refused edit changed the gate to %q", gateState(after, "code-review"))
		}
	}

	// Echoing the derived value back is a no-op, not an error: a client that
	// re-sends the state it was given should not get a failure.
	same := Gate{Name: "code-review", State: "fail", By: "human"}
	cur, _ = st.GetTicket(slug, id)
	if _, err := st.Update(slug, id, cur.Version, Patch{Gate: &same}); err != nil {
		t.Fatalf("setting it to the value it already derives: %v", err)
	}

	// The other gates are untouched by any of this.
	other := Gate{Name: "security-test", State: "pending", By: "human"}
	cur, _ = st.GetTicket(slug, id)
	if _, err := st.Update(slug, id, cur.Version, Patch{Gate: &other}); err != nil {
		t.Fatalf("another gate must still be hand-set: %v", err)
	}

	// And resolving the finding — the way that IS allowed — moves it.
	fs, _ := st.Findings(slug, id)
	var fid string
	for _, f := range fs.Findings {
		if f.Blocking() {
			fid = f.ID
		}
	}
	_, tk, err := st.SetFindingState(slug, id, fid, FindingDecision{
		State: FindingAccepted, Reason: "a known limit", By: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if gateState(tk, "code-review") != "pass" {
		t.Fatalf("gate = %q after accepting the blocking finding, want pass", gateState(tk, "code-review"))
	}
}

// "We cannot read the findings" must not become "go ahead". readFindings only
// errors when the sidecar EXISTS and is unreadable, so that is a ticket whose
// record is damaged — the one case where a hand-set gate is least checkable.
func TestDerivedGate_anUnreadableSidecarRefusesTheEdit(t *testing.T) {
	st, slug, id := findingsFixture(t)
	if _, err := st.RecordReview(slug, id, Review{SHA: "bbbbbbb1212", Verdict: "fail", By: "agent",
		Findings: []ReviewFinding{blocking("x")}}); err != nil {
		t.Fatal(err)
	}
	path := sidecarPath(t, st, slug, id)
	if err := os.WriteFile(path, []byte("{ this is not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	cur, _ := st.GetTicket(slug, id)
	g := Gate{Name: "code-review", State: "pass", By: "human"}
	if _, err := st.Update(slug, id, cur.Version, Patch{Gate: &g}); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused — an unreadable record is not permission", err)
	}
	// A ticket with no sidecar at all is still free: absence is not a verdict.
	st2, slug2, id2 := findingsFixture(t)
	cur2, _ := st2.GetTicket(slug2, id2)
	if _, err := st2.Update(slug2, id2, cur2.Version, Patch{Gate: &g}); err != nil {
		t.Fatalf("an unreviewed ticket must still accept a hand-set gate: %v", err)
	}
}
