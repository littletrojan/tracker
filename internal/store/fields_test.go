package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFieldsLine(t *testing.T, root, line, body string) {
	t.Helper()
	dir := filepath.Join(root, ".scratch", ".fields", "lines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, line+".json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeFieldsAux(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, ".scratch", ".fields")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const lineBody = `{
  "line": "linux-ebpf",
  "asOf": "2026-12-15",
  "indexPattern": "mdr-linux-*",
  "agentType": "forwarder",
  "ecsVersion": "9.6.0",
  "counts": {"fields": 2, "ecs": 1, "notEcs": 1, "readByRules": 1},
  "sources": {"ecs": "fields.csv"},
  "fields": [
    {"field": "event.code", "type": "long", "ecs": {"status": "ecs"},
     "opsUse": {"rulesLinux": 24, "rulesWindows": 279},
     "somethingTheGeneratorAddedLater": {"keep": "me"}},
    {"field": "user.uid", "type": "text", "ecs": {"status": "not-ecs"},
     "opsUse": {"rulesLinux": 0, "rulesWindows": 0}}
  ]
}`

// Absence is the normal state of every board but the example one, and it must
// never read as "this line sends no fields".
func TestFields_absentIsNotAnError(t *testing.T) {
	s, _ := newTestStore(t)

	idx, err := s.FieldsIndex("w")
	if err != nil {
		t.Fatalf("absent directory should not error: %v", err)
	}
	if idx.Present || len(idx.Lines) != 0 {
		t.Fatalf("absent directory should be Present false with no lines, got %+v", idx)
	}

	line, err := s.Fields("w", "linux-ebpf")
	if err != nil {
		t.Fatalf("absent line should not error: %v", err)
	}
	if line.Present {
		t.Fatal("Present should be false when the line has no file")
	}
	if line.Fields != nil {
		t.Fatalf("absent line must carry no field list, got %s", line.Fields)
	}
}

func TestFields_readsLineAndListsIt(t *testing.T) {
	s, root := newTestStore(t)
	writeFieldsLine(t, root, "linux-ebpf", lineBody)
	writeFieldsLine(t, root, "windows", `{"asOf":"2026-12-15","counts":{"fields":615},"fields":[]}`)

	idx, err := s.FieldsIndex("w")
	if err != nil {
		t.Fatal(err)
	}
	if !idx.Present || len(idx.Lines) != 2 {
		t.Fatalf("expected two lines, got %+v", idx)
	}
	// Sorted, so a page's line picker does not reorder between reads.
	if idx.Lines[0].Line != "linux-ebpf" || idx.Lines[1].Line != "windows" {
		t.Fatalf("lines should be sorted by name, got %+v", idx.Lines)
	}
	if idx.Lines[1].Fields != 615 || idx.Lines[0].AsOf != "2026-12-15" {
		t.Fatalf("envelope not read: %+v", idx.Lines)
	}

	line, err := s.Fields("w", "linux-ebpf")
	if err != nil {
		t.Fatal(err)
	}
	if !line.Present || line.AgentType != "forwarder" || line.EcsVersion != "9.6.0" {
		t.Fatalf("envelope not read: %+v", line)
	}
	if line.IndexPattern != "mdr-linux-*" {
		t.Fatalf("indexPattern not read: %q", line.IndexPattern)
	}
}

// The generator owns the per-field schema and keeps adding to it. Anything it
// writes must reach the page untouched, or the reference silently omits fields.
func TestFields_unknownPerFieldKeysSurvive(t *testing.T) {
	s, root := newTestStore(t)
	writeFieldsLine(t, root, "linux-ebpf", lineBody)

	line, err := s.Fields("w", "linux-ebpf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(line.Fields), "somethingTheGeneratorAddedLater") {
		t.Fatalf("a key the store does not model was dropped: %s", line.Fields)
	}
	var rows []map[string]any
	if err := json.Unmarshal(line.Fields, &rows); err != nil {
		t.Fatalf("fields should still be a JSON array: %v", err)
	}
	if len(rows) != 2 || rows[0]["field"] != "event.code" {
		t.Fatalf("rows not passed through: %+v", rows)
	}
}

// "Nobody has looked" and "nothing reads this field" are different answers, and
// the mirror only ever gets the first one.
func TestFields_ruleUseAbsentMeansNotChecked(t *testing.T) {
	s, root := newTestStore(t)
	writeFieldsLine(t, root, "linux-ebpf", lineBody)

	line, err := s.Fields("w", "linux-ebpf")
	if err != nil {
		t.Fatal(err)
	}
	if line.RuleUse.Checked {
		t.Fatal("with no ops-rule-usage.json, rule use must read as NOT checked")
	}
	if line.RuleUse.Local || line.RuleUse.ByField != nil || line.RuleUse.Rules != 0 {
		t.Fatalf("unchecked rule use must carry nothing, got %+v", line.RuleUse)
	}
	// The counts still arrive, because they live in the line file — this is what
	// the mirror shows.
	if !strings.Contains(string(line.Fields), `"rulesWindows": 279`) {
		t.Fatal("per-field counts must survive without the local-only file")
	}
}

func TestFields_ruleUseReadWhenPresent(t *testing.T) {
	s, root := newTestStore(t)
	writeFieldsLine(t, root, "linux-ebpf", lineBody)
	writeFieldsAux(t, root, "ops-rule-usage.json", `{
      "asOf": "2026-12-14",
      "source": {"rules": 312},
      "byField": {"event.code": [{"id": "ffcc58e1", "title": "a rule", "os": "Windows", "as": "match"}]}
    }`)

	line, err := s.Fields("w", "linux-ebpf")
	if err != nil {
		t.Fatal(err)
	}
	if !line.RuleUse.Checked || !line.RuleUse.Local {
		t.Fatalf("present file must read as checked AND local, got %+v", line.RuleUse)
	}
	if line.RuleUse.Rules != 312 || line.RuleUse.AsOf != "2026-12-14" {
		t.Fatalf("rule-usage envelope not read: %+v", line.RuleUse)
	}
	if !strings.Contains(string(line.RuleUse.ByField), "event.code") {
		t.Fatalf("byField not served: %s", line.RuleUse.ByField)
	}
}

func TestFields_notesJoined(t *testing.T) {
	s, root := newTestStore(t)
	writeFieldsLine(t, root, "linux-ebpf", lineBody)
	writeFieldsAux(t, root, "notes.json", `{"fields": {"user.uid": {"origin": "collector 6.x"}}}`)

	line, err := s.Fields("w", "linux-ebpf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(line.Notes), "collector 6.x") {
		t.Fatalf("notes not joined: %s", line.Notes)
	}
}

// A broken record is not a missing one: reporting "nothing recorded" for a corrupt
// file would hide the corruption behind the same words as an empty board.
func TestFields_corruptLineIsAnError(t *testing.T) {
	s, root := newTestStore(t)
	writeFieldsLine(t, root, "linux-ebpf", `{"asOf": "2026-12-15", `)

	if _, err := s.Fields("w", "linux-ebpf"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a corrupt line file must be an error, got %v", err)
	}
}

// One broken file must not take the other lines off the page.
func TestFields_corruptLineStillListed(t *testing.T) {
	s, root := newTestStore(t)
	writeFieldsLine(t, root, "linux-ebpf", lineBody)
	writeFieldsLine(t, root, "windows", `{"asOf": `)

	idx, err := s.FieldsIndex("w")
	if err != nil {
		t.Fatalf("listing should survive one broken file: %v", err)
	}
	if len(idx.Lines) != 2 {
		t.Fatalf("both lines should be listed, got %+v", idx.Lines)
	}
}

// The line name reaches the filesystem, so it is checked against a name shape and
// then against the listing. Neither a traversal nor an absolute path may read a
// file the field reference does not own.
func TestFields_lineNameCannotEscapeTheDirectory(t *testing.T) {
	s, root := newTestStore(t)
	writeFieldsLine(t, root, "linux-ebpf", lineBody)
	if err := os.WriteFile(filepath.Join(root, "secret.json"), []byte(`{"a":1}`), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{
		"../../secret", "../secret", "/etc/passwd", "linux-ebpf/../../secret",
		"Linux-EBPF", "linux ebpf", "linux.ebpf", "",
	} {
		line, err := s.Fields("w", bad)
		if err == nil && line.Present {
			t.Fatalf("line %q must not resolve to a readable file", bad)
		}
		if err != nil && !errors.Is(err, ErrInvalid) {
			t.Fatalf("line %q should be refused as invalid, got %v", bad, err)
		}
	}
}
