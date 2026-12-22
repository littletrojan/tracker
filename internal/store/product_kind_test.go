package store

import (
	"errors"
	"strings"
	"testing"
)

// A product line that ships nothing (F21). `support` ("Customer Support Cases")
// records client reports, not versions, so its "releases" are MONTHS. Before
// this, a finished month could not be closed: its cases end in the terminal
// column, which failed both the "nothing delivered" and "everything resolved by
// a decision" tests, leaving `planned` as the only status a past month could
// hold.

func TestProductKindValidation(t *testing.T) {
	ok := []string{"", KindSoftware, KindCases}
	for _, k := range ok {
		if err := validateProducts([]Product{{ID: "support", Label: "Cases", Kind: k}}); err != nil {
			t.Errorf("kind %q rejected: %v", k, err)
		}
	}
	// A typo must fail loudly. If it fell through to "software" the page would
	// go on asking a case line for a git tag, which is the bug kind exists to
	// remove — and nothing would say why.
	for _, k := range []string{"case", "Cases", "CASES", "software ", "none", "period"} {
		if err := validateProducts([]Product{{ID: "support", Label: "Cases", Kind: k}}); err == nil {
			t.Errorf("kind %q accepted, expected rejection", k)
		}
	}
}

func TestProductKindAbsenceReadsAsSoftware(t *testing.T) {
	if (Product{ID: "agent-3.x"}).IsCases() {
		t.Error("absent kind must read as software")
	}
	if (Product{ID: "agent-3.x", Kind: KindSoftware}).IsCases() {
		t.Error("explicit software must read as software")
	}
	if !(Product{ID: "support", Kind: KindCases}).IsCases() {
		t.Error("cases line must read as cases")
	}

	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{
		{ID: "agent-3.x", Label: "Linux Agent 3.x"},
		{ID: "support", Label: "Customer Support Cases", Kind: KindCases},
	})
	if s.productIsCases("w", "agent-3.x") {
		t.Error("a line with no kind must not read as cases")
	}
	if !s.productIsCases("w", "support") {
		t.Error("the cases line must read as cases")
	}
	// Fails closed: every caller uses this to RELAX a check software must pass.
	if s.productIsCases("w", "never-configured") {
		t.Error("an unknown line must read as software, not cases")
	}
}

