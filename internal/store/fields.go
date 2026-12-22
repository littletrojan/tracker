// The field reference: every field each product line sends, where its name came
// from, and which of ops' rules depend on it.
//
// WHAT IT IS. Dated, pre-aggregated records under
// <workspace-root>/.scratch/.fields/, written by example-project's
// scripts/fields-snapshot.py. The tracker only READS them, exactly like .fleet/.
// The dot-prefixed directory keeps them out of the feature-board scan.
//
//	lines/<line>.json     one product line's fields, with per-field ops-use COUNTS
//	notes.json            hand-written origins, a namespace prefix map, and history
//	ops-rule-usage.json   which rules use a field, WITH rule titles — local only
//
// WHY THE SPLIT MATTERS. The counts are in the line files and the titles are not.
// That is the whole mirror story in one sentence: push-mirror.sh excludes
// ops-rule-usage.json, so the mirror serves the same pages with counts and no
// titles, and nothing here has to know which side it is running on. A reader can
// tell the two apart because the response says so (RuleUse.Local).
//
// WHY `fields` IS PASSED THROUGH UNPARSED. The generator owns that schema and is
// still growing it — per-field rule-matched values are already planned (F30-08 part
// B). A typed struct here would silently drop every key the generator adds until
// someone remembered to widen it, and a field reference that quietly omits fields is
// worse than no field reference. The envelope is typed because the page needs it;
// the rows travel as they were written.
//
// ABSENCE. No .fields/ directory, or no file for the line asked for, is 200 with
// Present false — not an error and never an empty field list, which would read as
// "this line sends nothing". No ops-rule-usage.json means rule use was NOT CHECKED,
// which is a different statement from "no rule uses this field": that distinction is
// why RuleUse carries Checked rather than relying on an empty map. A file that
// exists but will not parse IS an error, because that is a broken record rather than
// a missing one.
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// lineNameRe is what a line file may be called. The real guard is that the name
// must appear in the directory listing — this only keeps a traversal attempt from
// reaching the filesystem at all. Underscore is allowed because the generator
// writes _unattributed.json for fields it could not attribute to a line.
var lineNameRe = regexp.MustCompile(`^[a-z0-9_-]+$`)

// FieldsLineRef is one recorded product line, as the index lists it.
type FieldsLineRef struct {
	Line   string `json:"line"`
	AsOf   string `json:"asOf,omitempty"`
	Fields int    `json:"fields,omitempty"`
}

// FieldsIndex is the answer to "which lines have a field reference recorded".
type FieldsIndex struct {
	Present bool            `json:"present"`
	Lines   []FieldsLineRef `json:"lines"`
}

// FieldsRuleUse is who reads a field, when that has been established at all.
//
// Checked false means ops-rule-usage.json was absent, i.e. nobody has looked —
// never "no rule uses these fields". Local says whether ByField carries rule
// titles, so a page can tell a full answer from a counts-only one without
// guessing from the data.
type FieldsRuleUse struct {
	Checked bool            `json:"checked"`
	Local   bool            `json:"local"`
	AsOf    string          `json:"asOf,omitempty"`
	Rules   int             `json:"rules,omitempty"`
	ByField json.RawMessage `json:"byField,omitempty"`
}

// FieldsLine is one line's record: the envelope typed, the rows as written.
type FieldsLine struct {
	Present      bool            `json:"present"`
	Line         string          `json:"line"`
	AsOf         string          `json:"asOf,omitempty"`
	IndexPattern string          `json:"indexPattern,omitempty"`
	AgentType    string          `json:"agentType,omitempty"`
	EcsVersion   string          `json:"ecsVersion,omitempty"`
	Counts       json.RawMessage `json:"counts,omitempty"`
	Sources      json.RawMessage `json:"sources,omitempty"`
	Fields       json.RawMessage `json:"fields,omitempty"`
	Notes        json.RawMessage `json:"notes,omitempty"`
	RuleUse      FieldsRuleUse   `json:"ruleUse"`
}

func (s *Store) fieldsDir(ws string) (string, error) {
	r, err := s.rootFor(ws)
	if err != nil {
		return "", err
	}
	return filepath.Join(r.Path, ".scratch", ".fields"), nil
}

