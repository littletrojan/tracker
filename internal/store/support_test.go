package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func supportFixture(t *testing.T) (*Store, string) {
	t.Helper()
	s, root := newTestStore(t)
	if _, err := s.SetProducts("w", []Product{{ID: "agent-3.x", Label: "agent-3.x"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRelease("w", Release{
		Product: "agent-3.x", Version: "3.3.0.6", Status: StatusPlanned}); err != nil {
		t.Fatal(err)
	}
	return s, root
}

func seedRows() []SupportRow {
	return []SupportRow{
		{Dimension: DimSystemd, Claim: ">= 219", Note: "EL7 / Amazon Linux 2 floor",
			Verified: []Verification{
				{Date: "2026-11-11", Path: PathCollector, Target: "CentOS 7.9, systemd 219",
					Evidence: "example #144"},
			}},
		{Dimension: DimKernel, Claim: "eBPF >= 5.15 + BTF, else collector",
			Verified: []Verification{
				{Date: "2026-11-11", Path: PathEBPF, Target: "Ubuntu 20.04, kernel 5.15"},
			}},
		{Dimension: DimGlibc, Claim: "GLIBC 2.30 / GLIBCXX 3.4.26 (eBPF path)",
			Note: "floor measured at build; no client verification yet"},
	}
}

// Absence is the answer "nothing recorded" — NOT an error, and never "nothing
// supported". Every other invariant in this file depends on that distinction.
func TestSupportAbsentIsNotRecordedAndNotAnError(t *testing.T) {
	s, _ := supportFixture(t)
	m, err := s.Support("w", "agent-3.x", "3.3.0.6")
	if err != nil {
		t.Fatalf("an absent matrix must not be an error: %v", err)
	}
	if m.Recorded {
		t.Fatal("recorded = true with no file on disk")
	}
	if len(m.Rows) != 0 {
		t.Fatalf("rows = %+v, want none", m.Rows)
	}
}

func TestSupportRoundTripsAndIsCanonical(t *testing.T) {
	s, root := supportFixture(t)
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	m, err := s.Support("w", "agent-3.x", "3.3.0.6")
	if err != nil || !m.Recorded {
		t.Fatalf("read back: recorded=%v err=%v", m.Recorded, err)
	}
	// Rows come back in dimension order whatever order they were written in —
	// two releases' matrices have to line up row by row to be comparable.
	var gotDims []string
	plain := make([]SupportRow, 0, len(m.Rows))
	for _, r := range m.Rows {
		gotDims = append(gotDims, r.Dimension)
		plain = append(plain, r.SupportRow)
	}
	if strings.Join(gotDims, ",") != "kernel,systemd,glibc" {
		t.Fatalf("dimension order = %v, want kernel,systemd,glibc", gotDims)
	}

	// write -> read -> write must produce the same bytes, or every reader of the
	// file (git, the mirror push, a human diff) sees churn that means nothing.
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", plain); err != nil {
		t.Fatal(err)
	}
	second, _ := os.ReadFile(path)
	if string(first) != string(second) {
		t.Fatalf("the file does not round-trip:\n--- first\n%s\n--- second\n%s", first, second)
	}

	// An absent path means n/a and an absent result means pass — stored
	// explicitly so no later reader has to guess.
	var doc supportDoc
	if err := json.Unmarshal(first, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Product != "agent-3.x" || doc.Version != "3.3.0.6" {
		t.Fatalf("the file does not name its release: %+v", doc)
	}
	for _, r := range doc.Rows {
		for _, v := range r.Verified {
			if v.Path == "" || v.Result == "" {
				t.Fatalf("path/result not normalized on disk: %+v", v)
			}
		}
	}
}

// A sidecar that cannot be parsed must read as "not recorded", with the problem
// stated — not take the Releases page down with it.
func TestSupportCorruptFileReadsAsUnrecorded(t *testing.T) {
	s, root := supportFixture(t)
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	if err := os.WriteFile(path, []byte("{this is not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := s.Support("w", "agent-3.x", "3.3.0.6")
	if err != nil {
		t.Fatalf("a corrupt sidecar must not be an error: %v", err)
	}
	if m.Recorded || m.Problem == "" {
		t.Fatalf("want unrecorded with a problem, got %+v", m)
	}
	// and the release list still works
	if rs, rerr := s.Releases("w"); rerr != nil || len(rs) != 1 {
		t.Fatalf("Releases broke on a corrupt sidecar: %v %v", rs, rerr)
	}
}

// A file whose own version does not match the release it was read for was copied
// by hand — exactly how a borrowed verification would pass itself off as fresh.
func TestSupportFileCopiedFromAnotherVersionReadsAsCarried(t *testing.T) {
	s, root := supportFixture(t)
	if _, err := s.CreateRelease("w", Release{
		Product: "agent-3.x", Version: "3.3.0.7", Status: StatusPlanned}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".scratch", ".releases")
	data, _ := os.ReadFile(filepath.Join(dir, "agent-3.x@3.3.0.6.support.json"))
	if err := os.WriteFile(filepath.Join(dir, "agent-3.x@3.3.0.7.support.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := s.Support("w", "agent-3.x", "3.3.0.7")
	if err != nil {
		t.Fatal(err)
	}
	if !m.Recorded || m.Problem == "" {
		t.Fatalf("want recorded with the mismatch stated, got %+v", m)
	}
	for _, r := range m.Rows {
		if len(r.Verified) == 0 {
			continue
		}
		if r.State != SupportCarried {
			t.Fatalf("row %s state = %s, want carried on a copied file", r.Dimension, r.State)
		}
		if len(r.CarriedFrom) != 1 || r.CarriedFrom[0] != "3.3.0.6" {
			t.Fatalf("row %s carriedFrom = %v, want [3.3.0.6]", r.Dimension, r.CarriedFrom)
		}
	}
}

func TestSupportRejectsBadPayloadsWholesale(t *testing.T) {
	s, root := supportFixture(t)
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	before, _ := os.ReadFile(path)

	bad := map[string][]SupportRow{
		"unknown dimension": {{Dimension: "endianness", Claim: "x"}}, // "cpu" is a real dimension now (F16-01)
		"empty claim":       {{Dimension: DimKernel, Claim: "   "}},
		"bad date":          {{Dimension: DimKernel, Claim: "x", Verified: []Verification{{Date: "11/11/2026"}}}},
		"no date":           {{Dimension: DimKernel, Claim: "x", Verified: []Verification{{Path: PathEBPF}}}},
		"unknown path":      {{Dimension: DimKernel, Claim: "x", Verified: []Verification{{Date: "2026-11-11", Path: "kprobe"}}}},
		"unknown result":    {{Dimension: DimKernel, Claim: "x", Verified: []Verification{{Date: "2026-11-11", Result: "maybe"}}}},
		"broken with no reference": {{Dimension: DimKernel, Claim: "x",
			Verified: []Verification{{Date: "2026-11-11", Result: ResultBroken}}}},
		"overlong claim": {{Dimension: DimKernel, Claim: strings.Repeat("x", maxSupportClaim+1)}},
		"overlong note":  {{Dimension: DimKernel, Claim: "x", Note: strings.Repeat("x", maxSupportNote+1)}},
		"bad fromVersion": {{Dimension: DimKernel, Claim: "x",
			Verified: []Verification{{Date: "2026-11-11", FromVersion: "../../etc"}}}},
	}
	for name, rows := range bad {
		if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", rows); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	tooMany := make([]SupportRow, maxSupportRows+1)
	for i := range tooMany {
		tooMany[i] = SupportRow{Dimension: DimDistro, Claim: "x"}
	}
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", tooMany); err == nil {
		t.Error("row cap not enforced")
	}

	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("a rejected payload changed the stored matrix")
	}
}

// A matrix attached to a release nobody declared is an orphan record — the exact
// stale data this feature exists to prevent.
func TestSupportRefusesAnUnknownRelease(t *testing.T) {
	s, _ := supportFixture(t)
	if _, err := s.SetSupport("w", "agent-3.x", "9.9.9.9", seedRows()); err == nil {
		t.Fatal("stored a matrix for a release that does not exist")
	}
	if _, err := s.SetSupport("w", "agent-3.x", "../../../etc/passwd", seedRows()); err == nil {
		t.Fatal("accepted a traversing version")
	}
}

// Deleting the release must take the sidecar with it, or a recreated version
// inherits verifications nobody re-ran.
func TestDeleteReleaseRemovesTheSupportSidecar(t *testing.T) {
	s, root := supportFixture(t)
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRelease("w", "agent-3.x", "3.3.0.6"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the sidecar outlived its release")
	}
}

// An empty list means "no matrix", which is a deletion. Storing an empty file
// would make "recorded" true for a matrix that claims nothing.
func TestSupportEmptyListDeletesTheSidecar(t *testing.T) {
	s, _ := supportFixture(t)
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}
	m, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Recorded {
		t.Fatal("recorded = true after clearing the matrix")
	}
	again, _ := s.Support("w", "agent-3.x", "3.3.0.6")
	if again.Recorded {
		t.Fatal("the cleared matrix is still on disk")
	}
}

// The states, and their precedence. This is the claim the whole feature makes.
func TestSupportRowStatePrecedence(t *testing.T) {
	v := func(from, result string) Verification {
		return Verification{Date: "2026-11-11", Path: PathEBPF, Result: result,
			FromVersion: from, Ticket: "#114"}
	}
	cases := []struct {
		name string
		row  SupportRow
		want string
	}{
		{"never verified", SupportRow{Dimension: DimGlibc, Claim: "x"}, SupportClaimed},
		{"verified here", SupportRow{Verified: []Verification{v("", ResultPass)}}, SupportVerified},
		{"carried", SupportRow{Verified: []Verification{v("3.3.0.5", ResultPass)}}, SupportCarried},
		{"carried from THIS version is not carried",
			SupportRow{Verified: []Verification{v("3.3.0.6", ResultPass)}}, SupportVerified},
		{"broken beats a pass",
			SupportRow{Verified: []Verification{v("", ResultPass), v("", ResultBroken)}}, SupportBroken},
		{"broken beats a carried pass",
			SupportRow{Verified: []Verification{v("3.3.0.5", ResultPass), v("", ResultBroken)}}, SupportBroken},
		{"a fresh pass beats a carried one",
			SupportRow{Verified: []Verification{v("3.3.0.5", ResultPass), v("", ResultPass)}}, SupportVerified},
	}
	for _, c := range cases {
		if got := c.row.State("3.3.0.6"); got != c.want {
			t.Errorf("%s: state = %q, want %q", c.name, got, c.want)
		}
	}
}

// Carrying a matrix forward is the natural move when cutting a version, and the
// moment the record can start lying: the claims carry over, the EVIDENCE does not.
func TestCarryOverMarksEveryVerificationAsCarried(t *testing.T) {
	s, _ := supportFixture(t)
	if _, err := s.CreateRelease("w", Release{
		Product: "agent-3.x", Version: "3.3.0.7", Status: StatusPlanned}); err != nil {
		t.Fatal(err)
	}
	rows := append(seedRows(), SupportRow{
		Dimension: DimDistro, Claim: "CentOS 7.9, Ubuntu 20.04",
		Verified: []Verification{
			// already carried once, from an older version than the source
			{Date: "2026-09-16", Path: PathCollector, Target: "CentOS 7.9", FromVersion: "3.3.0.4"},
		}})
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", rows); err != nil {
		t.Fatal(err)
	}

	got, err := s.CarryOverSupport("w", "agent-3.x", "3.3.0.7", "3.3.0.6")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Recorded || len(got.Rows) != len(rows) {
		t.Fatalf("carried %d rows, want %d", len(got.Rows), len(rows))
	}
	for _, r := range got.Rows {
		for _, v := range r.Verified {
			if v.FromVersion == "" {
				t.Fatalf("row %s has an unmarked verification after carry-over: %+v", r.Dimension, v)
			}
		}
		if len(r.Verified) > 0 && r.State != SupportCarried {
			t.Fatalf("row %s state = %s, want carried", r.Dimension, r.State)
		}
		// Claims and notes are the release's own words and must survive verbatim.
		for _, want := range rows {
			if want.Dimension == r.Dimension && (want.Claim != r.Claim || want.Note != r.Note) {
				t.Fatalf("row %s claim/note changed: %q/%q -> %q/%q",
					r.Dimension, want.Claim, want.Note, r.Claim, r.Note)
			}
		}
	}
	// Evidence already carried from 3.3.0.4 must keep THAT version. Re-stamping
	// it with the version it last passed through would launder its provenance.
	for _, r := range got.Rows {
		if r.Dimension != DimDistro {
			continue
		}
		if r.Verified[0].FromVersion != "3.3.0.4" {
			t.Fatalf("provenance laundered: fromVersion = %q, want 3.3.0.4", r.Verified[0].FromVersion)
		}
	}
}

func TestCarryOverRefusesToOverwriteOrSelfCopy(t *testing.T) {
	s, _ := supportFixture(t)
	if _, err := s.CreateRelease("w", Release{
		Product: "agent-3.x", Version: "3.3.0.7", Status: StatusPlanned}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}
	real := []SupportRow{{Dimension: DimKernel, Claim: "kernel 7.0 eBPF",
		Verified: []Verification{{Date: "2026-11-11", Path: PathEBPF, Target: "Fedora 44, kernel 7.0"}}}}
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.7", real); err != nil {
		t.Fatal(err)
	}

	if _, err := s.CarryOverSupport("w", "agent-3.x", "3.3.0.7", "3.3.0.6"); err == nil {
		t.Fatal("carry-over overwrote a matrix that had real verifications in it")
	}
	// and nothing moved
	m, _ := s.Support("w", "agent-3.x", "3.3.0.7")
	if len(m.Rows) != 1 || m.Rows[0].State != SupportVerified {
		t.Fatalf("the target matrix was changed by a refused carry-over: %+v", m.Rows)
	}

	if _, err := s.CarryOverSupport("w", "agent-3.x", "3.3.0.6", "3.3.0.6"); err == nil {
		t.Fatal("a release carried its own matrix onto itself")
	}
	if _, err := s.CarryOverSupport("w", "agent-3.x", "3.3.0.6", "9.9.9.9"); err == nil {
		t.Fatal("carried over from a release that does not exist")
	}
}

// The sidecar is meant to be READ — by a person opening it and by whoever reads
// the diff. json.Marshal escapes <, > and & as < and friends, which turns
// the claims this file exists to record (">= 219") into something you have to
// decode by eye.
func TestSupportFileIsReadableByAHuman(t *testing.T) {
	s, root := supportFixture(t)
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", []SupportRow{
		{Dimension: DimSystemd, Claim: ">= 219"},
		{Dimension: DimKernel, Claim: "kernel >= 5.15 && BTF"},
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "\\u003e") || strings.Contains(string(data), "\\u0026") {
		t.Fatalf("claims are HTML-escaped on disk:\n%s", data)
	}
	if !strings.Contains(string(data), ">= 219") {
		t.Fatalf("the claim is not readable in the file:\n%s", data)
	}
}

// --- what the reviewer found on F08-01 and F08-03 -------------------------
//
// Every test below is a way a hand-edited or copied sidecar could overstate what
// was actually verified. Writes are validated; reads have to fail safe alone.

// A result value nobody recognises must not count as a pass. "failed" and
// "borken" are the realistic typos, and reading either as verified is the exact
// lie this feature exists to prevent.
func TestSupportUnknownResultIsNotAPass(t *testing.T) {
	s, root := supportFixture(t)
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	if err := os.WriteFile(path, []byte(`{
  "product": "agent-3.x",
  "version": "3.3.0.6",
  "rows": [
    {"dimension": "kernel", "claim": "k", "verified": [
      {"date": "2026-11-11", "path": "ebpf", "result": "failed"}]},
    {"dimension": "systemd", "claim": "s", "verified": [
      {"date": "2026-11-11", "path": "ebpf", "result": "Broken"}]}
  ]
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := s.Support("w", "agent-3.x", "3.3.0.6")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range m.Rows {
		if r.State == SupportVerified {
			t.Fatalf("row %s with result %q reads as verified",
				r.Dimension, r.Verified[0].Result)
		}
	}
	// and it has to SAY so — a row that silently turns broken is as confusing as
	// one that silently passes
	if !strings.Contains(m.Problem, "unrecognised result") {
		t.Fatalf("problem does not mention the unrecognised results: %q", m.Problem)
	}
}

// The provenance check must look at the PRODUCT too. 3.3.0.1 exists in both the
// agent and the sensor repo, so a sidecar copied between lines keeps a matching
// version string — and used to read as fully verified.
func TestSupportFileFromAnotherProductOrWithNoVersionIsCarried(t *testing.T) {
	s, root := supportFixture(t)
	dir := filepath.Join(root, ".scratch", ".releases")
	path := filepath.Join(dir, "agent-3.x@3.3.0.6.support.json")

	for name, body := range map[string]string{
		"another product": `{"product": "sensor-3.x", "version": "3.3.0.6", "rows": [
			{"dimension": "kernel", "claim": "k", "verified": [{"date": "2026-11-11", "path": "ebpf"}]}]}`,
		"no provenance at all": `{"rows": [
			{"dimension": "kernel", "claim": "k", "verified": [{"date": "2026-11-11", "path": "ebpf"}]}]}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		m, err := s.Support("w", "agent-3.x", "3.3.0.6")
		if err != nil {
			t.Fatal(err)
		}
		if m.Rows[0].State != SupportCarried {
			t.Errorf("%s: state = %s, want carried", name, m.Rows[0].State)
		}
		if m.Problem == "" {
			t.Errorf("%s: no problem reported", name)
		}
	}
	// A file that names no version records "unknown" as the source rather than
	// inventing one — we do not know which build it was run against.
	m, _ := s.Support("w", "agent-3.x", "3.3.0.6")
	if len(m.Rows[0].CarriedFrom) != 1 || m.Rows[0].CarriedFrom[0] != unknownSource {
		t.Fatalf("carriedFrom = %v, want [%s]", m.Rows[0].CarriedFrom, unknownSource)
	}
}

// An I/O error is not absence. Reporting it as "nothing recorded" hides a matrix
// that exists behind a message saying nobody filled one in.
func TestSupportUnreadableFileIsAProblemNotAbsence(t *testing.T) {
	s, root := supportFixture(t)
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	// A directory where the file belongs: reading it fails, with an error that
	// is not "does not exist", on every platform and as any user. Permission
	// bits were the old way to fail this read, and they prove nothing on
	// Windows or as root.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}

	m, err := s.Support("w", "agent-3.x", "3.3.0.6")
	if err != nil {
		t.Fatal(err)
	}
	if m.Problem == "" {
		t.Fatal("an unreadable matrix reported as plain absence")
	}
}

// If the sidecar cannot be removed, the release must NOT be deleted: an orphan
// sidecar is inherited by the next release of that version, with its product and
// version matching, so it reads as verified with nothing to suggest otherwise.
func TestDeleteReleaseFailsRatherThanOrphanTheSidecar(t *testing.T) {
	s, root := supportFixture(t)
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".scratch", ".releases")
	// Make the sidecar impossible to remove: a non-empty directory under its
	// name, which os.Remove refuses on every platform. A read-only directory
	// stops unlink only on Unix, and only for a user who is not root.
	sidecar := filepath.Join(dir, "agent-3.x@3.3.0.6.support.json")
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sidecar, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteRelease("w", "agent-3.x", "3.3.0.6"); err == nil {
		t.Fatal("DeleteRelease reported success while the sidecar survived")
	}
	if _, err := os.Stat(filepath.Join(dir, "agent-3.x@3.3.0.6.md")); err != nil {
		t.Fatal("the release was deleted even though its sidecar could not be")
	}
}

// The "never overwrite" guard has to be the file's EXISTENCE, not whether it
// parsed. A sidecar that cannot be read is still somebody's record.
func TestCarryOverRefusesOverAnUnreadableTarget(t *testing.T) {
	s, root := supportFixture(t)
	if _, err := s.CreateRelease("w", Release{
		Product: "agent-3.x", Version: "3.3.0.7", Status: StatusPlanned}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.7.support.json")
	if err := os.WriteFile(target, []byte("{ truncated"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CarryOverSupport("w", "agent-3.x", "3.3.0.7", "3.3.0.6"); err == nil {
		t.Fatal("carry-over overwrote a sidecar it could not read")
	}
	if data, _ := os.ReadFile(target); string(data) != "{ truncated" {
		t.Fatal("the unreadable sidecar was destroyed anyway")
	}
}

// The check and the write are one critical section. Two carry-overs racing must
// not both win — the loser's rows would overwrite the winner's.
func TestCarryOverIsAtomicUnderConcurrency(t *testing.T) {
	s, _ := supportFixture(t)
	if _, err := s.CreateRelease("w", Release{
		Product: "agent-3.x", Version: "3.3.0.7", Status: StatusPlanned}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}

	const racers = 8
	var wg sync.WaitGroup
	results := make(chan error, racers)
	start := make(chan struct{})
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := s.CarryOverSupport("w", "agent-3.x", "3.3.0.7", "3.3.0.6")
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	won := 0
	for err := range results {
		switch {
		case err == nil:
			won++
		case errors.Is(err, ErrConflict):
		default:
			t.Fatalf("unexpected error from a racing carry-over: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d of %d concurrent carry-overs succeeded, want exactly 1", won, racers)
	}
}

// The reviewer flagged that the new "unknown" provenance might fail the
// write-side validator, which would make a flagged matrix unsavable. It does
// not — versionRe accepts it — but the interaction is worth pinning, because the
// read path minting a value the write path rejects is a real failure shape.
func TestUnknownSourceSurvivesTheWriteValidator(t *testing.T) {
	if !versionRe.MatchString(unknownSource) {
		t.Fatalf("versionRe rejects %q, so a carried-from-unknown matrix cannot be saved back", unknownSource)
	}
	s, _ := supportFixture(t)
	rows := []SupportRow{{Dimension: DimKernel, Claim: "k",
		Verified: []Verification{{Date: "2026-11-11", Path: PathEBPF, FromVersion: unknownSource}}}}
	m, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", rows)
	if err != nil {
		t.Fatalf("a carried-from-unknown matrix cannot be written back: %v", err)
	}
	if m.Rows[0].State != SupportCarried {
		t.Fatalf("state = %s, want carried", m.Rows[0].State)
	}
}

// F16-01. arch and cpu are real dimensions, they sort ahead of everything else,
// and adding them must not disturb a matrix that does not use them.
func TestSupportArchAndCPUDimensions(t *testing.T) {
	s, root := supportFixture(t)

	// Written last, in the wrong order, with a kernel row in between: they must
	// still come back first, and arch before cpu.
	rows := []SupportRow{
		{Dimension: DimKernel, Claim: "5.15+"},
		{Dimension: DimCPU, Claim: "x86-64 baseline (v1); AVX / AES-NI behind runtime detection",
			Verified: []Verification{{Date: "2026-11-14", Path: PathNA, Target: "qemu -cpu qemu64"}}},
		{Dimension: DimArch, Claim: "x86_64", Note: "arm64 not built — see example #187"},
	}
	m, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", rows)
	if err != nil {
		t.Fatalf("arch/cpu refused: %v", err)
	}
	var got []string
	for _, r := range m.Rows {
		got = append(got, r.Dimension)
	}
	if strings.Join(got, ",") != "arch,cpu,kernel" {
		t.Fatalf("dimension order = %v, want arch,cpu,kernel", got)
	}

	// The state machine is untouched: a claim with no verification is claimed,
	// one checked against this version is verified.
	byDim := map[string]SupportRowView{}
	for _, r := range m.Rows {
		byDim[r.Dimension] = r
	}
	if byDim[DimArch].State != SupportClaimed {
		t.Errorf("arch with no check = %q, want claimed", byDim[DimArch].State)
	}
	if byDim[DimCPU].State != SupportVerified {
		t.Errorf("cpu checked on this version = %q, want verified", byDim[DimCPU].State)
	}

	// And the file still round-trips byte-identically with the new rows in it.
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	first, _ := os.ReadFile(path)
	plain := make([]SupportRow, 0, len(m.Rows))
	for _, r := range m.Rows {
		plain = append(plain, r.SupportRow)
	}
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", plain); err != nil {
		t.Fatal(err)
	}
	if second, _ := os.ReadFile(path); string(first) != string(second) {
		t.Fatalf("arch/cpu rows do not round-trip:\n--- first\n%s\n--- second\n%s", first, second)
	}
}

// The dimensions a caller is TOLD about must be the dimensions that are
// accepted. The old message named five by hand and would have gone stale the
// moment this feature landed.
func TestSupportUnknownDimensionMessageListsEveryDimension(t *testing.T) {
	s, _ := supportFixture(t)
	_, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", []SupportRow{{Dimension: "bios", Claim: "x"}})
	if err == nil {
		t.Fatal("an unknown dimension was accepted")
	}
	for _, d := range dimensionOrder() {
		if !strings.Contains(err.Error(), d) {
			t.Errorf("the refusal does not mention %q: %s", d, err)
		}
	}
}

// An absent arch row means "architecture not recorded". It must never read as
// "every architecture", and never as "x86_64, obviously" — the same absence
// rule the rest of this file is built on.
func TestSupportAbsentArchIsNotAClaim(t *testing.T) {
	s, _ := supportFixture(t)
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatal(err)
	}
	m, err := s.Support("w", "agent-3.x", "3.3.0.6")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range m.Rows {
		if r.Dimension == DimArch || r.Dimension == DimCPU {
			t.Fatalf("a row nobody wrote appeared: %+v", r)
		}
	}
}

// A note is prose and a claim is one assertion, so they do not share a bound.
// The 716-character kernel note on agent-3.x@3.3.0.6 is the case this exists
// for: under one 300-character limit that matrix could be read and never saved
// again, which made the release impossible to add a row to.
func TestSupportNoteMayBeProseWhileAClaimStaysShort(t *testing.T) {
	s, _ := supportFixture(t)
	long := strings.Repeat("why the floor is what it is. ", 25) // 725 characters
	if len(long) < 700 {
		t.Fatalf("fixture note is only %d characters", len(long))
	}
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6",
		[]SupportRow{{Dimension: DimKernel, Claim: ">= 5.15", Note: long}}); err != nil {
		t.Fatalf("a %d-character note was refused: %v", len(long), err)
	}
	// The claim is still held to one assertion.
	_, err := s.SetSupport("w", "agent-3.x", "3.3.0.6",
		[]SupportRow{{Dimension: DimKernel, Claim: strings.Repeat("x", maxSupportClaim+1)}})
	if err == nil {
		t.Fatal("an overlong claim was accepted")
	}
	if !strings.Contains(err.Error(), "one assertion") {
		t.Errorf("the refusal does not say what a claim is for: %s", err)
	}
}

// kernel-config is a real dimension, sorts directly after kernel, and is
// claimed until someone attaches on that kernel.
func TestSupportKernelConfigDimension(t *testing.T) {
	s, _ := supportFixture(t)
	rows := []SupportRow{
		{Dimension: DimDistro, Claim: "Ubuntu 20.04"},
		{Dimension: DimKernelConfig, Claim: "CONFIG_KPROBES, CONFIG_KPROBE_EVENTS, CONFIG_BPF_EVENTS = y"},
		{Dimension: DimKernel, Claim: ">= 5.15 with BTF"},
		{Dimension: DimCPU, Claim: "x86-64 v1"},
	}
	m, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", rows)
	if err != nil {
		t.Fatalf("kernel-config refused: %v", err)
	}
	var got []string
	for _, r := range m.Rows {
		got = append(got, r.Dimension)
	}
	if strings.Join(got, ",") != "cpu,kernel,kernel-config,distro" {
		t.Fatalf("dimension order = %v, want cpu,kernel,kernel-config,distro", got)
	}
	for _, r := range m.Rows {
		if r.Dimension == DimKernelConfig && r.State != SupportClaimed {
			t.Errorf("kernel-config with no attach check = %q, want claimed", r.State)
		}
	}
}

// "Which product line have I not revisited yet" turns on when the MATRIX was
// last written, which is not a question the per-row verification dates can
// answer. The example board has the proof: agent-3.x@3.3.0.6 carries a
// `kernel-config` row with no verification at all. Adding a claim nobody has
// checked yet is a real edit that produces no date, so the newest verification
// date reports the matrix as untouched the day after it changed.
func TestSupportMatrixRecordsWhenItWasLastWritten(t *testing.T) {
	s, root := supportFixture(t)

	orig := now
	defer func() { now = orig }()
	now = func() string { return "2026-03-04" }

	m, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows())
	if err != nil {
		t.Fatalf("SetSupport: %v", err)
	}
	if m.Updated != "2026-03-04" {
		t.Fatalf("SetSupport did not date the matrix: got %q", m.Updated)
	}

	// It has to be in the FILE: that is the record, and it is what the next
	// read, the backup and the mirror see.
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	raw, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatalf("read sidecar: %v", rerr)
	}
	var doc struct {
		Updated string `json:"updated"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode sidecar: %v", err)
	}
	if doc.Updated != "2026-03-04" {
		t.Fatalf("sidecar on disk says %q", doc.Updated)
	}

	// And it survives the read path, which trusts nothing in the file.
	back, err := s.Support("w", "agent-3.x", "3.3.0.6")
	if err != nil {
		t.Fatalf("Support: %v", err)
	}
	if back.Updated != "2026-03-04" {
		t.Fatalf("read back %q", back.Updated)
	}
	if back.Mtime == 0 {
		t.Fatal("the sidecar's mtime did not reach the caller")
	}

	// A row added with NO verification still moves the date. This is the case
	// the whole ticket exists for.
	now = func() string { return "2026-03-09" }
	rows := append(seedRows(), SupportRow{Dimension: DimKernelConfig,
		Claim: "CONFIG_KPROBES, CONFIG_BPF_EVENTS", Note: "new limitation, unverified"})
	m2, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", rows)
	if err != nil {
		t.Fatalf("SetSupport: %v", err)
	}
	if m2.Updated != "2026-03-09" {
		t.Fatalf("adding an unverified claim did not re-date the matrix: got %q", m2.Updated)
	}
	// Proof that the newest verification date could NOT have told us this: the
	// edit added no verification, so that number did not move.
	newest := ""
	for _, r := range m2.Rows {
		for _, v := range r.Verified {
			if v.Date > newest {
				newest = v.Date
			}
		}
	}
	if newest != "2026-11-11" {
		t.Fatalf("expected the newest verification to be unchanged at 2026-11-11, got %q", newest)
	}
}

// Carry-over counts as a write. Every row it produces is marked `carried`
// because the EVIDENCE is older, but the file itself was written today — and
// "when was this matrix last changed" is a different question from "when was
// its evidence produced". One stamp site (writeSupportLocked) is what keeps the
// two paths from disagreeing.
func TestCarryOverDatesTheMatrixItWrites(t *testing.T) {
	s, _ := supportFixture(t)
	if _, err := s.CreateRelease("w", Release{
		Product: "agent-3.x", Version: "3.3.0.7", Status: StatusPlanned}); err != nil {
		t.Fatal(err)
	}

	orig := now
	defer func() { now = orig }()

	now = func() string { return "2026-03-04" }
	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatalf("SetSupport: %v", err)
	}

	now = func() string { return "2026-03-20" }
	m, err := s.CarryOverSupport("w", "agent-3.x", "3.3.0.7", "3.3.0.6")
	if err != nil {
		t.Fatalf("CarryOverSupport: %v", err)
	}
	if m.Updated != "2026-03-20" {
		t.Fatalf("carry-over did not date the file it wrote: got %q", m.Updated)
	}
	// The evidence is still old, and still says so.
	for _, r := range m.Rows {
		if len(r.Verified) > 0 && r.State != SupportCarried {
			t.Fatalf("row %s is %q, want carried", r.Dimension, r.State)
		}
	}
}

// A sidecar written before the field existed has no `updated` key. Absence must
// read as absence, with the file's own timestamp as the only thing on offer.
func TestSupportSidecarWithoutUpdatedReadsAsUnrecorded(t *testing.T) {
	s, root := supportFixture(t)
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	legacy := `{
  "product": "agent-3.x",
  "version": "3.3.0.6",
  "rows": [
    { "dimension": "systemd", "claim": ">= 219" }
  ]
}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := s.Support("w", "agent-3.x", "3.3.0.6")
	if err != nil {
		t.Fatalf("Support: %v", err)
	}
	if !m.Recorded {
		t.Fatal("a legacy sidecar must still read as recorded")
	}
	if m.Updated != "" {
		t.Fatalf("absence became a date: %q", m.Updated)
	}
	if m.Mtime == 0 {
		t.Fatal("no file date either, so the page has nothing to show")
	}
}

// The sidecar is hand-editable, so a hand-written `updated` that is not a date
// is dropped rather than printed. The page renders this as a fact about when
// the record changed; "soon" shown verbatim would be a claim nobody can check,
// and absence is already a state the page handles.
func TestSupportRejectsAnUnparseableUpdatedRatherThanShowIt(t *testing.T) {
	s, root := supportFixture(t)
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	for _, bad := range []string{"soon", "11/18/26", "2026-13-99x", "yesterday"} {
		doc := `{"product":"agent-3.x","version":"3.3.0.6","updated":"` + bad +
			`","rows":[{"dimension":"systemd","claim":">= 219"}]}`
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		m, err := s.Support("w", "agent-3.x", "3.3.0.6")
		if err != nil {
			t.Fatalf("Support: %v", err)
		}
		if m.Updated != "" {
			t.Errorf("hand-written %q was passed through as %q", bad, m.Updated)
		}
	}
}

// A hand-written `updated` that is not a REAL date is dropped. supportDateRe
// checks the shape only, so "2026-13-99" and "2026-02-31" match it; the page
// prints this value on its own as the answer to "when was this last
// revisited", and a nonsense date there is worse than no date, because absence
// is a state the page already states plainly.
func TestSupportRejectsADateThatDoesNotExist(t *testing.T) {
	s, root := supportFixture(t)
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	for _, bad := range []string{"2026-13-99", "2026-02-31", "0000-00-00", "2026-00-10", "2026-11-00"} {
		doc := `{"product":"agent-3.x","version":"3.3.0.6","updated":"` + bad +
			`","rows":[{"dimension":"systemd","claim":">= 219"}]}`
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		m, err := s.Support("w", "agent-3.x", "3.3.0.6")
		if err != nil {
			t.Fatalf("Support: %v", err)
		}
		if m.Updated != "" {
			t.Errorf("%q is not a real date but was passed through as %q", bad, m.Updated)
		}
	}
	// A real date still gets through, including a leap day.
	for _, good := range []string{"2026-11-18", "2024-02-29", "2026-01-01", "2026-12-31"} {
		doc := `{"product":"agent-3.x","version":"3.3.0.6","updated":"` + good +
			`","rows":[{"dimension":"systemd","claim":">= 219"}]}`
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		m, _ := s.Support("w", "agent-3.x", "3.3.0.6")
		if m.Updated != good {
			t.Errorf("%q is a real date but was dropped (got %q)", good, m.Updated)
		}
	}
}

// The audit must round-trip a sidecar the API itself wrote.
//
// It did not, between `updated` being added and 2026-12-17: the audit rewrote
// with supportDoc{Product, Version, Rows} and dropped the one key
// writeSupportLocked stamps on EVERY write. So the audit passed only on files
// old enough to predate the field, and reported VALUE LOSS on the first sidecar
// anyone saved through the API — agent-3.x@3.3.0.7, found on the example
// board the day it was written.
//
// This test exists because the audits themselves SKIP without AUDIT_ROOT. A
// regression in them is invisible to a normal `go test ./...`, so the check
// that the audit is honest has to run without a real board.
func TestAuditRewriteKeepsEveryKeyTheWritePathStamps(t *testing.T) {
	s, root := supportFixture(t)

	orig := now
	defer func() { now = orig }()
	now = func() string { return "2026-12-17" }

	if _, err := s.SetSupport("w", "agent-3.x", "3.3.0.6", seedRows()); err != nil {
		t.Fatalf("SetSupport: %v", err)
	}
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	before, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatalf("read sidecar: %v", rerr)
	}
	if !strings.Contains(string(before), `"updated"`) {
		t.Fatal("the fixture no longer writes `updated`, so this test proves nothing")
	}

	// Exactly what TestAuditSupportSidecars does, against a file the real write
	// path produced.
	var doc supportDoc
	if jerr := json.Unmarshal(before, &doc); jerr != nil {
		t.Fatalf("unreadable: %v", jerr)
	}
	normalized, nerr := normalizeSupport(doc.Rows)
	if nerr != nil {
		t.Fatalf("the write path produced a file its own validator refuses: %v", nerr)
	}
	tmp := filepath.Join(t.TempDir(), "rt.json")
	// auditRewriteDoc, NOT a copy of it: this test is only a guard on the audit
	// if breaking the audit breaks this too.
	if werr := writeSupport(tmp, auditRewriteDoc(doc, normalized)); werr != nil {
		t.Fatalf("rewrite failed: %v", werr)
	}
	after, aerr := os.ReadFile(tmp)
	if aerr != nil {
		t.Fatalf("read rewrite: %v", aerr)
	}
	if string(before) != string(after) {
		t.Errorf("a sidecar the API wrote does not survive the audit's rewrite\n--- on disk ---\n%s\n--- rewritten ---\n%s",
			before, after)
	}
}
