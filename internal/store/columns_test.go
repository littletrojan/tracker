package store

import (
	"path/filepath"
	"testing"
)

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	return New([]Root{{Name: "w", Path: dir}}), dir
}

func TestColumns_defaultWhenNoFile(t *testing.T) {
	s, _ := newTestStore(t)
	cols, err := s.Columns("w")
	if err != nil {
		t.Fatalf("Columns: %v", err)
	}
	if len(cols) != 4 || cols[0].ID != "todo" || cols[3].ID != "done" || !cols[3].Terminal {
		t.Fatalf("unexpected defaults: %+v", cols)
	}
}

func TestColumns_unknownWorkspace(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Columns("nope"); err == nil {
		t.Fatal("expected error for unknown workspace")
	}
}

func TestValidateColumns(t *testing.T) {
	ok := []Column{{ID: "todo", Label: "To do"}, {ID: "done", Label: "Done", Terminal: true}}
	if err := validateColumns(ok); err != nil {
		t.Fatalf("valid set rejected: %v", err)
	}
	bad := map[string][]Column{
		"no terminal":       {{ID: "todo", Label: "To do"}, {ID: "x", Label: "X"}},
		"terminal not last": {{ID: "done", Label: "Done", Terminal: true}, {ID: "todo", Label: "To do"}},
		"terminal wrong id": {{ID: "todo", Label: "To do"}, {ID: "fin", Label: "Fin", Terminal: true}},
		"dup id":            {{ID: "todo", Label: "A"}, {ID: "todo", Label: "B"}, {ID: "done", Label: "Done", Terminal: true}},
		"bad id":            {{ID: "To Do", Label: "A"}, {ID: "done", Label: "Done", Terminal: true}},
		"empty label":       {{ID: "todo", Label: ""}, {ID: "done", Label: "Done", Terminal: true}},
		"two terminal":      {{ID: "todo", Label: "A", Terminal: true}, {ID: "done", Label: "Done", Terminal: true}},
	}
	for name, cols := range bad {
		if err := validateColumns(cols); err == nil {
			t.Errorf("%s: expected rejection, got nil", name)
		}
	}
}

func TestSetColumns_roundTrip(t *testing.T) {
	s, dir := newTestStore(t)
	set := []Column{
		{ID: "todo", Label: "To do"},
		{ID: "doing", Label: "In progress"},
		{ID: "review", Label: "Review"},
		{ID: "x4pending", Label: "3.x done · 4.x pending"},
		{ID: "done", Label: "Done", Terminal: true},
	}
	if _, err := s.SetColumns("w", set); err != nil {
		t.Fatalf("SetColumns: %v", err)
	}
	if _, err := filepath.Glob(filepath.Join(dir, ".scratch", "columns.json")); err != nil {
		t.Fatal(err)
	}
	got, err := s.Columns("w")
	if err != nil {
		t.Fatalf("Columns: %v", err)
	}
	if len(got) != 5 || got[3].ID != "x4pending" || got[3].Label != "3.x done · 4.x pending" {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
	if s.validStage("w", "x4pending") != true || s.validStage("w", "nope") != false {
		t.Fatal("validStage disagrees with stored columns")
	}
}

// Deleting a non-empty column must move its tickets to the nearest surviving
// column on its left — never orphan them.
func TestSetColumns_reassignsOnDelete(t *testing.T) {
	s, _ := newTestStore(t)
	f, err := s.CreateFeature("w", "Demo Feature", "pitch", "tester")
	if err != nil {
		t.Fatalf("CreateFeature: %v", err)
	}
	tk, err := s.Create(f.Slug, "A ticket", "needs-triage", "medium", "tester")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// add a custom column and park the ticket in it
	withX := []Column{
		{ID: "todo", Label: "To do"},
		{ID: "doing", Label: "In progress"},
		{ID: "review", Label: "Review"},
		{ID: "x4pending", Label: "4.x pending"},
		{ID: "done", Label: "Done", Terminal: true},
	}
	if _, err := s.SetColumns("w", withX); err != nil {
		t.Fatalf("SetColumns add: %v", err)
	}
	stage := "x4pending"
	moved, err := s.Update(f.Slug, tk.ID, tk.Version, Patch{Stage: &stage})
	if err != nil {
		t.Fatalf("Update stage: %v", err)
	}
	if moved.Stage != "x4pending" {
		t.Fatalf("ticket not in custom stage: %q", moved.Stage)
	}
	// delete the custom column → ticket should fall back to its left neighbor "review"
	without := []Column{
		{ID: "todo", Label: "To do"},
		{ID: "doing", Label: "In progress"},
		{ID: "review", Label: "Review"},
		{ID: "done", Label: "Done", Terminal: true},
	}
	if _, err := s.SetColumns("w", without); err != nil {
		t.Fatalf("SetColumns delete: %v", err)
	}
	after, err := s.GetTicket(f.Slug, tk.ID)
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if after.Stage != "review" {
		t.Fatalf("expected reassignment to left neighbor 'review', got %q", after.Stage)
	}
}

// Moving a ticket into the terminal column stamps a completion date; leaving clears it.
func TestSetColumns_terminalStampingPreserved(t *testing.T) {
	s, _ := newTestStore(t)
	f, _ := s.CreateFeature("w", "Stamp Feature", "", "tester")
	tk, _ := s.Create(f.Slug, "T", "needs-triage", "medium", "tester")
	done := "done"
	d, err := s.Update(f.Slug, tk.ID, tk.Version, Patch{Stage: &done})
	if err != nil {
		t.Fatalf("Update done: %v", err)
	}
	if d.Completed == "" {
		t.Fatal("entering Done did not stamp Completed")
	}
	todo := "todo"
	u, err := s.Update(f.Slug, tk.ID, d.Version, Patch{Stage: &todo})
	if err != nil {
		t.Fatalf("Update back: %v", err)
	}
	if u.Completed != "" {
		t.Fatal("leaving Done did not clear Completed")
	}
}
