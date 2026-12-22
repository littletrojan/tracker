package store

import (
	"os"
	"path/filepath"
	"testing"
)

func mkFeature(t *testing.T, s *Store, root, slug string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// intake sits BEFORE proposed: "somebody reported this" is a different claim
// from "we think this is worth building", and the sync must not write unreviewed
// customer text straight into the product decision pipeline.
func TestIntakeIsAValidState(t *testing.T) {
	if !ValidFeatureStates["intake"] {
		t.Fatal("intake must be a valid feature state")
	}
	for _, s := range []string{"proposed", "accepted", "active", "shipped", "declined"} {
		if !ValidFeatureStates[s] {
			t.Fatalf("existing state %q was lost", s)
		}
	}
}

// Splitting a synced report into tickets is the moment it becomes real work, so
// it must leave the intake column — otherwise the column reads as "untriaged"
// for something already being worked.
func TestSplittingAnIntakeFeaturePromotesItToActive(t *testing.T) {
	s, root := newTestStore(t)
	slug := "portal-85-linux-294"
	mkFeature(t, s, root, slug)
	cur, err := s.GetFeature(slug)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateFeature(slug, cur.Version, FeaturePatch{State: strp("intake")}); err != nil {
		t.Fatalf("intake must be settable: %v", err)
	}
	if _, err := s.Create(slug, "split out of the report", "needs-triage", "medium", "tester"); err != nil {
		t.Fatal(err)
	}
	f, err2 := s.GetFeature(slug)
	if err2 != nil {
		t.Fatal(err2)
	}
	if f.State != "active" {
		t.Fatalf("intake feature with tickets should be active, got %q", f.State)
	}
}

func strp(s string) *string { return &s }
