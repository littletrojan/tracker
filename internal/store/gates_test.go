package store

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The frontmatter writer has been wrong twice before — quoteIfComment truncated
// any title containing " #", and the first fix escaped quotes that unquote()
// does not unescape. A new structured field is exactly where that class of bug
// lives, so the round trip is asserted on bytes, not on the parsed struct.

func TestGatesRoundTripIsByteIdentical(t *testing.T) {
	for _, tc := range []struct {
		name  string
		gates []Gate
	}{
		{"none", nil},
		{"one bare", []Gate{{Name: "code-review", State: "pending"}}},
		{"state and by", []Gate{{Name: "code-review", State: "pass", By: "human"}}},
		{"full", []Gate{{Name: "threat-model", State: "fail", By: "agent", At: "2026-10-23"}}},
		{"several", []Gate{
			{Name: "dependency-check", State: "pass", By: "tool", At: "2026-10-23"},
			{Name: "code-review", State: "pending"},
			{Name: "sec-requirements", State: "fail", By: "human", At: "2026-10-01"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := Ticket{
				ID: "01", Title: "t", Status: "ready-for-agent", Stage: "todo",
				Priority: "medium", Tags: []string{}, BlockedBy: []string{},
				Releases: []string{}, Created: "2026-10-23", Updated: "2026-10-23",
				Gates: tc.gates, Body: "## What to build\nbody\n",
			}
			first := serialize(orig)
			reparsed := parse([]byte(first))
			second := serialize(reparsed)
			if first != second {
				t.Fatalf("round trip changed the file:\n--- first ---\n%s\n--- second ---\n%s", first, second)
			}
			if len(reparsed.Gates) != len(tc.gates) {
				t.Fatalf("gate count: got %d want %d", len(reparsed.Gates), len(tc.gates))
			}
		})
	}
}

// Absence IS n/a. A ticket nobody has gated must keep exactly the frontmatter it
// has today — this is what makes "no backfill" true for every existing ticket on
// both workspaces.
func TestNoGatesMeansNoGatesKey(t *testing.T) {
	out := serialize(Ticket{ID: "01", Title: "t", Status: "ready-for-agent", Stage: "todo"})
	if strings.Contains(out, "gates:") {
		t.Fatalf("a gate-less ticket must not grow a gates: key:\n%s", out)
	}
	if got := parse([]byte(out)); len(got.Gates) != 0 {
		t.Fatalf("absent key should parse to no gates, got %v", got.Gates)
	}
}

// Setting a gate to n/a is how it is cleared, and clearing the last one must take
// the key away again rather than leaving "gates: []" behind.
func TestSettingNAClearsTheGate(t *testing.T) {
	gs := upsertGate(nil, Gate{Name: "code-review", State: "pass", By: "human"})
	if len(gs) != 1 {
		t.Fatalf("upsert should add, got %v", gs)
	}
	gs = upsertGate(gs, Gate{Name: "code-review", State: GateNA})
	if len(gs) != 0 {
		t.Fatalf("n/a should remove the gate, got %v", gs)
	}
	out := serialize(Ticket{ID: "01", Title: "t", Gates: gs})
	if strings.Contains(out, "gates:") {
		t.Fatalf("clearing the last gate must drop the key:\n%s", out)
	}
}

func TestUpsertTouchesOnlyOneGate(t *testing.T) {
	gs := []Gate{
		{Name: "code-review", State: "pending"},
		{Name: "security-test", State: "pass", By: "tool", At: "2026-10-01"},
	}
	got := upsertGate(gs, Gate{Name: "code-review", State: "pass", By: "human", At: "2026-10-23"})

	var sec Gate
	for _, g := range got {
		if g.Name == "security-test" {
			sec = g
		}
	}
	want := Gate{Name: "security-test", State: "pass", By: "tool", At: "2026-10-01"}
	if !reflect.DeepEqual(sec, want) {
		t.Fatalf("the untouched gate changed: got %+v want %+v", sec, want)
	}
}

// Gates serialize in canonical order whatever order they arrive in, or the file
// would churn on every write and every save would look like a diff.
func TestGatesSerializeInCanonicalOrder(t *testing.T) {
	got := renderGates(parseGates([]string{"security-test:pass", "sec-requirements:pending", "code-review:fail"}))
	want := "[sec-requirements:pending, code-review:fail, security-test:pass]"
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

// Reading is liberal, writing is strict: a gate name this build does not know
// must survive a read/write cycle rather than being silently dropped, because
// dropping it on read makes the loss permanent on the next write.
func TestUnknownGateNameSurvivesButCannotBeWritten(t *testing.T) {
	gs := parseGates([]string{"code-review:pass", "future-gate:pending"})
	if len(gs) != 2 {
		t.Fatalf("unknown gate was dropped on read: %v", gs)
	}
	if gateRank("future-gate") < gateRank("dependency-check") {
		t.Fatal("unknown gates must sort after the known ones")
	}
	if err := validateGate(Gate{Name: "future-gate", State: "pending"}); err == nil {
		t.Fatal("the API write path must refuse an unknown gate name")
	}
}

func TestValidateGate(t *testing.T) {
	for _, tc := range []struct {
		name string
		g    Gate
		ok   bool
	}{
		{"good", Gate{Name: "code-review", State: "pass", By: "human"}, true},
		{"n/a is valid (it clears)", Gate{Name: "code-review", State: GateNA}, true},
		{"empty by is valid", Gate{Name: "code-review", State: "pending"}, true},
		{"bad name", Gate{Name: "nope", State: "pass"}, false},
		{"bad state", Gate{Name: "code-review", State: "maybe"}, false},
		{"bad by", Gate{Name: "code-review", State: "pass", By: "robot"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateGate(tc.g); (err == nil) != tc.ok {
				t.Fatalf("validateGate(%+v) = %v, want ok=%v", tc.g, err, tc.ok)
			}
		})
	}
}

// GateBlockers is what the Done block (#05) will consult. A gate at n/a is absent
// and must never block; only one someone put in play does.
func TestGateBlockers(t *testing.T) {
	gs := []Gate{
		{Name: "sec-requirements", State: "pass"},
		{Name: "code-review", State: "pending"},
		{Name: "security-test", State: "fail"},
	}
	got := GateBlockers(gs)
	if len(got) != 2 {
		t.Fatalf("want 2 blockers (pending + fail), got %v", got)
	}
	if len(GateBlockers(nil)) != 0 {
		t.Fatal("a ticket with no gates must not be blocked")
	}
	if len(GateBlockers([]Gate{{Name: "code-review", State: "pass"}})) != 0 {
		t.Fatal("an all-pass ticket must not be blocked")
	}
}

// --- the Done block -------------------------------------------------------

func TestGateCheckRefusesDoneWhileGatesAreInPlay(t *testing.T) {
	for _, tc := range []struct {
		name     string
		gates    []Gate
		stage    string
		blocked  bool
		wantName string // the gate the message must name — only the BLOCKING one
	}{
		{"no gates", nil, TerminalStage, false, ""},
		{"all pass", []Gate{{Name: "code-review", State: "pass"}}, TerminalStage, false, ""},
		{"one pending", []Gate{{Name: "code-review", State: "pending"}}, TerminalStage, true, "code-review"},
		{"one failing", []Gate{{Name: "code-review", State: "fail"}}, TerminalStage, true, "code-review"},
		// A passing gate must NOT be reported as the reason — only the one
		// actually standing in the way.
		{"pass + pending", []Gate{
			{Name: "code-review", State: "pass"},
			{Name: "security-test", State: "pending"},
		}, TerminalStage, true, "security-test"},
		{"pending but not moving to done", []Gate{{Name: "code-review", State: "pending"}}, "review", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := gateCheck(Ticket{Gates: tc.gates}, tc.stage == TerminalStage)
			if tc.blocked && err == nil {
				t.Fatal("expected the move to be refused")
			}
			if !tc.blocked && err != nil {
				t.Fatalf("expected the move to be allowed, got %v", err)
			}
			if tc.blocked && !errors.Is(err, ErrGateBlocked) {
				t.Fatalf("want ErrGateBlocked, got %v", err)
			}
			if tc.blocked && !strings.Contains(err.Error(), tc.wantName) {
				t.Fatalf("the error must name the offending gate %q, got %q", tc.wantName, err)
			}
			if tc.name == "pass + pending" && strings.Contains(err.Error(), "code-review") {
				t.Fatalf("a PASSING gate must not be blamed, got %q", err)
			}
		})
	}
}

// A refused move must not leave a completion date behind — that would be worse
// than having no gate at all, because the ticket would read as finished on the
// release page while still sitting in review.
func TestRefusedMoveLeavesNoCompletionDate(t *testing.T) {
	st, slug := gateFixture(t)

	cur, err := st.GetTicket(slug, "01")
	if err != nil {
		t.Fatal(err)
	}
	pending := "pending"
	if _, err := st.Update(slug, "01", cur.Version, Patch{
		Gate: &Gate{Name: "code-review", State: pending, By: "human"},
	}); err != nil {
		t.Fatal(err)
	}

	cur, _ = st.GetTicket(slug, "01")
	done := TerminalStage
	if _, err := st.Update(slug, "01", cur.Version, Patch{Stage: &done}); !errors.Is(err, ErrGateBlocked) {
		t.Fatalf("want ErrGateBlocked, got %v", err)
	}

	after, _ := st.GetTicket(slug, "01")
	if after.Stage == TerminalStage {
		t.Fatal("the stage moved despite the refusal")
	}
	if after.Completed != "" {
		t.Fatalf("a refused move stamped a completion date: %q", after.Completed)
	}
}

// Drag-and-drop does NOT go through Update. A check in only one path would make
// the board's main gesture a way round the rule.
func TestReorderIsGatedToo(t *testing.T) {
	st, slug := gateFixture(t)
	cur, _ := st.GetTicket(slug, "01")
	if _, err := st.Update(slug, "01", cur.Version, Patch{
		Gate: &Gate{Name: "security-test", State: "fail", By: "tool"},
	}); err != nil {
		t.Fatal(err)
	}

	err := st.Reorder(slug, map[string][]string{TerminalStage: {"01"}})
	if !errors.Is(err, ErrGateBlocked) {
		t.Fatalf("drag onto Done must be refused, got %v", err)
	}
	after, _ := st.GetTicket(slug, "01")
	if after.Stage == TerminalStage || after.Completed != "" {
		t.Fatalf("refused drag still moved the ticket: stage=%s completed=%q", after.Stage, after.Completed)
	}
}

// Passing the last gate and moving to Done in ONE patch must succeed: the gate
// is applied before the stage is checked, or the call would see stale state.
func TestPassingAGateAndClosingInOnePatch(t *testing.T) {
	st, slug := gateFixture(t)
	cur, _ := st.GetTicket(slug, "01")
	if _, err := st.Update(slug, "01", cur.Version, Patch{
		Gate: &Gate{Name: "code-review", State: "pending"},
	}); err != nil {
		t.Fatal(err)
	}

	cur, _ = st.GetTicket(slug, "01")
	done := TerminalStage
	got, err := st.Update(slug, "01", cur.Version, Patch{
		Gate:  &Gate{Name: "code-review", State: "pass", By: "human"},
		Stage: &done,
	})
	if err != nil {
		t.Fatalf("passing the gate in the same patch should allow the move: %v", err)
	}
	if got.Stage != TerminalStage {
		t.Fatalf("stage = %s, want %s", got.Stage, TerminalStage)
	}
	if got.Completed == "" {
		t.Fatal("an allowed move should stamp a completion date")
	}
}

func gateFixture(t *testing.T) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	slug := "gated"
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := New([]Root{{Name: "ws", Path: root}})
	if _, err := st.Create(slug, "a gated ticket", "ready-for-agent", "medium", "tester"); err != nil {
		t.Fatal(err)
	}
	return st, slug
}

