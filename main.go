// Command tracker is an issue tracker: a graphical board over .scratch/ markdown
// tickets. It serves a REST API and the embedded static frontend from one binary,
// spanning one or more workspace roots.
//
// On a workstation it needs no login. Served to a network with -users, it signs
// people in (internal/server/auth.go); `tracker users` manages the accounts.
package main

import (
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tracker/internal/server"
	"tracker/internal/store"
)

//go:embed all:frontend/out
var frontendFS embed.FS

func main() {
	if len(os.Args) > 1 && os.Args[1] == "users" {
		os.Exit(runUsers(os.Args[2:], os.Stdout, os.Stderr))
	}

	// --workspaces is a comma-separated list of roots. Each entry is either
	// "name=path" or a bare "path" (name defaults to the dir's base name).
	// Example: --workspaces "tracker=.,example=/path/to/another-board"
	workspaces := flag.String("workspaces", ".", "comma-separated workspace roots (name=path or path)")
	addr := flag.String("addr", "127.0.0.1:8787", "listen address")
	readOnly := flag.Bool("read-only", false,
		"serve a read-only MIRROR: refuse every mutating request, and never write to the workspace")
	// Two maintenance runs that exit instead of serving. Both REPORT by default
	// and write only with -apply: one adds files to the workspace, the other
	// changes what a gate says on tickets people are already looking at.
	allowOrigin := flag.String("allow-origin", "",
		"comma-separated origins allowed to call the API cross-origin, e.g. http://localhost:3000 "+
			"for `next dev` (default none: the SPA is served same-origin)")
	allowHost := flag.String("allow-host", "",
		"comma-separated DNS names this board may be reached by; IP addresses and localhost "+
			"are always accepted (guards against DNS rebinding)")
	importReviews := flag.String("import-reviews", "",
		"import commit-review records from this directory into the board's review sidecars, then exit "+
			"(\"auto\" = ~/experiments/commit-review/var/reviews)")
	gateReport := flag.Bool("gate-report", false,
		"report every ticket whose stored code-review gate differs from the one derived from its findings, then exit")
	apply := flag.Bool("apply", false,
		"with -import-reviews or -gate-report: write the changes (without it, both only report)")
	includeShipped := flag.Bool("include-shipped", false,
		"with -gate-report -apply: also write the gate on tickets whose code has already shipped "+
			"(held back by default — an imported finding with no fix record reads as open, which on "+
			"shipped work is a question for a human, not a verdict)")
	// Serving to a network (added 2026-12-22). See README, "Serving a board on
	// an intranet".
	usersPath := flag.String("users", "",
		"turn sign-in on, with the accounts in this file (manage it with `tracker users`); "+
			"keep it outside every board")
	activityLog := flag.String("activity-log", "",
		"append sign-ins and every write request to this file (default with -users: activity.log beside the account file)")
	sessionDays := flag.Int("session-days", 7, "with -users: how long a sign-in lasts")
	tlsCert := flag.String("tls-cert", "", "serve HTTPS with this certificate (PEM); needs -tls-key")
	tlsKey := flag.String("tls-key", "", "the private key for -tls-cert (PEM)")
	allowPlainHTTP := flag.Bool("allow-plain-http", false,
		"with -users on a network address: serve sign-in without HTTPS anyway (passwords cross the network readable)")
	operator := flag.String("user", "",
		"without -users: the author of what this board writes when a request does not say (default: the OS account)")
	flag.Parse()

	roots, err := parseWorkspaces(*workspaces)
	if err != nil {
		log.Fatal(err)
	}

	if *importReviews != "" {
		runImport(store.New(roots), *importReviews, *apply)
		return
	}
	if *gateReport {
		runGateReport(store.New(roots), *apply, *includeShipped)
		return
	}

	static, err := fs.Sub(frontendFS, "frontend/out")
	if err != nil {
		log.Fatalf("embed: %v", err)
	}

	st := store.New(roots)
	// Give every feature its short handle before serving. Idempotent and
	// append-only, so it also catches a feature directory created by hand — the
	// invariant "every feature has a ref" is maintained by the server rather than
	// by whoever remembers to run a migration.
	//
	// SKIPPED on a mirror, and this is not a detail: it writes spec.md files. A
	// "read-only" service that rewrites its own data on every restart is a
	// contradiction, and on a mirror it could mint refs that disagree with the
	// machine that owns the board.
	if *readOnly {
		log.Printf("tracker: READ-ONLY mirror — mutating requests refused, workspace never written")
	} else if assigned, err := st.BackfillRefs(); err != nil {
		log.Printf("tracker: WARNING could not assign feature refs: %v", err)
	} else if len(assigned) > 0 {
		log.Printf("tracker: assigned feature refs: %s", strings.Join(assigned, ", "))
	}

	h := server.NewWithOptions(st, static, *readOnly).WithAccess(server.Access{
		Origins: splitList(*allowOrigin),
		Hosts:   splitList(*allowHost),
	})
	if *operator != "" {
		h = h.WithOperator(*operator)
	}

	useTLS := *tlsCert != "" || *tlsKey != ""
	if useTLS && (*tlsCert == "" || *tlsKey == "") {
		log.Fatal("tracker: -tls-cert and -tls-key go together")
	}
	onNetwork := !isLoopbackAddr(*addr)

	if *usersPath != "" {
		accounts, err := store.OpenAccounts(*usersPath)
		if err != nil {
			log.Fatalf("tracker: %v\n  create it with: tracker users add <name> -users %s", err, *usersPath)
		}
		list, err := accounts.List()
		if err != nil {
			log.Fatal(err)
		}
		if len(list) == 0 {
			log.Fatalf("tracker: %s has no accounts, so nobody could sign in\n  add one with: tracker users add <name> -users %s",
				accounts.Path(), *usersPath)
		}
		// A password sent over plain HTTP on a network can be read by anyone on
		// the path. Refuse rather than warn: a warning in a service log is read
		// after the fact, if at all.
		if onNetwork && !useTLS && !*allowPlainHTTP {
			log.Fatalf("tracker: sign-in on %s without HTTPS would send passwords readable on the network.\n"+
				"  give -tls-cert and -tls-key (see README, \"Serving a board on an intranet\"),\n"+
				"  or -allow-plain-http if you accept that", *addr)
		}
		if onNetwork && !useTLS {
			log.Printf("tracker: WARNING sign-in over plain HTTP (-allow-plain-http): passwords cross the network readable")
		}
		if *operator != "" {
			log.Printf("tracker: -user is ignored with -users: authors are the signed-in accounts")
		}
		h = h.WithAuth(server.AuthOptions{Accounts: accounts, SessionTTL: time.Duration(*sessionDays) * 24 * time.Hour})
		log.Printf("tracker: sign-in ON — %d account(s) in %s", len(list), accounts.Path())
		if *activityLog == "" {
			*activityLog = filepath.Join(filepath.Dir(accounts.Path()), "activity.log")
		}
	} else if onNetwork && !*readOnly {
		log.Printf("tracker: WARNING listening on %s with no sign-in: anyone who can reach it can change the board "+
			"(give -users, or -read-only for a mirror)", *addr)
	}
	if *activityLog != "" {
		al, err := store.OpenActivityLog(*activityLog)
		if err != nil {
			log.Fatalf("tracker: activity log: %v", err)
		}
		h = h.WithActivityLog(al)
		log.Printf("tracker: activity log %s", al.Path())
	}

	names := make([]string, len(roots))
	for i, r := range roots {
		names[i] = r.Name + "=" + r.Path
	}
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	log.Printf("tracker: workspaces=[%s] listening on %s://%s", strings.Join(names, " "), scheme, *addr)
	// ReadHeaderTimeout: a server on a network must not let a client hold a
	// connection open by sending its headers one byte at a time.
	srv := &http.Server{Addr: *addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	if useTLS {
		err = srv.ListenAndServeTLS(*tlsCert, *tlsKey)
	} else {
		err = srv.ListenAndServe()
	}
	if err != nil {
		log.Fatal(err)
	}
}

// isLoopbackAddr reports whether a listen address is reachable only from this
// machine. An empty host (":8787") or 0.0.0.0 listens on every interface.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func parseWorkspaces(spec string) ([]store.Root, error) {
	var roots []store.Root
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, path := "", part
		if i := strings.Index(part, "="); i >= 0 {
			name, path = strings.TrimSpace(part[:i]), strings.TrimSpace(part[i+1:])
		}
		path = expandHome(path)
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(abs); err != nil {
			return nil, err
		}
		if name == "" {
			name = filepath.Base(abs)
		}
		roots = append(roots, store.Root{Name: name, Path: abs})
	}
	if len(roots) == 0 {
		return nil, os.ErrInvalid
	}
	return roots, nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// runImport folds commit-review's own records into the board, or says what it would
