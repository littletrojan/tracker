package store

// What a release COSTS, measured (F28).
//
// A release record can say what it CLAIMS to support (support.go) but not what
// it costs to run. That number existed — the 2026-12-02 sensor cost run lived in
// a ticket comment and a report file — and the page ops and CI/CD actually read
// showed none of it.
//
// This is the support matrix's twin and deliberately copies its shape: a sidecar
// per release, `<product>@<version>.perf.json`, so it is backed up, diffable and
// pushed to the mirror like every other board record, and so that the 28 release
// records that will never have one are not touched at all. Release frontmatter is
// hand-parsed and must round-trip byte-identically; adding a field there to hold
// a table would put that at risk for nothing.
//
// THE RULES THIS FILE EXISTS TO ENFORCE, each because its opposite is a lie a
// reader would act on:
//
//  1. ABSENCE IS "NOT RECORDED". Never "no cost", never "fine". Recorded is
//     explicit and false by default, as on SupportMatrix. This extends to a
//     single number: Value is a *float64, because a missing measurement must not
//     arrive as 0 — "0 % of one core" is a claim, and a confident one.
//
//  2. A RECORD NEEDS ITS EVIDENCE. method, host, build and evidence are
//     required, and a write without them is ErrRefused (422), the same answer
//     for the same reason as marking a finding `fixed` with no commit: the
//     request is well formed, the record would just be uncheckable afterwards.
//
//  3. A RECORD BELONGS TO THE BUILD IT MEASURED — and an ABSENT release commit
//     is NOT a mismatch. See buildState: three answers, not two. This is not
//     hypothetical. `sensor-3.x@3.3.0.3` is `planned` with an empty commit:, so
//     the first record ever written meets this case.
//
//  4. CARRY-OVER REFUSES TO OVERWRITE. A carry-over that replaced a real
//     measurement with a borrowed one is the worst bug this feature could have,
//     exactly as CarryOverSupport argues.
//
//  5. A RECORD'S LIMITS TRAVEL WITH IT. Limits is part of the record rather than
//     a note somewhere, because the seed run reports a clean CPU figure for a run
//     that recorded 7 file events out of ~60,000 (example #225). A reader who
//     sees the number without the hole draws the wrong conclusion.
//
//  6. COMPARABILITY IS A THIRD THING, NOT A BOOLEAN. A line that declares no
//     reference host cannot have non-comparable records — we do not know what
//     they would differ from. See PerfComparability.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// How a record was produced.
const (
	PerfMeasured = "measured" // someone ran it against this release
	PerfCarried  = "carried"  // copied from an earlier release and NOT re-run
)

var validPerfStates = map[string]bool{PerfMeasured: true, PerfCarried: true}

// Which series a record belongs to.
//
// SeriesReference is what absence means: the point of the whole feature is one
// benchmark, run the same way every release, on our own machine. A number from a
// CLIENT's host answers a different question ("is their machine slow, or is our
// release heavier?") and is useful only while it stays distinguishable — mixed
// into the reference series it would look like a regression we shipped.
const (
	SeriesReference = "reference"
	SeriesField     = "field"
)

var validPerfSeries = map[string]bool{SeriesReference: true, SeriesField: true}

// Whether a record's build is the build the release says it is. THREE answers:
// an absent release commit is its own case and must never read as a mismatch.
const (
	BuildMatches     = "match"
	BuildDiffers     = "differs"
	BuildNotRecorded = "release-build-not-recorded"
)

// PerfComparability says whether a record can sit in the reference series.
const (
	CompReference     = "reference"      // same host as the line's reference
	CompNotComparable = "not-comparable" // a different host
	CompUnknown       = "unknown"        // the line declares no reference host
	CompField         = "field"          // declared a field entry; never in the series
)

const (
	maxPerfRecords = 20
	maxPerfMetrics = 80
	maxPerfText    = 2000
	maxPerfName    = 120
)

// PerfMetric is one measured number.
//
// Value is a POINTER on purpose. A metric whose value is missing must not arrive
// as 0: every metric here is one where zero is a meaningful, reassuring reading
// (0 % CPU, 0 dropped events), so "absent" and "zero" cannot share a
// representation. Baseline is absent when there was nothing to compare against.
type PerfMetric struct {
	Name     string   `json:"name"`
	Unit     string   `json:"unit,omitempty"`
	Phase    string   `json:"phase,omitempty"`
	Value    *float64 `json:"value"`
	Baseline *float64 `json:"baseline,omitempty"`
}

