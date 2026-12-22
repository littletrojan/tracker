// A release's SUPPORT MATRIX: what the release claims to support, and — per
// claim — whether anyone verified it, on which date, on which sensor path, with
// a pointer to the evidence.
//
// It lives in a SIDECAR next to the release record:
//
//	<workspace>/.scratch/.releases/<product>@<version>.support.json
//
// Not in the release's front matter. That parser is hand-written, has been wrong
// twice, and must round-trip byte-identically for every existing release; a
// separate file keeps a new nested structure away from all of them. The release
// scan only reads *.md, so these files are invisible to it.
//
// JSON rather than the YAML the feature spec sketched: this module has no
// third-party dependencies at all, and the board already keeps its structured
// configuration in JSON sidecars (columns.json, tags.json, products.json).
// Hand-rolling a YAML parser would repeat exactly the mistake this sidecar
// exists to avoid. The spec's field names are kept verbatim.
//
// THE POINT OF THE WHOLE FILE: a claim nobody tested must not look like one that
// was tested. Everything here exists to keep those two apart — see State.
package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The dimensions a release makes claims about. Fixed rather than free-form: the
// value is in two releases being comparable row by row.
const (
	// DimArch is the instruction-set FAMILY the binaries were built for:
	// x86_64, aarch64. Getting it wrong means the binary does not load at all.
	DimArch = "arch"
	// DimCPU is the minimum set of extensions WITHIN that family the code
	// needs. Getting it wrong means the binary loads and then dies with SIGILL
	// on an older or smaller CPU, often only on a path nobody exercised. It is
	// the same trap as the glibc floor: a build host's -march, or one library
	// compiled for a newer level, silently raises what a customer needs, and
	// nobody writes it down.
	DimCPU    = "cpu"
	DimKernel = "kernel"
	// DimKernelConfig is the kernel BUILD options the sensor needs —
	// CONFIG_KPROBES, CONFIG_KPROBE_EVENTS, CONFIG_BPF_EVENTS, CONFIG_DEBUG_INFO_BTF.
	// It is not the kernel row again. A version says what the kernel CAN do; the
	// config says what the distro chose to build in. 6.x with CONFIG_KPROBES off
	// satisfies "kernel >= 5.15" and still cannot attach a single kprobe. Reading
	// a distro's published config is a CLAIM; only attaching on that kernel is a
	// verification (the same rule as reading a binary for arch/cpu).
	DimKernelConfig = "kernel-config"
	DimSystemd      = "systemd"
	DimGlibc        = "glibc"
	DimToolchain    = "toolchain"
	DimDistro       = "distro"
)

// dimensionOrder is the order rows are stored and rendered in, regardless of the
// order they arrive in — so two releases' matrices line up when read side by side.
//
// Architecture comes first because it decides everything below it: a kernel
// version means nothing if the binary cannot execute on the machine at all.
//
// THIS IS THE ONE LIST. ValidDimensions and the error message a caller sees are
// both derived from it, so adding a dimension cannot leave a validator or a
// message behind — which is exactly what happened when arch and cpu were added
// and the "want kernel, systemd, …" text still named five.
func dimensionOrder() []string {
	return []string{DimArch, DimCPU, DimKernel, DimKernelConfig, DimSystemd, DimGlibc, DimToolchain, DimDistro}
}

var ValidDimensions = func() map[string]bool {
	m := map[string]bool{}
	for _, d := range dimensionOrder() {
		m[d] = true
	}
	return m
}()

// The sensor paths. eBPF and collector are DIFFERENT CODE: a check on one says
// nothing about the other, which is why every verification has to name one.
// PathNA is for a claim no sensor path is involved in, such as the build toolchain.
const (
	PathEBPF      = "ebpf"
	PathCollector = "collector"
	PathNA        = "n/a"
)

var ValidSupportPaths = map[string]bool{PathEBPF: true, PathCollector: true, PathNA: true}

// A verification either passed or found the claim broken.
const (
	ResultPass   = "pass"
	ResultBroken = "broken"
)

var ValidSupportResults = map[string]bool{ResultPass: true, ResultBroken: true}

// The four states a row can be in, in precedence order: a row with one passing
// check and one known failure is NOT a passing row.
const (
	SupportBroken   = "broken"   // known broken, with a ticket
	SupportVerified = "verified" // checked on THIS release
	SupportCarried  = "carried"  // checked on an earlier release only — stale
	SupportClaimed  = "claimed"  // claimed, never verified
)

