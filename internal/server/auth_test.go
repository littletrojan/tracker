package server

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tracker/internal/store"
)

// fastHash encodes a password the way store.HashPassword does, with few
// iterations: the format carries its own count, so the server checks it as is.
func fastHash(t *testing.T, pw string) string {
	t.Helper()
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, pw, salt, 1000, 32)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$1000$%s$%s", enc.EncodeToString(salt), enc.EncodeToString(key))
}

type authBoard struct {
	srv      *httptest.Server
	root     string
	accounts *store.AccountFile
	logPath  string
	token    string
}

// newAuthBoard serves the demo board with sign-in on and three accounts:
// cipher (editor), rebecca (viewer) and claude (editor, token only).
func newAuthBoard(t *testing.T, readOnly bool) *authBoard {
	t.Helper()
	base, root := newTestServer(t)
	base.Close()
	dir := t.TempDir()
	raw, tok := store.NewAPIToken("tests")
	doc, _ := json.Marshal(map[string]any{"accounts": []store.Account{
		{Name: "cipher", Display: "Cipher", Role: store.RoleEditor, Password: fastHash(t, "cipher-password"), Created: "2026-12-22"},
		{Name: "rebecca", Role: store.RoleViewer, Password: fastHash(t, "rebecca-password"), Created: "2026-12-22"},
		{Name: "claude", Role: store.RoleEditor, Tokens: []store.APIToken{tok}, Created: "2026-12-22"},
	}})
	usersPath := filepath.Join(dir, "users.json")
	if err := os.WriteFile(usersPath, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	accounts, err := store.OpenAccounts(usersPath)
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "activity.log")
	al, err := store.OpenActivityLog(logPath)
	if err != nil {
		t.Fatal(err)
	}
	h := NewWithOptions(store.New([]store.Root{{Name: "demo", Path: root}}), nil, readOnly).
		WithOperator("operator").
		WithAuth(AuthOptions{Accounts: accounts}).
		WithActivityLog(al)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &authBoard{srv: srv, root: root, accounts: accounts, logPath: logPath, token: raw}
}

// client is one browser: it keeps its cookies.
func (b *authBoard) client(t *testing.T) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func call(t *testing.T, c *http.Client, method, url string, body any, header ...string) (int, []byte, http.Header) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	r, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	resp, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes(), resp.Header
}

func (b *authBoard) signin(t *testing.T, name, pw string) *http.Client {
	t.Helper()
	c := b.client(t)
	code, body, _ := call(t, c, "POST", b.srv.URL+"/api/signin", map[string]string{"name": name, "password": pw})
	if code != 200 {
		t.Fatalf("sign in as %s: %d %s", name, code, body)
	}
	return c
}

func TestSigninOffByDefault(t *testing.T) {
	srv, root := newTestServer(t)
	code, _, _ := call(t, http.DefaultClient, "POST", srv.URL+"/api/signin", map[string]string{"name": "x", "password": "y"})
	if code != 404 {
		t.Fatalf("sign-in on a board without -users: %d, want 404", code)
	}
	var cfg struct {
		Auth struct {
			Enabled bool            `json:"enabled"`
			User    json.RawMessage `json:"user"`
		} `json:"auth"`
	}
	_, body, _ := call(t, http.DefaultClient, "GET", srv.URL+"/api/config", nil)
	json.Unmarshal(body, &cfg)
	if cfg.Auth.Enabled || cfg.Auth.User != nil {
		t.Fatalf("config = %s, want sign-in off and no user", body)
	}
	// Without sign-in, a comment with no author is signed by the operator,
	// never by a hard-coded name.
	op := DefaultOperator()
	if op == "" {
		t.Skip("no OS account name on this machine")
	}
	code, body, _ = call(t, http.DefaultClient, "POST", srv.URL+"/api/features/demo/tickets/01/comments",
		map[string]string{"text": "unsigned"})
	if code != 200 {
		t.Fatalf("comment: %d %s", code, body)
	}
	data, _ := os.ReadFile(filepath.Join(root, ".scratch", "demo", "issues", "01-first.md"))
	if !strings.Contains(string(data), " "+op+": unsigned") {
		t.Fatalf("an unsigned comment was not signed by the operator %q:\n%s", op, data)
	}
}

