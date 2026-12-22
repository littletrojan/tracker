package store

import "testing"

// A support case's ORIGIN is a tag (F14-16). The Releases page is where a month
// of cases is read, so the row has to carry the ticket's tags to show it — the
// view used to carry progress only, which is why the origin was invisible
// exactly where it was wanted.
//
// The store does NOT decide which tag is an origin. tags.json is data a
// workspace edits, so the vocabulary cannot live in Go; the page derives the
// chip from these tags and is tested there (frontend/lib/lines.test.mjs).
func TestReleaseRowCarriesTheTicketsTags(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.SetProducts("w", []Product{{ID: "support", Label: "Cases", Kind: KindCases}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRelease("w", Release{Product: "support", Version: "2026.11",
		Status: StatusPlanned, Date: "2026-11-17"}); err != nil {
		t.Fatal(err)
	}
	f, _ := s.CreateFeature("w", "backlog", "", "tester")

	tagged, _ := s.Create(f.Slug, "org 694 audit loss", "needs-triage", "high", "tester")
	bare, _ := s.Create(f.Slug, "org 745 sensor CPU", "needs-triage", "high", "tester")

	rels := []string{"support@2026.11"}
	tags := []string{"portal:84", "org-7", "support", "from-portal"}
	if _, err := s.Update(f.Slug, tagged.ID, "", Patch{Releases: &rels, Tags: &tags}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(f.Slug, bare.ID, "", Patch{Releases: &rels}); err != nil {
		t.Fatal(err)
	}

	views, err := s.ReleasesView("w")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]ReleaseTicket{}
	for _, v := range views {
		for _, feat := range v.Features {
			for _, row := range feat.Tickets {
				rows[row.ID] = row
			}
		}
	}

	got := rows[tagged.ID].Tags
	if len(got) != 4 || got[3] != "from-portal" {
		t.Fatalf("tags = %v, want the ticket's four tags with from-portal among them", got)
	}

	// AND NOTHING INVENTED FOR THE ONE THAT HAS NONE. Every product ticket on
	// a real board is this case, and a row that grew a tag here would put a
	// capsule on a ticket nobody tagged.
	if n := len(rows[bare.ID].Tags); n != 0 {
		t.Fatalf("an untagged ticket came back with %d tags: %v", n, rows[bare.ID].Tags)
	}
}
