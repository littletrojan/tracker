package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func minutesPath(t *testing.T, root, visibility, id string) string {
	t.Helper()
	return filepath.Join(root, ".scratch", ".meetings", visibility, id+".md")
}

func seedMinute(t *testing.T, s *Store, m Minute) Minute {
	t.Helper()
	got, err := s.CreateMinute("w", m)
	if err != nil {
		t.Fatalf("CreateMinute: %v", err)
	}
	return got
}

func TestMinute_createReadsBackEveryField(t *testing.T) {
	s, root := newTestStore(t)
	in := Minute{
		Date: "2026-12-07", Title: "Tech meeting",
		Source: "notetaker", SourceURL: "https://notes.example.com/view/abc123",
		Attendees: []string{"alice", "Dave"}, Received: "2026-12-16T10:22:00Z",
		Notes: "## Decisions\n\n> event 2000 after 1000, like Windows\n",
	}
	m := seedMinute(t, s, in)
	if m.ID != "2026-12-07-tech-meeting" {
		t.Fatalf("id = %q, want 2026-12-07-tech-meeting", m.ID)
	}
	if _, err := os.Stat(minutesPath(t, root, MinutesPrivate, m.ID)); err != nil {
		t.Fatalf("not written to private/: %v", err)
	}
	got, err := s.Minute("w", m.ID)
	if err != nil {
		t.Fatalf("Minute: %v", err)
	}
	// A URL carries a colon; the parser must keep all of it.
	if got.SourceURL != in.SourceURL {
		t.Errorf("sourceUrl = %q, want %q", got.SourceURL, in.SourceURL)
	}
	if strings.Join(got.Attendees, ",") != "alice,Dave" {
		t.Errorf("attendees = %v", got.Attendees)
	}
	if got.Source != "notetaker" || got.Received != in.Received || got.Title != "Tech meeting" {
		t.Errorf("fields lost: %+v", got)
	}
	if !strings.Contains(got.Notes, "event 2000 after 1000") {
		t.Errorf("notes lost: %q", got.Notes)
	}
}

// The whole point of the design: nothing in the FILE says where it may go, so a
// field can never disagree with the directory rsync actually selects on.
func TestMinute_visibilityIsTheDirectoryAndNotInTheFile(t *testing.T) {
	s, root := newTestStore(t)
	m := seedMinute(t, s, Minute{Date: "2026-12-07", Title: "Tech meeting"})
	raw, err := os.ReadFile(minutesPath(t, root, MinutesPrivate, m.ID))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if strings.Contains(string(raw), "visibility") {
		t.Fatalf("the record must not carry a visibility key:\n%s", raw)
	}
	if m.Visibility != MinutesPrivate {
		t.Fatalf("visibility = %q, want %q", m.Visibility, MinutesPrivate)
	}
	if m.OnMirror() {
		t.Fatal("a private minute must not report itself as on the mirror")
	}
}

// Defaulting the other way publishes a meeting to the intranet because a field
// was left blank. Absence means "nobody said this may be shared".
func TestMinute_visibilityDefaultsToPrivate(t *testing.T) {
	s, root := newTestStore(t)
	m := seedMinute(t, s, Minute{Date: "2026-12-07", Title: "Unspecified"})
	if m.Visibility != MinutesPrivate {
		t.Fatalf("default visibility = %q, want private", m.Visibility)
	}
	if _, err := os.Stat(minutesPath(t, root, MinutesShared, m.ID)); err == nil {
		t.Fatal("a minute with no stated visibility reached shared/")
	}
}

func TestMinute_sharedIsWrittenWhenAskedFor(t *testing.T) {
	s, root := newTestStore(t)
	m := seedMinute(t, s, Minute{Date: "2026-12-07", Title: "Public", Visibility: MinutesShared})
	if _, err := os.Stat(minutesPath(t, root, MinutesShared, m.ID)); err != nil {
		t.Fatalf("not in shared/: %v", err)
	}
	if !m.OnMirror() {
		t.Fatal("a shared minute must report itself as on the mirror")
	}
}

func TestMinute_unknownVisibilityIsRefused(t *testing.T) {
	s, _ := newTestStore(t)
	_, err := s.CreateMinute("w", Minute{Date: "2026-12-07", Title: "X", Visibility: "internal"})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid — 'internal' is exactly the word this design rejects", err)
	}
}