// PerfMetricView adds the delta, computed only when BOTH numbers exist — a
// delta against a missing baseline would be the value itself wearing a plus sign.
type PerfMetricView struct {
	PerfMetric
	Delta *float64 `json:"delta,omitempty"`
}

// PerfRecord is one measurement run, as stored.
type PerfRecord struct {
	Measured string       `json:"measured"`
	Baseline string       `json:"baseline,omitempty"`
	Build    string       `json:"build"`
	Host     string       `json:"host"`
	Method   string       `json:"method"`
	Metrics  []PerfMetric `json:"metrics"`
	Limits   string       `json:"limits,omitempty"`
	Evidence string       `json:"evidence"`
	By       string       `json:"by,omitempty"`
	State    string       `json:"state,omitempty"`
	// FromVersion is set only on a carried record, and names the version the
	// evidence was produced against — never the file it most recently passed
	// through, which would launder it.
	FromVersion string `json:"fromVersion,omitempty"`
	Series      string `json:"series,omitempty"`
}

// PerfRecordView is a record plus what the page must not work out for itself.
//
// Metrics deliberately SHADOWS the embedded PerfRecord.Metrics: encoding/json
// takes the shallower field, so the JSON carries the metrics WITH their deltas.
// Nothing unmarshals a view — the write path takes []PerfRecord — so the shadow
// is read-only and cannot swallow an incoming field.
type PerfRecordView struct {
	PerfRecord
	Metrics       []PerfMetricView `json:"metrics"`
	BuildState    string           `json:"buildState"`
	Comparability string           `json:"comparability"`
	// MethodDiffers is surfaced rather than used to eject the record from the
	// series. The HOST is what actually invalidates a comparison; `method` is
	// long prose, and diffing prose would turn a reworded sentence into a false
	// "not comparable". So a method that differs from the line's is FLAGGED, and
	// whether it matters stays a person's call.
	MethodDiffers bool `json:"methodDiffers,omitempty"`
}

// PerfReport is one release's sidecar as the API serves it.
//
// Recorded is explicit and false by default: ABSENT IS NOT "COSTS NOTHING". A
// corrupt file gives the same answer with Problem set — a bad sidecar must not
// break the page.
type PerfReport struct {
	Product  string           `json:"product"`
	Version  string           `json:"version"`
	Recorded bool             `json:"recorded"`
	Updated  string           `json:"updated,omitempty"`
	Mtime    int64            `json:"mtime,omitempty"`
	Records  []PerfRecordView `json:"records"`
	Problem  string           `json:"problem,omitempty"`
}

// perfDoc is the on-disk shape.
type perfDoc struct {
	Product string       `json:"product"`
	Version string       `json:"version"`
	Updated string       `json:"updated,omitempty"`
	Records []PerfRecord `json:"records"`
}

func (s *Store) perfFile(ws, product, version string) (string, error) {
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
	return filepath.Join(dir, product+"@"+version+".perf.json"), nil
}

// perfPaths returns the release record and its sidecar together, so the two
// names cannot drift apart.
func (s *Store) perfPaths(ws, product, version string) (rel, sidecar string, err error) {
	if rel, err = s.releaseFile(ws, product, version); err != nil {
		return "", "", err
	}
	if sidecar, err = s.perfFile(ws, product, version); err != nil {
		return "", "", err
	}
	return rel, sidecar, nil
}

// buildState answers rule 3, in three values rather than two.
//
// `build` is free text — a run may name a sensor commit and an installer hash —
// so the test is whether the release's commit appears IN it, not equality.
//
// An EMPTY release commit is BuildNotRecorded. Treating empty as "differs" is
// the bug this function exists to prevent: it would announce a build mismatch
// for a release that has simply never recorded a commit, which is most planned
// releases, including the one the first record will be written against.
func buildState(releaseCommit, build string) string {
	rc := strings.TrimSpace(releaseCommit)
	if rc == "" {
		return BuildNotRecorded
	}
	if strings.Contains(strings.ToLower(build), strings.ToLower(rc)) {
		return BuildMatches
	}
	return BuildDiffers
}

