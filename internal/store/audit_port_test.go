package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// An opt-in data audit, not part of the normal suite:
//
//	AUDIT_ROOT=~/experiments/example-project/.scratch go test ./internal/store/ -run Audit -v
//
// It answers the question worth asking before pointing a new writer at a board
// that already holds real work: would reading and rewriting every ticket lose
// anything?
//
// It separates two different findings on purpose.
//
//   - VALUE LOSS fails the test. If parse -> serialize -> parse does not round
//     trip every field, the writer is destructive and must not be let near the
//     board.
//
//   - KEY-ORDER DRIFT is only reported. A file whose frontmatter keys sit in a
//     different order than serialize emits is still read correctly; it just
//     produces a one-off reordering diff the next time anyone edits it through
//     the GUI. That is cosmetic, and failing on it would make this audit
//     permanently red for a reason nobody needs to act on.
func TestAuditRoundTripOverRealTickets(t *testing.T) {
	root := os.Getenv("AUDIT_ROOT")
	if root == "" {
		t.Skip("set AUDIT_ROOT to a .scratch tree to run this audit")
	}

	var files, drift, withGates int
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		if !strings.Contains(p, string(os.PathSeparator)+"issues"+string(os.PathSeparator)) {
			return nil // tickets only; specs go through serializeSpec
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files++

		first := parse(data)
		if len(first.Gates) > 0 {
			withGates++
		}
		rewritten := serialize(first)
		second := parse([]byte(rewritten))

		// Version and Mtime are derived from the file, not stored in it.
		first.Version, second.Version = "", ""
		first.Mtime, second.Mtime = 0, 0
		if !reflect.DeepEqual(first, second) {
			t.Errorf("VALUE LOSS in %s\n  before: %+v\n  after:  %+v", filepath.Base(p), first, second)
			return nil
		}
		if rewritten != string(data) {
			drift++
			if drift <= 5 {
				t.Logf("key-order drift (cosmetic): %s", filepath.Base(p))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("audited %d tickets: 0 value loss, %d with key-order drift, %d already carry gates",
		files, drift, withGates)
}

// The same question for RELEASE files, which phases made structured enough to
// need it: would reading and rewriting every release lose anything?
//
//	AUDIT_ROOT=~/experiments/example-project/.scratch go test ./internal/store/ -run Audit -v -count=1
//
// Release files are hand-edited far more often than tickets are, and `phases:`
// is the only multi-line key in the format — so this is the one place where the
// hand-written parser reads a block instead of a line.
func TestAuditReleaseFilesRoundTrip(t *testing.T) {
	root := os.Getenv("AUDIT_ROOT")
	if root == "" {
		t.Skip("set AUDIT_ROOT to a .scratch tree to run this audit")
	}
	dir := filepath.Join(root, ".releases")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Skipf("no .releases dir under %s", root)
	}
	var files, drift, withPhases int
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Errorf("%s: %v", e.Name(), rerr)
			continue
		}
		files++
		first := parseRelease(data)
		if len(first.Phases) > 0 {
			withPhases++
		}
		out := filepath.Join(t.TempDir(), e.Name())
		if werr := writeRelease(out, first); werr != nil {
			t.Errorf("%s: writeRelease: %v", e.Name(), werr)
			continue
		}
		rewritten, rbErr := os.ReadFile(out)
		if rbErr != nil {
			// Swallowing this reports a misleading "VALUE LOSS" (nil bytes parse
			// as an empty release) instead of the I/O error that actually happened.
			t.Errorf("%s: reading back the rewritten file: %v", e.Name(), rbErr)
			continue
		}
		second := parseRelease(rewritten)
		if !reflect.DeepEqual(first, second) {
			t.Errorf("VALUE LOSS in %s\n  before: %+v\n  after:  %+v", e.Name(), first, second)
			continue
		}
		if string(rewritten) != string(data) {
			drift++
			if drift <= 5 {
				t.Logf("key-order drift (cosmetic): %s", e.Name())
			}
		}
	}
	t.Logf("audited %d releases: 0 value loss, %d with key-order drift, %d carry a phase plan",
		files, drift, withPhases)
}

