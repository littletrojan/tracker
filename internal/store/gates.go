package store

// Gates are the secure-SDLC checkpoints a ticket clears before it is fit to move
// on: security requirements, threat model, code review, security test, and the
// dependency/supply-chain check.
//
// They are a FIRST-CLASS FIELD rather than tags because a gate is a record, not
// a label — it carries a state, who filled it and when — and because the Done
// block is enforcement. Policy that decides whether a stage move is legal belongs
// in the store, not in string handling over the tag list. (`release:*` tags were
// removed for the same reason once `releases:` existed.)
//
// AN ABSENT `gates:` KEY MEANS THE TICKET HAS NO GATES. A gate resting at n/a is
// never written, so absence and n/a can never disagree on disk. That is the whole
// of "default all gates to n/a, no backfill": every existing ticket, and the
// entire example workspace, are untouched until someone sets a gate.

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// GateNA is the resting state. It is never serialized — absence IS n/a.
const GateNA = "n/a"

// gateOrder is the canonical gate set, and the order gates serialize in. Fixed in
// code for now, mirroring defaultColumns(): per-workspace gate sets are a later
// step and are not needed to ship the model.
func gateOrder() []string {
	return []string{
		"sec-requirements",
		"threat-model",
		"code-review",
		"security-test",
		"dependency-check",
	}
}

// ValidGateNames is the canonical set, derived from gateOrder so the two cannot
// drift apart.
var ValidGateNames = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range gateOrder() {
		m[n] = true
	}
	return m
}()

// ValidGateStates includes n/a, which is how a gate is cleared back to nothing.
var ValidGateStates = map[string]bool{
	GateNA:    true,
	"pending": true,
	"pass":    true,
	"fail":    true,
}

// ValidGateBy records who filled the gate. The empty string is allowed: a gate
// may be set to pending by policy before anyone has acted on it.
var ValidGateBy = map[string]bool{
	"":      true,
	"human": true,
	"agent": true,
	"tool":  true,
}

// Gate is one checkpoint on one ticket.
type Gate struct {
	Name  string `json:"name"`
	State string `json:"state"`        // pending | pass | fail (n/a is never stored)
	By    string `json:"by,omitempty"` // human | agent | tool
	At    string `json:"at,omitempty"` // YYYY-MM-DD
}

// gateRank gives a gate its position in the canonical order. Unknown names sort
// after the known ones (and alphabetically among themselves) so that a gate this
// build does not recognise still round-trips to a stable position instead of
// being dropped or shuffled.
func gateRank(name string) int {
	for i, n := range gateOrder() {
		if n == name {
			return i
		}
	}
	return len(gateOrder())
}

// sortGates puts gates in canonical order in place.
func sortGates(gs []Gate) {
	sort.SliceStable(gs, func(i, j int) bool {
		ri, rj := gateRank(gs[i].Name), gateRank(gs[j].Name)
		if ri != rj {
			return ri < rj
		}
		return gs[i].Name < gs[j].Name
	})
}

// parseGates reads the list form written by renderGates: each item is
// "name:state", optionally "name:state:by" or "name:state:by:date".
//
// Reading is deliberately LIBERAL — an unrecognised gate name or state is kept
// rather than dropped, because silently discarding a field on read would lose
// data the next write then makes permanent. Strictness lives on the API write
// path (validateGate), which is where a bad value can still be refused.
func parseGates(items []string) []Gate {
	out := []Gate{}
	for _, it := range items {
		parts := strings.Split(it, ":")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if len(parts) < 2 || parts[0] == "" {
			continue
		}
		g := Gate{Name: parts[0], State: parts[1]}
		if len(parts) > 2 {
			g.By = parts[2]
		}
		if len(parts) > 3 {
			g.At = parts[3]
		}
		if g.State == GateNA {
			continue // absence is n/a; never hold one in memory either
		}
		out = append(out, g)
	}
	sortGates(out)
	return out
}

// renderGates writes the list form. Trailing empty fields are omitted so the
// common case stays short and readable: "code-review:pending".
//
// It sorts a COPY before writing rather than trusting the caller's order. Without
// that, a Ticket built in memory serializes in whatever order it was assembled
// while the same ticket read back from disk serializes canonically — so write,
// read, write produced two different files and every save looked like a diff.
// Caught by TestGatesRoundTripIsByteIdentical.
func renderGates(gs []Gate) string {
	sorted := make([]Gate, len(gs))
	copy(sorted, gs)
	sortGates(sorted)

	items := make([]string, 0, len(sorted))
	for _, g := range sorted {
		s := g.Name + ":" + g.State
		switch {
		case g.At != "":
			s += ":" + g.By + ":" + g.At
		case g.By != "":
			s += ":" + g.By
		}
		items = append(items, s)
	}
	return renderList(items)
}

