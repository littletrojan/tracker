// A ticket's CODE-REVIEW FINDINGS, and what a human decided about each one.
//
// They live in a SIDECAR beside the ticket:
//
//	<workspace>/.scratch/<slug>/reviews/<ticket-id>.json
//
// WHY HERE, AND NOT IN commit-review/var. The reviewer already writes a rich record
// per commit under `commit-review/var/reviews/<sha>.json`. That file is
// MACHINE-scoped: it is not backed up with the board, it is not pushed to the
// mirror, and a second machine reviewing the same repo would hold a different
// set. A finding that someone has accepted as a known limit is a record OF THE
// WORK — the same kind of thing as a comment — so it belongs in the workspace,
// where the backup, the mirror and git already carry it. The feature spec
// suggested serving var/reviews over HTTP instead; that would have left the
// Findings view blank on the mirror, which the same spec requires to work, and
// would have opened a file-read surface for data we can simply own.
//
// WHAT ABSENCE MEANS. No sidecar means NO FINDINGS RECORDED. It never means
// "reviewed and clean", and it never means a finding was fixed. A ticket that
// was never reviewed and a ticket whose findings are all resolved must not look
// alike, which is why the review list is kept as well as the findings.
//
// JSON, not front matter: the ticket parser is hand-written, must round-trip
// byte-identically for every existing ticket, and has been wrong twice. The
// board already keeps structured side data in JSON sidecars (columns.json,
// tags.json, products.json, <release>.support.json).
package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The four states a finding can be in. Only a human sets anything but open:
// the reviewer's endpoint can raise a finding and can never resolve one.
const (
	FindingOpen          = "open"
	FindingFixed         = "fixed"
	FindingAccepted      = "accepted"
	FindingFalsePositive = "false-positive"
)

var ValidFindingStates = map[string]bool{
	FindingOpen: true, FindingFixed: true, FindingAccepted: true, FindingFalsePositive: true,
}

// findingSchema is written into every sidecar so a later format can be told
// apart from this one instead of guessed at.
const findingSchema = "tracker/review-findings/1"

// BlockingConfidence is the floor for a finding to be able to fail a gate.
//
// The reviewer speaks in words and the endpoint in a float: commit-review maps
// high->0.9, medium->0.6, low->0.3. The threshold sits BETWEEN medium and high
// rather than at 0.9 exactly, so a poster that reports 0.85 is not silently
// demoted to "cannot block" by a rounding difference. Lowering it to 0.6 would
// let every medium-confidence guess block a ticket, which is how a reviewer
// becomes something people switch off.
const BlockingConfidence = 0.8

// Bounds. A sidecar is written by a reviewer that could malfunction and read by
// people; neither wants an unbounded file.
const (
	maxSidecarFindings = 400
	maxSidecarReviews  = 200
	maxReasonLen       = 500
	maxResolverLen     = 60
)

// ReviewRef is one commit's review of this ticket: the row the per-ticket view
// lists, and the thing that makes "never reviewed" distinguishable from
// "reviewed, nothing found".
type ReviewRef struct {
	SHA      string `json:"sha"`
	Verdict  string `json:"verdict"` // pass | fail, as recorded at the time
	By       string `json:"by"`
	At       string `json:"at"`
	Findings int    `json:"findings"` // how many this review raised
}

// Resolution is the human decision that took a finding out of `open`.
//
// It is deliberately not optional-by-convention: the API refuses `fixed`
// without a sha and `accepted`/`false-positive` without a reason, because a
// resolved finding with no trace of why is indistinguishable from one nobody
// looked at.
type Resolution struct {
	SHA    string `json:"sha,omitempty"`    // required for fixed
	Reason string `json:"reason,omitempty"` // required for accepted / false-positive
	By     string `json:"by"`
	At     string `json:"at"`
}

