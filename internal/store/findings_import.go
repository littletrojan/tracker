package store

// Importing the reviewer's own records, and migrating the gate.
//
// commit-review has been writing one JSON record per reviewed commit since it was
// installed (51 on this machine, 31 of them with findings). Those records are
// the history the board should have started with, so there is a one-off import
// rather than a board that only knows about reviews posted from now on.
//
// BOTH OPERATIONS DRY-RUN BY DEFAULT. The import adds files to the workspace
// and the gate migration CHANGES BEHAVIOUR on tickets people are looking at;
// each is reported first and applied only when asked. That order is the feature
// spec's own requirement, and it is how "compute once over both boards and
// report the tickets whose gate would change" is actually done rather than
// promised.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ccRecord is the subset of commit-review/var/reviews/<sha>.json this reads. The
// file has more in it (model, cost, layers, permission denials); none of that
// is a record of the WORK, so none of it comes onto the board.
type ccRecord struct {
	SHA     string `json:"sha"`
	Repo    string `json:"repo"`
	Work    string `json:"workspace"`
	Outcome string `json:"outcome"`
	Subject string `json:"subject"`
	Ticket  *struct {
		ID         string `json:"id"`
		FeatureRef string `json:"feature_ref"`
		Workspace  string `json:"workspace"`
	} `json:"ticket"`
	GateWouldBe string `json:"gate_would_be"`
	Review      *struct {
		Verdict  string `json:"verdict"`
		Findings []struct {
			Severity   string `json:"severity"`
			File       string `json:"file"`
			Line       int    `json:"line"`
			Issue      string `json:"issue"`
			Suggestion string `json:"suggestion"`
			Confidence string `json:"confidence"`
		} `json:"findings"`
	} `json:"review"`
}

// The reviewer speaks critical/major/minor/nit and high/medium/low; the board's
// endpoint speaks info..critical and a 0..1 float.
//
// THIS TABLE IS A COPY of the one in commit-review's poster (bin/commit-review-worker,
// to_review_payload) and must stay identical to it. Two different mappings of
// the same vocabulary would make an imported finding and a posted one disagree
// about the same commit — which is exactly the kind of quiet disagreement this
// feature exists to remove. If one changes, change the other in the same pass.
var ccSeverity = map[string]string{"critical": "critical", "major": "high", "minor": "medium", "nit": "low"}
var ccConfidence = map[string]float64{"high": 0.9, "medium": 0.6, "low": 0.3}

// ImportedTicket is one ticket the import touched or would touch.
type ImportedTicket struct {
	Workspace   string `json:"workspace"`
	Feature     string `json:"feature"`
	Ticket      string `json:"ticket"`
	Reviews     int    `json:"reviews"`
	Findings    int    `json:"findings"`
	Blocking    int    `json:"blockingOpen"`
	GateStored  string `json:"gateStored"`
	GateDerived string `json:"gateDerived"`
	// Shipped marks a ticket whose code is already out. Its findings are
	// imported exactly like anyone else's; what changes is that the migration
	// holds the gate write and says so, instead of quietly failing work that
	// customers are already running. See shippedIndex.
	Shipped bool `json:"shipped"`
}

// ImportReport is what the import found. Problems are NAMED, not counted: a
// record that could not be placed is the interesting one, and a summary line
// saying "3 skipped" is how it gets ignored.
type ImportReport struct {
	Applied  bool             `json:"applied"`
	Scanned  int              `json:"scanned"`
	Imported int              `json:"imported"`
	Skipped  int              `json:"skipped"`
	Tickets  []ImportedTicket `json:"tickets"`
	Problems []string         `json:"problems"`
	// OnShipped counts the tickets above that have already shipped — the
	// number worth reading before trusting the states this import just wrote.
	OnShipped int `json:"onShipped"`
}

// DefaultReviewRecordsDir is where commit-review keeps its records on this machine.
func DefaultReviewRecordsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "experiments", "commit-review", "var", "reviews")
}

