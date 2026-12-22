package main

// `tracker users` — manage the accounts of a board served with sign-in.
//
// Accounts are managed here, on the server, by whoever can write the account
// file, rather than from a page in the board: that person is the only one who
// could be trusted with an admin page anyway, and a page would be one more thing
// on the network that can create accounts.
//
// Passwords are never typed here. `add` and `reset` print a generated one-time
// password, and the server makes the person choose their own at first sign-in.
// That keeps passwords out of shell history, and needs no terminal tricks to
// hide what is typed.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"tracker/internal/store"
)

const usersUsage = `usage: tracker users <command> [name] -users <file> [options]

commands:
  add <name>            add an account and print its one-time password
                        (creates the file if it does not exist)
      -role editor|viewer   default editor
      -display "Name"       how the board greets them
  list                  list the accounts
  reset <name>          print a new one-time password and sign them out everywhere
  token <name>          print a new API token for a script or agent (shown once)
      -label text           what the token is for
  revoke-tokens <name>  delete every API token the account holds
  disable <name>        refuse sign-in and sign them out everywhere
  enable <name>         undo disable
  remove <name>         delete the account

-users can also be given as the TRACKER_USERS environment variable.
The file holds password hashes: keep it outside every board, readable only by
the account that runs the server.
`

func runUsers(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "-help" || args[0] == "help" {
		fmt.Fprint(stdout, usersUsage)
		return 0
	}
	cmd := args[0]
	fs := flag.NewFlagSet("tracker users "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("users", os.Getenv("TRACKER_USERS"), "account file")
	role := fs.String("role", store.RoleEditor, "editor or viewer")
	display := fs.String("display", "", "display name")
	label := fs.String("label", "", "token label")

	name, err := parseWithName(fs, args[1:])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *path == "" {
		fmt.Fprintln(stderr, "tracker users: -users <file> is required (or set TRACKER_USERS)")
		return 2
	}
	needsName := cmd != "list"
	if needsName && name == "" {
		fmt.Fprintf(stderr, "tracker users %s: an account name is required\n", cmd)
		return 2
	}
	name = strings.ToLower(name)

	var f *store.AccountFile
	if cmd == "add" {
		if _, statErr := os.Stat(*path); errors.Is(statErr, os.ErrNotExist) {
			if f, err = store.CreateAccountFile(*path); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			fmt.Fprintf(stdout, "created %s\n", f.Path())
		}
	}
	if f == nil {
		if f, err = store.OpenAccounts(*path); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}

	now := time.Now()
	stamp := now.UTC().Format(time.RFC3339Nano)
	switch cmd {
	case "add":
		if !store.ValidAccountName(name) {
			fmt.Fprintf(stderr, "invalid name %q: use a-z, 0-9, ., -, _ (at most 32)\n", name)
			return 2
		}
		pw := store.GeneratePassword()
		hash, err := store.HashPassword(pw)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		err = f.Update(func(as []store.Account) ([]store.Account, error) {
			for _, a := range as {
				if a.Name == name {
					return nil, fmt.Errorf("account %q already exists (use reset for a new password)", name)
				}
			}
			return append(as, store.Account{
				Name: name, Display: strings.TrimSpace(*display), Role: *role,
				Password: hash, MustChange: true, Created: now.Format("2006-01-02"),
			}), nil
		})
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "added %s (%s)\none-time password: %s\n", name, *role, pw)
		fmt.Fprintln(stdout, "They choose their own password when they first sign in.")
	case "list":
		as, err := f.List()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tDISPLAY\tROLE\tPASSWORD\tTOKENS\tSTATE\tCREATED")
		for _, a := range as {
			pw := "set"
			switch {
			case a.Password == "":
				pw = "none"
			case a.MustChange:
				pw = "one-time"
			}
			state := "active"
			if a.Disabled {
				state = "disabled"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", a.Name, a.Display, a.Role, pw, len(a.Tokens), state, a.Created)
		}
		tw.Flush()
	case "reset":
		pw := store.GeneratePassword()
		hash, err := store.HashPassword(pw)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err := editAccount(f, name, func(a *store.Account) {
			a.Password, a.MustChange, a.ValidAfter = hash, true, stamp
		}); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "reset %s, signed out everywhere\none-time password: %s\n", name, pw)
	case "token":
		raw, entry := store.NewAPIToken(*label)
		if err := editAccount(f, name, func(a *store.Account) { a.Tokens = append(a.Tokens, entry) }); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "token %s for %s (shown once; send it as \"Authorization: Bearer <token>\"):\n%s\n", entry.ID, name, raw)
	case "revoke-tokens":
		n := 0
		if err := editAccount(f, name, func(a *store.Account) { n = len(a.Tokens); a.Tokens = nil }); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "revoked %d token(s) of %s\n", n, name)
	case "disable", "enable":
		off := cmd == "disable"
		if err := editAccount(f, name, func(a *store.Account) {
			a.Disabled = off
			if off {
				a.ValidAfter = stamp
			}
		}); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "%sd %s\n", cmd, name)
	case "remove":
		err := f.Update(func(as []store.Account) ([]store.Account, error) {
			for i, a := range as {
				if a.Name == name {
					return append(as[:i], as[i+1:]...), nil
				}
			}
			return nil, fmt.Errorf("%w: %s", store.ErrNoAccount, name)
		})
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "removed %s\n", name)
	default:
		fmt.Fprintf(stderr, "tracker users: unknown command %q\n\n%s", cmd, usersUsage)
		return 2
	}
	return 0
}

// parseWithName parses flags on either side of one positional name.
func parseWithName(fs *flag.FlagSet, args []string) (string, error) {
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return "", nil
	}
	name := rest[0]
	if err := fs.Parse(rest[1:]); err != nil {
		return "", err
	}
	if fs.NArg() > 0 {
		return "", fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	return name, nil
}

func editAccount(f *store.AccountFile, name string, fn func(*store.Account)) error {
	return f.Update(func(as []store.Account) ([]store.Account, error) {
		for i := range as {
			if as[i].Name == name {
				fn(&as[i])
				return as, nil
			}
		}
		return nil, fmt.Errorf("%w: %s", store.ErrNoAccount, name)
	})
}