// Finding is one issue the reviewer raised on one commit, plus its state.
//
// Severity and Confidence are kept exactly as the endpoint received them. The
// reviewer's own vocabulary (critical/major/minor/nit, high/medium/low) is
// mapped once, in commit-review's poster, and must not be re-interpreted here: two
// mappings of the same thing is how they drift.
type Finding struct {
	ID         string      `json:"id"`
	SHA        string      `json:"sha"`
	Severity   string      `json:"severity"` // info | low | medium | high | critical
	Confidence float64     `json:"confidence"`
	File       string      `json:"file,omitempty"`
	Line       int         `json:"line,omitempty"`
	Issue      string      `json:"issue"`
	Suggestion string      `json:"suggestion,omitempty"`
	Raised     string      `json:"raised"`            // date the review was recorded
	State      string      `json:"state"`             // open | fixed | accepted | false-positive
	PriorID    string      `json:"priorId,omitempty"` // the same issue, seen on an earlier commit
	Resolution *Resolution `json:"resolution,omitempty"`
}

// Blocking reports whether this finding can fail the code-review gate: today's
// rule, a high-confidence critical or major finding. (`major` reaches the
// tracker as `high` — see the mapping note on the type.)
func (f Finding) Blocking() bool {
	return (f.Severity == "critical" || f.Severity == "high") && f.Confidence >= BlockingConfidence
}

// Resolved reports whether a human has dealt with this finding either way.
//
// ALLOW-LIST, not "anything that is not open". A hand-edited or garbled state
// — "probably fine", "wontfix", a typo — carries no resolution and nobody
// decided anything, so counting it as handled would let a typo act as an
// approval and flip a blocking finding's gate to pass. The same reasoning as
// Verification.Passed() in support.go: reads have to fail safe on their own.
// An unknown state is kept verbatim (see readFindings) and reported by the
// audit, but for the gate it counts as OPEN.
func (f Finding) Resolved() bool {
	switch f.State {
	case FindingFixed, FindingAccepted, FindingFalsePositive:
		return true
	}
	return false
}

// FindingSet is one ticket's sidecar.
type FindingSet struct {
	Schema   string      `json:"schema"`
	Ticket   string      `json:"ticket"`
	Reviews  []ReviewRef `json:"reviews"`
	Findings []Finding   `json:"findings"`
}

// OpenBlocking counts the findings standing between this ticket and a passing
// gate.
func (fs FindingSet) OpenBlocking() int {
	n := 0
	for _, f := range fs.Findings {
		if !f.Resolved() && f.Blocking() {
			n++
		}
	}
	return n
}

// DerivedGate is the code-review gate computed from the findings rather than
// from the last verdict to arrive.
//
// THE BUG THIS EXISTS FOR: example #158. A failing review of the main commit
// was overwritten by a passing review of a one-function follow-up, so the
// ticket read PASS with six findings still open. A gate derived from the open
// findings cannot be erased that way.
//
// An EMPTY RESULT means "no reviews, so nothing to say" — never "pass". Absence
// is not a verdict, here as everywhere else on this board.
//
// A FAILING VERDICT IS ONLY ANSWERED BY EVIDENCE. Deriving purely from open
// blocking findings would introduce the mirror image of the bug: a review that
// said FAIL while recording no blocking finding — a human verdict, a different
// tool, a reviewer whose rule differs from ours — would be argued away into a
// pass by a set of findings that never explained it. So a fail stands until the
// blocking findings it actually raised are resolved, and a fail that raised
// none can only be replaced by a later review of the same commit.
func (fs FindingSet) DerivedGate() string {
	if len(fs.Reviews) == 0 {
		return ""
	}
	for _, r := range fs.Reviews {
		if r.Verdict != "fail" {
			continue
		}
		raised := 0
		for _, f := range fs.Findings {
			if f.SHA != r.SHA || !f.Blocking() {
				continue
			}
			raised++
			if !f.Resolved() {
				return "fail"
			}
		}
		if raised == 0 {
			return "fail" // nothing recorded to resolve; the verdict stands
		}
	}
	if fs.OpenBlocking() > 0 {
		return "fail"
	}
	return "pass"
}

// ---------------------------------------------------------------- identity

