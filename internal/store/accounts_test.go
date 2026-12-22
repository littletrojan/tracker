package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func cheapHashing(t *testing.T) {
	t.Helper()
	old := passwordIterations
	passwordIterations = 1000
	t.Cleanup(func() { passwordIterations = old })
}

func TestPasswordHashRoundTrip(t *testing.T) {
	cheapHashing(t)
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "pbkdf2-sha256$1000$") {
		t.Fatalf("hash %q does not record its algorithm and iteration count", h)
	}
	if !CheckPassword(h, "correct horse battery") {
		t.Fatal("the right password does not match")
	}
	if CheckPassword(h, "correct horse batterY") {
		t.Fatal("a wrong password matches")
	}
	h2, _ := HashPassword("correct horse battery")
	if h == h2 {
		t.Fatal("two hashes of one password are identical — the salt is not random")
	}
}

func TestMalformedHashNeverMatches(t *testing.T) {
	for _, h := range []string{"", "plain", "pbkdf2-sha256$0$AAAA$AAAA", "md5$1$a$b", "pbkdf2-sha256$x$a$b",
		"pbkdf2-sha256$1000$!!!$AAAA", "pbkdf2-sha256$1000$AAAA$"} {
		if CheckPassword(h, "") || CheckPassword(h, "anything") {
			t.Errorf("malformed hash %q matched", h)
		}
	}
}

func TestPasswordRules(t *testing.T) {
	if err := CheckPasswordRules("short"); !errors.Is(err, ErrInvalid) {
		t.Errorf("a 5-character password was accepted: %v", err)
	}
	if err := CheckPasswordRules("ten chars!"); err != nil {
		t.Errorf("a 10-character password was refused: %v", err)
	}
	if err := CheckPasswordRules(strings.Repeat("x", 300)); !errors.Is(err, ErrInvalid) {
		t.Errorf("a 300-byte password was accepted")
	}
}

func writeAccountDoc(t *testing.T, path string, as []Account) {
	t.Helper()
	doc, _ := json.Marshal(map[string]any{"accounts": as})
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAccountFileValidation(t *testing.T) {
	dir := t.TempDir()
	cases := map[string][]Account{
		"upper-case name":  {{Name: "Cipher", Role: RoleEditor}},
		"colon in name":    {{Name: "a:b", Role: RoleEditor}},
		"duplicate":        {{Name: "a", Role: RoleEditor}, {Name: "a", Role: RoleViewer}},
		"missing role":     {{Name: "a"}},
		"unknown role":     {{Name: "a", Role: "admin"}},
		"two-line display": {{Name: "a", Role: RoleEditor, Display: "A\nB"}},
		"malformed token":  {{Name: "a", Role: RoleEditor, Tokens: []APIToken{{ID: "x", Hash: "plain"}}}},
	}
	for name, as := range cases {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		writeAccountDoc(t, p, as)
		if _, err := OpenAccounts(p); err == nil {
			t.Errorf("%s: an invalid account file was accepted", name)
		}
	}
	if _, err := OpenAccounts(filepath.Join(dir, "absent.json")); err == nil {
		t.Error("a missing account file opened as an empty one")
	}
	if _, err := os.ReadFile(filepath.Join(dir, "absent.json")); err == nil {
		t.Error("OpenAccounts created a file it was only asked to read")
	}
}

func TestAccountFileCreateRefusesOverwrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "users.json")
	if _, err := CreateAccountFile(p); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateAccountFile(p); err == nil {
		t.Fatal("CreateAccountFile overwrote an existing file")
	}
}