// Bounds. This is a hand-maintained record, not a data feed; a payload beyond
// these is a malfunctioning writer, and the file is read by people.
const (
	maxSupportRows         = 20
	maxVerificationsPerRow = 20
	// A CLAIM is one assertion — ">= 219", "x86_64", the eBPF selection rule.
	// A NOTE is the prose that explains it, and on a real board those are
	// different sizes: across the two matrices on the example board the
	// claims run 6–263 characters and the notes 107–716. One bound of 300 for
	// both meant the board's most carefully written record — the kernel row on
	// agent-3.x@3.3.0.6, 716 characters of why the floor is what it is — could
	// be READ but never SAVED again, so adding a row to that release was
	// refused by the validator (found by TestAuditSupportSidecars, F16-01).
	//
	// The bound exists to catch a malfunctioning writer, not to ration a human
	// explaining a support floor. So: claims stay short, notes get room.
	maxSupportClaim  = 300
	maxSupportNote   = 2000
	maxSupportText   = 300 // target / evidence: a pointer, not prose
	maxSupportTicket = 60
)

var supportDateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// isCalendarDate reports whether s is a date that actually exists.
//
// supportDateRe checks the SHAPE only, so "2026-13-99", "2026-02-31" and
// "0000-00-00" all match it. That is tolerable for a verification date, which a
// reader sees next to the target it ran on and can weigh; it is not tolerable
// for the matrix's own `updated`, which the page prints on its own as the
// answer to "when was this last revisited". A nonsense date there is worse than
// no date, because absence is a state the page already states plainly.
//
// Checked by parsing and comparing back, since time.Parse normalises some
// out-of-range values rather than rejecting them.
//
// Applied to `updated` only, deliberately. Widening it to verification dates
// would change how existing records validate, and that is a separate decision —
// though measured against the real board today, all 39 verification dates would
// pass it unchanged.
func isCalendarDate(s string) bool {
	if !supportDateRe.MatchString(s) {
		return false
	}
	t, err := time.Parse("2006-01-02", s)
	return err == nil && t.Format("2006-01-02") == s
}

// Verification is one performed check of one claim.
//
// Result is "pass" when absent. That is the single place in this file where
// absence carries a value, and it is defensible because the list is named
// "verified": an entry means a check was performed, so a check that FAILED is
// the exception and has to say so. It is documented in docs/agents/issue-tracker.md.
//
// FromVersion is what stops the matrix from lying. A verification copied forward
// from an earlier release keeps the version it was actually run against, and
// reads as "carried" — visibly stale — until someone re-runs it.
type Verification struct {
	Date        string `json:"date"`
	Path        string `json:"path"`                  // ebpf | collector | n/a
	Target      string `json:"target,omitempty"`      // what it ran on, in words
	Evidence    string `json:"evidence,omitempty"`    // ticket, worknote, results dir
	Ticket      string `json:"ticket,omitempty"`      // required when result is broken
	Result      string `json:"result,omitempty"`      // pass (default) | broken
	FromVersion string `json:"fromVersion,omitempty"` // set = carried from that version
}

// Passed reports whether this verification found the claim to hold.
//
// ALLOW-LIST, not deny-list. An absent Result means pass (see the type comment),
// but anything else unrecognised does NOT: this file is hand-edited, so a typo
// like "borken", or a plausible-looking "failed", would otherwise be counted as
// a pass and shown as verified — the exact lie the whole feature exists to
// prevent. Writes are validated; reads have to fail safe on their own.
func (v Verification) Passed() bool { return v.Result == "" || v.Result == ResultPass }

// SupportRow is one claim plus the checks performed against it.
type SupportRow struct {
	Dimension string         `json:"dimension"`
	Claim     string         `json:"claim"`
	Note      string         `json:"note,omitempty"`
	Verified  []Verification `json:"verified,omitempty"`
}