// hash8 is a short, stable digest used to identify a finding by its content.
func hash8(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return fmt.Sprintf("%x", h[:4])
}

// issueKey identifies the ISSUE, independent of which commit raised it: the
// same problem reported again on a later commit produces the same key. Leading
// and trailing space and case are normalized so cosmetic rewording of the same
// sentence still matches; anything more clever would start merging findings
// that are not the same, which this must never do silently.
func issueKey(file string, line int, issue string) string {
	return hash8(strings.TrimSpace(file), fmt.Sprint(line), strings.ToLower(strings.Join(strings.Fields(issue), " ")))
}

// findingID identifies one finding: the issue, on the commit that raised it.
// Re-posting the same sha therefore produces the same ids, which is what makes
// a retry replace a review instead of doubling it.
func findingID(sha, file string, line int, issue string) string {
	return shortSHA2(sha) + "-" + issueKey(file, line, issue)
}

func shortSHA2(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	if sha == "" {
		return "nosha"
	}
	return sha
}

// ---------------------------------------------------------------- paths

// findingsDir is <slug>/reviews. It is created on demand by the writer only;
// its absence is the normal state of a ticket nobody has reviewed.
func (s *Store) findingsPath(slug, id string) (string, error) {
	dir, err := s.resolveFeatureDir(slug)
	if err != nil {
		return "", err
	}
	// Confirms the ticket exists: a typo must 404 rather than create a sidecar
	// for a ticket that will never be there.
	ticket, err := s.pathForID(slug, id)
	if err != nil {
		return "", err
	}
	// The file is named after the ticket's CANONICAL id, taken from the ticket's
	// own filename — not after the spelling the caller used. "#01", "01" and "1"
	// all resolve to the same ticket, and they must resolve to the same sidecar;
	// keying it on the caller's spelling wrote reviews/1.json and then read
	// reviews/01.json back as empty.
	canonical := id
	if m := ticketFile.FindStringSubmatch(filepath.Base(ticket)); m != nil {
		canonical = m[1]
	}
	safe, err := safeAttachmentName(canonical)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "reviews", safe+".json"), nil
}

// ---------------------------------------------------------------- read

// Findings returns one ticket's sidecar. A missing file is an EMPTY SET, not an
// error: most tickets have never been reviewed.
func (s *Store) Findings(slug, id string) (FindingSet, error) {
	path, err := s.findingsPath(slug, id)
	if err != nil {
		return FindingSet{}, err
	}
	return readFindings(path, id)
}

