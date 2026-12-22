package store

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func writeTags(t *testing.T, root, json string) {
	t.Helper()
	if err := os.MkdirAll(root+"/.scratch", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/.scratch/tags.json", []byte(json), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An absent registry must leave every existing board working untouched. This is
// what makes enforcement opt-in rather than a breaking upgrade.
func TestNoRegistryMeansUnrestricted(t *testing.T) {
	s, root := newTestStore(t)
	_ = root
	if err := s.checkTicketTags("w", []string{"anything", "at-all", "ci-cd"}); err != nil {
		t.Fatalf("absent registry must allow everything: %v", err)
	}
	ts, err := s.Tags("w")
	if err != nil {
		t.Fatal(err)
	}
	if ts != nil {
		t.Fatalf("absent registry should read as nil (not empty), got %+v", ts)
	}
}

// An EMPTY registry is a different statement from an absent one: it forbids
// everything. Collapsing the two would make "I deleted all my tags" silently
// mean "stop checking".
func TestEmptyRegistryForbidsEverything(t *testing.T) {
	s, root := newTestStore(t)
	writeTags(t, root, `{"tags":[]}`)
	if err := s.checkTicketTags("w", []string{"3.x"}); err == nil {
		t.Fatal("an empty registry should reject every tag")
	}
}

// The sync writes portal:85, portal-ref:87, org-7 — one per issue and per
// customer org. They can never be enumerated, so the registry must accept a
// prefix family, or the next sync run fails.
func TestPrefixFamilyAllowsMachineTags(t *testing.T) {
	s, root := newTestStore(t)
	writeTags(t, root, `{"tags":[
	  {"name":"3.x"},
	  {"prefix":"portal:","managed":true},
	  {"prefix":"portal-ref:","managed":true},
	  {"prefix":"org-","managed":true}]}`)

	ok := []string{"3.x", "portal:85", "portal-ref:87", "org-7"}
	if err := s.checkTicketTags("w", ok); err != nil {
		t.Fatalf("registered tags and families must pass: %v", err)
	}
	// A bare prefix with nothing after it is not a real tag.
	if err := s.checkTicketTags("w", []string{"portal:"}); err == nil {
		t.Fatal("a bare prefix should not be accepted as a tag")
	}
	// The typo this whole feature exists to catch.
	if err := s.checkTicketTags("w", []string{"prtal:85"}); err == nil {
		t.Fatal("a typo'd prefix should be rejected")
	}
}

// The drift this feature exists to stop: cicd vs ci-cd.
func TestUnregisteredSynonymIsRejectedAndNamed(t *testing.T) {
	s, root := newTestStore(t)
	writeTags(t, root, `{"tags":[{"name":"ci-cd"}]}`)
	err := s.checkTicketTags("w", []string{"ci-cd", "cicd"})
	if err == nil {
		t.Fatal("expected the unregistered synonym to be rejected")
	}
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}
	// The message must name the offender AND show what is valid — otherwise
	// people guess, and guessing is how the synonyms appeared.
	if !strings.Contains(err.Error(), "cicd") || !strings.Contains(err.Error(), "ci-cd") {
		t.Fatalf("error should name the bad tag and the valid ones: %v", err)
	}
}

// A corrupt registry must not brick the board, and must not start rejecting
// everything either — both would be worse than no enforcement.
func TestCorruptRegistryFallsBackToUnrestricted(t *testing.T) {
	s, root := newTestStore(t)
	writeTags(t, root, `{ this is not json`)
	if err := s.checkTicketTags("w", []string{"whatever"}); err != nil {
		t.Fatalf("a corrupt registry must not reject tags: %v", err)
	}
}

func TestSetTagsValidates(t *testing.T) {
	s, _ := newTestStore(t)
	bad := [][]Tag{
		{{Name: "a", Prefix: "b"}}, // both
		{{Description: "neither"}}, // neither
		{{Name: "has space"}},      // illegal char
		{{Name: "dup"}, {Name: "dup"}},
	}
	for i, ts := range bad {
		if _, err := s.SetTags("w", ts); err == nil {
			t.Errorf("case %d should have been rejected: %+v", i, ts)
		}
	}
	good := []Tag{{Name: "verified:ci", Description: "CI/CD team ran it"}, {Prefix: "portal:"}}
	if _, err := s.SetTags("w", good); err != nil {
		t.Fatalf("valid registry rejected: %v", err)
	}
	back, err := s.Tags("w")
	if err != nil || len(back) != 2 {
		t.Fatalf("registry did not round-trip: %+v %v", back, err)
	}
	if back[0].Description == "" {
		t.Error("description must survive — it carries the convention (e.g. what to record in the body)")
	}
}