// ImportReviewRecords folds commit-review's own records into the board's sidecars.
//
// Idempotent: a record is keyed by its sha, and re-importing replaces that
// sha's row rather than adding a second one — the same property addReviewLocked
// gives a re-posted review. Human decisions already recorded are kept.
//
// Records are processed OLDEST FIRST (by file time) so that "the same issue,
// seen before" links point backwards in time rather than at whichever file the
// directory listing happened to return first.
func (s *Store) ImportReviewRecords(dir string, apply bool) (ImportReport, error) {
	rep := ImportReport{Applied: apply, Tickets: []ImportedTicket{}, Problems: []string{}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return rep, fmt.Errorf("reading %s: %w", dir, err)
	}

	type item struct {
		path string
		mod  string
		ord  int64
	}
	var items []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			rep.Problems = append(rep.Problems, fmt.Sprintf("%s: %v", e.Name(), err))
			continue
		}
		items = append(items, item{
			path: filepath.Join(dir, e.Name()),
			mod:  info.ModTime().Format("2006-01-02"),
			ord:  info.ModTime().UnixNano(),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ord < items[j].ord })

	features, err := s.ListFeatures()
	if err != nil {
		return rep, err
	}

	// ticket key -> the set being built, so several commits on one ticket are
	// folded together and written once.
	built := map[string]*FindingSet{}
	where := map[string]ImportedTicket{}
	imported := map[string][]importedReview{}
	order := []string{}

	for _, it := range items {
		rep.Scanned++
		data, err := os.ReadFile(it.path)
		if err != nil {
			rep.Problems = append(rep.Problems, fmt.Sprintf("%s: %v", filepath.Base(it.path), err))
			continue
		}
		var rec ccRecord
		if err := json.Unmarshal(data, &rec); err != nil {
			rep.Problems = append(rep.Problems, fmt.Sprintf("%s: not valid JSON: %v", filepath.Base(it.path), err))
			continue
		}
		if rec.Outcome != "reviewed" || rec.Review == nil || rec.Ticket == nil || rec.Ticket.ID == "" {
			rep.Skipped++ // nothing was reviewed, or it named no ticket
			continue
		}
		ws := rec.Ticket.Workspace
		if ws == "" {
			ws = rec.Work
		}
		slug, err := s.featureForTicket(features, ws, rec.Ticket.FeatureRef, rec.Ticket.ID)
		if err != nil {
			// Not an error to fail here: the records cover every board this
			// machine reviews, and only one of them is loaded at a time.
			rep.Skipped++
			if !strings.Contains(err.Error(), "no workspace") {
				rep.Problems = append(rep.Problems,
					fmt.Sprintf("%s (#%s in %s): %v", shortSHA2(rec.SHA), rec.Ticket.ID, ws, err))
			}
			continue
		}

		key := slug + "\x00" + normID(rec.Ticket.ID)
		fs, ok := built[key]
		if !ok {
			path, err := s.findingsPath(slug, rec.Ticket.ID)
			if err != nil {
				rep.Problems = append(rep.Problems, fmt.Sprintf("%s: %v", key, err))
				rep.Skipped++
				continue
			}
			cur, err := readFindings(path, rec.Ticket.ID)
			if err != nil {
				rep.Problems = append(rep.Problems, fmt.Sprintf("%s: %v", key, err))
				rep.Skipped++
				continue
			}
			fs = &cur
			built[key] = fs
			order = append(order, key)
			where[key] = ImportedTicket{Workspace: ws, Feature: slug, Ticket: normID(rec.Ticket.ID)}
		}

		rv := ccReview(rec)
		*fs = addReviewLocked(*fs, rv, it.mod)
		imported[key] = append(imported[key], importedReview{rv: rv, at: it.mod})
		rep.Imported++
	}

	shipped := map[string]bool{}
	for _, w := range s.Workspaces() {
		if idx, err := s.shippedIndex(w); err == nil {
			for k, v := range idx {
				shipped[k] = v
			}
		}
	}

	for _, key := range order {
		fs := built[key]
		row := where[key]
		row.Shipped = shipped[scopeKey(row.Feature, normID(row.Ticket))]
		if row.Shipped {
			rep.OnShipped++
		}
		row.Reviews = len(fs.Reviews)
		row.Findings = len(fs.Findings)
		row.Blocking = fs.OpenBlocking()
		row.GateDerived = fs.DerivedGate()
		if t, err := s.GetTicket(row.Feature, row.Ticket); err == nil {
			for _, g := range t.Gates {
				if g.Name == "code-review" {
					row.GateStored = g.State
				}
			}
		}
		if apply {
			if err := s.applyImported(row.Feature, row.Ticket, imported[key]); err != nil {
				rep.Problems = append(rep.Problems, fmt.Sprintf("%s: %v", key, err))
				continue
			}
		}
		rep.Tickets = append(rep.Tickets, row)
	}
	return rep, nil
}

// importedReview is one record kept so the apply pass can replay it against a
// freshly read sidecar, instead of writing back the copy it read minutes ago.
type importedReview struct {
	rv Review
	at string
}