// A terminal column with a different id cannot be created through the API —
// validateColumns forbids it. But readColumns DELIBERATELY does not validate, so
// a corrupt file never bricks the board, which means a hand-edited columns.json
// can produce exactly this state. columns.json is a plain file in the repo and
// is how columns are documented to be managed, so this is reachable in practice.
//
// The gate must follow the board's ACTUAL behaviour rather than a parallel
// assumption about which id is terminal.
func TestGateUsesTheWorkspacesOwnTerminalColumn(t *testing.T) {
	root := t.TempDir()
	slug := "custom"
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Written by hand, as a person editing columns.json would.
	cols := `{"columns":[{"id":"todo","label":"To do"},{"id":"shipped","label":"Shipped","terminal":true}]}`
	if err := os.WriteFile(filepath.Join(root, ".scratch", "columns.json"), []byte(cols), 0o644); err != nil {
		t.Fatal(err)
	}
	st := New([]Root{{Name: "ws", Path: root}})
	if _, err := st.Create(slug, "a ticket", "ready-for-agent", "medium", "tester"); err != nil {
		t.Fatal(err)
	}

	if !st.isTerminalStage("ws", "shipped") {
		t.Fatal("shipped is this workspace's terminal column")
	}
	if st.isTerminalStage("ws", TerminalStage) {
		t.Fatal(`"done" is not a column here, so it must not count as terminal`)
	}

	cur, _ := st.GetTicket(slug, "01")
	if _, err := st.Update(slug, "01", cur.Version, Patch{
		Gate: &Gate{Name: "code-review", State: "fail", By: "human"},
	}); err != nil {
		t.Fatal(err)
	}
	cur, _ = st.GetTicket(slug, "01")
	shipped := "shipped"
	if _, err := st.Update(slug, "01", cur.Version, Patch{Stage: &shipped}); !errors.Is(err, ErrGateBlocked) {
		t.Fatalf("a renamed terminal column must still be gated, got %v", err)
	}
	if err := st.Reorder(slug, map[string][]string{"shipped": {"01"}}); !errors.Is(err, ErrGateBlocked) {
		t.Fatalf("drag onto the renamed terminal column must be gated, got %v", err)
	}
}

