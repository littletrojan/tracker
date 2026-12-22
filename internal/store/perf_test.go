package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func f64(v float64) *float64 { return &v }

// perfFixture: one product line and two releases of it — 3.3.0.2 with a commit
// recorded, 3.3.0.3 planned with NONE. That second one is not padding: it is the
// real state of sensor-3.x@3.3.0.3 on the board, and it is the case rule 3 is about.
func perfFixture(t *testing.T) (*Store, string) {
	t.Helper()
	s, root := newTestStore(t)
	if _, err := s.SetProducts("w", []Product{{ID: "sensor-3.x", Label: "Linux Sensor 3.x"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRelease("w", Release{
		Product: "sensor-3.x", Version: "3.3.0.2", Status: StatusReleased, Commit: "0f49f83"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRelease("w", Release{
		Product: "sensor-3.x", Version: "3.3.0.3", Status: StatusPlanned}); err != nil {
		t.Fatal(err)
	}
	return s, root
}

func seedRecord() PerfRecord {
	return PerfRecord{
		Measured: "2026-12-02",
		Baseline: "sensor-3.x@3.3.0.2",
		Build:    "sensor 0d68f81",
		Host:     "Ubuntu 20.04 box, kernel 5.15, 8 vCPU",
		Method:   "10 min idle + 10 min load (exec 100/s, file 100/s, connect 20/s); example-tamper-poc/costrun/",
		Evidence: "example #180 attachment cost-run-2026-12-02-report.md",
		Limits:   "file events not exercised (example #225)",
		By:       "claude",
		Metrics: []PerfMetric{
			{Name: "sensor_cpu_mean", Unit: "% of one core", Phase: "load", Value: f64(21.57), Baseline: f64(21.25)},
			{Name: "threads_peak", Unit: "threads", Phase: "load", Value: f64(30), Baseline: f64(28)},
			{Name: "sensor_cpu_mean", Unit: "% of one core", Phase: "idle", Value: f64(1.09), Baseline: f64(0.99)},
		},
	}
}

// Absence is "nothing recorded", never an error and never "costs nothing".
// Every other invariant here depends on that distinction holding.
func TestPerfAbsentIsNotRecordedAndNotAnError(t *testing.T) {
	s, _ := perfFixture(t)
	rep, err := s.Perf("w", "sensor-3.x", "3.3.0.3")
	if err != nil {
		t.Fatalf("an absent record must not be an error: %v", err)
	}
	if rep.Recorded {
		t.Fatal("recorded = true with no file on disk")
	}
	if len(rep.Records) != 0 {
		t.Fatalf("records = %+v, want none", rep.Records)
	}
}

// A release nobody declared is a 404, not "nothing recorded" — a typo in a
// version must not read as an unmeasured release.
func TestPerfUnknownReleaseIsNotFound(t *testing.T) {
	s, _ := perfFixture(t)
	if _, err := s.Perf("w", "sensor-3.x", "9.9.9.9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// The file must come back byte-identical through the write path, or a re-save
// through the API silently reorders somebody's hand-edited record.
func TestPerfRoundTripsByteIdentically(t *testing.T) {
	s, root := perfFixture(t)
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{seedRecord()}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".scratch", ".releases", "sensor-3.x@3.3.0.3.perf.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc perfDoc
	if err := json.Unmarshal(before, &doc); err != nil {
		t.Fatalf("what we wrote does not parse: %v", err)
	}
	normalized, err := normalizePerf(doc.Records)
	if err != nil {
		t.Fatalf("what we wrote would now be refused: %v", err)
	}
	tmp := filepath.Join(t.TempDir(), "rt.json")
	if err := writePerf(tmp, perfDoc{Product: doc.Product, Version: doc.Version,
		Updated: doc.Updated, Records: normalized}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("VALUE LOSS\n--- on disk ---\n%s\n--- rewritten ---\n%s", before, after)
	}
	// The sidecar is meant to be read by people: ">=" must not arrive as >=.
	if strings.Contains(string(before), `>`) {
		t.Error("HTML escaping is on — the file is meant to be read and diffed")
	}
}

// Rule 2. Each of the four is required, and the refusal must NAME the missing
// one, or whoever is writing the record cannot tell what to add.
func TestRecordWithoutEvidenceIsRefusedAndNamesTheField(t *testing.T) {
	s, _ := perfFixture(t)
	for _, c := range []struct {
		field   string
		breakIt func(r *PerfRecord)
	}{
		{"method", func(r *PerfRecord) { r.Method = "" }},
		{"host", func(r *PerfRecord) { r.Host = "" }},
		{"build", func(r *PerfRecord) { r.Build = "" }},
		{"evidence", func(r *PerfRecord) { r.Evidence = "" }},
	} {
		t.Run(c.field, func(t *testing.T) {
			r := seedRecord()
			c.breakIt(&r)
			_, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{r})
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("err = %v, want ErrRefused (422, not 400 — the record is declined, not malformed)", err)
			}
			if !strings.Contains(err.Error(), c.field) {
				t.Errorf("the refusal does not name %q: %v", c.field, err)
			}
		})
	}
}

// A refused write must leave NO file: a half-stored record is a measurement
// that quietly disagrees with what was sent.
func TestRefusedWriteLeavesNoSidecar(t *testing.T) {
	s, root := perfFixture(t)
	bad := seedRecord()
	bad.Evidence = ""
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{bad}); err == nil {
		t.Fatal("a record with no evidence was accepted")
	}
	path := filepath.Join(root, ".scratch", ".releases", "sensor-3.x@3.3.0.3.perf.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a refused write left a sidecar behind: %v", err)
	}
}

// Absence is not zero. "0 % of one core" is a claim, and a reassuring one, so a
// metric with no value is refused rather than stored as a confident zero.
func TestMetricWithNoValueIsRefusedNotStoredAsZero(t *testing.T) {
	s, _ := perfFixture(t)
	r := seedRecord()
	r.Metrics = []PerfMetric{{Name: "sensor_cpu_mean", Phase: "load", Value: nil}}
	_, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{r})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
	if !strings.Contains(err.Error(), "sensor_cpu_mean") {
		t.Errorf("the refusal does not name the metric: %v", err)
	}
}

func TestDuplicateMetricForOnePhaseIsRefused(t *testing.T) {
	s, _ := perfFixture(t)
	r := seedRecord()
	r.Metrics = append(r.Metrics, PerfMetric{Name: "SENSOR_CPU_MEAN", Phase: "LOAD", Value: f64(99)})
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{r}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid — two rows for one metric give the page a silent choice", err)
	}
}

// RULE 3, the case that happens first in real life: sensor-3.x@3.3.0.3 is
// `planned` with no commit, so an empty release commit must read as
// "not recorded" and NEVER as a build mismatch.
func TestAbsentReleaseCommitIsNotABuildMismatch(t *testing.T) {
	s, _ := perfFixture(t)
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{seedRecord()}); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Perf("w", "sensor-3.x", "3.3.0.3")
	if err != nil {
		t.Fatal(err)
	}
	if got := rep.Records[0].BuildState; got != BuildNotRecorded {
		t.Fatalf("buildState = %q, want %q — an absent commit is not a mismatch", got, BuildNotRecorded)
	}
}