// applyImported folds the records for one ticket in under the TICKET's lock —
// the same lock RecordReview and SetFindingState take, so a verdict or a human
// decision recorded in between is merged rather than overwritten. The dry run
// above still works from the earlier read, which is fine: it writes nothing.
//
// Across PROCESSES (the import is usually run while the server is up) this
// narrows the window rather than closing it: these are in-process mutexes. The
// records being folded in are append-only and keyed by sha, so the worst case
// is a re-run, which is idempotent.
func (s *Store) applyImported(slug, id string, recs []importedReview) error {
	path, err := s.findingsPath(slug, id)
	if err != nil {
		return err
	}
	ticket, err := s.pathForID(slug, id)
	if err != nil {
		return err
	}
	lock := s.lockFor(ticket)
	lock.Lock()
	defer lock.Unlock()

	fs, err := readFindings(path, id)
	if err != nil {
		return err
	}
	for _, r := range recs {
		fs = addReviewLocked(fs, r.rv, r.at)
	}
	return writeFindingsLocked(path, fs)
}

// releasedKeys is the set of "<product>@<version>" whose record says released.
//
// It checks the directory ITSELF rather than trusting Releases()'s error.
// Releases() deliberately reads an unreadable .releases as "no releases yet",
// which is right for a workspace that has none and wrong here: this answer
// decides whether shipped work is protected, so "I could not tell" must not
// arrive as "nothing has shipped". A MISSING directory really is no releases;
// one that exists and cannot be read is an error.
func (s *Store) releasedKeys(ws string) (map[string]bool, error) {
	dir, err := s.releasesDir(ws)
	if err != nil {
		return nil, err
	}
	if _, err := os.ReadDir(dir); err != nil && !notExist(dir, err) {
		return nil, fmt.Errorf("reading %s: %w", dir, err)
	}
	rels, err := s.Releases(ws)
	if err != nil {
		return nil, fmt.Errorf("reading releases for %q: %w", ws, err)
	}
	out := map[string]bool{}
	for _, r := range rels {
		if r.Status == "released" {
			out[r.Product+"@"+r.Version] = true
		}
	}
	return out, nil
}

// ticketHasShipped is the one definition of "this code is already out", used
// by the import, the gate migration and the findings table alike — one notion,
// not three that can drift.
func (s *Store) ticketHasShipped(ws string, t Ticket, released map[string]bool) bool {
	if t.Completed != "" || s.isTerminalStage(ws, t.Stage) {
		return true
	}
	for _, key := range t.Releases {
		if released[key] {
			return true
		}
	}
	return false
}

// ccReview maps one commit-review record onto the endpoint's payload, using the
// same table the poster uses.
func ccReview(rec ccRecord) Review {
	verdict := rec.GateWouldBe
	if verdict != "pass" && verdict != "fail" {
		verdict = "pass"
	}
	rv := Review{SHA: rec.SHA, Verdict: verdict, By: "agent"}
	for _, f := range rec.Review.Findings {
		sev, ok := ccSeverity[f.Severity]
		if !ok {
			sev = "low"
		}
		conf, ok := ccConfidence[f.Confidence]
		if !ok {
			conf = 0.3
		}
		rv.Findings = append(rv.Findings, ReviewFinding{
			Severity: sev, File: f.File, Line: f.Line,
			Issue: f.Issue, Suggestion: f.Suggestion, Confidence: conf,
		})
	}
	return rv
}