// State answers the question the page exists to answer, for THIS release.
//
// It is computed here, in Go, and travels in the API response — it is never
// derived in the frontend. The read-only mirror serves the same JSON to whatever
// ops point at it, and two implementations of "is this stale" would drift, which
// is the one failure this feature cannot afford.
func (r SupportRow) State(version string) string {
	state := SupportClaimed
	for _, v := range r.Verified {
		switch {
		case !v.Passed():
			return SupportBroken // worst wins; no need to look further
		case v.FromVersion != "" && v.FromVersion != version:
			if state == SupportClaimed {
				state = SupportCarried
			}
		default:
			state = SupportVerified
		}
	}
	return state
}

// CarriedFrom names the versions this row's evidence was borrowed from, for a
// UI that has to say so rather than just colour the cell.
func (r SupportRow) CarriedFrom(version string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range r.Verified {
		if v.FromVersion != "" && v.FromVersion != version && !seen[v.FromVersion] {
			seen[v.FromVersion] = true
			out = append(out, v.FromVersion)
		}
	}
	return out
}

// SupportRowView is a row with its computed state, as the API serves it.
type SupportRowView struct {
	SupportRow
	State       string   `json:"state"`
	CarriedFrom []string `json:"carriedFrom,omitempty"`
}

// SupportMatrix is the whole sidecar as the API serves it.
//
// Recorded is explicit and false by default: ABSENT IS NOT "NOTHING SUPPORTED".
// A release nobody has filled in says so, and a reader must be able to tell that
// apart from a release that genuinely claims nothing. The same answer is given
// for a corrupt file, with Problem set — a bad sidecar must not break the page.
type SupportMatrix struct {
	Product  string `json:"product"`
	Version  string `json:"version"`
	Recorded bool   `json:"recorded"`
	// Updated is the date this matrix was last written, and it is the question
	// "which lines have I already revisited" actually turns on. The per-row
	// verification dates cannot answer it: adding a claim nobody has checked
	// yet — a `kernel-config` row with no verification, say — is a real edit
	// that produces no date at all, so the newest verification date would
	// report the matrix as untouched the day after it changed.
	//
	// Empty means NOT RECORDED, like every other absence here. A sidecar
	// written before this field existed has no `updated` key and keeps none
	// until someone edits it.
	Updated string `json:"updated,omitempty"`
	// Mtime is the sidecar's own ModTime (UnixNano), informational, as on a
	// Ticket. It is a separate fact from Updated and the page must not render
	// it as the record — see Release.Mtime. It is ALSO why the release's own
	// mtime is not enough on its own: editing a matrix does not touch the
	// release `.md` at all.
	Mtime   int64            `json:"mtime,omitempty"`
	Rows    []SupportRowView `json:"rows"`
	Problem string           `json:"problem,omitempty"`
}

// supportDoc is the on-disk shape. Product and Version are written for whoever
// opens the file, and are load-bearing on read: see Support.
type supportDoc struct {
	Product string `json:"product"`
	Version string `json:"version"`
	// Updated is written by writeSupportLocked on every write, so a matrix edit
	// is dated without anyone having to remember to touch the release record.
	// omitempty so a sidecar that predates the field is not given a blank key.
	Updated string       `json:"updated,omitempty"`
	Rows    []SupportRow `json:"rows"`
}

func (s *Store) supportFile(ws, product, version string) (string, error) {
	dir, err := s.releasesDir(ws)
	if err != nil {
		return "", err
	}
	if product == "" || version == "" {
		return "", fmt.Errorf("%w: product and version are required", ErrInvalid)
	}
	if !versionRe.MatchString(version) {
		return "", fmt.Errorf("%w: version %q", ErrInvalid, version)
	}
	if strings.ContainsAny(product, "/\\") || product == "." || product == ".." {
		return "", fmt.Errorf("%w: product %q", ErrInvalid, product)
	}
	return filepath.Join(dir, product+"@"+version+".support.json"), nil
}

// supportPaths returns the release record and its sidecar together — every
// operation here needs both, and getting them in one place keeps the two names
// from drifting apart.
func (s *Store) supportPaths(ws, product, version string) (rel, sidecar string, err error) {
	if rel, err = s.releaseFile(ws, product, version); err != nil {
		return "", "", err
	}
	if sidecar, err = s.supportFile(ws, product, version); err != nil {
		return "", "", err
	}
	return rel, sidecar, nil
}

// unknownSource is the provenance recorded for evidence whose origin the file
// does not state. It is deliberately not a real version: "we do not know which
// build this was run against" must not round-trip into a confident claim.
const unknownSource = "unknown"