func TestAnonymousCallerIsRefused(t *testing.T) {
	b := newAuthBoard(t, false)
	c := b.client(t)
	for _, p := range []string{"/api/features", "/api/workspaces", "/api/features/demo/tickets/01",
		"/api/features/demo/tickets/01/attachments"} {
		if code, _, _ := call(t, c, "GET", b.srv.URL+p, nil); code != 401 {
			t.Errorf("GET %s anonymously: %d, want 401", p, code)
		}
	}
	if code, _, _ := call(t, c, "POST", b.srv.URL+"/api/features/demo/tickets/01/comments",
		map[string]string{"who": "cipher", "text": "pretending"}); code != 401 {
		t.Errorf("anonymous comment claiming to be cipher: %d, want 401", code)
	}
	if code, _, _ := call(t, c, "GET", b.srv.URL+"/api/health", nil); code != 200 {
		t.Errorf("health: %d, want 200", code)
	}
	code, body, _ := call(t, c, "GET", b.srv.URL+"/api/config", nil)
	if code != 200 || !strings.Contains(string(body), `"enabled":true`) || strings.Contains(string(body), `"user"`) {
		t.Errorf("config anonymously: %d %s", code, body)
	}
	// A non-API path is the page itself, which must load to show the form.
	if code, _, _ := call(t, c, "GET", b.srv.URL+"/", nil); code == 401 {
		t.Errorf("the page shell answered 401; it has to load before anyone can sign in")
	}
	// The review endpoint stays loopback-only AND needs an identity.
	if code, _, _ := call(t, c, "POST", b.srv.URL+"/api/features/demo/tickets/01/review",
		map[string]string{"sha": "abc", "verdict": "pass", "by": "agent"}); code != 401 {
		t.Errorf("anonymous review from loopback: %d, want 401", code)
	}
}

func TestSignedInAccountIsTheAuthor(t *testing.T) {
	b := newAuthBoard(t, false)
	c := b.signin(t, "Cipher ", "cipher-password") // name is case- and space-insensitive
	code, body, _ := call(t, c, "GET", b.srv.URL+"/api/config", nil)
	if code != 200 || !strings.Contains(string(body), `"name":"cipher"`) || !strings.Contains(string(body), `"display":"Cipher"`) {
		t.Fatalf("config after sign-in: %s", body)
	}
	// The body claims another author; the account wins.
	code, body, _ = call(t, c, "POST", b.srv.URL+"/api/features/demo/tickets/01/comments",
		map[string]string{"who": "alice", "text": "signed by my account"})
	if code != 200 {
		t.Fatalf("comment: %d %s", code, body)
	}
	data, _ := os.ReadFile(filepath.Join(b.root, ".scratch", "demo", "issues", "01-first.md"))
	if !strings.Contains(string(data), " cipher: signed by my account") || strings.Contains(string(data), "alice") {
		t.Fatalf("the comment is not signed by the signed-in account:\n%s", data)
	}
	code, body, _ = call(t, c, "POST", b.srv.URL+"/api/features/demo/tickets", map[string]string{"title": "new one"})
	if code != 201 || !strings.Contains(string(body), "cipher: created ticket") {
		t.Fatalf("create ticket: %d %s", code, body)
	}
	code, body, _ = call(t, c, "POST", b.srv.URL+"/api/features",
		map[string]string{"workspace": "demo", "title": "An idea"})
	if code != 201 || !strings.Contains(string(body), "cipher: proposed") {
		t.Fatalf("create feature: %d %s", code, body)
	}
}

func TestWrongPasswordLocksOut(t *testing.T) {
	b := newAuthBoard(t, false)
	c := b.client(t)
	bad := map[string]string{"name": "cipher", "password": "guess"}
	for i := 0; i < freeFailures; i++ {
		code, body, _ := call(t, c, "POST", b.srv.URL+"/api/signin", bad)
		if code != 401 || !strings.Contains(string(body), "wrong name or password") {
			t.Fatalf("attempt %d: %d %s", i+1, code, body)
		}
	}
	code, _, hdr := call(t, c, "POST", b.srv.URL+"/api/signin", map[string]string{"name": "cipher", "password": "cipher-password"})
	if code != 429 || hdr.Get("Retry-After") == "" {
		t.Fatalf("after %d failures even the right password must wait: %d (Retry-After %q)", freeFailures, code, hdr.Get("Retry-After"))
	}
	// An unknown name is refused with the same words as a wrong password.
	b2 := newAuthBoard(t, false)
	_, body, _ := call(t, b2.client(t), "POST", b2.srv.URL+"/api/signin", map[string]string{"name": "nobody", "password": "x"})
	if !strings.Contains(string(body), "wrong name or password") {
		t.Fatalf("unknown name: %s", body)
	}
	// A token-only account has no password to sign in with.
	_, body, _ = call(t, b2.client(t), "POST", b2.srv.URL+"/api/signin", map[string]string{"name": "claude", "password": ""})
	if !strings.Contains(string(body), "wrong name or password") {
		t.Fatalf("token-only account signed in with an empty password: %s", body)
	}
}