// comparability answers rule 6. ref is the line's declared reference, or nil.
func comparability(rec PerfRecord, ref *PerfLineSettings) string {
	if rec.Series == SeriesField {
		return CompField
	}
	if ref == nil || strings.TrimSpace(ref.Host) == "" {
		return CompUnknown
	}
	if strings.EqualFold(strings.TrimSpace(rec.Host), strings.TrimSpace(ref.Host)) {
		return CompReference
	}
	return CompNotComparable
}

func metricViews(ms []PerfMetric) []PerfMetricView {
	out := make([]PerfMetricView, 0, len(ms))
	for _, m := range ms {
		v := PerfMetricView{PerfMetric: m}
		if m.Value != nil && m.Baseline != nil {
			d := *m.Value - *m.Baseline
			v.Delta = &d
		}
		out = append(out, v)
	}
	return out
}

func recordViews(recs []PerfRecord, releaseCommit string, ref *PerfLineSettings) []PerfRecordView {
	out := make([]PerfRecordView, 0, len(recs))
	for _, r := range recs {
		v := PerfRecordView{
			PerfRecord:    r,
			Metrics:       metricViews(r.Metrics),
			BuildState:    buildState(releaseCommit, r.Build),
			Comparability: comparability(r, ref),
		}
		if ref != nil && strings.TrimSpace(ref.Method) != "" && strings.TrimSpace(r.Method) != "" {
			v.MethodDiffers = !strings.EqualFold(strings.TrimSpace(r.Method), strings.TrimSpace(ref.Method))
		}
		out = append(out, v)
	}
	return out
}

// Perf reads one release's performance records. An absent file is not an error —
// it is the answer "nothing recorded".
//
// The product's reference settings are read BEFORE colMu is taken. Products()
// takes colMu and colMu is a plain, non-reentrant Mutex, so reading them inside
// the critical section would self-deadlock the board — the same trap documented
// above checkClosable.
func (s *Store) Perf(ws, product, version string) (PerfReport, error) {
	relPath, path, err := s.perfPaths(ws, product, version)
	if err != nil {
		return PerfReport{}, err
	}
	ref := s.perfReference(ws, product)

	colMu.Lock()
	defer colMu.Unlock()
	// The release itself must exist. "No record" is a real answer about a real
	// release; for a release nobody declared, the honest answer is that there is
	// no such release, or a typo in a version reads as an unmeasured release.
	if _, statErr := os.Stat(relPath); statErr != nil {
		return PerfReport{}, fmt.Errorf("release %s: %w", product+"@"+version, ErrNotFound)
	}
	return readPerfLocked(path, product, version, releaseCommitLocked(relPath), ref), nil
}

// perfReference returns the line's declared reference, or nil when it declares
// none. A missing products.json or an unknown line is "none" rather than an
// error: the records are still readable and still worth showing.
func (s *Store) perfReference(ws, product string) *PerfLineSettings {
	ps, err := s.Products(ws)
	if err != nil {
		return nil
	}
	for _, p := range ps {
		if p.ID == product {
			return p.Perf
		}
	}
	return nil
}

// releaseCommitLocked reads just the commit out of a release record. The caller
// holds colMu. A release we cannot read yields "", which buildState reports as
// BuildNotRecorded — the honest answer, since we did not learn a commit.
func releaseCommitLocked(relPath string) string {
	data, err := os.ReadFile(relPath)
	if err != nil {
		return ""
	}
	return parseRelease(data).Commit
}