// REGRESSION (2026-10-23) — found by the automated reviewer, not by this suite.
//
// A columns.json that is READABLE but whose "done" column simply lacks
// terminal:true used to make isTerminalStage return false. The gate switched off
// silently, and stampCompleted — which kept its own copy of the rule — stamped a
// completion date anyway. Dropping a flag from a config file must never disable a
// security gate.
func TestReadableColumnsMissingTheTerminalFlagStillGate(t *testing.T) {
	root := t.TempDir()
	slug := "p"
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	// note: "done" is present, but NOT flagged terminal
	cols := `{"columns":[{"id":"todo","label":"To do"},{"id":"done","label":"Done"}]}`
	if err := os.WriteFile(filepath.Join(root, ".scratch", "columns.json"), []byte(cols), 0o644); err != nil {
		t.Fatal(err)
	}
	st := New([]Root{{Name: "ws", Path: root}})
	if _, err := st.Create(slug, "t", "ready-for-agent", "medium", "tester"); err != nil {
		t.Fatal(err)
	}
	if !st.isTerminalStage("ws", TerminalStage) {
		t.Fatal(`"done" is a column here, so it must still count as terminal`)
	}

	cur, _ := st.GetTicket(slug, "01")
	if _, err := st.Update(slug, "01", cur.Version, Patch{
		Gate: &Gate{Name: "code-review", State: "fail", By: "human"},
	}); err != nil {
		t.Fatal(err)
	}
	cur, _ = st.GetTicket(slug, "01")
	done := TerminalStage
	if _, err := st.Update(slug, "01", cur.Version, Patch{Stage: &done}); !errors.Is(err, ErrGateBlocked) {
		t.Fatalf("the gate must still apply, got %v", err)
	}
	after, _ := st.GetTicket(slug, "01")
	if after.Stage == TerminalStage || after.Completed != "" {
		t.Fatalf("refused move still landed: stage=%s completed=%q", after.Stage, after.Completed)
	}
	if err := st.Reorder(slug, map[string][]string{TerminalStage: {"01"}}); !errors.Is(err, ErrGateBlocked) {
		t.Fatalf("drag must be gated too, got %v", err)
	}
}

