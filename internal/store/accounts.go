package store

// Accounts — who may sign in to a board served on a network (added 2026-12-22).
//
// DECIDED 2026-12-22 by the owner: the board is deployed as an intranet server
// for more than one person, so it signs people in. Until then it had no login by
// design, and every author it wrote was one hard-coded name. Sign-in is OFF
// unless the server is started with -users; a board on a workstation behaves
// exactly as before.
//
// THE FILE IS NOT IN ANY WORKSPACE. A board is a git repository that people
// clone and push, and a credential file committed with a board is published with
// it. -users names the file explicitly, and nothing here derives its path from a
// workspace root.
//
// Accounts are local, not a third-party sign-in. An intranet server cannot be
// assumed to reach an outside identity provider, and two or three people do not
// justify running one.
//
// Passwords are stored as PBKDF2-HMAC-SHA256 (standard library, so the module
// keeps no dependencies), API tokens as SHA-256 of a 160-bit random secret. A
// token is high-entropy, so a slow hash would add nothing; a password is not.

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The two roles. There is no admin role: accounts are managed with the
// `tracker users` command on the server, by whoever can read the file, which is
// the only person who could be trusted with an admin role anyway.
const (
	RoleEditor = "editor"
	RoleViewer = "viewer"
)

// Account is one person or agent that may sign in.
type Account struct {
	// Name is the sign-in name and the author written on comments. It is a
	// stable key, so it is restricted to what a comment line can carry.
	Name string `json:"name"`
	// Display is how the page greets the account. Absent means Name.
	Display string `json:"display,omitempty"`
	// Role is required: a missing role is refused rather than read as either
	// of the two, because both readings are a guess about someone's access.
	Role string `json:"role"`
	// Password is the encoded hash. Absent means the account cannot sign in
	// with a password — an agent that only uses API tokens.
	Password string `json:"password,omitempty"`
	// MustChange is set by `tracker users add` and `reset`, whose passwords
	// are generated and printed. Until the person picks their own, the
	// server answers nothing but the password change.
	MustChange bool       `json:"mustChange,omitempty"`
	Tokens     []APIToken `json:"tokens,omitempty"`
	Disabled   bool       `json:"disabled,omitempty"`
	Created    string     `json:"created"`
	// ValidAfter (RFC 3339) refuses every session issued before it. A reset,
	// a password change or a disable moves it forward, which signs the account
	// out everywhere — including the server process, which does not share
	// memory with the `tracker users` command that edited the file.
	ValidAfter string `json:"validAfter,omitempty"`
}

// APIToken is a credential for a script or an agent, sent as a bearer token.
type APIToken struct {
	ID      string `json:"id"`
	Label   string `json:"label,omitempty"`
	Hash    string `json:"hash"`
	Created string `json:"created"`
}

// DisplayName is what the page shows for the account.
func (a Account) DisplayName() string {
	if a.Display != "" {
		return a.Display
	}
	return a.Name
}

// IssuedBefore reports whether a session issued at t predates ValidAfter.
func (a Account) IssuedBefore(t time.Time) bool {
	if a.ValidAfter == "" {
		return false
	}
	va, err := time.Parse(time.RFC3339Nano, a.ValidAfter)
	if err != nil {
		// An unreadable stamp must not quietly re-admit old sessions.
		return true
	}
	return t.Before(va)
}

var accountNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// ValidAccountName reports whether n can be a sign-in name. Lower case only, so
// "Cipher" and "cipher" cannot become two people.
func ValidAccountName(n string) bool { return accountNameRe.MatchString(n) }

func validateAccounts(as []Account) error {
	seen := map[string]bool{}
	tokenIDs := map[string]bool{}
	for _, a := range as {
		if !ValidAccountName(a.Name) {
			return fmt.Errorf("%w: account name %q (use a-z, 0-9, ., -, _; at most 32)", ErrInvalid, a.Name)
		}
		if seen[a.Name] {
			return fmt.Errorf("%w: duplicate account %q", ErrInvalid, a.Name)
		}
		seen[a.Name] = true
		if a.Role != RoleEditor && a.Role != RoleViewer {
			return fmt.Errorf("%w: account %q role %q (use %q or %q)", ErrInvalid, a.Name, a.Role, RoleEditor, RoleViewer)
		}
		if strings.ContainsAny(a.Display, "\r\n") || len(a.Display) > 64 {
			return fmt.Errorf("%w: account %q display name must be one line of at most 64 characters", ErrInvalid, a.Name)
		}
		for _, t := range a.Tokens {
			if t.ID == "" || !strings.HasPrefix(t.Hash, "sha256:") {
				return fmt.Errorf("%w: account %q has a malformed token entry", ErrInvalid, a.Name)
			}
			if tokenIDs[t.ID] {
				return fmt.Errorf("%w: token id %q appears twice", ErrInvalid, t.ID)
			}
			tokenIDs[t.ID] = true
		}
	}
	return nil
}

// AccountFile is the -users file, re-read whenever it changes on disk so that
// `tracker users` can edit it while the server runs.
type AccountFile struct {
	path string

	mu    sync.Mutex
	list  []Account
	mtime time.Time
	size  int64
}