func TestLimiterDoubles(t *testing.T) {
	now := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	l := newSigninLimiter(func() time.Time { return now })
	for i := 0; i < freeFailures-1; i++ {
		l.fail("k")
	}
	if l.blocked("k") != 0 {
		t.Fatal("blocked before the free failures ran out")
	}
	want := []time.Duration{1, 2, 4, 8, 16, 16}
	for _, m := range want {
		l.fail("k")
		if got := l.blocked("k"); got != m*time.Minute {
			t.Fatalf("lock = %v, want %v", got, m*time.Minute)
		}
	}
	l.succeed("k")
	if l.blocked("k") != 0 {
		t.Fatal("a success did not clear the key")
	}
}

func TestViewerReadsButCannotWrite(t *testing.T) {
	b := newAuthBoard(t, false)
	c := b.signin(t, "rebecca", "rebecca-password")
	if code, _, _ := call(t, c, "GET", b.srv.URL+"/api/features", nil); code != 200 {
		t.Fatalf("viewer read: %d", code)
	}
	code, body, _ := call(t, c, "POST", b.srv.URL+"/api/features/demo/tickets/01/comments", map[string]string{"text": "hi"})
	if code != 403 || !strings.Contains(string(body), "not change it") {
		t.Fatalf("viewer comment: %d %s", code, body)
	}
	if code, _, _ := call(t, c, "PATCH", b.srv.URL+"/api/features/demo/tickets/01", map[string]string{"stage": "done"}); code != 403 {
		t.Fatalf("viewer stage move: %d, want 403", code)
	}
}

func TestBearerToken(t *testing.T) {
	b := newAuthBoard(t, false)
	c := b.client(t)
	code, body, _ := call(t, c, "POST", b.srv.URL+"/api/features/demo/tickets/01/comments",
		map[string]string{"who": "cipher", "text": "from the agent"}, "Authorization", "Bearer "+b.token)
	if code != 200 {
		t.Fatalf("token comment: %d %s", code, body)
	}
	data, _ := os.ReadFile(filepath.Join(b.root, ".scratch", "demo", "issues", "01-first.md"))
	if !strings.Contains(string(data), " claude: from the agent") {
		t.Fatalf("a token's comment is not signed by the token's account:\n%s", data)
	}
	for _, hdr := range []string{"Bearer " + b.token + "x", "Bearer ", "Basic Y2lwaGVyOng="} {
		if code, _, _ := call(t, c, "GET", b.srv.URL+"/api/features", nil, "Authorization", hdr); code != 401 {
			t.Errorf("Authorization %q: %d, want 401", hdr, code)
		}
	}
}