// readFindings is liberal, like parseGates: an unrecognised state is KEPT, not
// dropped or repaired, because silently normalizing a hand edit on read makes
// the loss permanent at the next write. The audit reports those; the API write
// path refuses to create them.
func readFindings(path, id string) (FindingSet, error) {
	fs := FindingSet{Schema: findingSchema, Ticket: id, Reviews: []ReviewRef{}, Findings: []Finding{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if notExist(path, err) {
			return fs, nil
		}
		return fs, err
	}
	var doc FindingSet
	if err := json.Unmarshal(data, &doc); err != nil {
		return fs, fmt.Errorf("%w: %s is not valid JSON: %v", ErrInvalid, filepath.Base(path), err)
	}
	if doc.Reviews == nil {
		doc.Reviews = []ReviewRef{}
	}
	if doc.Findings == nil {
		doc.Findings = []Finding{}
	}
	doc.Schema = findingSchema
	if doc.Ticket == "" {
		doc.Ticket = id
	}
	for i := range doc.Findings {
		if doc.Findings[i].State == "" {
			// A finding with no state has never been triaged. Reading it as
			// open is the safe direction: the other way round would retire a
			// finding nobody looked at.
			doc.Findings[i].State = FindingOpen
		}
	}
	return doc, nil
}

// writeFindingsLocked serializes canonically: stable field order (the struct),
// two-space indent, one trailing newline. Byte-identical round-trip is a
// requirement, not a nicety — these files live in git next to the tickets.
func writeFindingsLocked(path string, fs FindingSet) error {
	fs.Schema = findingSchema
	if fs.Reviews == nil {
		fs.Reviews = []ReviewRef{}
	}
	if fs.Findings == nil {
		fs.Findings = []Finding{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fs); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---------------------------------------------------------------- record

// addReviewLocked folds one review's findings into the set.
//
// Idempotent per sha: re-posting the same commit REPLACES that commit's review
// and findings rather than appending a second copy — the same property that
// makes `commit-review-ctl retry` safe on the attachment. Human decisions on the
// previous copy of an identical finding are carried across, because a retry
// must not quietly reopen something someone already accepted.
func addReviewLocked(fs FindingSet, rv Review, at string) FindingSet {
	prior := map[string]Finding{} // id -> old finding, for this sha only
	for _, f := range fs.Findings {
		if f.SHA == rv.SHA {
			prior[f.ID] = f
		}
	}

	kept := make([]Finding, 0, len(fs.Findings))
	for _, f := range fs.Findings {
		if f.SHA != rv.SHA {
			kept = append(kept, f)
		}
	}

	added := make([]Finding, 0, len(rv.Findings))
	for _, rf := range rv.Findings {
		f := Finding{
			ID:         findingID(rv.SHA, rf.File, rf.Line, rf.Issue),
			SHA:        rv.SHA,
			Severity:   rf.Severity,
			Confidence: rf.Confidence,
			File:       rf.File,
			Line:       rf.Line,
			Issue:      strings.TrimSpace(rf.Issue),
			Suggestion: strings.TrimSpace(rf.Suggestion),
			Raised:     at,
			State:      FindingOpen,
		}
		// The same issue raised before, on a different commit. Linked, never
		// merged: two rows with a pointer is honest, one row is a guess.
		key := issueKey(rf.File, rf.Line, rf.Issue)
		for _, old := range kept {
			if issueKey(old.File, old.Line, old.Issue) == key {
				f.PriorID = old.ID
				break
			}
		}
		if p, ok := prior[f.ID]; ok {
			f.State, f.Resolution, f.Raised = p.State, p.Resolution, p.Raised
		}
		added = append(added, f)
	}

	fs.Findings = append(kept, added...)

	ref := ReviewRef{SHA: rv.SHA, Verdict: rv.Verdict, By: rv.By, At: at, Findings: len(rv.Findings)}
	replaced := false
	for i := range fs.Reviews {
		if fs.Reviews[i].SHA == rv.SHA {
			fs.Reviews[i], replaced = ref, true
			break
		}
	}
	if !replaced {
		fs.Reviews = append(fs.Reviews, ref)
	}
	return trimOldestReviews(fs)
}

// trimOldestReviews enforces the bounds by dropping whole reviews, oldest
// first — the ReviewRef AND the findings it raised, together.
//
// Trimming findings alone would leave a failing review whose blocking findings
// are gone, and DerivedGate reads "a fail that raised nothing" as a fail that
// stands forever: unresolvable, because only a re-review of a sha that may be
// long gone could clear it. A review is the unit here precisely so that the
// record cannot be left in a state nobody can act on.
// A REVIEW WITH OPEN BLOCKING FINDINGS IS NEVER EVICTED. DerivedGate reads
// every review in the set, so dropping one would flip a gate from fail to pass
// with no human decision and no trace — the exact failure this whole feature
// exists to prevent, arrived at from the other direction. When nothing is
// evictable the file simply stays over the bound: a slightly larger sidecar is
// a much better outcome than a silently cleared gate. (Raised by the reviewer
// on e60dfd5, at low confidence because the diff did not show DerivedGate.)
func trimOldestReviews(fs FindingSet) FindingSet {
	for len(fs.Reviews) > maxSidecarReviews || len(fs.Findings) > maxSidecarFindings {
		if len(fs.Reviews) == 0 {
			// No review owns the overflow (hand-edited file): drop the oldest
			// findings, which is the only move left.
			fs.Findings = fs.Findings[len(fs.Findings)-maxSidecarFindings:]
			break
		}
		// "Evictable" is asked of DerivedGate itself rather than restated as a
		// condition here. The first version of this guard checked only for open
		// blocking findings and so would have evicted a FAIL that raised none —
		// which DerivedGate reads as a fail that stands — silently clearing the
		// gate. Any second statement of that rule can be wrong in a way the
		// gate is not; this one cannot.
		victim := -1
		for i := range fs.Reviews {
			if !evictionClearsAFail(fs, i) {
				victim = i
				break
			}
		}
		if victim < 0 {
			return fs // everything left is unresolved: keep it all
		}
		oldest := fs.Reviews[victim].SHA
		fs.Reviews = append(fs.Reviews[:victim], fs.Reviews[victim+1:]...)
		keep := fs.Findings[:0]
		for _, f := range fs.Findings {
			if f.SHA != oldest {
				keep = append(keep, f)
			}
		}
		fs.Findings = keep
	}
	return fs
}

// evictionClearsAFail reports whether dropping reviews[i] (and its findings)
// would turn a failing derived gate into a passing one — the one outcome a
// bound is never allowed to produce.
func evictionClearsAFail(fs FindingSet, i int) bool {
	if fs.DerivedGate() != "fail" {
		return false
	}
	sha := fs.Reviews[i].SHA
	trial := FindingSet{Ticket: fs.Ticket}
	trial.Reviews = append(trial.Reviews, fs.Reviews[:i]...)
	trial.Reviews = append(trial.Reviews, fs.Reviews[i+1:]...)
	for _, f := range fs.Findings {
		if f.SHA != sha {
			trial.Findings = append(trial.Findings, f)
		}
	}
	return trial.DerivedGate() != "fail"
}

// OverBound reports whether this sidecar is past its bounds BECAUSE nothing in
// it could be evicted without clearing a fail. That is a deliberate trade-off
// (a bigger file beats a gate nobody cleared), but an unbounded one would be a
// surprise, so the audit reports it instead of it being invisible.
func (fs FindingSet) OverBound() bool {
	return len(fs.Reviews) > maxSidecarReviews || len(fs.Findings) > maxSidecarFindings
}

// ---------------------------------------------------------------- state

// FindingDecision is a human's verdict on one finding.
type FindingDecision struct {
	State  string `json:"state"`
	SHA    string `json:"sha,omitempty"`
	Reason string `json:"reason,omitempty"`
	By     string `json:"by,omitempty"`
}

// ErrRefused is a well-formed request that POLICY declines — as opposed to
// ErrInvalid, which is a malformed one. The two map to different status codes
// (422 vs 400) because they are different conversations with the caller: "fix
// your request" and "that is not something you may record".
var ErrRefused = fmt.Errorf("refused")

// validateDecision enforces the guardrails SERVER-SIDE. The page asks for a
// reason, but the page is not a check: the API is reachable directly, and the
// whole value of a resolved finding is that someone said why.
func validateDecision(d *FindingDecision) error {
	if !ValidFindingStates[d.State] {
		return fmt.Errorf("%w: state %q (want open, fixed, accepted or false-positive)", ErrInvalid, d.State)
	}
	d.By = strings.TrimSpace(d.By)
	d.Reason = strings.Join(strings.Fields(d.Reason), " ")
	d.SHA = strings.TrimSpace(d.SHA)
	if len(d.Reason) > maxReasonLen {
		return fmt.Errorf("%w: reason is %d characters (max %d)", ErrInvalid, len(d.Reason), maxReasonLen)
	}
	if len(d.By) > maxResolverLen {
		return fmt.Errorf("%w: by is %d characters (max %d)", ErrInvalid, len(d.By), maxResolverLen)
	}
	switch d.State {
	case FindingFixed:
		if d.SHA == "" {
			return fmt.Errorf("%w: marking a finding fixed needs the commit that fixed it", ErrRefused)
		}
		if !shaRe.MatchString(d.SHA) {
			return fmt.Errorf("%w: sha %q (want 7–64 hex characters)", ErrInvalid, d.SHA)
		}
	case FindingAccepted, FindingFalsePositive:
		if d.Reason == "" {
			return fmt.Errorf("%w: marking a finding %s needs a reason", ErrRefused, d.State)
		}
		if d.By == "" {
			return fmt.Errorf("%w: marking a finding %s needs a name", ErrRefused, d.State)
		}
	}
	return nil
}

// SetFindingState records a human decision about one finding, recomputes the
// ticket's code-review gate from the findings, and — for a decision to live
// with a finding — leaves a one-line comment where people actually read.
//
// Sidecar first, ticket second, under the TICKET's lock: the same ordering and
// the same lock RecordReview uses, so a gate can never point at a decision that
// was not written, and the two cannot interleave.
func (s *Store) SetFindingState(slug, id, findingID string, d FindingDecision) (FindingSet, Ticket, error) {
	if err := validateDecision(&d); err != nil {
		return FindingSet{}, Ticket{}, err
	}
	sidecar, err := s.findingsPath(slug, id)
	if err != nil {
		return FindingSet{}, Ticket{}, err
	}
	ticketPath, err := s.pathForID(slug, id)
	if err != nil {
		return FindingSet{}, Ticket{}, err
	}
	lock := s.lockFor(ticketPath)
	lock.Lock()
	defer lock.Unlock()

	fs, err := readFindings(sidecar, id)
	if err != nil {
		return FindingSet{}, Ticket{}, err
	}
	idx := -1
	for i := range fs.Findings {
		if fs.Findings[i].ID == findingID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return FindingSet{}, Ticket{}, fmt.Errorf("finding %q on ticket %q: %w", findingID, id, ErrNotFound)
	}

	f := &fs.Findings[idx]
	was := f.State
	f.State = d.State
	if d.State == FindingOpen {
		f.Resolution = nil
	} else {
		by := d.By
		if by == "" {
			by = "human"
		}
		f.Resolution = &Resolution{SHA: d.SHA, Reason: d.Reason, By: by, At: now()}
	}

	if err := writeFindingsLocked(sidecar, fs); err != nil {
		return FindingSet{}, Ticket{}, err
	}

	data, err := os.ReadFile(ticketPath)
	if err != nil {
		return FindingSet{}, Ticket{}, err
	}
	t := parse(data)
	if line := decisionComment(*f, was); line != "" {
		t.Body = appendComment(t.Body, line)
	}
	// A gate recomputed because a HUMAN resolved a finding is that human's,
	// not the agent's. "by" is part of the record, not decoration.
	who := d.By
	if who == "" {
		who = "human"
	}
	applyDerivedGate(&t, fs, who)
	t.Updated = now()
	saved, err := s.write(slug, ticketPath, t)
	if err != nil {
		return FindingSet{}, Ticket{}, err
	}
	return fs, saved, nil
}

// decisionComment is the one-line note left on the ticket. A decision to live
// with a finding has to be visible where people read, not only in a sidecar —
// and it must be ONE line: parseComments keeps only "- " lines, and a later
// body edit makes a dropped continuation permanent.
func decisionComment(f Finding, was string) string {
	if f.State != FindingAccepted && f.State != FindingFalsePositive && !(was == FindingAccepted || was == FindingFalsePositive) {
		return ""
	}
	loc := f.File
	if f.Line > 0 {
		loc = fmt.Sprintf("%s:%d", f.File, f.Line)
	}
	who := "human"
	if f.Resolution != nil && f.Resolution.By != "" {
		who = f.Resolution.By
	}
	var b strings.Builder
	fmt.Fprintf(&b, "- %s %s: **Code-review finding %s — %s.**", now(), who, f.State, strings.ToUpper(f.Severity))
	if loc != "" {
		fmt.Fprintf(&b, " `%s`", loc)
	}
	fmt.Fprintf(&b, " %s", clip(f.Issue, 300))
	if f.Resolution != nil && f.Resolution.Reason != "" {
		fmt.Fprintf(&b, " — _%s_", clip(f.Resolution.Reason, maxReasonLen))
	}
	fmt.Fprintf(&b, " (`%s`, finding `%s`)", shortSHA2(f.SHA), f.ID)
	return strings.ReplaceAll(strings.ReplaceAll(b.String(), "\r", " "), "\n", " ")
}

// applyDerivedGate writes the computed code-review state onto the ticket.
//
// It only ever acts when there is at least one review to derive from, so a
// ticket nobody reviewed keeps exactly the gate it has — including a gate a
// human set by hand. Absence stays absence.
func applyDerivedGate(t *Ticket, fs FindingSet, by string) {
	state := fs.DerivedGate()
	if state == "" {
		return
	}
	if by == "" {
		by = "agent"
	}
	t.Gates = upsertGate(t.Gates, Gate{Name: "code-review", State: state, By: by, At: now()})
}

// ---------------------------------------------------------------- listing

// FindingView is a finding as the API returns it: the stored record plus the
// one thing the page would otherwise have to re-derive.
//
// The BLOCKS badge and the "open and blocking" count are explanations of the
// gate, so they must come from the same rule the gate uses. A copy of the
// threshold in JavaScript is a second rule that drifts the day the first one
// changes.
type FindingView struct {
	Finding
	Blocking bool `json:"blocking"`
}

// Viewable wraps findings for the API.
func Viewable(fs []Finding) []FindingView {
	out := make([]FindingView, 0, len(fs))
	for _, f := range fs {
		out = append(out, FindingView{Finding: f, Blocking: f.Blocking()})
	}
	return out
}

// FindingRow is one finding with enough of its ticket attached to be read in a
// table that spans the whole board: which ticket, how far along it is, and
// which releases it ships in (the "what is still open in sensor-3.x@3.3.0.4"
// question this view exists to answer).
type FindingRow struct {
	Workspace   string   `json:"workspace"`
	Feature     string   `json:"feature"`
	FeatureRef  string   `json:"featureRef"`
	Ticket      string   `json:"ticket"`
	TicketTitle string   `json:"ticketTitle"`
	Stage       string   `json:"stage"`
	Releases    []string `json:"releases"`
	// Shipped: this ticket's code is already out (see shippedIndex). An open
	// finding on shipped work is worth a second look — it may simply be that
	// nobody recorded the fix, which is how example #48 read fail for a
	// defect fixed six weeks earlier.
	Shipped bool `json:"shipped"`
	FindingView
}

// severityRank orders findings worst-first. An unknown severity sorts after
// the known ones rather than between them — a value this build does not
// recognise must not be able to impersonate a high.
func severityRank(sev string) int {
	switch sev {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	case "info":
		return 4
	}
	return 5
}

// WorkspaceFindings returns every recorded finding in one workspace (or in all
// of them, when ws is empty), joined to its ticket.
//
// Reading the sidecars is the whole of it: no commit-review state is consulted, so
// this answers identically on the mirror, which is the point.
func (s *Store) WorkspaceFindings(ws string) ([]FindingRow, error) {
	features, err := s.ListFeatures()
	if err != nil {
		return nil, err
	}
	// The released keys are read once; whether a ticket has shipped is then
	// decided from the ticket this loop already holds. Calling shippedIndex
	// here instead walked every feature's tickets a second time on every
	// request, for rows the join reads anyway. (Reviewer, 99f4ba4.)
	// PER WORKSPACE, not merged. Release keys are only unique within a board:
	// merging them marked a ticket shipped because some OTHER workspace had
	// released a "product@version" of the same name. (Reviewer, 10fa1ff —
	// the regression arrived with the previous fix, which is why the index it
	// replaced was per workspace.)
	released := map[string]map[string]bool{}
	for _, w := range s.Workspaces() {
		if ws != "" && w != ws {
			continue
		}
		keys, err := s.releasedKeys(w)
		if err != nil {
			return nil, err
		}
		released[w] = keys
	}
	rows := []FindingRow{}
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
			continue // no reviews dir: nothing recorded for this feature
		}
		var tickets map[string]Ticket
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".json") {
				continue
			}
			id := strings.TrimSuffix(name, ".json")
			fs, err := readFindings(filepath.Join(dir, "reviews", name), id)
			if err != nil {
				// A malformed sidecar is reported by the audit; a table that
				// refuses to render because one file is broken is worse than
				// one that is missing a row, so skip it here.
				continue
			}
			if len(fs.Findings) == 0 {
				continue
			}
			if tickets == nil {
				tickets = map[string]Ticket{}
				if ts, err := s.ListTickets(f.Slug); err == nil {
					for _, t := range ts {
						tickets[normID(t.ID)] = t
					}
				}
			}
			t := tickets[normID(id)]
			for _, fi := range fs.Findings {
				rows = append(rows, FindingRow{
					Workspace: f.Workspace, Feature: f.Slug, FeatureRef: f.Ref,
					Ticket: id, TicketTitle: t.Title, Stage: t.Stage,
					Releases:    t.Releases,
					Shipped:     s.ticketHasShipped(f.Workspace, t, released[f.Workspace]),
					FindingView: FindingView{Finding: fi, Blocking: fi.Blocking()},
				})
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Resolved() != b.Resolved() {
			return !a.Resolved() // open work first
		}
		if ra, rb := severityRank(a.Severity), severityRank(b.Severity); ra != rb {
			return ra < rb
		}
		if a.Confidence != b.Confidence {
			return a.Confidence > b.Confidence
		}
		if a.Ticket != b.Ticket {
			return idAsRank(a.Ticket) < idAsRank(b.Ticket)
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	return rows, nil
}

// checkDerivedGate refuses a hand-set `code-review` gate on a ticket whose
// findings already decide it.
//
// Agreement is allowed: setting it to the value it already derives is a no-op
// and refusing that would only produce a confusing error for a client echoing
// state back. Everything else — including clearing it to n/a — is refused,
// because the next review or finding decision would overwrite it anyway, and a
// value that silently changes under the person who set it is worse than one
// they could not set.
//
// A ticket with NO reviews is untouched: absence is not a verdict, and every
// gate on this board is hand-set until something records otherwise.
func (s *Store) checkDerivedGate(slug, id string, g Gate) error {
	if g.Name != "code-review" {
		return nil
	}
	path, err := s.findingsPath(slug, id)
	if err != nil {
		return nil // no such ticket is the caller's problem, not this check's
	}
	fs, err := readFindings(path, id)
	if err != nil {
		// FAIL SAFE. readFindings only errors when the file EXISTS and cannot
		// be read or parsed — a missing sidecar comes back empty. So this is a
		// ticket that has findings we cannot read, and "we cannot tell" must
		// not become "go ahead": the first version returned nil here and let
		// any hand-set gate through on exactly the tickets whose record is
		// damaged. Raised by the reviewer on 3218e9c.
		return fmt.Errorf("%w: this ticket's findings could not be read (%v), and the "+
			"code-review gate is derived from them — repair the sidecar, or resolve the "+
			"findings, before setting it by hand", ErrRefused, err)
	}
	derived := fs.DerivedGate()
	if derived == "" || g.State == derived {
		return nil
	}
	// The link is FEATURE-QUALIFIED. A bare "#02" is ambiguous — five features
	// on this board each hold one — and pointing someone at the wrong ticket
	// in the message that refuses their edit would be its own small insult.
	ref := id
	if feats, err := s.ListFeatures(); err == nil {
		for _, f := range feats {
			if f.Slug == slug && f.Ref != "" {
				ref = f.Ref + "-" + id
			}
		}
	}
	return fmt.Errorf("%w: the code-review gate is derived from this ticket's findings "+
		"(%d review(s), %d open and blocking, so it reads %q) — resolve the findings to change it, "+
		"at /review/%s", ErrRefused, len(fs.Reviews), fs.OpenBlocking(), derived, ref)
}