// OpenAccounts reads the account file. A missing file is an error, not an empty
// list: sign-in with no accounts is a server nobody can use, and the operator
// should hear that at start-up rather than at the first sign-in.
func OpenAccounts(path string) (*AccountFile, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	a := &AccountFile{path: abs}
	if _, err := a.List(); err != nil {
		return nil, err
	}
	return a, nil
}

// CreateAccountFile makes an empty account file, refusing to overwrite one.
func CreateAccountFile(path string) (*AccountFile, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err == nil {
		return nil, fmt.Errorf("%w: %s already exists", ErrInvalid, abs)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return nil, err
	}
	if err := writeAccounts(abs, []Account{}); err != nil {
		return nil, err
	}
	return &AccountFile{path: abs}, nil
}

// Path is the file's absolute path.
func (f *AccountFile) Path() string { return f.path }

// List returns every account, re-reading the file if it changed.
func (f *AccountFile) List() ([]Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.refreshLocked(); err != nil {
		return nil, err
	}
	return append([]Account(nil), f.list...), nil
}

func (f *AccountFile) refreshLocked() error {
	fi, err := os.Stat(f.path)
	if err != nil {
		return fmt.Errorf("account file %s: %w", f.path, err)
	}
	if f.list != nil && fi.ModTime().Equal(f.mtime) && fi.Size() == f.size {
		return nil
	}
	data, err := os.ReadFile(f.path)
	if err != nil {
		return fmt.Errorf("account file %s: %w", f.path, err)
	}
	var doc struct {
		Accounts []Account `json:"accounts"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("account file %s does not parse: %w", f.path, err)
	}
	if doc.Accounts == nil {
		doc.Accounts = []Account{}
	}
	if err := validateAccounts(doc.Accounts); err != nil {
		return fmt.Errorf("account file %s: %w", f.path, err)
	}
	f.list, f.mtime, f.size = doc.Accounts, fi.ModTime(), fi.Size()
	return nil
}

// Find returns the named account.
func (f *AccountFile) Find(name string) (Account, bool, error) {
	as, err := f.List()
	if err != nil {
		return Account{}, false, err
	}
	for _, a := range as {
		if a.Name == name {
			return a, true, nil
		}
	}
	return Account{}, false, nil
}

// FindToken returns the account holding the bearer token raw.
func (f *AccountFile) FindToken(raw string) (Account, bool, error) {
	as, err := f.List()
	if err != nil {
		return Account{}, false, err
	}
	want := tokenHash(raw)
	for _, a := range as {
		for _, t := range a.Tokens {
			if subtle.ConstantTimeCompare([]byte(t.Hash), []byte(want)) == 1 {
				return a, true, nil
			}
		}
	}
	return Account{}, false, nil
}

// Update applies fn to the current list and writes the result atomically.
func (f *AccountFile) Update(fn func([]Account) ([]Account, error)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.refreshLocked(); err != nil {
		return err
	}
	next, err := fn(append([]Account(nil), f.list...))
	if err != nil {
		return err
	}
	if err := validateAccounts(next); err != nil {
		return err
	}
	if err := writeAccounts(f.path, next); err != nil {
		return err
	}
	f.list = nil // force a re-read, which also records the new mtime
	return f.refreshLocked()
}

func writeAccounts(path string, as []Account) error {
	doc, err := json.MarshalIndent(map[string]any{"accounts": as}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	// 0600: the file holds password hashes. Windows ignores the bits; there the
	// protection is the directory's ACL, which the README says to set.
	if err := os.WriteFile(tmp, append(doc, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---------------------------------------------------------------- secrets

// passwordIterations is OWASP's 2023 figure for PBKDF2-HMAC-SHA256. A variable
// only so tests can make hashing cheap; stored hashes carry their own count.
var passwordIterations = 600_000

const (
	MinPasswordLen = 10
	maxPasswordLen = 256
)

// CheckPasswordRules refuses a password a person may not choose.
func CheckPasswordRules(pw string) error {
	if len([]rune(pw)) < MinPasswordLen {
		return fmt.Errorf("%w: a password needs at least %d characters", ErrInvalid, MinPasswordLen)
	}
	if len(pw) > maxPasswordLen {
		return fmt.Errorf("%w: a password may be at most %d bytes", ErrInvalid, maxPasswordLen)
	}
	return nil
}

// HashPassword encodes pw as "pbkdf2-sha256$<iterations>$<salt>$<key>".
func HashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, pw, salt, passwordIterations, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", passwordIterations, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// CheckPassword reports whether pw matches the encoded hash. A malformed hash
// never matches.
func CheckPassword(encoded, pw string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// GeneratePassword returns a random password for `tracker users add/reset`.
// 26 base32 characters, 130 bits.
func GeneratePassword() string { return rand.Text() }

// NewAPIToken returns a fresh token: the raw secret, shown once, and the entry
// to store, which holds only its hash.
func NewAPIToken(label string) (raw string, entry APIToken) {
	raw = "trk_" + strings.ToLower(rand.Text())
	idBytes := make([]byte, 4)
	_, _ = rand.Read(idBytes)
	return raw, APIToken{
		ID:      hex.EncodeToString(idBytes),
		Label:   strings.TrimSpace(label),
		Hash:    tokenHash(raw),
		Created: time.Now().Format("2006-01-02"),
	}
}

func tokenHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ErrNoAccount is returned by account edits naming an account that is not there.
var ErrNoAccount = errors.New("no such account")
