package store

import (
	"errors"
	"testing"
)

// The ticket-to-ticket link (F22-02). A customer support case and the product
// ticket that fixes it are two separate tickets, so `releases:` — which joins a
// ticket to a RELEASE — cannot express their relationship. `blocked_by` is the
// only field that can, and until now it could only be set by hand-editing the
// file, which is also the write path that skips the `updated:` stamp.

func blockFixture(t *testing.T) (*Store, string, []Ticket) {
	t.Helper()
	s, _ := newTestStore(t)
	f, err := s.CreateFeature("w", "backlog", "", "tester")
	if err != nil {
		t.Fatal(err)
	}
	var ts []Ticket
	for _, title := range []string{"org 694 audit loss", "add event.outcome", "unrelated"} {
		tk, cerr := s.Create(f.Slug, title, "needs-triage", "high", "tester")
		if cerr != nil {
			t.Fatal(cerr)
		}
		ts = append(ts, tk)
	}
	return s, f.Slug, ts
}

func TestBlockedByIsSettableThroughThePatch(t *testing.T) {
	s, slug, ts := blockFixture(t)
	want := []string{ts[1].ID}

	got, err := s.Update(slug, ts[0].ID, "", Patch{BlockedBy: &want})
	if err != nil {
		t.Fatalf("setting blocked_by: %v", err)
	}
	if len(got.BlockedBy) != 1 || got.BlockedBy[0] != ts[1].ID {
		t.Fatalf("blocked_by = %v, want [%s]", got.BlockedBy, ts[1].ID)
	}

	// And it survives the round trip to disk, which is the whole point — this
	// used to require editing frontmatter by hand.
	again, rerr := s.GetTicket(slug, ts[0].ID)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if len(again.BlockedBy) != 1 || again.BlockedBy[0] != ts[1].ID {
		t.Fatalf("after reload blocked_by = %v", again.BlockedBy)
	}
}

func TestBlockedByRefusesAnIdThatNamesNothing(t *testing.T) {
	// A typo renders as "blocked by #999" forever, and the task queue reads a
	// non-existent ticket as "not done" — so the ticket sits blocked by nothing,
	// permanently and invisibly. It must fail loudly instead.
	s, slug, ts := blockFixture(t)
	bad := []string{"999"}
	if _, err := s.Update(slug, ts[0].ID, "", Patch{BlockedBy: &bad}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	// And nothing was written.
	got, _ := s.GetTicket(slug, ts[0].ID)
	if len(got.BlockedBy) != 0 {
		t.Fatalf("a refused patch still wrote %v", got.BlockedBy)
	}
}

func TestBlockedByRefusesSelfReference(t *testing.T) {
	s, slug, ts := blockFixture(t)
	self := []string{ts[0].ID}
	if _, err := s.Update(slug, ts[0].ID, "", Patch{BlockedBy: &self}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid — a ticket waiting on itself is never meant", err)
	}
}

func TestBlockedByNormalizesWhatItStores(t *testing.T) {
	s, slug, ts := blockFixture(t)
	// A leading "#" is how people write it, duplicates are how a UI sends it.
	messy := []string{"#" + ts[1].ID, ts[1].ID, "  " + ts[2].ID + "  ", ""}
	got, err := s.Update(slug, ts[0].ID, "", Patch{BlockedBy: &messy})
	if err != nil {
		t.Fatalf("normalizing: %v", err)
	}
	if len(got.BlockedBy) != 2 || got.BlockedBy[0] != ts[1].ID || got.BlockedBy[1] != ts[2].ID {
		t.Fatalf("blocked_by = %v, want [%s %s] with the hash stripped and the dup dropped",
			got.BlockedBy, ts[1].ID, ts[2].ID)
	}
}

func TestBlockedByEmptyListClearsIt(t *testing.T) {
	s, slug, ts := blockFixture(t)
	set := []string{ts[1].ID}
	if _, err := s.Update(slug, ts[0].ID, "", Patch{BlockedBy: &set}); err != nil {
		t.Fatal(err)
	}
	none := []string{}
	got, err := s.Update(slug, ts[0].ID, "", Patch{BlockedBy: &none})
	if err != nil {
		t.Fatalf("clearing: %v", err)
	}
	if len(got.BlockedBy) != 0 {
		t.Fatalf("blocked_by = %v, want empty", got.BlockedBy)
	}
}

func TestBlockedByUntouchedWhenThePatchOmitsIt(t *testing.T) {
	// Absence is not an instruction — the same rule as every other field here.
	s, slug, ts := blockFixture(t)
	set := []string{ts[1].ID}
	if _, err := s.Update(slug, ts[0].ID, "", Patch{BlockedBy: &set}); err != nil {
		t.Fatal(err)
	}
	pri := "low"
	got, err := s.Update(slug, ts[0].ID, "", Patch{Priority: &pri})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.BlockedBy) != 1 {
		t.Fatalf("an unrelated patch cleared blocked_by: %v", got.BlockedBy)
	}
}

func TestBlockedByRefusesAMutualBlock(t *testing.T) {
	// A waiting on B while B waits on A leaves both waiting forever, which the
	// board renders as an ordinary block and the queue counts as legitimately
	// not-done. Self-reference is only the shortest version of this.
	s, slug, ts := blockFixture(t)
	a, b := ts[0].ID, ts[1].ID

	first := []string{a}
	if _, err := s.Update(slug, b, "", Patch{BlockedBy: &first}); err != nil {
		t.Fatalf("B blocked by A should be fine: %v", err)
	}
	back := []string{b}
	if _, err := s.Update(slug, a, "", Patch{BlockedBy: &back}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid for a mutual block", err)
	}
}

func TestBlockedByRefusesALongerCycle(t *testing.T) {
	// A -> B -> C -> A. The loop is only visible by walking the graph.
	s, slug, ts := blockFixture(t)
	a, b, c := ts[0].ID, ts[1].ID, ts[2].ID

	ab := []string{a}
	if _, err := s.Update(slug, b, "", Patch{BlockedBy: &ab}); err != nil {
		t.Fatal(err)
	}
	bc := []string{b}
	if _, err := s.Update(slug, c, "", Patch{BlockedBy: &bc}); err != nil {
		t.Fatal(err)
	}
	ca := []string{c}
	if _, err := s.Update(slug, a, "", Patch{BlockedBy: &ca}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid closing a three-ticket loop", err)
	}
}

func TestBlockedByStillAllowsAChain(t *testing.T) {
	// A chain is not a cycle: C waits on B waits on A is ordinary sequencing,
	// and refusing it would make the field useless for real work.
	s, slug, ts := blockFixture(t)
	a, b, c := ts[0].ID, ts[1].ID, ts[2].ID
	ab := []string{a}
	if _, err := s.Update(slug, b, "", Patch{BlockedBy: &ab}); err != nil {
		t.Fatal(err)
	}
	bc := []string{b}
	if _, err := s.Update(slug, c, "", Patch{BlockedBy: &bc}); err != nil {
		t.Fatalf("a chain must be allowed: %v", err)
	}
}