// Support reads one release's matrix. An absent file is not an error — it is the
// answer "nothing recorded".
func (s *Store) Support(ws, product, version string) (SupportMatrix, error) {
	relPath, path, err := s.supportPaths(ws, product, version)
	if err != nil {
		return SupportMatrix{}, err
	}
	colMu.Lock()
	defer colMu.Unlock()
	// The release itself must exist. "No matrix recorded" is a real answer about
	// a real release; for a release nobody declared, the honest answer is that
	// there is no such release — otherwise a typo in a version reads as an
	// untested release, which is a different and alarming claim.
	if _, statErr := os.Stat(relPath); statErr != nil {
		return SupportMatrix{}, fmt.Errorf("release %s: %w", product+"@"+version, ErrNotFound)
	}
	return readSupportLocked(path, product, version), nil
}

// readSupportLocked is the whole read path. The caller holds colMu.
//
// It TRUSTS NOTHING in the file. The sidecar is meant to be hand-editable, so
// every way a hand-edited file could overstate what was verified is turned into
// a visible problem rather than a quiet pass.
func readSupportLocked(path, product, version string) SupportMatrix {
	out := SupportMatrix{Product: product, Version: version, Rows: []SupportRowView{}}

	data, readErr := os.ReadFile(path)
	if readErr != nil {
		if !notExist(path, readErr) {
			// A permission or I/O error is NOT absence. Reporting it as "nothing
			// recorded" would hide a matrix that exists behind a message saying
			// nobody has filled one in.
			out.Problem = "the support matrix could not be read: " + readErr.Error()
		}
		return out
	}

	var doc supportDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		out.Problem = "the stored support matrix could not be parsed: " + err.Error()
		return out // a corrupt sidecar must not break the Releases page
	}

	rows := doc.Rows
	problems := []string{}

	// The file must name THIS release, by product AND version. A sidecar copied
	// by hand is how borrowed evidence would otherwise present itself as fresh,
	// and one copied between PRODUCTS is not even a far-fetched case: 3.3.0.1
	// exists in both the agent and the sensor repo. A file that names nothing is
	// treated the same way — silence about provenance is not a claim of freshness.
	if doc.Version != version || doc.Product != product {
		from := doc.Version
		// Attribute the evidence to a version only when the file is this
		// product's. A sidecar from ANOTHER line carries a version string that
		// means nothing here — and when it happens to equal ours, stamping it
		// would make foreign evidence read as freshly verified, which is how
		// this check came to be wrong in the first place.
		if doc.Product != product || from == "" || from == version || !versionRe.MatchString(from) {
			from = unknownSource
		}
		rows = markCarried(rows, from)
		problems = append(problems, fmt.Sprintf(
			"this file records %s, not %s — its verifications are shown as carried over",
			releaseLabel(doc.Product, doc.Version), product+"@"+version))
	}

	// An unrecognised result value never counts as a pass (see Verification.Passed),
	// but it must also be SAID — a row that silently turns broken would be as
	// confusing as one that silently passes.
	if bad := unknownResults(rows); len(bad) > 0 {
		problems = append(problems, fmt.Sprintf(
			"unrecognised result %s — treated as not verified (want pass or broken)",
			strings.Join(bad, ", ")))
	}

	out.Recorded = true
	out.Problem = strings.Join(problems, "; ")
	out.Rows = viewRows(rows, version)
	// A hand-edited `updated` is accepted only if it looks like the date this
	// file writes. Anything else is left empty rather than passed through: the
	// page prints this as a fact about when the record changed, and "soon" or
	// "11/18/26" rendered verbatim would be a claim nobody can check. Absence
	// is already a state the page handles, so dropping it loses nothing.
	if isCalendarDate(doc.Updated) {
		out.Updated = doc.Updated
	}
	// The file's own timestamp, for sidecars that predate the field. Separate
	// from Updated on purpose; the page may fall back to it but must show it
	// as a file fact.
	if info, serr := os.Stat(path); serr == nil {
		out.Mtime = info.ModTime().UnixNano()
	}
	return out
}

// releaseLabel names what a file says it is, including when it says nothing.
func releaseLabel(product, version string) string {
	if product == "" && version == "" {
		return "no product or version"
	}
	if product == "" {
		return "an unnamed product at " + version
	}
	if version == "" {
		return product + " at no version"
	}
	return product + "@" + version
}

