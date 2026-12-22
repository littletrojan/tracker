package store

import "testing"

// A title containing " #" used to be truncated on the next read: the
// frontmatter reader treats " #" as the start of a comment. Two real titles
// were lost that way, so the round trip is pinned here.
func TestTitleWithHashSurvivesRoundTrip(t *testing.T) {
	for _, title := range []string{
		"Test matrix — downgrade policy end to end, including the #55 interaction",
		"install.sh — auditd stop is refused on RHEL (RefuseManualStop) #59",
		"no hash here at all",
		`a "quoted" word and #12`,
	} {
		tk := Ticket{ID: "01", Title: title, Status: "needs-triage", Stage: "todo", Priority: "medium"}
		got := parse([]byte(serialize(tk)))
		if got.Title != title {
			t.Errorf("round trip lost the title:\n  want %q\n  got  %q", title, got.Title)
		}
	}
}