// casesFixture: a support line with a month holding two cases, plus a software
// line and a resolution column, so the same shapes can be compared across kinds.
func casesFixture(t *testing.T) (*Store, string, []Ticket) {
	t.Helper()
	s, _ := newTestStore(t)
	if _, err := s.SetProducts("w", []Product{
		{ID: "support", Label: "Customer Support Cases", Kind: KindCases},
		{ID: "agent-3.x", Label: "Linux Agent 3.x"},
	}); err != nil {
		t.Fatal(err)
	}
	cols := []Column{
		{ID: "todo", Label: "To do"},
		{ID: "risk-accept", Label: "Risk accepted", Resolution: ResolutionRiskAccepted,
			ResolutionFor: []string{"support", "agent-3.x"}},
		{ID: "done", Label: "Done", Terminal: true},
	}
	if _, err := s.SetColumns("w", cols); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Release{
		{Product: "support", Version: "2026.09", Status: StatusPlanned, Date: "2026-09-30"},
		{Product: "support", Version: "2026.10", Status: StatusPlanned, Date: "2026-10-01"},
		{Product: "agent-3.x", Version: "3.3.0.6", Status: StatusPlanned, Date: "2026-11-12"},
	} {
		if _, err := s.CreateRelease("w", r); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := s.CreateFeature("w", "backlog", "", "tester")
	rels := []string{"support@2026.09"}
	var ts []Ticket
	for _, title := range []string{"org 694 audit loss", "org 745 sensor CPU"} {
		tk, err := s.Create(f.Slug, title, "needs-triage", "high", "tester")
		if err != nil {
			t.Fatal(err)
		}
		if tk, err = s.Update(f.Slug, tk.ID, tk.Version, Patch{Releases: &rels}); err != nil {
			t.Fatal(err)
		}
		ts = append(ts, tk)
	}
	return s, f.Slug, ts
}

func finish(t *testing.T, s *Store, slug string, tk Ticket) {
	t.Helper()
	stage := "done"
	if _, err := s.Update(slug, tk.ID, "", Patch{Stage: &stage}); err != nil {
		t.Fatalf("moving a case to done: %v", err)
	}
}

func TestCasesMonthClosesWhenEveryCaseIsHandled(t *testing.T) {
	s, slug, ts := casesFixture(t)
	closed := StatusClosed

	// Both cases handled. On a software line this is a RELEASE; on a cases line
	// it is simply a month that is over.
	finish(t, s, slug, ts[0])
	finish(t, s, slug, ts[1])

	rel, err := s.UpdateRelease("w", "support", "2026.09", ReleasePatch{Status: &closed})
	if err != nil {
		t.Fatalf("a month with every case handled must close: %v", err)
	}
	if rel.Status != StatusClosed {
		t.Fatalf("status = %q, want closed", rel.Status)
	}
	// And it must leave the open-plans group, which is the visible point.
	if !isPast(rel.Status) {
		t.Error("a closed month must sort with history, not with open plans")
	}
}

func TestCasesMonthClosesWithAMixOfHandledAndDismissed(t *testing.T) {
	s, slug, ts := casesFixture(t)
	closed := StatusClosed

	// One handled, one dismissed by a decision. Done and Resolved are disjoint
	// and both inside Total, so the predicate has to add them.
	finish(t, s, slug, ts[0])
	accept(t, s, slug, ts[1])

	if _, err := s.UpdateRelease("w", "support", "2026.09", ReleasePatch{Status: &closed}); err != nil {
		t.Fatalf("handled + dismissed is still every case finished: %v", err)
	}
}

func TestCasesMonthRefusedWhileACaseIsStillOpen(t *testing.T) {
	s, slug, ts := casesFixture(t)
	closed := StatusClosed

	finish(t, s, slug, ts[0]) // one handled, one left in todo

	_, err := s.UpdateRelease("w", "support", "2026.09", ReleasePatch{Status: &closed})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused — the kind must not excuse open work", err)
	}
	// The wording matters: this is the test that proves the predicate reads real
	// state rather than trusting the line's kind.
	if !strings.Contains(err.Error(), "1 of 2 case(s) are still open") {
		t.Errorf("message should name the open cases, got: %v", err)
	}
}

func TestEmptyCasesMonthRefused(t *testing.T) {
	s, _, _ := casesFixture(t)
	closed := StatusClosed

	// 2026.10 has no cases joined to it. Closing it would assert that every
	// case in it is finished, which is vacuously true and therefore misleading.
	_, err := s.UpdateRelease("w", "support", "2026.10", ReleasePatch{Status: &closed})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused for an empty month", err)
	}
	if !strings.Contains(err.Error(), "no cases are recorded") {
		t.Errorf("an empty cases month deserves the cases wording, got: %v", err)
	}
}

// THE REGRESSION GUARD. The software path must be untouched: the same shape that
// now closes a support month must still be refused on a software line, with the
// same advice as before.
func TestSoftwareLineStillRefusesADeliveredRelease(t *testing.T) {
	s, slug, _ := casesFixture(t)
	closed := StatusClosed

	rels := []string{"agent-3.x@3.3.0.6"}
	tk, err := s.Create(slug, "ship the thing", "needs-triage", "high", "tester")
	if err != nil {
		t.Fatal(err)
	}
	if tk, err = s.Update(slug, tk.ID, tk.Version, Patch{Releases: &rels}); err != nil {
		t.Fatal(err)
	}
	finish(t, s, slug, tk)

	_, err = s.UpdateRelease("w", "agent-3.x", "3.3.0.6", ReleasePatch{Status: &closed})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused — a delivered software release is not closed", err)
	}
	if !strings.Contains(err.Error(), "that is a release") {
		t.Errorf("software advice changed, got: %v", err)
	}
}