// Do the recorded plans agree with the recorded scope?
//
// This one only REPORTS. A phase naming a ticket outside `releases:` is a real
// disagreement between the plan and the scope, but it is a data question for a
// human, not a broken writer — failing the audit on it would make it permanently
// red for a reason the code cannot fix.
func TestAuditPhasesAgreeWithScope(t *testing.T) {
	root := os.Getenv("AUDIT_ROOT")
	if root == "" {
		t.Skip("set AUDIT_ROOT to a .scratch tree to run this audit")
	}
	ws := "audit"
	s := New([]Root{{Name: ws, Path: filepath.Dir(strings.TrimRight(root, string(os.PathSeparator)))}})
	views, err := s.ReleasesView(ws)
	if err != nil {
		t.Fatalf("ReleasesView: %v", err)
	}
	var planned, outOfScope, unphased int
	for _, v := range views {
		if len(v.Phases) == 0 {
			continue
		}
		planned++
		for _, ph := range v.Phases {
			if ph.Unphased {
				unphased += len(ph.Tickets)
				t.Logf("%s@%s: %d in-scope ticket(s) no phase lists: %s",
					v.Product, v.Version, len(ph.Tickets), ids(ph.Tickets))
				continue
			}
			var stray []ReleaseTicket
			for _, row := range ph.Tickets {
				if row.Scope == ScopeNotInScope {
					stray = append(stray, row)
				}
			}
			if len(stray) > 0 {
				outOfScope += len(stray)
				t.Logf("%s@%s phase %q names %s, which is NOT in the release's scope",
					v.Product, v.Version, ph.Name, ids(stray))
			}
		}
	}
	t.Logf("audited %d release(s) with a plan: %d out-of-scope phase reference(s), %d unphased in-scope ticket(s)",
		planned, outOfScope, unphased)
}

func ids(ts []ReleaseTicket) string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, "#"+t.ID)
	}
	return strings.Join(out, ", ")
}