// fold in. Printed as a table rather than JSON: a human reads this once, before
// deciding to run it for real.
func runImport(st *store.Store, dir string, apply bool) {
	if dir == "auto" {
		dir = store.DefaultReviewRecordsDir()
	}
	rep, err := st.ImportReviewRecords(dir, apply)
	if err != nil {
		log.Fatalf("import: %v", err)
	}
	mode := "DRY RUN — nothing was written (add -apply)"
	if apply {
		mode = "APPLIED"
	}
	fmt.Printf("import from %s\n%s\n", dir, mode)
	fmt.Printf("  records: %d scanned, %d folded in, %d skipped (no ticket, not reviewed, or another board)\n",
		rep.Scanned, rep.Imported, rep.Skipped)
	if rep.OnShipped > 0 {
		fmt.Printf("  %d ticket(s) marked SHIPPED below: their findings import as open because no fix was recorded,\n", rep.OnShipped)
		fmt.Println("  which on shipped code is a question for a human. -gate-report holds those gate writes back.")
	}
	if len(rep.Tickets) == 0 {
		fmt.Println("  no ticket on this board matched a record")
	}
	for _, t := range rep.Tickets {
		gate := t.GateStored
		if gate == "" {
			gate = "—"
		}
		mark := ""
		if t.Shipped {
			mark = "  SHIPPED"
		}
		fmt.Printf("  %-12s #%-4s %2d review(s) %3d finding(s) %2d blocking open · gate %s -> %s%s\n",
			t.Feature, t.Ticket, t.Reviews, t.Findings, t.Blocking, gate, t.GateDerived, mark)
	}
	for _, p := range rep.Problems {
		fmt.Printf("  PROBLEM %s\n", p)
	}
}

