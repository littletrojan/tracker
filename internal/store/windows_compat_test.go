package store

// Behaviour that has to hold on Windows as well as Linux: a board directory is
// synced between machines by git, and the tracker runs on both.

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// assertBoardFileMode checks that path exists and carries the 0644 every board
// file is written with. Windows has no permission bits for Go to report — any
// writable file reads as 0666 whatever was asked for — so there the check is
// only that the file is there.
func assertBoardFileMode(t *testing.T, path, what string) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if got := fi.Mode().Perm(); got != 0o644 {
		t.Errorf("%s mode = %o, want 644 like every other file on the board", what, got)
	}
}

func TestNotExistIsAbsenceOnly(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "releases")
	if err := os.WriteFile(file, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}

	missing := filepath.Join(dir, "missing")
	_, err := os.ReadDir(missing)
	if !notExist(missing, err) {
		t.Errorf("a missing directory is absence: %v", err)
	}
	deep := filepath.Join(dir, "missing", "child.md")
	_, err = os.ReadFile(deep)
	if !notExist(deep, err) {
		t.Errorf("a file under a missing directory is absence: %v", err)
	}

	// The two cases Windows reports as "path not found" and Linux as ENOTDIR.
	_, err = os.ReadDir(file)
	if err == nil {
		t.Fatal("reading a file as a directory succeeded")
	}
	if notExist(file, err) {
		t.Errorf("a FILE where a directory belongs read as absence: %v", err)
	}
	child := filepath.Join(file, "child.md")
	_, err = os.ReadFile(child)
	if err == nil {
		t.Fatal("reading under a file succeeded")
	}
	if notExist(child, err) {
		t.Errorf("a path under a FILE read as absence: %v", err)
	}

	// A failure that was never "not found" stays a failure.
	_, err = os.ReadFile(dir)
	if err == nil {
		t.Fatal("reading a directory as a file succeeded")
	}
	if notExist(dir, err) {
		t.Errorf("reading a directory as a file read as absence: %v", err)
	}
	if notExist(missing, nil) {
		t.Error("no error read as absence")
	}
}

func TestAttachmentRelPathUsesForwardSlashes(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)
	a, err := s.CreateAttachment(slug, id, "shot-1.png", strings.NewReader("x"), 0)
	if err != nil {
		t.Fatal(err)
	}
	want := path.Join(".scratch", slug, "attachments", id, "shot-1.png")
	if a.RelPath != want {
		t.Errorf("RelPath = %q, want %q: ticket bodies link to it from any machine", a.RelPath, want)
	}
	list, err := s.ListAttachments(slug, id)
	if err != nil || len(list) != 1 || list[0].RelPath != want {
		t.Errorf("listed RelPath = %v (err %v), want %q", list, err, want)
	}
}

func TestCreateAttachmentRefusesNamesWindowsCannotHold(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)
	cases := map[string]string{
		`sh"ot.png`:      `'"'`,
		"a:b.png":        "':'",
		"what?.png":      "'?'",
		"a*b.png":        "'*'",
		"a<b>.png":       "'<', '>'",
		"a|b.png":        "'|'",
		"tab\there.png":  "a control character",
		"notes.":         "ends in a dot",
		"two:colons:.md": "':'", // listed once, however often it appears
	}
	for name, want := range cases {
		_, err := s.CreateAttachment(slug, id, name, strings.NewReader("x"), 0)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: err = %v, want ErrInvalid", name, err)
			continue
		}
		if !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "rename the file") {
			t.Errorf("%q: message %q should name %s and say what to do", name, err, want)
		}
	}
	if !strings.Contains(mustErr(t, s, slug, id, "two:colons:.md"), "contains ':', which") {
		t.Error("a repeated character should be named once")
	}
	if list, _ := s.ListAttachments(slug, id); len(list) != 0 {
		t.Errorf("a refused upload left files behind: %v", list)
	}

	// Ordinary names, including non-ASCII ones, are untouched.
	for _, name := range []string{"Screenshot 2026-12-22 101532.png", "報告 v2.pdf", "a.b.c.txt"} {
		a, err := s.CreateAttachment(slug, id, name, strings.NewReader("x"), 0)
		if err != nil {
			t.Errorf("%q refused: %v", name, err)
			continue
		}
		if a.Name != name {
			t.Errorf("%q stored as %q: the board never renames", name, a.Name)
		}
	}
}

func mustErr(t *testing.T, s *Store, slug, id, name string) string {
	t.Helper()
	_, err := s.CreateAttachment(slug, id, name, strings.NewReader("x"), 0)
	if err == nil {
		t.Fatalf("%q was accepted", name)
	}
	return err.Error()
}

func TestOpenAttachmentWithANonPortableNameIsNotFound(t *testing.T) {
	s, root := newTestStore(t)
	slug, id := newTestFeature(t, s, root)
	// On Windows opening this name fails as a syntax error, not "not found";
	// either way the file is not here and the answer must be a 404, not a 500.
	for _, name := range []string{`sh"ot.png`, "a:b.png", "missing.png"} {
		if _, err := s.OpenAttachment(slug, id, name); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: err = %v, want ErrNotFound", name, err)
		}
	}
}

func TestParseReleaseReadsCRLFAsLF(t *testing.T) {
	lf := `---
product: rebake
version: 0.2.0
status: released
date: 2026-12-22
commit: abc1234
tag: v0.2.0
phases:
  - name: P1 correctness
    tickets: [01, 02]
  - name: P2 polish
    tickets: [03]
---

First paragraph of the notes.

Second paragraph.
`
	want := parseRelease([]byte(lf))
	got := parseRelease([]byte(strings.ReplaceAll(lf, "\n", "\r\n")))
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CRLF release parsed differently:\n got %+v\nwant %+v", got, want)
	}
	if strings.Contains(got.Notes, "\r") || len(got.Phases) != 2 || got.Status != "released" {
		t.Errorf("CRLF release lost something: %+v", got)
	}
}

func TestParseMinuteReadsCRLFAsLF(t *testing.T) {
	lf := `---
date: 2026-12-16
title: Tech meeting
confirmed: false
source: notetaker
attendees: [Alice Example, Bob Example]
---

## Decisions
- one

## Action items
- two
`
	want := parseMinute([]byte(lf))
	got := parseMinute([]byte(strings.ReplaceAll(lf, "\n", "\r\n")))
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CRLF minute parsed differently:\n got %+v\nwant %+v", got, want)
	}
	if strings.Contains(got.Notes, "\r") || len(got.Attendees) != 2 {
		t.Errorf("CRLF minute lost something: %+v", got)
	}
}