// Absence must never read as a deliberate value. For `confirmed` the safe
// direction is the only correct one: silence means nobody has reviewed it.
func TestMinute_confirmedAbsentOrMistypedReadsAsUnconfirmed(t *testing.T) {
	for _, tc := range []struct{ name, fm string }{
		{"absent", "---\ndate: 2026-12-07\ntitle: T\n---\n\nbody\n"},
		{"mistyped", "---\ndate: 2026-12-07\ntitle: T\nconfirmed: ture\n---\n\nbody\n"},
		{"yes", "---\ndate: 2026-12-07\ntitle: T\nconfirmed: yes\n---\n\nbody\n"},
		{"capitalised", "---\ndate: 2026-12-07\ntitle: T\nconfirmed: True\n---\n\nbody\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if parseMinute([]byte(tc.fm)).Confirmed {
				t.Fatal("read as CONFIRMED; only an exact `true` may promote a record to reviewed")
			}
		})
	}
	if !parseMinute([]byte("---\ndate: 2026-12-07\ntitle: T\nconfirmed: true\n---\n\nb\n")).Confirmed {
		t.Fatal("an exact `true` must read as confirmed")
	}
}

// Unlike every other optional key, `confirmed` is always written: whether a
// record has been reviewed is the one thing a reader must not have to infer
// from silence.
func TestMinute_confirmedIsAlwaysWritten(t *testing.T) {
	s, root := newTestStore(t)
	m := seedMinute(t, s, Minute{Date: "2026-12-07", Title: "T"})
	raw, _ := os.ReadFile(minutesPath(t, root, MinutesPrivate, m.ID))
	if !strings.Contains(string(raw), "confirmed: false") {
		t.Fatalf("expected an explicit `confirmed: false`:\n%s", raw)
	}
}

func TestMinute_attendeesAbsentMeansNotRecorded(t *testing.T) {
	m := parseMinute([]byte("---\ndate: 2026-12-07\ntitle: T\n---\n\nb\n"))
	if m.Attendees != nil {
		t.Fatalf("attendees = %v, want nil (not recorded), never an empty claim", m.Attendees)
	}
	s, root := newTestStore(t)
	got := seedMinute(t, s, Minute{Date: "2026-12-07", Title: "T"})
	raw, _ := os.ReadFile(minutesPath(t, root, MinutesPrivate, got.ID))
	if strings.Contains(string(raw), "attendees") {
		t.Fatalf("an unrecorded attendee list must write no key:\n%s", raw)
	}
}

// The board's standing invariant: frontmatter must round-trip byte-identically,
// because the parser is hand-written and has been wrong twice.
func TestMinute_roundTripsByteIdentically(t *testing.T) {
	for _, src := range []string{
		"---\ndate: 2026-12-07\ntitle: Tech meeting\nconfirmed: false\n---\n\nbody\n",
		"---\ndate: 2026-12-07\ntitle: Tech meeting\nconfirmed: true\nsource: notetaker\nsource_url: https://notes.example.com/view/abc\nattendees: [alice, Dave]\nreceived: 2026-12-16T10:22:00Z\n---\n\n## Decisions\n\n> something said\n",
	} {
		dir := t.TempDir()
		p := filepath.Join(dir, "m.md")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(p)
		if err := writeMinute(p, parseMinute(data)); err != nil {
			t.Fatalf("writeMinute: %v", err)
		}
		back, _ := os.ReadFile(p)
		if string(back) != src {
			t.Fatalf("round trip changed the file.\n--- was ---\n%s\n--- now ---\n%s", src, back)
		}
	}
}

func TestMinute_idIsRefusedWhenItCouldTraverse(t *testing.T) {
	s, _ := newTestStore(t)
	for _, bad := range []string{
		"../../../etc/passwd", "2026-12-07-../escape", "..", ".", "", "no-date-here",
		"2026-12-07-UPPER", "/abs/path", "2026-12-07-a/b",
	} {
		if _, err := s.Minute("w", bad); !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrNotFound) {
			t.Errorf("Minute(%q) err = %v, want refusal", bad, err)
		}
		if _, err := safeMinuteID(bad); err == nil {
			t.Errorf("safeMinuteID(%q) accepted it", bad)
		}
	}
	if _, err := safeMinuteID("2026-12-07-tech-meeting"); err != nil {
		t.Errorf("a real id was refused: %v", err)
	}
	// The stored filename is what a caller gets back, so accept it with or
	// without the extension.
	if _, err := safeMinuteID("2026-12-07-tech-meeting.md"); err != nil {
		t.Errorf("the .md form was refused: %v", err)
	}
}

