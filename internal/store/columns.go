// Per-workspace board columns (the progress-stage axis, made user-editable).
// A column set lives in <workspace-root>/.scratch/columns.json; absent that
// file the built-in defaults apply, so an untouched workspace behaves exactly as
// before. Column ids are stable and are what a ticket stores in `stage:`, so
// renaming/reordering a column never rewrites tickets.
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

// Column is one board column. ID is the stable stage key; Label is the display
// name (rename = Label only); Terminal marks the fixed Done column.
//
// Delivery is a SEPARATE axis from Terminal, because board-completion and
// release-completion are genuinely different questions. A column can mean "the work
// shipped in this product line, but follow-up remains" — e.g. a "migrate to 4.x"
// column holds tickets whose 3.x fix is released while the 4.x port is still open.
// Such a column is correctly NOT terminal on the board (work remains) yet its tickets
// HAVE shipped, so a release that contains them is complete. Without this distinction
// every release reports 0/N and the progress figure is worthless.
//
// AND IT IS PER PRODUCT LINE. "Shipped" in a column like "migrate to 4.x" is a claim
// about the 3.x line only — the 4.x port is precisely what has NOT happened. A single
// boolean applied that claim to every line, so attaching such a ticket to a 4.x release
// made it report complete with zero 4.x work done. ShippedFor names the lines the claim
// covers, so the same column can read "delivered" for 3.x and "outstanding" for 4.x.
//
// Shipped (the old boolean) is kept for compatibility and means "every line". A stored
// column that predates ShippedFor therefore keeps its exact behaviour on upgrade — the
// fix is opt-in per workspace, not a silent change to someone's release figures.
//
// Description is what this stage MEANS on this board, in the team's own words.
// It has to be per-workspace data rather than product copy: the stages are
// user-defined, so no text shipped with the tracker could ever be correct for
// "In progress (migrate to 4.x)". It is optional and renders nothing when empty
// — a placeholder on every column of every workspace that never fills one in
// would be permanent grey noise, which is worse than the current silence.
type Column struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Description string   `json:"description,omitempty"`
	Terminal    bool     `json:"terminal,omitempty"`
	Shipped     bool     `json:"shipped,omitempty"`    // LEGACY: delivered for EVERY product line
	ShippedFor  []string `json:"shippedFor,omitempty"` // product-line ids this column delivers for
	// Resolution marks a column that CLOSES a ticket without delivering anything,
	// for the lines in ResolutionFor (e.g. "risk-accepted": an owner decided to
	// live with the problem). Such tickets are no longer open work, but they are
	// NOT delivered either, and a release reports them in their own count rather
	// than in Done. Added 2026-11-16: rules@2026.11 read "7/7 done" with
	// nothing changed, because the only tool was ShippedFor.
	//
	// Absent = an ordinary column. A resolution column is never terminal and
	// never ships, so one column cannot say "delivered" and "not delivered".
	Resolution    string   `json:"resolution,omitempty"`
	ResolutionFor []string `json:"resolutionFor,omitempty"`
}

// ResolutionRiskAccepted is the only resolution so far. Kept as a closed list:
// a free-text resolution would let any wording become a way of closing work.
const ResolutionRiskAccepted = "risk-accepted"

var validResolutions = map[string]bool{ResolutionRiskAccepted: true}

// ResolvesFor returns the resolution this column records for a ticket of the
// given product line, or "" when it records none for that line.
func (c Column) ResolvesFor(product string) string {
	if c.Resolution == "" {
		return ""
	}
	for _, p := range c.ResolutionFor {
		if p == product {
			return c.Resolution
		}
	}
	return ""
}

// DeliversFor reports whether a ticket sitting in this column counts as DELIVERED
// for the given product line, when computing a release's progress.
//
// ShippedFor wins when set; the legacy Shipped boolean is the fallback and means
// every line. The terminal column is handled by the caller — Done is Done on any
// line, and making it configurable would let a workspace define a board on which
// finished work is never finished.
func (c Column) DeliversFor(product string) bool {
	if len(c.ShippedFor) > 0 {
		for _, p := range c.ShippedFor {
			if p == product {
				return true
			}
		}
		return false
	}
	return c.Shipped
}

// maxColumnDescription keeps a description to roughly one line under a column
// head. Anything longer belongs in the feature spec, not in board furniture.
const maxColumnDescription = 200