func TestOneTimePasswordMustBeChanged(t *testing.T) {
	b := newAuthBoard(t, false)
	if err := b.accounts.Update(func(as []store.Account) ([]store.Account, error) {
		for i := range as {
			if as[i].Name == "cipher" {
				as[i].MustChange = true
			}
		}
		return as, nil
	}); err != nil {
		t.Fatal(err)
	}
	c := b.signin(t, "cipher", "cipher-password")
	other := b.signin(t, "cipher", "cipher-password") // a second browser
	if code, body, _ := call(t, c, "GET", b.srv.URL+"/api/features", nil); code != 403 || !strings.Contains(string(body), "new password") {
		t.Fatalf("before choosing a password: %d %s", code, body)
	}
	if code, _, _ := call(t, c, "POST", b.srv.URL+"/api/account/password",
		map[string]string{"current": "wrong-password", "next": "a brand new one"}); code != 403 {
		t.Fatalf("wrong current password: %d, want 403", code)
	}
	if code, _, _ := call(t, c, "POST", b.srv.URL+"/api/account/password",
		map[string]string{"current": "cipher-password", "next": "short"}); code != 400 {
		t.Fatalf("too-short new password: %d, want 400", code)
	}
	code, body, _ := call(t, c, "POST", b.srv.URL+"/api/account/password",
		map[string]string{"current": "cipher-password", "next": "a brand new one"})
	if code != 200 {
		t.Fatalf("change password: %d %s", code, body)
	}
	if code, _, _ := call(t, c, "GET", b.srv.URL+"/api/features", nil); code != 200 {
		t.Fatalf("this browser after the change: %d, want 200", code)
	}
	if code, _, _ := call(t, other, "GET", b.srv.URL+"/api/features", nil); code != 401 {
		t.Fatalf("the other browser after the change: %d, want 401 — a password change signs out everywhere else", code)
	}
	if code, _, _ := call(t, b.client(t), "POST", b.srv.URL+"/api/signin",
		map[string]string{"name": "cipher", "password": "a brand new one"}); code != 200 {
		t.Fatalf("sign in with the new password: %d", code)
	}
}

func TestAccountFileEditsSignOut(t *testing.T) {
	b := newAuthBoard(t, false)
	c := b.signin(t, "cipher", "cipher-password")
	// `tracker users reset` in another process: it moves ValidAfter forward.
	time.Sleep(10 * time.Millisecond)
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	if err := b.accounts.Update(func(as []store.Account) ([]store.Account, error) {
		as[0].ValidAfter = stamp
		return as, nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := call(t, c, "GET", b.srv.URL+"/api/features", nil); code != 401 {
		t.Fatalf("a session from before a reset still works: %d", code)
	}
	c = b.signin(t, "cipher", "cipher-password")
	b.accounts.Update(func(as []store.Account) ([]store.Account, error) {
		as[0].Disabled = true
		return as, nil
	})
	if code, _, _ := call(t, c, "GET", b.srv.URL+"/api/features", nil); code != 401 {
		t.Fatalf("a disabled account's session still works: %d", code)
	}
}

func TestSignout(t *testing.T) {
	b := newAuthBoard(t, false)
	c := b.signin(t, "cipher", "cipher-password")
	if code, _, _ := call(t, c, "POST", b.srv.URL+"/api/signout", nil); code != 204 {
		t.Fatalf("sign out: %d", code)
	}
	if code, _, _ := call(t, c, "GET", b.srv.URL+"/api/features", nil); code != 401 {
		t.Fatalf("after sign-out: %d, want 401", code)
	}
}

func TestActivityLogRecordsWho(t *testing.T) {
	b := newAuthBoard(t, false)
	call(t, b.client(t), "POST", b.srv.URL+"/api/signin", map[string]string{"name": "cipher", "password": "nope"})
	c := b.signin(t, "cipher", "cipher-password")
	call(t, c, "GET", b.srv.URL+"/api/features", nil)
	call(t, c, "PATCH", b.srv.URL+"/api/features/demo/tickets/01", map[string]any{"stage": "doing"})
	data, _ := os.ReadFile(b.logPath)
	var events []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var a store.Activity
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		events = append(events, a.Event+"/"+a.User+"/"+a.Method)
		if a.Remote == "" {
			t.Errorf("line %q has no address", line)
		}
	}
	got := strings.Join(events, " ")
	if got != "signin-refused/cipher/ signin/cipher/ write/cipher/PATCH" {
		t.Fatalf("activity = %s", got)
	}
}

func TestMirrorWithSignin(t *testing.T) {
	b := newAuthBoard(t, true)
	c := b.signin(t, "cipher", "cipher-password")
	if code, _, _ := call(t, c, "GET", b.srv.URL+"/api/features", nil); code != 200 {
		t.Fatalf("read on a mirror: %d", code)
	}
	code, body, _ := call(t, c, "POST", b.srv.URL+"/api/features/demo/tickets/01/comments", map[string]string{"text": "x"})
	if code != 403 || !strings.Contains(string(body), "mirror") {
		t.Fatalf("write on a mirror, signed in as an editor: %d %s", code, body)
	}
}