func TestBuildStateMatchesAndDiffers(t *testing.T) {
	s, _ := perfFixture(t)
	// 3.3.0.2 has commit 0f49f83 recorded.
	r := seedRecord()
	r.Build = "sensor 0f49f83, installer 08ee69a7"
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.2", []PerfRecord{r}); err != nil {
		t.Fatal(err)
	}
	rep, _ := s.Perf("w", "sensor-3.x", "3.3.0.2")
	if got := rep.Records[0].BuildState; got != BuildMatches {
		t.Fatalf("buildState = %q, want %q (the commit appears in a free-text build)", got, BuildMatches)
	}

	r.Build = "sensor 0d68f81"
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.2", []PerfRecord{r}); err != nil {
		t.Fatal(err)
	}
	rep, _ = s.Perf("w", "sensor-3.x", "3.3.0.2")
	if got := rep.Records[0].BuildState; got != BuildDiffers {
		t.Fatalf("buildState = %q, want %q", got, BuildDiffers)
	}
}

// A delta against a missing baseline would be the value itself wearing a plus sign.
func TestDeltaOnlyWhenBothNumbersExist(t *testing.T) {
	s, _ := perfFixture(t)
	r := seedRecord()
	r.Metrics = []PerfMetric{
		{Name: "a_with_baseline", Value: f64(21.57), Baseline: f64(21.25)},
		{Name: "b_no_baseline", Value: f64(5)},
	}
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{r}); err != nil {
		t.Fatal(err)
	}
	rep, _ := s.Perf("w", "sensor-3.x", "3.3.0.3")
	got := map[string]*float64{}
	for _, m := range rep.Records[0].Metrics {
		got[m.Name] = m.Delta
	}
	if got["a_with_baseline"] == nil {
		t.Error("no delta where both numbers exist")
	} else if d := *got["a_with_baseline"]; d < 0.31 || d > 0.33 {
		t.Errorf("delta = %v, want ~0.32", d)
	}
	if got["b_no_baseline"] != nil {
		t.Errorf("delta = %v with no baseline, want none", *got["b_no_baseline"])
	}
}