// TerminalStage is the fixed id of the Done column, and the id validateColumns
// requires a terminal column to use. It is no longer the sole definition of
// "terminal" — Store.isTerminalStage is, and both the gate check and the
// completion-date stamp go through it. This constant remains the fallback for a
// workspace whose columns cannot be read, and keeps the historical "done" stage
// its meaning.
const TerminalStage = "done"

// defaultColumns is the built-in set for a workspace with no columns.json. Its
// ids match the historical hardcoded stages, so existing tickets need no migration.
func defaultColumns() []Column {
	return []Column{
		{ID: "todo", Label: "To do"},
		{ID: "doing", Label: "In progress"},
		{ID: "review", Label: "Review"},
		{ID: TerminalStage, Label: "Done", Terminal: true},
	}
}

// colMu guards columns.json reads/writes. One file per workspace, low contention,
// so a single mutex across workspaces is fine.
var colMu sync.Mutex

var columnIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func (s *Store) rootFor(ws string) (Root, error) {
	for _, r := range s.roots {
		if r.Name == ws {
			return r, nil
		}
	}
	return Root{}, fmt.Errorf("workspace %q: %w", ws, ErrNotFound)
}

func (s *Store) columnsPath(ws string) (string, error) {
	r, err := s.rootFor(ws)
	if err != nil {
		return "", err
	}
	return filepath.Join(r.Path, ".scratch", "columns.json"), nil
}

// Columns returns the workspace's column set, or the defaults if none is stored.
func (s *Store) Columns(ws string) ([]Column, error) {
	path, err := s.columnsPath(ws)
	if err != nil {
		return nil, err
	}
	colMu.Lock()
	defer colMu.Unlock()
	return readColumns(path), nil
}

