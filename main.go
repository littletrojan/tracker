// Command tracker is a local, single-user issue-tracker: a graphical board over
// .scratch/ markdown tickets. It serves a REST API and the embedded static
// frontend from one binary, spanning one or more workspace roots.
package main

import (
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"tracker/internal/server"
	"tracker/internal/store"
)

//go:embed all:frontend/out
var frontendFS embed.FS

func main() {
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

	names := make([]string, len(roots))
	for i, r := range roots {
		names[i] = r.Name + "=" + r.Path
	}
	log.Printf("tracker: workspaces=[%s] listening on http://%s", strings.Join(names, " "), *addr)
	if err := http.ListenAndServe(*addr, h); err != nil {
		log.Fatal(err)
	}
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