func TestAccountFileSeesOutsideEdits(t *testing.T) {
	p := filepath.Join(t.TempDir(), "users.json")
	writeAccountDoc(t, p, []Account{{Name: "cipher", Role: RoleEditor, Created: "2026-12-22"}})
	f, err := OpenAccounts(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := f.Find("rebecca"); ok {
		t.Fatal("found an account that is not there")
	}
	// Another process (`tracker users add`) edits the file while the server runs.
	time.Sleep(20 * time.Millisecond)
	writeAccountDoc(t, p, []Account{
		{Name: "cipher", Role: RoleEditor, Created: "2026-12-22"},
		{Name: "rebecca", Role: RoleViewer, Created: "2026-12-22"},
	})
	a, ok, err := f.Find("rebecca")
	if err != nil || !ok || a.Role != RoleViewer {
		t.Fatalf("the server did not see an account added to the file: %+v %v %v", a, ok, err)
	}
}

func TestAccountFileUpdateIsValidated(t *testing.T) {
	p := filepath.Join(t.TempDir(), "users.json")
	writeAccountDoc(t, p, []Account{{Name: "cipher", Role: RoleEditor}})
	f, _ := OpenAccounts(p)
	err := f.Update(func(as []Account) ([]Account, error) {
		return append(as, Account{Name: "cipher", Role: RoleViewer}), nil
	})
	if err == nil {
		t.Fatal("an update creating a duplicate account was written")
	}
	as, _ := f.List()
	if len(as) != 1 {
		t.Fatalf("a refused update changed the file: %+v", as)
	}
}

func TestTokenLookup(t *testing.T) {
	p := filepath.Join(t.TempDir(), "users.json")
	raw, entry := NewAPIToken("review worker")
	if !strings.HasPrefix(raw, "trk_") || strings.Contains(entry.Hash, raw) {
		t.Fatalf("token %q / entry %+v: the raw secret must not be stored", raw, entry)
	}
	writeAccountDoc(t, p, []Account{{Name: "claude", Role: RoleEditor, Tokens: []APIToken{entry}}})
	f, _ := OpenAccounts(p)
	if a, ok, _ := f.FindToken(raw); !ok || a.Name != "claude" {
		t.Fatalf("the token did not find its account")
	}
	if _, ok, _ := f.FindToken(raw + "x"); ok {
		t.Fatal("a wrong token found an account")
	}
}

func TestIssuedBefore(t *testing.T) {
	now := time.Now()
	a := Account{}
	if a.IssuedBefore(now) {
		t.Fatal("with no ValidAfter, every session is valid")
	}
	a.ValidAfter = now.UTC().Format(time.RFC3339Nano)
	if !a.IssuedBefore(now.Add(-time.Second)) || a.IssuedBefore(now.Add(time.Second)) {
		t.Fatal("ValidAfter did not divide sessions at its instant")
	}
	a.ValidAfter = "not a time"
	if !a.IssuedBefore(now) {
		t.Fatal("an unreadable ValidAfter re-admitted a session")
	}
}

func TestActivityLogAppends(t *testing.T) {
	p := filepath.Join(t.TempDir(), "logs", "activity.log")
	l, err := OpenActivityLog(p)
	if err != nil {
		t.Fatal(err)
	}
	l.Record(Activity{Event: "signin", User: "cipher"})
	l.Record(Activity{Event: "write", User: "cipher", Method: "PATCH", Path: "/api/x", Status: 200})
	data, _ := os.ReadFile(p)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %q", data)
	}
	var a Activity
	if err := json.Unmarshal([]byte(lines[1]), &a); err != nil || a.User != "cipher" || a.Status != 200 || a.Time == "" {
		t.Fatalf("line 2 = %q (%v)", lines[1], err)
	}
}

func TestCommentAuthorIsRequiredAndOneLine(t *testing.T) {
	root := t.TempDir()
	s := New([]Root{{Name: "w", Path: root}})
	f, err := s.CreateFeature("w", "Demo", "", "cipher")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.Body, " cipher: proposed") {
		t.Fatalf("the proposer is not the author given: %q", f.Body)
	}
	for _, who := range []string{"", "  ", "a:b", "two\nlines"} {
		if _, err := s.Create(f.Slug, "t", "", "", who); !errors.Is(err, ErrInvalid) {
			t.Errorf("Create with author %q: err = %v, want ErrInvalid", who, err)
		}
	}
	tk, err := s.Create(f.Slug, "t", "", "", "rebecca")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tk.Body, " rebecca: created ticket") || strings.Contains(tk.Body, "alice") {
		t.Fatalf("ticket body %q", tk.Body)
	}
	if _, err := s.AppendComment(f.Slug, tk.ID, "x: y", "hello"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a colon in the author was written: %v", err)
	}
}