// readColumns loads columns.json, falling back to defaults on any absence/parse
// error (a corrupt file must never brick the board). Caller holds colMu.
func readColumns(path string) []Column {
	data, err := os.ReadFile(path)
	if err != nil {
		return defaultColumns()
	}
	var doc struct {
		Columns []Column `json:"columns"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || len(doc.Columns) == 0 {
		return defaultColumns()
	}
	return doc.Columns
}

// validateColumns enforces the invariants the frontend must not violate: uniquely
// well-formed ids, non-empty labels, and exactly one terminal column that is the
// fixed Done (id "done") in last position.
func validateColumns(cols []Column) error {
	if len(cols) < 2 {
		return fmt.Errorf("%w: need at least one column plus Done", ErrInvalid)
	}
	seen := map[string]bool{}
	terminals := 0
	for i, c := range cols {
		if !columnIDRe.MatchString(c.ID) {
			return fmt.Errorf("%w: column id %q (use a-z, 0-9, -, _)", ErrInvalid, c.ID)
		}
		if seen[c.ID] {
			return fmt.Errorf("%w: duplicate column id %q", ErrInvalid, c.ID)
		}
		seen[c.ID] = true
		if c.Label == "" {
			return fmt.Errorf("%w: column %q needs a label", ErrInvalid, c.ID)
		}
		if len(c.Description) > maxColumnDescription {
			return fmt.Errorf("%w: column %q description is %d characters (max %d) — put the long version in the feature spec",
				ErrInvalid, c.ID, len(c.Description), maxColumnDescription)
		}
		if c.Resolution != "" || len(c.ResolutionFor) > 0 {
			if !validResolutions[c.Resolution] {
				return fmt.Errorf("%w: column %q: resolution %q (allowed: %s)", ErrInvalid, c.ID, c.Resolution, ResolutionRiskAccepted)
			}
			if len(c.ResolutionFor) == 0 {
				return fmt.Errorf("%w: column %q: a resolution must name its product lines in resolutionFor", ErrInvalid, c.ID)
			}
			if c.Terminal || c.Shipped || len(c.ShippedFor) > 0 {
				return fmt.Errorf("%w: column %q: a resolution column closes without delivering; it cannot also be Done or set shipped/shippedFor", ErrInvalid, c.ID)
			}
		}
		if c.Terminal {
			terminals++
			if c.ID != TerminalStage {
				return fmt.Errorf("%w: the Done column must have id %q", ErrInvalid, TerminalStage)
			}
			if i != len(cols)-1 {
				return fmt.Errorf("%w: the Done column must be last", ErrInvalid)
			}
		}
	}
	if terminals != 1 || !seen[TerminalStage] {
		return fmt.Errorf("%w: exactly one Done column (id %q, last) is required", ErrInvalid, TerminalStage)
	}
	return nil
}

// validStage reports whether stage is a live column id in the workspace.
func (s *Store) validStage(ws, stage string) bool {
	cols, err := s.Columns(ws)
	if err != nil {
		return false
	}
	for _, c := range cols {
		if c.ID == stage {
			return true
		}
	}
	return false
}

// SetColumns validates and stores a workspace's column set. Any column removed
// relative to the current set has its tickets reassigned to the nearest surviving
// column on its left (so nothing is orphaned), then columns.json is written
// atomically. Returns the stored set.
func (s *Store) SetColumns(ws string, cols []Column) ([]Column, error) {
	if err := validateColumns(cols); err != nil {
		return nil, err
	}
	// A line id in ShippedFor must be a line that exists. A typo there would not
	// fail loudly — it would just quietly stop counting, and a release would under-
	// report forever. Same reasoning as refusing an unregistered tag.
	known := map[string]bool{}
	if prods, perr := s.Products(ws); perr == nil {
		for _, p := range prods {
			known[p.ID] = true
		}
	}
	for i, c := range cols {
		if c.Terminal && len(c.ShippedFor) > 0 {
			return nil, fmt.Errorf("%w: the Done column delivers for every line; it cannot set shippedFor", ErrInvalid)
		}
		for _, id := range append(append([]string{}, c.ShippedFor...), c.ResolutionFor...) {
			if !known[id] {
				return nil, fmt.Errorf("%w: column %q: unknown product line %q — create it under Settings > Product lines first",
					ErrInvalid, c.ID, id)
			}
		}
		// One source of truth: naming lines replaces the legacy "every line" bool,
		// so a stored column never carries a contradiction for a later reader.
		if len(c.ShippedFor) > 0 {
			cols[i].Shipped = false
		}
	}
	path, err := s.columnsPath(ws)
	if err != nil {
		return nil, err
	}

	colMu.Lock()
	old := readColumns(path)
	newIDs := map[string]bool{}
	for _, c := range cols {
		newIDs[c.ID] = true
	}
	reassign := map[string]string{} // removed id -> target id (computed on the OLD order)
	for i, c := range old {
		if !newIDs[c.ID] {
			reassign[c.ID] = leftSurvivor(old, i, newIDs)
		}
	}
	doc, _ := json.MarshalIndent(map[string]any{"columns": cols}, "", "  ")
	tmp := path + ".tmp"
	if derr := os.MkdirAll(filepath.Dir(path), 0o755); derr != nil {
		colMu.Unlock()
		return nil, derr
	}
	if werr := os.WriteFile(tmp, append(doc, '\n'), 0o644); werr != nil {
		colMu.Unlock()
		return nil, werr
	}
	if rerr := os.Rename(tmp, path); rerr != nil {
		colMu.Unlock()
		return nil, rerr
	}
	colMu.Unlock()

	if len(reassign) > 0 {
		if rerr := s.reassignStages(ws, reassign); rerr != nil {
			return cols, rerr
		}
	}
	return cols, nil
}

// leftSurvivor returns the id of the nearest column left of index i (old order)
// that survives; else the first surviving column; else the terminal stage.
func leftSurvivor(old []Column, i int, newIDs map[string]bool) string {
	for j := i - 1; j >= 0; j-- {
		if newIDs[old[j].ID] {
			return old[j].ID
		}
	}
	for _, c := range old {
		if newIDs[c.ID] {
			return c.ID
		}
	}
	return TerminalStage
}

// reassignStages moves every ticket in the workspace whose stage was removed to
// its mapped target, appended after the target column's existing tickets.
func (s *Store) reassignStages(ws string, reassign map[string]string) error {
	features, err := s.ListFeatures()
	if err != nil {
		return err
	}
	for _, f := range features {
		if f.Workspace != ws {
			continue
		}
		tickets, terr := s.ListTickets(f.Slug)
		if terr != nil {
			return terr
		}
		maxRank := map[string]int{}
		for _, t := range tickets {
			if t.Rank > maxRank[t.Stage] {
				maxRank[t.Stage] = t.Rank
			}
		}
		dir, derr := s.resolveFeatureDir(f.Slug)
		if derr != nil {
			return derr
		}
		issues := filepath.Join(dir, "issues")
		for _, t := range tickets {
			target, ok := reassign[t.Stage]
			if !ok {
				continue
			}
			path, perr := fileForID(issues, f.Slug, t.ID)
			if perr != nil {
				return perr
			}
			maxRank[target]++
			if serr := s.setStageRank(f.Slug, path, target, maxRank[target]); serr != nil {
				return serr
			}
		}
	}
	return nil
}