// RULE 6: with no declared reference a record cannot be "not comparable" —
// we do not know what it would differ from.
func TestComparabilityIsUnknownWithoutAReference(t *testing.T) {
	s, _ := perfFixture(t)
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{seedRecord()}); err != nil {
		t.Fatal(err)
	}
	rep, _ := s.Perf("w", "sensor-3.x", "3.3.0.3")
	if got := rep.Records[0].Comparability; got != CompUnknown {
		t.Fatalf("comparability = %q, want %q", got, CompUnknown)
	}
}

func TestComparabilityAgainstADeclaredReference(t *testing.T) {
	s, _ := perfFixture(t)
	ref := &PerfLineSettings{
		Host:     "Ubuntu 20.04 box, kernel 5.15, 8 vCPU",
		Method:   "10 min idle + 10 min load (exec 100/s, file 100/s, connect 20/s); example-tamper-poc/costrun/",
		Headline: []string{"sensor_cpu_mean", "threads_peak"},
	}
	if _, err := s.SetProducts("w", []Product{{ID: "sensor-3.x", Label: "Linux Sensor 3.x", Perf: ref}}); err != nil {
		t.Fatal(err)
	}
	onRef := seedRecord()
	elsewhere := seedRecord()
	elsewhere.Host = "a client's laptop"
	fieldEntry := seedRecord()
	fieldEntry.Host = "org 771 host"
	fieldEntry.Series = SeriesField
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3",
		[]PerfRecord{onRef, elsewhere, fieldEntry}); err != nil {
		t.Fatal(err)
	}
	rep, _ := s.Perf("w", "sensor-3.x", "3.3.0.3")
	got := map[string]string{}
	for _, r := range rep.Records {
		got[r.Host] = r.Comparability
	}
	if got[ref.Host] != CompReference {
		t.Errorf("the reference host reads %q, want %q", got[ref.Host], CompReference)
	}
	if got["a client's laptop"] != CompNotComparable {
		t.Errorf("another host reads %q, want %q", got["a client's laptop"], CompNotComparable)
	}
	// A field entry stays a field entry even though its host also differs:
	// it answers a different question and must stay distinguishable.
	if got["org 771 host"] != CompField {
		t.Errorf("a field entry reads %q, want %q", got["org 771 host"], CompField)
	}
}

// Prose is flagged, not diffed into a false "not comparable".
func TestAMethodThatDiffersIsFlaggedNotEjected(t *testing.T) {
	s, _ := perfFixture(t)
	if _, err := s.SetProducts("w", []Product{{ID: "sensor-3.x", Label: "x",
		Perf: &PerfLineSettings{Host: "ref host", Method: "the canonical method"}}}); err != nil {
		t.Fatal(err)
	}
	r := seedRecord()
	r.Host = "ref host"
	r.Method = "something else entirely"
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{r}); err != nil {
		t.Fatal(err)
	}
	rep, _ := s.Perf("w", "sensor-3.x", "3.3.0.3")
	if rep.Records[0].Comparability != CompReference {
		t.Errorf("comparability = %q, want %q — the host decides", rep.Records[0].Comparability, CompReference)
	}
	if !rep.Records[0].MethodDiffers {
		t.Error("methodDiffers = false, want true")
	}
}

func TestCarryOverMarksCarriedAndRefusesToOverwrite(t *testing.T) {
	s, _ := perfFixture(t)
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.2", []PerfRecord{seedRecord()}); err != nil {
		t.Fatal(err)
	}
	rep, err := s.CarryOverPerf("w", "sensor-3.x", "3.3.0.3", "3.3.0.2")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Records[0].State != PerfCarried {
		t.Fatalf("state = %q, want %q", rep.Records[0].State, PerfCarried)
	}
	if rep.Records[0].FromVersion != "3.3.0.2" {
		t.Fatalf("fromVersion = %q, want 3.3.0.2", rep.Records[0].FromVersion)
	}
	// The refusal is the point: replacing a real measurement with a borrowed one,
	// silently, is the worst bug this feature could have.
	if _, err := s.CarryOverPerf("w", "sensor-3.x", "3.3.0.3", "3.3.0.2"); !errors.Is(err, ErrConflict) {
		t.Fatalf("second carry-over err = %v, want ErrConflict", err)
	}
}