// The gate and the completion date must come from ONE predicate. If they can
// disagree, a board exists where a ticket is refused entry to Done and still
// carries a completion date, or passes the gate and never gets one.
func TestGateAndCompletionStampAgree(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cols     string
		stage    string
		terminal bool
	}{
		{"default columns", "", TerminalStage, true},
		{"done flagged", `{"columns":[{"id":"todo","label":"T"},{"id":"done","label":"D","terminal":true}]}`, TerminalStage, true},
		{"done present, flag dropped", `{"columns":[{"id":"todo","label":"T"},{"id":"done","label":"D"}]}`, TerminalStage, true},
		{"renamed terminal column", `{"columns":[{"id":"todo","label":"T"},{"id":"shipped","label":"S","terminal":true}]}`, "shipped", true},
		{"done absent entirely", `{"columns":[{"id":"todo","label":"T"},{"id":"shipped","label":"S","terminal":true}]}`, TerminalStage, false},
		{"a non-terminal stage", `{"columns":[{"id":"todo","label":"T"},{"id":"done","label":"D","terminal":true}]}`, "todo", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			slug := "p"
			if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.cols != "" {
				if err := os.WriteFile(filepath.Join(root, ".scratch", "columns.json"), []byte(tc.cols), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			st := New([]Root{{Name: "ws", Path: root}})
			got := st.isTerminalStage("ws", tc.stage)
			if got != tc.terminal {
				t.Fatalf("isTerminalStage(%q) = %v, want %v", tc.stage, got, tc.terminal)
			}
			// the stamp follows the same bool, so it cannot diverge
			var tk Ticket
			stampCompleted(&tk, got)
			if (tk.Completed != "") != tc.terminal {
				t.Fatalf("stamp disagreed with the gate: completed=%q terminal=%v", tk.Completed, tc.terminal)
			}
		})
	}
}