// validateGate checks one gate against the canonical vocabulary. Used on the API
// write path only.
func validateGate(g Gate) error {
	if !ValidGateNames[g.Name] {
		return fmt.Errorf("%w: gate %q (want one of %s)", ErrInvalid, g.Name,
			strings.Join(gateOrder(), ", "))
	}
	if !ValidGateStates[g.State] {
		return fmt.Errorf("%w: gate state %q (want n/a, pending, pass or fail)", ErrInvalid, g.State)
	}
	if !ValidGateBy[g.By] {
		return fmt.Errorf("%w: gate filled-by %q (want human, agent or tool)", ErrInvalid, g.By)
	}
	return nil
}

// upsertGate sets one gate without touching the others — the operation the drawer
// needs. Setting a gate to n/a REMOVES it, which is how a gate is cleared.
func upsertGate(gs []Gate, g Gate) []Gate {
	out := make([]Gate, 0, len(gs)+1)
	for _, cur := range gs {
		if cur.Name != g.Name {
			out = append(out, cur)
		}
	}
	if g.State != GateNA {
		out = append(out, g)
	}
	sortGates(out)
	return out
}

// GateBlockers lists the gates that are not yet satisfied — the ones standing
// between a ticket and the terminal stage. A gate at n/a is absent and so never
// blocks; only a gate someone has actually put in play does.
func GateBlockers(gs []Gate) []Gate {
	var out []Gate
	for _, g := range gs {
		if g.State == "pending" || g.State == "fail" {
			out = append(out, g)
		}
	}
	return out
}

// ErrGateBlocked is returned when a ticket is moved into the terminal stage with
// a gate still pending or failing.
//
// DISTINCT FROM ErrConflict on purpose. The frontend treats 409 as "changed on
// disk — reload and reapply", which would be both wrong and confusing here: the
// file did not change, the move was refused on policy. A separate error keeps
// those two stories apart.
var ErrGateBlocked = errors.New("unsatisfied gate")

// gateCheck refuses a move into the workspace's TERMINAL stage while any gate is
// still in play. Every other stage is unaffected, and a ticket with no gates is
// never blocked — absence is n/a.
//
// `enteringTerminal` is passed in rather than compared against the TerminalStage
// constant here: columns are per-workspace and user-editable and carry their own
// `terminal` flag, so "the stage called done" and "the stage this workspace ends
// at" are not the same question. Asking the constant would quietly stop gating a
// board that renamed its last column.
//
// It is called from BOTH write paths. Update() is the drawer's stage dropdown;
// setStageRank() is drag-and-drop, which does not go through Update at all. A
// check in only one of them would leave the board's main gesture as a way round
// the rule.
func gateCheck(t Ticket, enteringTerminal bool) error {
	if !enteringTerminal {
		return nil
	}
	blockers := GateBlockers(t.Gates)
	if len(blockers) == 0 {
		return nil
	}
	parts := make([]string, 0, len(blockers))
	for _, g := range blockers {
		parts = append(parts, fmt.Sprintf("%s is %s", g.Name, g.State))
	}
	return fmt.Errorf("%w: cannot move to Done — %s", ErrGateBlocked, strings.Join(parts, ", "))
}

// resolutionCheck refuses a move into a RESOLUTION column (e.g. Risk accepted)
// unless the ticket already records the decision: status wontfix (it was not
// fixed, and the status must not claim otherwise) and a comment that says
// "risk accepted" — the comment line carries the date and the name, and its
// text the reason. Same evidence rule as an accepted review finding.
//
// Called from BOTH write paths, exactly like gateCheck. Status is applied
// before stage in Update, so one patch may set both; the comment comes first.
func (s *Store) resolutionCheck(ws string, t Ticket, stage string) error {
	cols, err := s.Columns(ws)
	if err != nil {
		return nil
	}
	for _, c := range cols {
		if c.ID != stage || c.Resolution == "" {
			continue
		}
		phrase := strings.ReplaceAll(c.Resolution, "-", " ")
		var missing []string
		if t.Status != "wontfix" {
			missing = append(missing, fmt.Sprintf("status must be wontfix (is %q)", t.Status))
		}
		if !hasCommentContaining(t.Body, phrase) {
			missing = append(missing, fmt.Sprintf("a comment saying %q, who decided and why", phrase))
		}
		if len(missing) > 0 {
			return fmt.Errorf("%w: cannot move to %s — %s", ErrRefused, c.Label, strings.Join(missing, "; "))
		}
	}
	return nil
}

// hasCommentContaining reports whether a "- " line under ## Comments contains
// phrase (case-insensitive).
func hasCommentContaining(body, phrase string) bool {
	loc := commentsHeading.FindStringIndex(body)
	if loc == nil {
		return false
	}
	phrase = strings.ToLower(phrase)
	for _, line := range strings.Split(body[loc[1]:], "\n") {
		if strings.HasPrefix(line, "- ") && strings.Contains(strings.ToLower(line), phrase) {
			return true
		}
	}
	return false
}