// A minute records something that happened. Overwriting one on a re-upload is
// not recoverable from the board, so a collision is refused.
func TestMinute_duplicateIsRefusedRatherThanOverwriting(t *testing.T) {
	s, _ := newTestStore(t)
	seedMinute(t, s, Minute{Date: "2026-12-07", Title: "Tech meeting", Notes: "first"})
	_, err := s.CreateMinute("w", Minute{Date: "2026-12-07", Title: "Tech meeting", Notes: "second"})
	// ErrExists, not ErrConflict: ErrConflict means "the file changed under us"
	// and is not in writeStoreErr's switch, so it would surface as a 500. This
	// is the attachment case -- a write that would have replaced something
	// already there -- which is a 409.
	if !errors.Is(err, ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
	got, _ := s.Minute("w", "2026-12-07-tech-meeting")
	if got.Notes != "first" {
		t.Fatalf("the original was overwritten: %q", got.Notes)
	}
}

func TestMinute_dateAndTitleAreRequired(t *testing.T) {
	s, _ := newTestStore(t)
	for _, m := range []Minute{
		{Title: "no date"},
		{Date: "2026-12-07"},
		{Date: "7 Dec 2026", Title: "bad date"},
		{Date: "2026-12-07", Title: "   "},
		// Shape is not enough: these match YYYY-MM-DD and are not real days.
		{Date: "2026-13-09", Title: "month 13"},
		{Date: "2026-02-30", Title: "30 February"},
		{Date: "2026-00-10", Title: "month zero"},
	} {
		if _, err := s.CreateMinute("w", m); !errors.Is(err, ErrInvalid) {
			t.Errorf("CreateMinute(%+v) err = %v, want ErrInvalid", m, err)
		}
	}
}

// Publishing is its own transition and never a side effect of editing text.
func TestMinute_updateCannotChangeVisibility(t *testing.T) {
	s, root := newTestStore(t)
	m := seedMinute(t, s, Minute{Date: "2026-12-07", Title: "T"})
	title := "Retitled"
	got, err := s.UpdateMinute("w", m.ID, MinutePatch{Title: &title})
	if err != nil {
		t.Fatalf("UpdateMinute: %v", err)
	}
	if got.Visibility != MinutesPrivate {
		t.Fatalf("visibility = %q after an edit, want private", got.Visibility)
	}
	if _, err := os.Stat(minutesPath(t, root, MinutesShared, m.ID)); err == nil {
		t.Fatal("editing the text published the record")
	}
	// The id must NOT follow the title: it is in links, and a record that moves
	// when someone fixes a typo is a record nobody can cite.
	if got.ID != "2026-12-07-t" {
		t.Fatalf("id = %q, want it unchanged at 2026-12-07-t", got.ID)
	}
}

func TestMinute_setVisibilityMovesTheFileAndLeavesOneCopy(t *testing.T) {
	s, root := newTestStore(t)
	m := seedMinute(t, s, Minute{Date: "2026-12-07", Title: "T", Notes: "the text"})

	pub, err := s.SetMinuteVisibility("w", m.ID, MinutesShared)
	if err != nil {
		t.Fatalf("SetMinuteVisibility: %v", err)
	}
	if pub.Visibility != MinutesShared || !pub.OnMirror() {
		t.Fatalf("after publishing: %+v", pub)
	}
	if _, err := os.Stat(minutesPath(t, root, MinutesPrivate, m.ID)); err == nil {
		t.Fatal("the private copy survived publishing — the record is in two places")
	}
	if pub.Notes != "the text" {
		t.Fatalf("the text did not survive the move: %q", pub.Notes)
	}
	// And back again, because publishing by mistake must be undoable.
	back, err := s.SetMinuteVisibility("w", m.ID, MinutesPrivate)
	if err != nil {
		t.Fatalf("un-publish: %v", err)
	}
	if back.Visibility != MinutesPrivate {
		t.Fatalf("visibility = %q, want private", back.Visibility)
	}
	if _, err := os.Stat(minutesPath(t, root, MinutesShared, m.ID)); err == nil {
		t.Fatal("the shared copy survived un-publishing")
	}
}

// A link to a minute must keep working across a publish.
func TestMinute_isFoundByIdInEitherDirectory(t *testing.T) {
	s, _ := newTestStore(t)
	m := seedMinute(t, s, Minute{Date: "2026-12-07", Title: "T"})
	if _, err := s.Minute("w", m.ID); err != nil {
		t.Fatalf("not found while private: %v", err)
	}
	if _, err := s.SetMinuteVisibility("w", m.ID, MinutesShared); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Minute("w", m.ID); err != nil {
		t.Fatalf("not found after publishing — the link broke: %v", err)
	}
}

func TestMinute_listsNewestFirstAcrossBothDirectories(t *testing.T) {
	s, _ := newTestStore(t)
	seedMinute(t, s, Minute{Date: "2026-11-02", Title: "HA three nodes"})
	seedMinute(t, s, Minute{Date: "2026-12-07", Title: "Tech meeting", Visibility: MinutesShared})
	seedMinute(t, s, Minute{Date: "2026-12-04", Title: "org41 mitigations"})

	got, err := s.Minutes("w")
	if err != nil {
		t.Fatalf("Minutes: %v", err)
	}
	var dates []string
	for _, m := range got {
		dates = append(dates, m.Date)
	}
	if strings.Join(dates, ",") != "2026-12-07,2026-12-04,2026-11-02" {
		t.Fatalf("order = %v, want newest first", dates)
	}
	// Each must carry the visibility of the directory it came from.
	for _, m := range got {
		if m.Date == "2026-12-07" && m.Visibility != MinutesShared {
			t.Errorf("the shared record reports %q", m.Visibility)
		}
		if m.Date != "2026-12-07" && m.Visibility != MinutesPrivate {
			t.Errorf("%s reports %q", m.Date, m.Visibility)
		}
	}
}

// No minutes recorded is the state every board starts in; it is not an error
// and must not read as one.
func TestMinute_missingDirectoryMeansNoneRecorded(t *testing.T) {
	s, _ := newTestStore(t)
	got, err := s.Minutes("w")
	if err != nil {
		t.Fatalf("Minutes on a board with no .meetings dir: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got %d minutes from an empty board", len(got))
	}
}

func TestMinute_unknownWorkspaceIsRefused(t *testing.T) {
	s, _ := newTestStore(t)
	if _, err := s.Minutes("nope"); err == nil {
		t.Fatal("expected an error for an unknown workspace")
	}
	if _, err := s.CreateMinute("nope", Minute{Date: "2026-12-07", Title: "T"}); err == nil {
		t.Fatal("expected an error for an unknown workspace")
	}
}

func TestMinute_deleteRemovesItFromBothViews(t *testing.T) {
	s, _ := newTestStore(t)
	m := seedMinute(t, s, Minute{Date: "2026-12-07", Title: "T"})
	if err := s.DeleteMinute("w", m.ID); err != nil {
		t.Fatalf("DeleteMinute: %v", err)
	}
	if _, err := s.Minute("w", m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	got, _ := s.Minutes("w")
	if len(got) != 0 {
		t.Fatalf("still listed: %+v", got)
	}
}

// A malformed key must not make the text unreachable: these files are
// hand-editable, same as a release record.
func TestMinute_malformedFrontmatterKeepsTheText(t *testing.T) {
	m := parseMinute([]byte("not frontmatter at all\n\nbut it has words\n"))
	if !strings.Contains(m.Notes, "but it has words") {
		t.Fatalf("text lost: %q", m.Notes)
	}
	if m.Confirmed {
		t.Fatal("a file with no frontmatter read as confirmed")
	}
}

// Minutes are full of `---`: markdown horizontal rules between sections, and
// table delimiter rows. parseMinute splits the file on "---" to find the
// frontmatter, so this is the case where a hand-written parser goes wrong.
// SplitN(.., 3) keeps everything after the second marker in one piece, body
// rules included -- asserted because the real 2026-12-16 sample carries five.
func TestMinute_bodyKeepsItsHorizontalRulesAndTables(t *testing.T) {
	for _, body := range []string{
		"## Decisions\n\n| a | b |\n|---|---|\n| x | y |\n\n---\n\n## Discussion\n\n---\n\n## Source\n\nnote",
		"---\n\n## Starts with a rule",
		"text\n\n---",
	} {
		dir := t.TempDir()
		p := filepath.Join(dir, "m.md")
		if err := writeMinute(p, Minute{Date: "2026-12-16", Title: "T", Notes: body}); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(p)
		got := parseMinute(raw)
		if strings.TrimSpace(got.Notes) != strings.TrimSpace(body) {
			t.Fatalf("body mangled.\n--- wrote ---\n%s\n--- read ---\n%s\n--- file ---\n%s", body, got.Notes, raw)
		}
		if err := writeMinute(p, got); err != nil {
			t.Fatal(err)
		}
		raw2, _ := os.ReadFile(p)
		if string(raw2) != string(raw) {
			t.Fatalf("a second trip changed it:\n%s\n----\n%s", raw, raw2)
		}
	}
}