// Evidence keeps the version it was produced against, not the last file it
// passed through — otherwise a chain of carries launders it.
func TestCarriedEvidenceKeepsItsOriginalVersion(t *testing.T) {
	s, _ := perfFixture(t)
	if _, err := s.CreateRelease("w", Release{
		Product: "sensor-3.x", Version: "3.3.0.4", Status: StatusPlanned}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.2", []PerfRecord{seedRecord()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CarryOverPerf("w", "sensor-3.x", "3.3.0.3", "3.3.0.2"); err != nil {
		t.Fatal(err)
	}
	rep, err := s.CarryOverPerf("w", "sensor-3.x", "3.3.0.4", "3.3.0.3")
	if err != nil {
		t.Fatal(err)
	}
	if got := rep.Records[0].FromVersion; got != "3.3.0.2" {
		t.Fatalf("fromVersion = %q after two carries, want 3.3.0.2 (the version it was MEASURED on)", got)
	}
}

func TestCarryOverRefusesWithNothingToCarry(t *testing.T) {
	s, _ := perfFixture(t)
	if _, err := s.CarryOverPerf("w", "sensor-3.x", "3.3.0.3", "3.3.0.2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if _, err := s.CarryOverPerf("w", "sensor-3.x", "3.3.0.3", "3.3.0.3"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("carrying onto itself: err = %v, want ErrInvalid", err)
	}
}

// A carried record with no source version is indistinguishable from a fresh run.
func TestCarriedRecordNeedsItsSourceVersion(t *testing.T) {
	s, _ := perfFixture(t)
	r := seedRecord()
	r.State = PerfCarried
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{r}); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
}

// "Nothing recorded" must be reachable, and must not leave an empty file that a
// later release could inherit.
func TestSetPerfWithNoRecordsRemovesTheSidecar(t *testing.T) {
	s, root := perfFixture(t)
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{seedRecord()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".scratch", ".releases", "sensor-3.x@3.3.0.3.perf.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the sidecar survived an empty write: %v", err)
	}
	rep, _ := s.Perf("w", "sensor-3.x", "3.3.0.3")
	if rep.Recorded {
		t.Error("recorded = true after the record was cleared")
	}
}

// Writing a record must not touch the release record itself — that file is
// hand-parsed frontmatter and the whole reason this is a sidecar.
func TestWritingARecordDoesNotTouchTheReleaseFile(t *testing.T) {
	s, root := perfFixture(t)
	rel := filepath.Join(root, ".scratch", ".releases", "sensor-3.x@3.3.0.3.md")
	before, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{seedRecord()}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("the release record changed when a performance record was written")
	}
}

// A sidecar whose header names another release is a PROBLEM, not silently
// adopted: a copied file reports one release's cost as another's.
func TestASidecarNamingAnotherReleaseIsAProblem(t *testing.T) {
	s, root := perfFixture(t)
	path := filepath.Join(root, ".scratch", ".releases", "sensor-3.x@3.3.0.3.perf.json")
	if err := writePerf(path, perfDoc{Product: "sensor-3.x", Version: "3.3.0.2",
		Records: []PerfRecord{seedRecord()}}); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Perf("w", "sensor-3.x", "3.3.0.3")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Problem == "" {
		t.Fatal("a sidecar for another release was adopted silently")
	}
	if rep.Recorded {
		t.Error("recorded = true for a file that records another release")
	}
}