// readPerfLocked is the whole read path. The caller holds colMu.
//
// It TRUSTS NOTHING in the file. The sidecar is meant to be hand-editable, so
// anything a hand edit could use to overstate a measurement becomes a visible
// problem rather than a quiet number.
func readPerfLocked(path, product, version, releaseCommit string, ref *PerfLineSettings) PerfReport {
	out := PerfReport{Product: product, Version: version, Records: []PerfRecordView{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return out // absent: nothing recorded, and that is not a problem
	}
	var doc perfDoc
	if jerr := json.Unmarshal(data, &doc); jerr != nil {
		out.Problem = "this performance record could not be read: " + jerr.Error()
		return out
	}
	// A sidecar naming another release is shown as a problem, not silently
	// adopted: a copied file whose header was not updated would otherwise report
	// one release's cost as another's.
	if (doc.Product != "" && doc.Product != product) || (doc.Version != "" && doc.Version != version) {
		out.Problem = fmt.Sprintf("this file records %s, not %s",
			releaseLabel(doc.Product, doc.Version), releaseLabel(product, version))
		return out
	}
	normalized, nerr := normalizePerf(doc.Records)
	if nerr != nil {
		out.Problem = "this performance record could not be read: " + nerr.Error()
		return out
	}
	if len(normalized) == 0 {
		return out // a file holding no records is "nothing recorded"
	}
	out.Recorded = true
	out.Updated = doc.Updated
	if fi, serr := os.Stat(path); serr == nil {
		out.Mtime = fi.ModTime().UnixNano()
	}
	out.Records = recordViews(normalized, releaseCommit, ref)
	return out
}

// SetPerf replaces a release's records wholesale. An empty list removes the
// sidecar, so "nothing recorded" is reachable and leaves no empty file behind.
func (s *Store) SetPerf(ws, product, version string, records []PerfRecord) (PerfReport, error) {
	relPath, path, err := s.perfPaths(ws, product, version)
	if err != nil {
		return PerfReport{}, err
	}
	normalized, err := normalizePerf(records)
	if err != nil {
		return PerfReport{}, err
	}
	ref := s.perfReference(ws, product)

	colMu.Lock()
	defer colMu.Unlock()
	if _, statErr := os.Stat(relPath); statErr != nil {
		return PerfReport{}, fmt.Errorf("release %s: %w", product+"@"+version, ErrNotFound)
	}
	if len(normalized) == 0 {
		if rmErr := removePerfFile(path); rmErr != nil {
			return PerfReport{}, rmErr
		}
		return PerfReport{Product: product, Version: version, Records: []PerfRecordView{}}, nil
	}
	return writePerfLocked(path, product, version, normalized, releaseCommitLocked(relPath), ref)
}

// writePerfLocked stores already-normalized records and is the ONE place a
// perf write is dated — carry-over included. The file really was written today
// even though every record it wrote is `carried`: "when did this change" and
// "when was the evidence produced" are different questions, and conflating them
// is what made the second one useless on the support matrix.
func writePerfLocked(path, product, version string, recs []PerfRecord,
	releaseCommit string, ref *PerfLineSettings) (PerfReport, error) {
	stamp := now()
	if werr := writePerf(path, perfDoc{Product: product, Version: version,
		Updated: stamp, Records: recs}); werr != nil {
		return PerfReport{}, werr
	}
	return PerfReport{Product: product, Version: version, Recorded: true, Updated: stamp,
		Records: recordViews(recs, releaseCommit, ref)}, nil
}

// removePerfFile deletes a sidecar. Absence is success; anything else is
// reported, because a sidecar that outlives its release would be inherited by
// the next release of that version as though its numbers were current.
func removePerfFile(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("removing the performance record: %w", err)
	}
	return nil
}

// removePerfLocked deletes a release's sidecar by name. The caller holds colMu.
func (s *Store) removePerfLocked(ws, product, version string) error {
	path, err := s.perfFile(ws, product, version)
	if err != nil {
		return err
	}
	return removePerfFile(path)
}