// FieldsIndex lists the lines that have a record, cheaply: it reads each file's
// envelope rather than its rows, so listing a board with 1,000+ fields across
// three lines does not cost a megabyte of parsing.
func (s *Store) FieldsIndex(ws string) (FieldsIndex, error) {
	dir, err := s.fieldsDir(ws)
	if err != nil {
		return FieldsIndex{}, err
	}
	linesDir := filepath.Join(dir, "lines")
	entries, err := os.ReadDir(linesDir)
	if notExist(linesDir, err) {
		return FieldsIndex{Present: false, Lines: []FieldsLineRef{}}, nil
	}
	if err != nil {
		return FieldsIndex{}, fmt.Errorf("field reference %s: %w", dir, err)
	}
	out := FieldsIndex{Present: true, Lines: []FieldsLineRef{}}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || !lineNameRe.MatchString(name) {
			continue
		}
		ref := FieldsLineRef{Line: name}
		// The envelope only. A parse failure here is NOT fatal to the listing: one
		// broken file must not make the other lines unreachable. Reading that line
		// reports the error.
		var env struct {
			AsOf   string `json:"asOf"`
			Counts struct {
				Fields int `json:"fields"`
			} `json:"counts"`
		}
		if data, err := os.ReadFile(filepath.Join(dir, "lines", e.Name())); err == nil {
			if json.Unmarshal(data, &env) == nil {
				ref.AsOf, ref.Fields = env.AsOf, env.Counts.Fields
			}
		}
		out.Lines = append(out.Lines, ref)
	}
	sort.Slice(out.Lines, func(i, j int) bool { return out.Lines[i].Line < out.Lines[j].Line })
	return out, nil
}

// Fields returns one line's record, joined with the hand-written notes and, when
// the local-only file is present, who reads each field.
//
// line is checked against the directory listing, so this cannot be turned into an
// arbitrary-file read by a crafted query.
func (s *Store) Fields(ws, line string) (FieldsLine, error) {
	dir, err := s.fieldsDir(ws)
	if err != nil {
		return FieldsLine{}, err
	}
	if !lineNameRe.MatchString(line) {
		return FieldsLine{}, fmt.Errorf("%w: field line %q is not a line name", ErrInvalid, line)
	}
	path := filepath.Join(dir, "lines", line+".json")
	data, err := os.ReadFile(path)
	if notExist(path, err) {
		return FieldsLine{Present: false, Line: line}, nil
	}
	if err != nil {
		return FieldsLine{}, fmt.Errorf("field reference %s: %w", path, err)
	}
	var rec struct {
		AsOf         string          `json:"asOf"`
		IndexPattern string          `json:"indexPattern"`
		AgentType    string          `json:"agentType"`
		EcsVersion   string          `json:"ecsVersion"`
		Counts       json.RawMessage `json:"counts"`
		Sources      json.RawMessage `json:"sources"`
		Fields       json.RawMessage `json:"fields"`
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return FieldsLine{}, fmt.Errorf("%w: field reference %s is not valid JSON: %v",
			ErrInvalid, filepath.Base(path), err)
	}
	out := FieldsLine{
		Present: true, Line: line, AsOf: rec.AsOf, IndexPattern: rec.IndexPattern,
		AgentType: rec.AgentType, EcsVersion: rec.EcsVersion,
		Counts: rec.Counts, Sources: rec.Sources, Fields: rec.Fields,
	}
	if out.Notes, err = s.fieldNotes(dir); err != nil {
		return FieldsLine{}, err
	}
	if out.RuleUse, err = s.fieldRuleUse(dir); err != nil {
		return FieldsLine{}, err
	}
	return out, nil
}

// fieldNotes reads the hand-written origins. Absent is normal and silent: a line
// with no notes still has every field, each reading "origin not recorded".
func (s *Store) fieldNotes(dir string) (json.RawMessage, error) {
	path := filepath.Join(dir, "notes.json")
	data, err := os.ReadFile(path)
	if notExist(path, err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("field notes: %w", err)
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("%w: field notes.json is not valid JSON", ErrInvalid)
	}
	return json.RawMessage(data), nil
}

// fieldRuleUse reads the local-only rule-usage record.
//
// The file carries rule titles and org names, which is exactly why push-mirror.sh
// leaves it behind. Nothing here strips anything: on the mirror the file simply is
// not there, and the answer is Checked false — "rule use not checked" rather than a
// silent zero.
func (s *Store) fieldRuleUse(dir string) (FieldsRuleUse, error) {
	path := filepath.Join(dir, "ops-rule-usage.json")
	data, err := os.ReadFile(path)
	if notExist(path, err) {
		return FieldsRuleUse{Checked: false}, nil
	}
	if err != nil {
		return FieldsRuleUse{}, fmt.Errorf("field rule usage: %w", err)
	}
	var rec struct {
		AsOf    string          `json:"asOf"`
		ByField json.RawMessage `json:"byField"`
		Source  struct {
			Rules int `json:"rules"`
		} `json:"source"`
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return FieldsRuleUse{}, fmt.Errorf("%w: ops-rule-usage.json is not valid JSON: %v",
			ErrInvalid, err)
	}
	return FieldsRuleUse{
		Checked: true, Local: true, AsOf: rec.AsOf,
		Rules: rec.Source.Rules, ByField: rec.ByField,
	}, nil
}