// The review sidecars get the same treatment as the ticket files: would reading
// and rewriting one lose anything, and does every finding carry a state the
// board can act on?
//
// VALUE LOSS fails. A state nobody defined, or a resolution missing the field
// that state requires, is REPORTED rather than failed: sidecars are plain files
// in the repo and can be hand-edited, and a hand edit should show up here
// instead of being silently repaired on the next write.
func TestAuditReviewSidecars(t *testing.T) {
	root := os.Getenv("AUDIT_ROOT")
	if root == "" {
		t.Skip("set AUDIT_ROOT to a .scratch tree to run this audit")
	}
	var files, findings, open, blocking, odd int
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		// Same rule as the support audit below: an unreadable path is reported.
		if err != nil {
			t.Errorf("%s: cannot be walked: %v", p, err)
			return nil
		}
		if fi.IsDir() || !strings.HasSuffix(p, ".json") {
			return nil
		}
		if filepath.Base(filepath.Dir(p)) != "reviews" {
			return nil
		}
		files++
		id := strings.TrimSuffix(filepath.Base(p), ".json")
		before, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Errorf("%s: %v", p, rerr)
			return nil
		}
		fs, ferr := readFindings(p, id)
		if ferr != nil {
			t.Errorf("%s: unreadable: %v", p, ferr)
			return nil
		}
		// Round trip through a temp file: the audit must never write to the
		// board it is auditing.
		tmp := filepath.Join(t.TempDir(), "rt.json")
		if werr := writeFindingsLocked(tmp, fs); werr != nil {
			t.Errorf("%s: rewrite failed: %v", p, werr)
			return nil
		}
		after, aerr := os.ReadFile(tmp)
		if aerr != nil {
			// Without this the comparison below reports a confident "VALUE
			// LOSS" with an empty body, which sends the reader looking for a
			// bug in the writer instead of at a failed read.
			t.Errorf("%s: could not read the rewritten copy: %v", p, aerr)
			return nil
		}
		if string(before) != string(after) {
			t.Errorf("VALUE LOSS: %s does not round trip\n--- on disk ---\n%s\n--- rewritten ---\n%s",
				p, before, after)
		}
		if fs.OverBound() {
			odd++
			t.Logf("%s: %d review(s) / %d finding(s) — over the bound because none can be dropped without clearing a fail",
				p, len(fs.Reviews), len(fs.Findings))
		}
		for _, f := range fs.Findings {
			findings++
			if !f.Resolved() {
				open++
				if f.Blocking() {
					blocking++
				}
			}
			if !ValidFindingStates[f.State] {
				odd++
				t.Logf("%s: finding %s has state %q, which is not one of the four", p, f.ID, f.State)
				continue
			}
			switch f.State {
			case FindingOpen:
				// Reopening clears the resolution; one left behind means a
				// hand edit that the docs say cannot happen.
				if f.Resolution != nil {
					odd++
					t.Logf("%s: finding %s is open but still carries a resolution (%+v)", p, f.ID, *f.Resolution)
				}
			case FindingFixed:
				if f.Resolution == nil || f.Resolution.SHA == "" {
					odd++
					t.Logf("%s: finding %s is fixed but names no commit", p, f.ID)
				}
			case FindingAccepted, FindingFalsePositive:
				if f.Resolution == nil || f.Resolution.Reason == "" {
					odd++
					t.Logf("%s: finding %s is %s but records no reason", p, f.ID, f.State)
				}
				if f.Resolution != nil && f.Resolution.By == "" {
					odd++
					t.Logf("%s: finding %s is %s but records no name", p, f.ID, f.State)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("audited %d sidecar(s): %d finding(s), %d open, %d open and blocking, %d needing a look",
		files, findings, open, blocking, odd)
}

// auditRewriteDoc is the rewrite the sidecar audits perform, in ONE place.
//
// It exists because the audits skip without AUDIT_ROOT, so the only test that
// can guard them on an ordinary `go test` is one that calls what they call. A
// test holding its own copy of this line passes happily while the audit beside
// it is broken — which is how the dropped `updated` survived review.
//
// Every key the write path stamps must be carried here. Dropping one does not
// make the audit lenient, it makes it report VALUE LOSS on every correct file.
func auditRewriteDoc(doc supportDoc, rows []SupportRow) supportDoc {
	return supportDoc{Product: doc.Product, Version: doc.Version,
		Updated: doc.Updated, Rows: rows}
}

// Every support sidecar on a real board, read and rewritten through the write
// path, must produce the same bytes — the check F16-01 needs, since adding the
// `arch` and `cpu` dimensions changed the canonical row order and a matrix that
// does not use them must not move at all.
//
// It also reports anything in the file the validator would now refuse, which is
// how a hand-edited sidecar gets found before someone trusts it.
//
//	AUDIT_ROOT=~/experiments/example-project/.scratch go test ./internal/store/ -run Audit -v -count=1
func TestAuditSupportSidecars(t *testing.T) {
	root := os.Getenv("AUDIT_ROOT")
	if root == "" {
		t.Skip("set AUDIT_ROOT to a .scratch tree to run this audit")
	}
	var files, rows, verified, carried, claimed, broken, odd int
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		// A path the walk could not read is REPORTED, never skipped quietly.
		// An audit that prints a clean summary while having stepped over files
		// it could not open is the same lie this board keeps finding in itself
		// — an absent reading presented as a good one.
		if err != nil {
			t.Errorf("%s: cannot be walked: %v", p, err)
			return nil
		}
		if fi.IsDir() || !strings.HasSuffix(p, ".support.json") {
			return nil
		}
		files++
		before, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Errorf("%s: %v", p, rerr)
			return nil
		}
		var doc supportDoc
		if jerr := json.Unmarshal(before, &doc); jerr != nil {
			t.Errorf("%s: unreadable: %v", p, jerr)
			return nil
		}
		normalized, nerr := normalizeSupport(doc.Rows)
		if nerr != nil {
			// A file the current validator would refuse. That is worth a
			// human's eye — it means a re-save through the API would be
			// rejected — but it is not a round-trip failure, so the bytes are
			// still checked below, using the rows exactly as they are on disk.
			odd++
			t.Logf("%s: the validator would now refuse this file: %v", p, nerr)
			normalized = sortSupportRows(doc.Rows)
		}
		// Rewritten into a temp file: an audit never writes to the board it is
		// auditing.
		tmp := filepath.Join(t.TempDir(), "rt.json")
		// `Updated` is carried, not dropped. writeSupportLocked stamps it on
		// EVERY write, so a rewrite that omits it reports a false value loss on
		// every sidecar the API has ever written -- which is exactly what
		// happened to agent-3.x@3.3.0.7 on 2026-12-17, the first support file
		// saved through the API after the field was added.
		if werr := writeSupport(tmp, auditRewriteDoc(doc, normalized)); werr != nil {
			t.Errorf("%s: rewrite failed: %v", p, werr)
			return nil
		}
		after, aerr := os.ReadFile(tmp)
		if aerr != nil {
			t.Errorf("%s: could not read the rewritten copy: %v", p, aerr)
			return nil
		}
		if string(before) != string(after) {
			t.Errorf("VALUE LOSS: %s does not round trip\n--- on disk ---\n%s\n--- rewritten ---\n%s",
				p, before, after)
		}
		// A carried date is still checked. Round-tripping proves the bytes
		// survive, not that they mean anything: `updated` is a plain string, so
		// "yesterday" or "2026-13-01" would round trip perfectly while making
		// the one question this field answers unanswerable.
		if doc.Updated != "" && !isCalendarDate(doc.Updated) {
			odd++
			t.Logf("%s: `updated` is %q, which is not a date that exists", p, doc.Updated)
		}
		for _, r := range normalized {
			rows++
			switch SupportRow(r).State(doc.Version) {
			case SupportVerified:
				verified++
			case SupportCarried:
				carried++
			case SupportBroken:
				broken++
			default:
				claimed++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("audited %d support sidecar(s): %d row(s) — %d verified, %d carried, %d claimed, %d broken, %d needing a look",
		files, rows, verified, carried, claimed, broken, odd)
}

// Every performance sidecar on a real board, read and rewritten through the
// write path, must produce the same bytes (F28-01). Same check as the support
// sidecars, and for the same reason: these files are meant to be hand-editable,
// so the canonical order written by normalizePerf has to agree with what is on
// disk or a re-save through the API silently reorders somebody's record.
//
// It rewrites `updated` too, because writePerfLocked always writes that key —
// dropping it would report a false value loss on every file. The support audit
// above did exactly that between the field being added and 2026-12-17; this
// comment used to point at that divergence instead of its being fixed.
//
//	AUDIT_ROOT=~/experiments/example-project/.scratch go test ./internal/store/ -run Audit -v -count=1
func TestAuditPerfSidecars(t *testing.T) {
	root := os.Getenv("AUDIT_ROOT")
	if root == "" {
		t.Skip("set AUDIT_ROOT to a .scratch tree to run this audit")
	}
	var files, records, metrics, measured, carried, field, odd, noLimits int
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		// A path the walk could not read is REPORTED, never skipped quietly.
		if err != nil {
			t.Errorf("%s: cannot be walked: %v", p, err)
			return nil
		}
		if fi.IsDir() || !strings.HasSuffix(p, ".perf.json") {
			return nil
		}
		files++
		before, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Errorf("%s: %v", p, rerr)
			return nil
		}
		var doc perfDoc
		if jerr := json.Unmarshal(before, &doc); jerr != nil {
			t.Errorf("%s: unreadable: %v", p, jerr)
			return nil
		}
		normalized, nerr := normalizePerf(doc.Records)
		if nerr != nil {
			// A file the current validator would refuse: worth a human's eye,
			// since a re-save through the API would be rejected. Not a
			// round-trip failure, so the bytes are still checked below using the
			// records exactly as they are on disk.
			odd++
			t.Logf("%s: the validator would now refuse this file: %v", p, nerr)
			normalized = doc.Records
			sortPerfRecords(normalized)
		}
		// Rewritten into a temp file: an audit never writes to the board it is
		// auditing.
		tmp := filepath.Join(t.TempDir(), "rt.json")
		if werr := writePerf(tmp, perfDoc{Product: doc.Product, Version: doc.Version,
			Updated: doc.Updated, Records: normalized}); werr != nil {
			t.Errorf("%s: rewrite failed: %v", p, werr)
			return nil
		}
		after, aerr := os.ReadFile(tmp)
		if aerr != nil {
			t.Errorf("%s: could not read the rewritten copy: %v", p, aerr)
			return nil
		}
		if string(before) != string(after) {
			t.Errorf("VALUE LOSS: %s does not round trip\n--- on disk ---\n%s\n--- rewritten ---\n%s",
				p, before, after)
		}
		// Checked for the same reason as in the support audit above: a string
		// that is not a date round trips just as cleanly as one that is.
		if doc.Updated != "" && !isCalendarDate(doc.Updated) {
			odd++
			t.Logf("%s: `updated` is %q, which is not a date that exists", p, doc.Updated)
		}
		for _, r := range normalized {
			records++
			metrics += len(r.Metrics)
			switch {
			case r.Series == SeriesField:
				field++
			case r.State == PerfCarried:
				carried++
			default:
				measured++
			}
			// Not an error — a run may genuinely have covered everything. It is
			// counted because a record with no stated limits is the one a reader
			// is most likely to over-trust.
			if strings.TrimSpace(r.Limits) == "" {
				noLimits++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("audited %d perf sidecar(s): %d record(s), %d metric(s) — %d measured, %d carried, %d field, %d with no stated limits, %d needing a look",
		files, records, metrics, measured, carried, field, noLimits, odd)
}

// The same question for MEETING MINUTES: would reading and rewriting every
// record lose anything?
//
//	AUDIT_ROOT=~/experiments/tracker/.scratch go test ./internal/store/ -run Audit -v -count=1
//
// Minutes are hand-editable like a release record, and their frontmatter is read
// by the same kind of hand-written parser that has been wrong twice. Two things
// here are specific to this format and are reported rather than asserted:
//
//   - how many sit in shared/, because that is how many reach the intranet
//     mirror, and a count nobody looks at is how a private meeting gets
//     published without anyone deciding to publish it;
//   - how many of those are UNCONFIRMED, i.e. in front of colleagues without
//     alice having said he read them. Legitimate, but worth seeing.
//
// A `visibility:` key inside a record IS a failure. The directory carries the
// visibility precisely so that nothing in the file can contradict what rsync
// selects on, and a key that crept back in would reintroduce that drift.
func TestAuditMeetingMinutesRoundTrip(t *testing.T) {
	root := os.Getenv("AUDIT_ROOT")
	if root == "" {
		t.Skip("set AUDIT_ROOT to a .scratch tree to run this audit")
	}
	base := filepath.Join(root, ".meetings")
	if _, err := os.Stat(base); err != nil {
		t.Skipf("no .meetings dir under %s", root)
	}
	var files, drift, shared, sharedUnconfirmed, unconfirmed int
	for _, vis := range []string{MinutesPrivate, MinutesShared} {
		entries, err := os.ReadDir(filepath.Join(base, vis))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Errorf("%s: %v", vis, err)
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			p := filepath.Join(base, vis, e.Name())
			data, rerr := os.ReadFile(p)
			if rerr != nil {
				t.Errorf("%s: %v", e.Name(), rerr)
				continue
			}
			files++
			first := parseMinute(data)
			if strings.Contains(string(data), "\nvisibility:") {
				t.Errorf("%s carries a visibility key. The DIRECTORY is the visibility; "+
					"a field can disagree with what rsync actually sends", e.Name())
			}
			if vis == MinutesShared {
				shared++
				if !first.Confirmed {
					sharedUnconfirmed++
				}
			}
			if !first.Confirmed {
				unconfirmed++
			}
			out := filepath.Join(t.TempDir(), e.Name())
			if werr := writeMinute(out, first); werr != nil {
				t.Errorf("%s: writeMinute: %v", e.Name(), werr)
				continue
			}
			rewritten, rbErr := os.ReadFile(out)
			if rbErr != nil {
				t.Errorf("%s: reading back the rewritten file: %v", e.Name(), rbErr)
				continue
			}
			if second := parseMinute(rewritten); !reflect.DeepEqual(first, second) {
				t.Errorf("VALUE LOSS in %s\n  before: %+v\n  after:  %+v", e.Name(), first, second)
				continue
			}
			if string(rewritten) != string(data) {
				drift++
				if drift <= 5 {
					t.Logf("key-order drift (cosmetic): %s", e.Name())
				}
			}
		}
	}
	t.Logf("audited %d minute(s): 0 value loss, %d with key-order drift, %d on the mirror "+
		"(%d of those unconfirmed), %d unconfirmed in all",
		files, drift, shared, sharedUnconfirmed, unconfirmed)
}