func writePerf(path string, doc perfDoc) error {
	// HTML escaping OFF, as writeSupport argues: Marshal turns ">= 5.15" into
	// ">= 5.15", and this file is meant to be read and diffed by people.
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

// normalizePerf validates the whole payload and returns it in canonical form.
// Canonical on write rather than trusting the caller's order is what makes the
// file round-trip byte-identically — the same reasoning as renderGates and
// normalizeSupport.
//
// It rejects the whole payload or none of it: a half-stored record is a measurement
// that quietly disagrees with what was sent.
func normalizePerf(recs []PerfRecord) ([]PerfRecord, error) {
	if len(recs) > maxPerfRecords {
		return nil, fmt.Errorf("%w: at most %d performance records per release", ErrInvalid, maxPerfRecords)
	}
	out := make([]PerfRecord, 0, len(recs))
	for _, r := range recs {
		n, err := normalizePerfRecord(r)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	sortPerfRecords(out)
	return out, nil
}

func normalizePerfRecord(r PerfRecord) (PerfRecord, error) {
	r.Measured = strings.TrimSpace(r.Measured)
	r.Baseline = strings.TrimSpace(r.Baseline)
	r.Build = strings.TrimSpace(r.Build)
	r.Host = strings.TrimSpace(r.Host)
	r.Method = strings.TrimSpace(r.Method)
	r.Limits = strings.TrimSpace(r.Limits)
	r.Evidence = strings.TrimSpace(r.Evidence)
	r.By = strings.TrimSpace(r.By)
	r.State = strings.TrimSpace(r.State)
	r.Series = strings.TrimSpace(r.Series)
	r.FromVersion = strings.TrimSpace(r.FromVersion)

	if r.Measured == "" || !isCalendarDate(r.Measured) {
		return PerfRecord{}, fmt.Errorf("%w: a performance record needs `measured` as a real YYYY-MM-DD date, got %q",
			ErrInvalid, r.Measured)
	}
	// RULE 2, and the reason this is ErrRefused rather than ErrInvalid: the
	// payload is well formed, the RECORD would be uncheckable. Same answer, for
	// the same reason, as marking a finding fixed with no commit.
	for _, f := range []struct{ name, val string }{
		{"method", r.Method}, {"host", r.Host}, {"build", r.Build}, {"evidence", r.Evidence},
	} {
		if f.val == "" {
			return PerfRecord{}, fmt.Errorf(
				"%w: a performance record needs %s — a measurement nobody can check afterwards is not a record",
				ErrRefused, f.name)
		}
	}
	if r.State == "" {
		r.State = PerfMeasured
	}
	if !validPerfStates[r.State] {
		return PerfRecord{}, fmt.Errorf("%w: performance state %q (want %s or %s)",
			ErrInvalid, r.State, PerfMeasured, PerfCarried)
	}
	if r.Series != "" && !validPerfSeries[r.Series] {
		return PerfRecord{}, fmt.Errorf("%w: performance series %q (want %s or %s; absent means %s)",
			ErrInvalid, r.Series, SeriesReference, SeriesField, SeriesReference)
	}
	// A carried record must say where the evidence came from, or the carry is
	// indistinguishable from a fresh run.
	if r.State == PerfCarried && r.FromVersion == "" {
		return PerfRecord{}, fmt.Errorf("%w: a carried record needs `fromVersion` — the version its evidence was produced against",
			ErrRefused)
	}
	for _, f := range []struct{ name, val string }{
		{"method", r.Method}, {"host", r.Host}, {"build", r.Build},
		{"evidence", r.Evidence}, {"limits", r.Limits}, {"baseline", r.Baseline},
	} {
		if len(f.val) > maxPerfText {
			return PerfRecord{}, fmt.Errorf("%w: %s is longer than %d characters", ErrInvalid, f.name, maxPerfText)
		}
	}
	if len(r.Metrics) == 0 {
		return PerfRecord{}, fmt.Errorf("%w: a performance record with no metrics records nothing", ErrInvalid)
	}
	if len(r.Metrics) > maxPerfMetrics {
		return PerfRecord{}, fmt.Errorf("%w: at most %d metrics per record", ErrInvalid, maxPerfMetrics)
	}
	seen := map[string]bool{}
	ms := make([]PerfMetric, 0, len(r.Metrics))
	for _, m := range r.Metrics {
		m.Name = strings.TrimSpace(m.Name)
		m.Unit = strings.TrimSpace(m.Unit)
		m.Phase = strings.TrimSpace(m.Phase)
		if m.Name == "" {
			return PerfRecord{}, fmt.Errorf("%w: every metric needs a name", ErrInvalid)
		}
		if len(m.Name) > maxPerfName {
			return PerfRecord{}, fmt.Errorf("%w: metric name %q is longer than %d characters",
				ErrInvalid, m.Name, maxPerfName)
		}
		if m.Value == nil {
			// Not a 0. A metric with no value is a row claiming a measurement
			// that was not made; see PerfMetric.Value.
			return PerfRecord{}, fmt.Errorf("%w: metric %q has no value — omit the metric rather than recording it empty",
				ErrRefused, m.Name)
		}
		// One name+phase per record. Two rows for the same thing give the page a
		// silent choice to make, and whichever it picked would be arbitrary.
		key := strings.ToLower(m.Name) + "\x00" + strings.ToLower(m.Phase)
		if seen[key] {
			return PerfRecord{}, fmt.Errorf("%w: metric %q is recorded twice for phase %q",
				ErrInvalid, m.Name, m.Phase)
		}
		seen[key] = true
		ms = append(ms, m)
	}
	sort.SliceStable(ms, func(i, j int) bool {
		if !strings.EqualFold(ms[i].Name, ms[j].Name) {
			return strings.ToLower(ms[i].Name) < strings.ToLower(ms[j].Name)
		}
		return strings.ToLower(ms[i].Phase) < strings.ToLower(ms[j].Phase)
	})
	r.Metrics = ms
	return r, nil
}

// sortPerfRecords orders newest measurement first, then by host, so a re-run
// leads and the order does not depend on how the caller happened to send them.
func sortPerfRecords(recs []PerfRecord) {
	sort.SliceStable(recs, func(i, j int) bool {
		if recs[i].Measured != recs[j].Measured {
			return recs[i].Measured > recs[j].Measured
		}
		return recs[i].Host < recs[j].Host
	})
}

// markPerfCarried stamps borrowed records. A record already carried keeps the
// version its evidence came from, not the file it passed through — attributing
// evidence to its most recent copy would launder it.
func markPerfCarried(recs []PerfRecord, from string) []PerfRecord {
	out := make([]PerfRecord, 0, len(recs))
	for _, r := range recs {
		if r.State != PerfCarried || r.FromVersion == "" {
			r.FromVersion = from
		}
		r.State = PerfCarried
		out = append(out, r)
	}
	return out
}

// CarryOverPerf copies one release's records onto another, every record marked
// `carried` so it reads as stale until someone re-runs it.
//
// It REFUSES to overwrite an existing record, for the reason CarryOverSupport
// gives: silently replacing a real measurement with a borrowed one would be the
// worst bug this feature could have. The caller clears the target first and means it.
func (s *Store) CarryOverPerf(ws, product, version, from string) (PerfReport, error) {
	if from == "" {
		return PerfReport{}, fmt.Errorf("%w: carry-over needs a source version", ErrInvalid)
	}
	if from == version {
		return PerfReport{}, fmt.Errorf("%w: cannot carry a release's performance record onto itself", ErrInvalid)
	}
	relPath, path, err := s.perfPaths(ws, product, version)
	if err != nil {
		return PerfReport{}, err
	}
	srcRelPath, srcPath, err := s.perfPaths(ws, product, from)
	if err != nil {
		return PerfReport{}, err
	}
	ref := s.perfReference(ws, product)

	// ONE critical section for the check and the write. Checking "does the
	// target already have a record?" under one lock and writing under another is
	// check-then-act: a PUT landing in the gap would have its real measurement
	// replaced by a borrowed one, which is the case this refusal exists to stop.
	colMu.Lock()
	defer colMu.Unlock()

	if _, statErr := os.Stat(relPath); statErr != nil {
		return PerfReport{}, fmt.Errorf("release %s: %w", product+"@"+version, ErrNotFound)
	}
	// EXISTENCE, not "did it parse". A sidecar that cannot be read is still
	// somebody's record and may be recoverable by hand; overwriting it because it
	// failed to parse would destroy it silently.
	if _, statErr := os.Stat(path); statErr == nil {
		return PerfReport{}, fmt.Errorf("%w: %s already has a performance record — clear it first",
			ErrConflict, product+"@"+version)
	}
	if _, statErr := os.Stat(srcRelPath); statErr != nil {
		return PerfReport{}, fmt.Errorf("release %s: %w", product+"@"+from, ErrNotFound)
	}

	source := readPerfLocked(srcPath, product, from, releaseCommitLocked(srcRelPath), ref)
	if !source.Recorded {
		return PerfReport{}, fmt.Errorf("%w: %s has no performance record to carry over",
			ErrNotFound, product+"@"+from)
	}
	recs := make([]PerfRecord, 0, len(source.Records))
	for _, r := range source.Records {
		recs = append(recs, r.PerfRecord)
	}
	normalized, nerr := normalizePerf(markPerfCarried(recs, from))
	if nerr != nil {
		return PerfReport{}, nerr
	}
	return writePerfLocked(path, product, version, normalized, releaseCommitLocked(relPath), ref)
}

// PerfMetricKey identifies a measurement across releases. Name alone does not:
// see PerfLineSeries.Metrics.
type PerfMetricKey struct {
	Name  string `json:"name"`
	Phase string `json:"phase,omitempty"`
}

// PerfReleasePoint is one release in a line's series.
type PerfReleasePoint struct {
	Version  string           `json:"version"`
	Status   string           `json:"status"`
	Date     string           `json:"date,omitempty"`
	Commit   string           `json:"commit,omitempty"`
	Recorded bool             `json:"recorded"`
	Updated  string           `json:"updated,omitempty"`
	Records  []PerfRecordView `json:"records,omitempty"`
	Problem  string           `json:"problem,omitempty"`
}

// PerfLineSeries is everything the Performance page needs for one product line.
//
// It lists EVERY release of the line, recorded or not, because "which releases
// have never been measured" is one of the questions the page exists to answer —
// dropping them would make the unmeasured ones invisible rather than visible.
type PerfLineSeries struct {
	Product   string             `json:"product"`
	Label     string             `json:"label,omitempty"`
	Reference *PerfLineSettings  `json:"reference,omitempty"`
	Releases  []PerfReleasePoint `json:"releases"`
	// Metrics is every metric the line's comparable records carry, in canonical
	// order. The page uses it to notice a record MISSING a metric the series
	// has: a renamed metric otherwise just stops appearing, which is
	// indistinguishable from "we stopped measuring it".
	//
	// It is keyed by NAME AND PHASE, not name alone. `sensor_cpu_mean` is
	// measured both idle and under load and the two are not interchangeable —
	// 1.09 and 21.57 in the same run. Keying on the name let a trend pick one of
	// them silently, which is the same "give the page an arbitrary choice" bug
	// normalizePerfRecord refuses INSIDE a record; this is it at series level.
	Metrics []PerfMetricKey `json:"metrics"`
}

// Perfs returns the whole series for one product line, oldest version first.
func (s *Store) Perfs(ws, product string) (PerfLineSeries, error) {
	if product == "" {
		return PerfLineSeries{}, fmt.Errorf("%w: product is required", ErrInvalid)
	}
	rels, err := s.Releases(ws)
	if err != nil {
		return PerfLineSeries{}, err
	}
	out := PerfLineSeries{Product: product, Releases: []PerfReleasePoint{}, Metrics: []PerfMetricKey{}}
	// Products() and Releases() both stay OUTSIDE colMu — see Perf.
	if ps, perr := s.Products(ws); perr == nil {
		for _, p := range ps {
			if p.ID == product {
				out.Label, out.Reference = p.Label, p.Perf
			}
		}
	}
	mine := make([]Release, 0, len(rels))
	for _, r := range rels {
		if r.Product == product {
			mine = append(mine, r)
		}
	}
	// Oldest first: a trend reads left to right. compareVersions already orders
	// "3.3.0.10" after "3.3.0.9"; a string compare gets exactly this project's
	// versions wrong, so do not write a second comparator.
	sort.SliceStable(mine, func(i, j int) bool {
		return compareVersions(mine[i].Version, mine[j].Version) < 0
	})

	seen := map[string]bool{}
	colMu.Lock()
	defer colMu.Unlock()
	for _, r := range mine {
		path, ferr := s.perfFile(ws, product, r.Version)
		if ferr != nil {
			continue // a release whose version we cannot form a path for
		}
		rep := readPerfLocked(path, product, r.Version, r.Commit, out.Reference)
		pt := PerfReleasePoint{Version: r.Version, Status: r.Status, Date: r.Date,
			Commit: r.Commit, Recorded: rep.Recorded, Updated: rep.Updated,
			Problem: rep.Problem}
		if rep.Recorded {
			pt.Records = rep.Records
			for _, rec := range rep.Records {
				if rec.Comparability == CompField {
					continue // field entries never define the reference series
				}
				for _, m := range rec.Metrics {
					key := strings.ToLower(m.Name) + "\x00" + strings.ToLower(m.Phase)
					if !seen[key] {
						seen[key] = true
						out.Metrics = append(out.Metrics, PerfMetricKey{Name: m.Name, Phase: m.Phase})
					}
				}
			}
		}
		out.Releases = append(out.Releases, pt)
	}
	sort.SliceStable(out.Metrics, func(i, j int) bool {
		if !strings.EqualFold(out.Metrics[i].Name, out.Metrics[j].Name) {
			return strings.ToLower(out.Metrics[i].Name) < strings.ToLower(out.Metrics[j].Name)
		}
		return strings.ToLower(out.Metrics[i].Phase) < strings.ToLower(out.Metrics[j].Phase)
	})
	return out, nil
}
