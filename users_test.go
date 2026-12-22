package main

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"tracker/internal/store"
)

func runUsersT(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runUsers(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestUsersCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets", "users.json")
	t.Setenv("TRACKER_USERS", "")

	code, out, errs := runUsersT(t, "add", "Cipher", "-users", path, "-display", "Cipher Kuo")
	if code != 0 {
		t.Fatalf("add: %d %s", code, errs)
	}
	pw := regexp.MustCompile(`one-time password: (\S+)`).FindStringSubmatch(out)
	if pw == nil || !strings.Contains(out, "created") {
		t.Fatalf("add output: %q", out)
	}
	f, err := store.OpenAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	a, ok, _ := f.Find("cipher")
	if !ok || a.Role != store.RoleEditor || !a.MustChange || !store.CheckPassword(a.Password, pw[1]) {
		t.Fatalf("stored account %+v (name lower-cased, editor, must change, printed password matches)", a)
	}

	if code, _, _ := runUsersT(t, "add", "cipher", "-users", path); code == 0 {
		t.Fatal("added the same account twice")
	}
	if code, _, _ := runUsersT(t, "add", "a:b", "-users", path); code == 0 {
		t.Fatal("added an account whose name holds a colon")
	}
	if code, _, errs := runUsersT(t, "add", "-users", path, "-role", "viewer", "rebecca"); code != 0 {
		t.Fatalf("add with flags before the name: %s", errs)
	}

	code, out, _ = runUsersT(t, "token", "cipher", "-users", path, "-label", "agent")
	tok := regexp.MustCompile(`(trk_\S+)`).FindStringSubmatch(out)
	if code != 0 || tok == nil {
		t.Fatalf("token: %d %q", code, out)
	}
	if a, ok, _ := f.FindToken(tok[1]); !ok || a.Name != "cipher" {
		t.Fatal("the printed token does not find its account")
	}

	code, out, _ = runUsersT(t, "list", "-users", path)
	if code != 0 || !strings.Contains(out, "rebecca") || !strings.Contains(out, "one-time") {
		t.Fatalf("list: %q", out)
	}

	if code, _, _ := runUsersT(t, "reset", "cipher", "-users", path); code != 0 {
		t.Fatal("reset failed")
	}
	a, _, _ = f.Find("cipher")
	if a.ValidAfter == "" || store.CheckPassword(a.Password, pw[1]) {
		t.Fatal("reset kept the old password or did not sign the account out")
	}

	runUsersT(t, "revoke-tokens", "cipher", "-users", path)
	if _, ok, _ := f.FindToken(tok[1]); ok {
		t.Fatal("a revoked token still works")
	}
	runUsersT(t, "disable", "rebecca", "-users", path)
	if a, _, _ := f.Find("rebecca"); !a.Disabled || a.ValidAfter == "" {
		t.Fatal("disable did not disable and sign out")
	}
	if code, _, _ := runUsersT(t, "remove", "rebecca", "-users", path); code != 0 {
		t.Fatal("remove failed")
	}
	if _, ok, _ := f.Find("rebecca"); ok {
		t.Fatal("removed account is still there")
	}
	if code, _, _ := runUsersT(t, "reset", "nobody", "-users", path); code == 0 {
		t.Fatal("reset of an unknown account succeeded")
	}
	if code, _, errs := runUsersT(t, "list"); code != 2 || !strings.Contains(errs, "-users") {
		t.Fatalf("list without -users: %d %q", code, errs)
	}
}

func TestIsLoopbackAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:8787": true, "localhost:8787": true, "[::1]:8787": true,
		":8787": false, "0.0.0.0:8787": false, "192.168.1.20:8787": false, "tracker.lan:443": false,
	} {
		if got := isLoopbackAddr(addr); got != want {
			t.Errorf("isLoopbackAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}