// unknownResults lists the distinct result values that are neither pass nor
// broken, in the order they appear.
func unknownResults(rows []SupportRow) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, r := range rows {
		for _, v := range r.Verified {
			if v.Result == "" || ValidSupportResults[v.Result] {
				continue
			}
			if !seen[v.Result] {
				seen[v.Result] = true
				out = append(out, fmt.Sprintf("%q", v.Result))
			}
		}
	}
	return out
}

// viewRows attaches the computed state to each row.
func viewRows(rows []SupportRow, version string) []SupportRowView {
	out := make([]SupportRowView, 0, len(rows))
	for _, r := range rows {
		out = append(out, SupportRowView{
			SupportRow:  r,
			State:       r.State(version),
			CarriedFrom: r.CarriedFrom(version),
		})
	}
	return out
}

// markCarried stamps every verification that does not already name a source.
func markCarried(rows []SupportRow, from string) []SupportRow {
	out := make([]SupportRow, 0, len(rows))
	for _, r := range rows {
		vs := make([]Verification, 0, len(r.Verified))
		for _, v := range r.Verified {
			if v.FromVersion == "" {
				v.FromVersion = from
			}
			vs = append(vs, v)
		}
		r.Verified = vs
		out = append(out, r)
	}
	return out
}

// SetSupport validates and stores a release's matrix, replacing it wholesale.
//
// The release must exist: a matrix attached to a release nobody declared is the
// orphan record this feature exists to prevent. An empty row list DELETES the
// sidecar rather than storing an empty one, so "recorded but empty" cannot
// masquerade as a filled-in matrix.
func (s *Store) SetSupport(ws, product, version string, rows []SupportRow) (SupportMatrix, error) {
	relPath, path, err := s.supportPaths(ws, product, version)
	if err != nil {
		return SupportMatrix{}, err
	}
	normalized, err := normalizeSupport(rows)
	if err != nil {
		return SupportMatrix{}, err
	}

	colMu.Lock()
	defer colMu.Unlock()
	if _, statErr := os.Stat(relPath); statErr != nil {
		return SupportMatrix{}, fmt.Errorf("release %s: %w", product+"@"+version, ErrNotFound)
	}
	if len(normalized) == 0 {
		if rmErr := removeSupportLocked(path); rmErr != nil {
			return SupportMatrix{}, rmErr
		}
		return SupportMatrix{Product: product, Version: version, Rows: []SupportRowView{}}, nil
	}
	return writeSupportLocked(path, product, version, normalized)
}

// writeSupportLocked stores an already-normalized matrix. The caller holds colMu.
//
// It is the ONE place a matrix write is dated, which is why both SetSupport and
// CarryOverSupport go through it. Carry-over counts: the file really was written
// today, even though every row it wrote is marked `carried` — "when was this
// matrix last changed" and "when was its evidence produced" are different
// questions, and conflating them is what made the second one useless for
// tracking a revision pass.
func writeSupportLocked(path, product, version string, rows []SupportRow) (SupportMatrix, error) {
	stamp := now()
	if werr := writeSupport(path, supportDoc{Product: product, Version: version,
		Updated: stamp, Rows: rows}); werr != nil {
		return SupportMatrix{}, werr
	}
	// Mtime is left zero here rather than re-stat'ing what we just wrote: the
	// caller is holding the write, and a read through Support() fills it in.
	return SupportMatrix{Product: product, Version: version, Recorded: true,
		Updated: stamp, Rows: viewRows(rows, version)}, nil
}

// removeSupportLocked deletes a sidecar. Absence is success; anything else is
// reported, because a sidecar that outlives its release is inherited by the next
// release of that version as though its checks were current. The caller holds colMu.
func removeSupportLocked(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("removing the support matrix: %w", err)
	}
	return nil
}

// removeSupportLocked deletes a release's sidecar by name. The caller holds colMu.
func (s *Store) removeSupportLocked(ws, product, version string) error {
	path, err := s.supportFile(ws, product, version)
	if err != nil {
		return err
	}
	return removeSupportLocked(path)
}

