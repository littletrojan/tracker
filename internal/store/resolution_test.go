package store

import (
	"errors"
	"testing"
)

// Risk accepted (2026-11-16): rules@2026.11 read "7/7 done" with nothing
// changed, because the only way to count a ticket as closed was ShippedFor,
// which says DELIVERED. A resolution column closes a ticket without that claim.

func riskCols() []Column {
	return []Column{
		{ID: "todo", Label: "To do"},
		{ID: "risk-accept", Label: "Risk accepted", Resolution: ResolutionRiskAccepted, ResolutionFor: []string{"rules"}},
		{ID: "done", Label: "Done", Terminal: true},
	}
}

func TestResolutionColumnValidation(t *testing.T) {
	if err := validateColumns(riskCols()); err != nil {
		t.Fatalf("valid resolution column rejected: %v", err)
	}
	done := Column{ID: "done", Label: "Done", Terminal: true}
	bad := map[string]Column{
		"unknown resolution":   {ID: "x", Label: "X", Resolution: "probably-fine", ResolutionFor: []string{"rules"}},
		"no lines":             {ID: "x", Label: "X", Resolution: ResolutionRiskAccepted},
		"lines, no resolution": {ID: "x", Label: "X", ResolutionFor: []string{"rules"}},
		"also ships":           {ID: "x", Label: "X", Resolution: ResolutionRiskAccepted, ResolutionFor: []string{"rules"}, ShippedFor: []string{"rules"}},
		"also legacy shipped":  {ID: "x", Label: "X", Resolution: ResolutionRiskAccepted, ResolutionFor: []string{"rules"}, Shipped: true},
	}
	for name, c := range bad {
		if err := validateColumns([]Column{c, done}); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
}

func TestSetColumnsRejectsUnknownResolutionLine(t *testing.T) {
	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{{ID: "rules", Label: "rules"}})
	cols := riskCols()
	cols[1].ResolutionFor = []string{"th-rulez"}
	if _, err := s.SetColumns("w", cols); err == nil {
		t.Fatal("a typo in resolutionFor must fail loudly, not quietly stop counting")
	}
}

// fixture: one rules release with two tickets in it.
func riskFixture(t *testing.T) (*Store, string, []Ticket) {
	t.Helper()
	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{{ID: "rules", Label: "rules"}, {ID: "sensor-3.x", Label: "sensor-3.x"}})
	if _, err := s.SetColumns("w", riskCols()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRelease("w", Release{Product: "rules", Version: "2026.11", Status: "planned", Date: "2026-11-14"}); err != nil {
		t.Fatal(err)
	}
	f, _ := s.CreateFeature("w", "backlog", "", "tester")
	rels := []string{"rules@2026.11"}
	var ts []Ticket
	for _, title := range []string{"rule A", "rule B"} {
		tk, err := s.Create(f.Slug, title, "ready-for-human", "high", "tester")
		if err != nil {
			t.Fatal(err)
		}
		tk, err = s.Update(f.Slug, tk.ID, tk.Version, Patch{Releases: &rels})
		if err != nil {
			t.Fatal(err)
		}
		ts = append(ts, tk)
	}
	return s, f.Slug, ts
}

func accept(t *testing.T, s *Store, slug string, tk Ticket) {
	t.Helper()
	if _, err := s.AppendComment(slug, tk.ID, "alice", "Risk accepted: ops own the rule and declined the change."); err != nil {
		t.Fatal(err)
	}
	st, stage := "wontfix", "risk-accept"
	if _, err := s.Update(slug, tk.ID, "", Patch{Status: &st, Stage: &stage}); err != nil {
		t.Fatalf("move with evidence refused: %v", err)
	}
}