// A corrupt sidecar must not break the page.
func TestACorruptSidecarIsAProblemNotAnError(t *testing.T) {
	s, root := perfFixture(t)
	path := filepath.Join(root, ".scratch", ".releases", "sensor-3.x@3.3.0.3.perf.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Perf("w", "sensor-3.x", "3.3.0.3")
	if err != nil {
		t.Fatalf("a corrupt file must not be an error: %v", err)
	}
	if rep.Problem == "" || rep.Recorded {
		t.Fatalf("problem = %q, recorded = %v; want a stated problem and recorded false", rep.Problem, rep.Recorded)
	}
}

// The series lists releases nobody has measured, because "which releases have
// never been measured" is a question the page exists to answer. And it orders
// 3.3.0.10 AFTER 3.3.0.9 — a string compare gets this project's versions wrong.
func TestPerfSeriesKeepsUnmeasuredReleasesAndOrdersVersionsNumerically(t *testing.T) {
	s, _ := perfFixture(t)
	for _, v := range []string{"3.3.0.9", "3.3.0.10"} {
		if _, err := s.CreateRelease("w", Release{
			Product: "sensor-3.x", Version: v, Status: StatusPlanned}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{seedRecord()}); err != nil {
		t.Fatal(err)
	}
	series, err := s.Perfs("w", "sensor-3.x")
	if err != nil {
		t.Fatal(err)
	}
	var versions []string
	recorded := map[string]bool{}
	for _, p := range series.Releases {
		versions = append(versions, p.Version)
		recorded[p.Version] = p.Recorded
	}
	want := []string{"3.3.0.2", "3.3.0.3", "3.3.0.9", "3.3.0.10"}
	if strings.Join(versions, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", versions, want)
	}
	if !recorded["3.3.0.3"] {
		t.Error("3.3.0.3 has a record and reads as unrecorded")
	}
	if recorded["3.3.0.9"] {
		t.Error("3.3.0.9 has no record and reads as recorded")
	}
	// The union of metric names, so the page can spot a record MISSING one.
	// THREE, not two: the seed measures sensor_cpu_mean both idle and under
	// load, and those are different measurements that must not share a series.
	if len(series.Metrics) != 3 {
		t.Errorf("metrics = %+v, want three distinct name+phase pairs", series.Metrics)
	}
}

// A field entry must not define the reference series' metric list, or a
// client-host measurement would silently add a metric the series then reports
// every reference run as missing.
func TestFieldEntriesDoNotDefineTheSeriesMetrics(t *testing.T) {
	s, _ := perfFixture(t)
	fieldOnly := seedRecord()
	fieldOnly.Series = SeriesField
	fieldOnly.Metrics = []PerfMetric{{Name: "only_in_the_field", Value: f64(1)}}
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{fieldOnly}); err != nil {
		t.Fatal(err)
	}
	series, err := s.Perfs("w", "sensor-3.x")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range series.Metrics {
		if m.Name == "only_in_the_field" {
			t.Fatal("a field entry's metric joined the reference series")
		}
	}
}

// A declared reference naming nothing is worse than none: the page would show an
// empty banner and call every record not-comparable against a host that is not there.
func TestAnEmptyPerfReferenceIsRefused(t *testing.T) {
	s, _ := newTestStore(t)
	_, err := s.SetProducts("w", []Product{{ID: "sensor-3.x", Label: "x", Perf: &PerfLineSettings{}}})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if _, err := s.SetProducts("w", []Product{{ID: "sensor-3.x", Label: "x",
		Perf: &PerfLineSettings{Headline: []string{"a", "A"}}}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate headline metric: err = %v, want ErrInvalid", err)
	}
}

// Absence means "no reference declared" and must survive a products round-trip
// untouched — the same rule Kind follows.
func TestProductsWithoutPerfRoundTripUnchanged(t *testing.T) {
	s, root := newTestStore(t)
	if _, err := s.SetProducts("w", []Product{{ID: "agent-3.x", Label: "Linux Agent 3.x", Color: "#3b82f6"}}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, ".scratch", "products.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "perf") {
		t.Errorf("a line with no reference gained a perf key:\n%s", data)
	}
	ps, err := s.Products("w")
	if err != nil {
		t.Fatal(err)
	}
	if ps[0].Perf != nil {
		t.Error("absence came back as a declared reference")
	}
}

// One metric name measured in two phases is TWO series entries. They are not
// interchangeable — sensor_cpu_mean is 1.09 idle and 21.57 under load in the
// same run — and keying the series on the name alone let a trend silently pick
// one of them.
func TestOneMetricNameInTwoPhasesIsTwoSeriesEntries(t *testing.T) {
	s, _ := perfFixture(t)
	r := seedRecord()
	r.Metrics = []PerfMetric{
		{Name: "sensor_cpu_mean", Phase: "idle", Unit: "% of one core", Value: f64(1.09)},
		{Name: "sensor_cpu_mean", Phase: "load", Unit: "% of one core", Value: f64(21.57)},
	}
	if _, err := s.SetPerf("w", "sensor-3.x", "3.3.0.3", []PerfRecord{r}); err != nil {
		t.Fatal(err)
	}
	series, err := s.Perfs("w", "sensor-3.x")
	if err != nil {
		t.Fatal(err)
	}
	if len(series.Metrics) != 2 {
		t.Fatalf("metrics = %+v, want both phases as separate entries", series.Metrics)
	}
	phases := []string{series.Metrics[0].Phase, series.Metrics[1].Phase}
	if phases[0] != "idle" || phases[1] != "load" {
		t.Errorf("phases = %v, want [idle load] in canonical order", phases)
	}
}