func writeSupport(path string, doc supportDoc) error {
	// An Encoder with HTML escaping OFF, not json.MarshalIndent. Marshal escapes
	// <, > and & as \u003c/\u003e/\u0026, which turns the very claims this file
	// exists to record — ">= 219", "kernel >= 5.15" — into something a human
	// reading the file or its diff has to decode. The sidecar is meant to be read.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	body := bytes.TrimRight(buf.Bytes(), "\n")
	if mkErr := os.MkdirAll(filepath.Dir(path), 0o755); mkErr != nil {
		return mkErr
	}
	tmp := path + ".tmp"
	if werr := os.WriteFile(tmp, append(body, '\n'), 0o644); werr != nil {
		return werr
	}
	return os.Rename(tmp, path)
}

// normalizeSupport validates the whole payload and returns it in canonical form:
// rows in dimension order, paths defaulted, text trimmed. Canonical on write
// rather than trusting the caller's order — the same reasoning renderGates
// follows, and it is what makes the file round-trip byte-identically.
//
// It rejects the whole payload or none of it: a half-stored matrix is a record
// that quietly disagrees with what was sent.
func normalizeSupport(rows []SupportRow) ([]SupportRow, error) {
	if len(rows) > maxSupportRows {
		return nil, fmt.Errorf("%w: %d rows (max %d)", ErrInvalid, len(rows), maxSupportRows)
	}
	out := make([]SupportRow, 0, len(rows))
	for i, r := range rows {
		r.Dimension = strings.TrimSpace(r.Dimension)
		if !ValidDimensions[r.Dimension] {
			return nil, fmt.Errorf("%w: row %d dimension %q (want one of %s)",
				ErrInvalid, i+1, r.Dimension, strings.Join(dimensionOrder(), ", "))
		}
		r.Claim = strings.TrimSpace(r.Claim)
		if r.Claim == "" {
			return nil, fmt.Errorf("%w: row %d (%s) has no claim — a row with nothing claimed says nothing",
				ErrInvalid, i+1, r.Dimension)
		}
		if len(r.Claim) > maxSupportClaim {
			return nil, fmt.Errorf("%w: row %d (%s) claim is %d characters (max %d) — a claim is one assertion; the reasoning belongs in the note",
				ErrInvalid, i+1, r.Dimension, len(r.Claim), maxSupportClaim)
		}
		if len(r.Note) > maxSupportNote {
			return nil, fmt.Errorf("%w: row %d (%s) note is %d characters (max %d)",
				ErrInvalid, i+1, r.Dimension, len(r.Note), maxSupportNote)
		}
		r.Note = strings.TrimSpace(r.Note)
		if len(r.Verified) > maxVerificationsPerRow {
			return nil, fmt.Errorf("%w: row %d (%s) has %d verifications (max %d)",
				ErrInvalid, i+1, r.Dimension, len(r.Verified), maxVerificationsPerRow)
		}
		vs := make([]Verification, 0, len(r.Verified))
		for j, v := range r.Verified {
			nv, err := normalizeVerification(v)
			if err != nil {
				return nil, fmt.Errorf("%w: row %d (%s) verification %d: %s",
					ErrInvalid, i+1, r.Dimension, j+1, strings.TrimPrefix(err.Error(), "invalid: "))
			}
			vs = append(vs, nv)
		}
		r.Verified = vs
		out = append(out, r)
	}
	return sortSupportRows(out), nil
}

func normalizeVerification(v Verification) (Verification, error) {
	v.Date = strings.TrimSpace(v.Date)
	if !supportDateRe.MatchString(v.Date) {
		return v, fmt.Errorf("%w: date %q (want YYYY-MM-DD)", ErrInvalid, v.Date)
	}
	v.Path = strings.TrimSpace(v.Path)
	if v.Path == "" {
		v.Path = PathNA
	}
	if !ValidSupportPaths[v.Path] {
		return v, fmt.Errorf("%w: path %q (want ebpf, collector or n/a)", ErrInvalid, v.Path)
	}
	v.Result = strings.TrimSpace(v.Result)
	if v.Result == "" {
		v.Result = ResultPass
	}
	if !ValidSupportResults[v.Result] {
		return v, fmt.Errorf("%w: result %q (want pass or broken)", ErrInvalid, v.Result)
	}
	v.Target = strings.TrimSpace(v.Target)
	v.Evidence = strings.TrimSpace(v.Evidence)
	v.Ticket = strings.TrimSpace(v.Ticket)
	v.FromVersion = strings.TrimSpace(v.FromVersion)
	for _, f := range []string{v.Target, v.Evidence} {
		if len(f) > maxSupportText {
			return v, fmt.Errorf("%w: target/evidence over %d characters", ErrInvalid, maxSupportText)
		}
	}
	if len(v.Ticket) > maxSupportTicket {
		return v, fmt.Errorf("%w: ticket reference over %d characters", ErrInvalid, maxSupportTicket)
	}
	if v.FromVersion != "" && !versionRe.MatchString(v.FromVersion) {
		return v, fmt.Errorf("%w: fromVersion %q", ErrInvalid, v.FromVersion)
	}
	// A "broken" with nowhere to read about it is an assertion nobody can act
	// on, and this record is read by ops.
	if v.Result == ResultBroken && v.Ticket == "" && v.Evidence == "" {
		return v, fmt.Errorf("%w: a broken result needs a ticket or evidence", ErrInvalid)
	}
	return v, nil
}