func TestEnteringResolutionColumnNeedsEvidence_BothWritePaths(t *testing.T) {
	s, slug, ts := riskFixture(t)
	stage := "risk-accept"
	// Drawer path: no comment, wrong status.
	if _, err := s.Update(slug, ts[0].ID, "", Patch{Stage: &stage}); !errors.Is(err, ErrRefused) {
		t.Fatalf("Update without evidence: err = %v, want ErrRefused", err)
	}
	// Drag path: must refuse too — it does not go through Update.
	if err := s.Reorder(slug, map[string][]string{"risk-accept": {ts[0].ID}}); !errors.Is(err, ErrRefused) {
		t.Fatalf("Reorder without evidence: err = %v, want ErrRefused", err)
	}
	// wontfix alone is not enough: the decision needs a name and a reason.
	st := "wontfix"
	if _, err := s.Update(slug, ts[0].ID, "", Patch{Status: &st, Stage: &stage}); !errors.Is(err, ErrRefused) {
		t.Fatalf("wontfix without comment: err = %v, want ErrRefused", err)
	}
	accept(t, s, slug, ts[0])
}

func TestResolvedIsCountedApartFromDone_AndClosedIsGuarded(t *testing.T) {
	s, slug, ts := riskFixture(t)
	closed := StatusClosed

	// Nothing resolved yet: closing is refused (work still open).
	if _, err := s.UpdateRelease("w", "rules", "2026.11", ReleasePatch{Status: &closed}); !errors.Is(err, ErrRefused) {
		t.Fatalf("close with open tickets: err = %v, want ErrRefused", err)
	}
	accept(t, s, slug, ts[0])
	accept(t, s, slug, ts[1])

	views, err := s.ReleasesView("w")
	if err != nil {
		t.Fatal(err)
	}
	v := views[0]
	if v.Done != 0 || v.Total != 2 || v.Resolved[ResolutionRiskAccepted] != 2 {
		t.Fatalf("done=%d resolved=%v total=%d, want 0 / risk-accepted:2 / 2", v.Done, v.Resolved, v.Total)
	}
	if _, err := s.UpdateRelease("w", "rules", "2026.11", ReleasePatch{Status: &closed}); err != nil {
		t.Fatalf("close a fully risk-accepted release: %v", err)
	}

	// Same column, another line: not a resolution there, the ticket stays open.
	if _, err := s.CreateRelease("w", Release{Product: "sensor-3.x", Version: "3.3.0.3", Status: "planned"}); err != nil {
		t.Fatal(err)
	}
	both := []string{"rules@2026.11", "sensor-3.x@3.3.0.3"}
	if _, err := s.Update(slug, ts[0].ID, "", Patch{Releases: &both}); err != nil {
		t.Fatal(err)
	}
	views, _ = s.ReleasesView("w")
	for _, v := range views {
		if v.Product == "sensor-3.x" && (v.Done != 0 || len(v.Resolved) != 0) {
			t.Fatalf("sensor-3.x must not count rules' resolution: done=%d resolved=%v", v.Done, v.Resolved)
		}
	}
	if _, err := s.UpdateRelease("w", "sensor-3.x", "3.3.0.3", ReleasePatch{Status: &closed}); !errors.Is(err, ErrRefused) {
		t.Fatalf("closing a release with open work: err = %v, want ErrRefused", err)
	}
}

func TestClosedRefusedWhenAnythingDelivered(t *testing.T) {
	s, slug, ts := riskFixture(t)
	accept(t, s, slug, ts[0])
	done := "done"
	if _, err := s.Update(slug, ts[1].ID, "", Patch{Stage: &done}); err != nil {
		t.Fatal(err)
	}
	closed := StatusClosed
	if _, err := s.UpdateRelease("w", "rules", "2026.11", ReleasePatch{Status: &closed}); !errors.Is(err, ErrRefused) {
		t.Fatalf("close with a delivered ticket: err = %v, want ErrRefused (it is a release)", err)
	}
}

func TestClosedCannotBeCreatedDirectly(t *testing.T) {
	s, _ := newTestStore(t)
	s.SetProducts("w", []Product{{ID: "rules", Label: "rules"}})
	if _, err := s.CreateRelease("w", Release{Product: "rules", Version: "2027.01", Status: StatusClosed}); !errors.Is(err, ErrRefused) {
		t.Fatalf("create as closed: err = %v, want ErrRefused", err)
	}
}