// runGateReport is the migration step the feature spec asks for: compute the
// derived gate over the whole board and show what would change, BEFORE anything
// changes.
func runGateReport(st *store.Store, apply, includeShipped bool) {
	changes, err := st.GateMigration("", apply, includeShipped)
	if err != nil {
		log.Fatalf("gate report: %v", err)
	}
	mode := "DRY RUN — nothing was written (add -apply)"
	if apply {
		mode = "APPLIED"
	}
	fmt.Println(mode)
	if len(changes) == 0 {
		fmt.Println("  no ticket's stored gate disagrees with its findings")
		return
	}
	held := 0
	for _, c := range changes {
		stored := c.Stored
		if stored == "" {
			stored = "(none)"
		}
		mark := " "
		if c.Held {
			mark, held = "HELD — already shipped:", held+1
		} else if c.Shipped {
			mark = "shipped:"
		}
		fmt.Printf("  %s %-10s %-14s #%-4s %-6s -> %-4s  %d blocking open  %s\n",
			mark, c.Workspace, c.Feature, c.Ticket, stored, c.Derived, c.Blocking, c.Title)
	}
	if held > 0 {
		fmt.Printf("  %d row(s) held: the code already shipped, so the gate is not rewritten by a bulk run.\n", held)
		fmt.Println("  Check whether those findings were fixed (and record the sha), or re-run with -include-shipped.")
	}
}

// splitList reads a comma-separated flag; empty items are dropped.
func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