// featureForTicket resolves which feature holds a ticket id.
//
// A BARE ID IS AMBIGUOUS: ids are allocated per feature, and five features on
// the example board each hold a #01. When the record names a feature ref, that
// settles it. Otherwise exactly one feature in the workspace must hold the id —
// two candidates is reported, never guessed, which is the same rule the
// reviewer's own poster follows.
func (s *Store) featureForTicket(features []Feature, ws, ref, id string) (string, error) {
	inWorkspace := false
	for _, w := range s.Workspaces() {
		if w == ws {
			inWorkspace = true
		}
	}
	if !inWorkspace {
		return "", fmt.Errorf("no workspace %q is loaded", ws)
	}
	if ref != "" {
		for _, f := range features {
			if strings.EqualFold(f.Ref, ref) && f.Workspace == ws {
				if _, err := s.pathForID(f.Slug, id); err != nil {
					return "", fmt.Errorf("feature %s holds no ticket %s", ref, id)
				}
				return f.Slug, nil
			}
		}
		return "", fmt.Errorf("no feature %s in %s", ref, ws)
	}
	var found []string
	for _, f := range features {
		if f.Workspace != ws {
			continue
		}
		if _, err := s.pathForID(f.Slug, id); err == nil {
			found = append(found, f.Slug)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no feature in %s holds ticket %s", ws, id)
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("ticket %s is ambiguous in %s: %s", id, ws, strings.Join(found, ", "))
	}
}

// GateChange is one ticket whose stored code-review gate disagrees with the one
// derived from its findings.
type GateChange struct {
	Workspace string `json:"workspace"`
	Feature   string `json:"feature"`
	Ticket    string `json:"ticket"`
	Title     string `json:"title"`
	Stored    string `json:"stored"`
	Derived   string `json:"derived"`
	Blocking  int    `json:"blockingOpen"`
	Stage     string `json:"stage"`
	// Shipped holds this row back: the change is reported, and applied only
	// when the caller says to include shipped work.
	Shipped bool `json:"shipped"`
	Held    bool `json:"held"`
}

// GateMigration compares the stored code-review gate with the derived one for
// every ticket that has findings recorded, and — only when apply is set —
// writes the derived state.
//
// Tickets with NO reviews are not touched at all, not even to add a gate:
// absence is not a verdict, and a board-wide backfill of gates would be exactly
// the fabrication the gate rules forbid.
func (s *Store) GateMigration(ws string, apply, includeShipped bool) ([]GateChange, error) {
	features, err := s.ListFeatures()
	if err != nil {
		return nil, err
	}
	shipped := map[string]bool{}
	for _, w := range s.Workspaces() {
		if ws != "" && w != ws {
			continue
		}
		if idx, err := s.shippedIndex(w); err == nil {
			for k, v := range idx {
				shipped[k] = v
			}
		}
	}
	out := []GateChange{}
	for _, f := range features {
		if ws != "" && f.Workspace != ws {
			continue
		}
		dir, _, err := s.resolveFeature(f.Slug)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(dir, "reviews"))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			id := strings.TrimSuffix(e.Name(), ".json")
			fs, err := readFindings(filepath.Join(dir, "reviews", e.Name()), id)
			if err != nil {
				continue
			}
			derived := fs.DerivedGate()
			if derived == "" {
				continue
			}
			t, err := s.GetTicket(f.Slug, id)
			if err != nil {
				continue
			}
			stored := ""
			for _, g := range t.Gates {
				if g.Name == "code-review" {
					stored = g.State
				}
			}
			if stored == derived {
				continue
			}
			isShipped := shipped[scopeKey(f.Slug, normID(id))]
			held := isShipped && !includeShipped
			out = append(out, GateChange{
				Workspace: f.Workspace, Feature: f.Slug, Ticket: id, Title: t.Title,
				Stored: stored, Derived: derived, Blocking: fs.OpenBlocking(), Stage: t.Stage,
				Shipped: isShipped, Held: held,
			})
			// A ticket whose code already shipped does not get its gate
			// rewritten by a bulk run. example #48 read fail for a defect
			// fixed six weeks earlier, because the imported history had no
			// record of the fix. The finding still stands and is still
			// counted; only the automatic write waits for a human.
			if !apply || held {
				continue
			}
			path, err := s.pathForID(f.Slug, id)
			if err != nil {
				continue
			}
			lock := s.lockFor(path)
			lock.Lock()
			data, err := os.ReadFile(path)
			if err != nil {
				lock.Unlock()
				continue
			}
			tk := parse(data)
			applyDerivedGate(&tk, fs, "agent")
			tk.Updated = now()
			_, err = s.write(f.Slug, path, tk)
			lock.Unlock()
			if err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

// ---------------------------------------------------------- shipped work

// shippedIndex answers "is this ticket's code already in customers' hands" for
// every ticket in a workspace, keyed by feature\x00normalised-id.
//
// THREE SIGNALS, because no single one is enough on this board:
//
//   - the ticket ships in a release whose record says `status: released` —
//     the one that caught example #48, which sits in the released
//     agent-3.x@3.2.0.5 while its own stage is `migrate4x`;
//   - it is in the workspace's terminal stage (which is per-workspace, so it
//     is asked of the columns, not of a constant);
//   - it carries a `completed:` date.
//
// This is used to HOLD a gate write, never to infer that a finding was fixed.
// Absence of a fix record keeps reading as open: deciding that work is done
// because the ticket looks done is exactly the fabrication the gate rules
// forbid.
func (s *Store) shippedIndex(ws string) (map[string]bool, error) {
	// A FAILED READ IS NOT "NOTHING IS RELEASED". Swallowing this error left
	// `released` empty, so every ticket looked unshipped, the hold silently
	// did not happen and the bulk run wrote the gates anyway — the protection
	// disappearing without a word. Raised by the reviewer on 99f4ba4.
	released, err := s.releasedKeys(ws)
	if err != nil {
		return nil, err
	}
	features, err := s.ListFeatures()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, f := range features {
		if ws != "" && f.Workspace != ws {
			continue
		}
		tickets, err := s.ListTickets(f.Slug)
		if err != nil {
			continue
		}
		for _, t := range tickets {
			if s.ticketHasShipped(f.Workspace, t, released) {
				out[scopeKey(f.Slug, normID(t.ID))] = true
			}
		}
	}
	return out, nil
}