// sortSupportRows puts rows in dimension order, keeping the caller's order
// within one dimension (several distro rows stay as written).
func sortSupportRows(rows []SupportRow) []SupportRow {
	out := make([]SupportRow, 0, len(rows))
	for _, dim := range dimensionOrder() {
		for _, r := range rows {
			if r.Dimension == dim {
				out = append(out, r)
			}
		}
	}
	return out
}

// CarryOverSupport copies one release's matrix onto another, marking every
// verification with the version it was actually run against.
//
// THIS IS THE MAIN DEFENCE AGAINST THE MATRIX LYING. Copying a matrix forward is
// the natural thing to do when cutting a version — the claims rarely change —
// but the verifications are about the OLD binaries. So each one keeps its real
// provenance and reads as "carried" until someone re-runs it. A verification
// already carried from an earlier version keeps THAT version, not this one:
// attributing evidence to the last file it passed through would launder it.
//
// It refuses to overwrite an existing matrix. A carry-over that silently
// replaced real verifications with borrowed ones would be the worst possible
// bug in this feature, so the caller has to clear the target first and mean it.
func (s *Store) CarryOverSupport(ws, product, version, from string) (SupportMatrix, error) {
	if from == "" {
		return SupportMatrix{}, fmt.Errorf("%w: carry-over needs a source version", ErrInvalid)
	}
	if from == version {
		return SupportMatrix{}, fmt.Errorf("%w: cannot carry a release's matrix onto itself", ErrInvalid)
	}
	relPath, path, err := s.supportPaths(ws, product, version)
	if err != nil {
		return SupportMatrix{}, err
	}
	srcRelPath, srcPath, err := s.supportPaths(ws, product, from)
	if err != nil {
		return SupportMatrix{}, err
	}

	// ONE critical section for the check and the write. Reading "does the target
	// already have a matrix?" under one lock and writing under another is
	// check-then-act: a PUT landing in the gap would have its real verifications
	// replaced by borrowed ones, which is precisely the case this refusal exists
	// to prevent.
	colMu.Lock()
	defer colMu.Unlock()

	if _, statErr := os.Stat(relPath); statErr != nil {
		return SupportMatrix{}, fmt.Errorf("release %s: %w", product+"@"+version, ErrNotFound)
	}
	// EXISTENCE, not "did it parse". A sidecar that cannot be read is still
	// somebody's record, and may be recoverable by hand; overwriting it because
	// it failed to parse would destroy it silently.
	if _, statErr := os.Stat(path); statErr == nil {
		return SupportMatrix{}, fmt.Errorf("%w: %s already has a support matrix — clear it first",
			ErrConflict, product+"@"+version)
	}
	if _, statErr := os.Stat(srcRelPath); statErr != nil {
		return SupportMatrix{}, fmt.Errorf("release %s: %w", product+"@"+from, ErrNotFound)
	}

	source := readSupportLocked(srcPath, product, from)
	if !source.Recorded {
		return SupportMatrix{}, fmt.Errorf("%w: %s has no support matrix to carry over",
			ErrNotFound, product+"@"+from)
	}

	rows := make([]SupportRow, 0, len(source.Rows))
	for _, r := range source.Rows {
		rows = append(rows, r.SupportRow)
	}
	normalized, nerr := normalizeSupport(markCarried(rows, from))
	if nerr != nil {
		return SupportMatrix{}, nerr
	}
	return writeSupportLocked(path, product, version, normalized)
}
