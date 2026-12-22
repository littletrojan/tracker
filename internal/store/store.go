// Package store is the filesystem-backed ticket store. It is the sole
// write-authority over the .scratch/<feature>/issues/NN-slug.md files that are
// the source of truth. The format contract lives in docs/agents/issue-tracker.md.
//
// The store spans one or more workspace roots; each root contributes its
// .scratch/<feature> directories, tagged with the root's name. Feature slugs are
// assumed unique across roots.
package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrConflict is returned when an update is attempted against a stale version —
// i.e. the file changed on disk (e.g. Claude edited it from the terminal) since
// the caller last read it. Surfaced to HTTP as 409.
var ErrConflict = errors.New("ticket changed on disk since it was read")

// ErrNotFound is returned when a feature or ticket path does not exist.
var ErrNotFound = errors.New("not found")

// ErrInvalid is returned for bad client input (unknown status/stage, empty
// title). Surfaced to HTTP as 400.
var ErrInvalid = errors.New("invalid field value")

// The five canonical triage roles (the status axis).
var ValidStatuses = map[string]bool{
	"needs-triage":    true,
	"needs-info":      true,
	"ready-for-agent": true,
	"ready-for-human": true,
	"wontfix":         true,
}

// The progress stages (the board-column axis) are per-workspace and editable;
// their definitions live in columns.go (defaultColumns) and columns.json. Stage
// validation goes through Store.validStage(workspace, stage). "review" in the
// default set = work finished, waiting for a human check (the coworking verify
// handoff); "done" (TerminalStage) is the fixed completion column.

// Root is a named workspace directory that contributes a .scratch/ tree.
type Root struct {
	Name string
	Path string
}

// Ticket is one issue file, frontmatter fields plus the markdown body.
type Ticket struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Status    string   `json:"status"`
	Stage     string   `json:"stage"`
	Rank      int      `json:"rank"` // order within a stage column
	Priority  string   `json:"priority"`
	Tags      []string `json:"tags"`
	BlockedBy []string `json:"blocked_by"`
	Created   string   `json:"created"`
	Updated   string   `json:"updated"`
	Completed string   `json:"completed"` // date the ticket entered stage "done"; cleared if it leaves
	Releases  []string `json:"releases"`  // release keys this ticket ships in: "<product-line>@<version>"
	Gates     []Gate   `json:"gates"`     // secure-SDLC checkpoints; empty means none set (see gates.go)
	Body      string   `json:"body"`
	Feature   string   `json:"feature"`
	Version   string   `json:"version"` // concurrency token: sha256 of the file bytes
	Mtime     int64    `json:"mtime"`   // file ModTime (UnixNano) — informational, for change detection
}

// Change is a compact "what changed" record for the changed-since view. Kind is
// "ticket" or "feature"; for a feature, ID is "spec" and Stage carries the
// lifecycle state, so an agent sees "the human accepted this idea" too.
type Change struct {
	Kind      string `json:"kind"`
	Workspace string `json:"workspace"`
	Feature   string `json:"feature"`
	ID        string `json:"id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Stage     string `json:"stage"`
	Updated   string `json:"updated"`
	Mtime     int64  `json:"mtime"`
	// The fields a cross-feature view needs to say WHY a ticket is in front of
	// you. Added for Alice's task queue (F14-07), which asks questions the board asks
	// per feature — "what is waiting on me", "what is blocked", "what has a
	// gate in play" — across the whole workspace. They are empty for a
	// feature row, where they have no meaning.
	Priority  string   `json:"priority,omitempty"`
	Releases  []string `json:"releases,omitempty"`
	Gates     []Gate   `json:"gates,omitempty"`
	BlockedBy []string `json:"blocked_by,omitempty"`
	Completed string   `json:"completed,omitempty"`
}

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Feature is a .scratch/<slug>/ directory: a board of tickets plus the spec.md
// that carries its lifecycle. See feature.go for the state machine.
type Feature struct {
	Slug string `json:"slug"`
	// Ref is the short stable handle people say out loud: "F07". A slug is
	// unambiguous but long and gets paraphrased; a title gets reworded. Ref is
	// assigned once, stored in spec.md frontmatter as `id:`, and never reused —
	// so a reference in a worknote, a commit message or a conversation still
	// resolves after the feature is renamed. Unique across ALL workspaces, not
	// per workspace, so the handle alone is enough to identify a feature.
	Ref       string         `json:"ref"`
	Title     string         `json:"title"`
	Workspace string         `json:"workspace"`
	State     string         `json:"state"`  // lifecycle: proposed|accepted|active|shipped|declined
	Status    string         `json:"status"` // triage axis — same five roles as a ticket
	Created   string         `json:"created"`
	Updated   string         `json:"updated"`
	Counts    map[string]int `json:"counts"` // stage -> count
	Total     int            `json:"total"`
	Body      string         `json:"body"`    // spec.md markdown; omitted from list responses
	Version   string         `json:"version"` // concurrency token: sha256 of spec.md
	Mtime     int64          `json:"mtime"`
}

// Store reads and writes tickets across one or more workspace roots.
type Store struct {
	roots []Root

	mu    sync.Mutex
	locks map[string]*sync.Mutex // per-file locks, keyed by absolute path
}

// New returns a store spanning the given workspace roots.
func New(roots []Root) *Store {
	return &Store{roots: roots, locks: map[string]*sync.Mutex{}}
}

// Workspaces returns the configured workspace names, in order.
func (s *Store) Workspaces() []string {
	out := make([]string, len(s.roots))
	for i, r := range s.roots {
		out[i] = r.Name
	}
	return out
}

// now is overridable in tests; returns today's date as YYYY-MM-DD.
var now = func() string { return time.Now().Format("2006-01-02") }

// stampCompleted maintains the completion date as a ticket enters or leaves the
// "done" stage: set it (once) on entering done, clear it on leaving. Idempotent.
func stampCompleted(t *Ticket, enteringTerminal bool) {
	if enteringTerminal {
		if t.Completed == "" {
			t.Completed = now()
		}
	} else {
		t.Completed = ""
	}
}

// lockFor returns the mutex guarding a single ticket path.
func (s *Store) lockFor(path string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.locks[path]
	if !ok {
		l = &sync.Mutex{}
		s.locks[path] = l
	}
	return l
}

// isFeatureDir reports whether a .scratch/<slug> dir counts as a feature. Either
// marker is enough: an issues/ dir (work exists) or a spec.md (an idea exists).
// A proposed feature has only the latter — that is precisely what makes it a
// proposal rather than committed work.
func isFeatureDir(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "issues")); err == nil {
		return true
	}
	_, err := os.Stat(filepath.Join(dir, "spec.md"))
	return err == nil
}

// resolveFeature finds the <root>/.scratch/<slug> dir for a feature slug,
// searching the roots in order, and reports which workspace it came from.
func (s *Store) resolveFeature(slug string) (dir, workspace string, err error) {
	for _, r := range s.roots {
		d := filepath.Join(r.Path, ".scratch", slug)
		if isFeatureDir(d) {
			return d, r.Name, nil
		}
	}
	return "", "", fmt.Errorf("feature %q: %w", slug, ErrNotFound)
}

// resolveFeatureDir is resolveFeature for callers that do not need the workspace.
func (s *Store) resolveFeatureDir(slug string) (string, error) {
	dir, _, err := s.resolveFeature(slug)
	return dir, err
}

// ListFeatures returns every .scratch/<slug>/ dir (with an issues/ subdir) across
// all roots, each tagged with its workspace.
func (s *Store) ListFeatures() ([]Feature, error) {
	var out []Feature
	for _, r := range s.roots {
		scratch := filepath.Join(r.Path, ".scratch")
		entries, err := os.ReadDir(scratch)
		if err != nil {
			if notExist(scratch, err) {
				continue
			}
			return nil, err
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			slug := e.Name()
			dir := filepath.Join(r.Path, ".scratch", slug)
			if !isFeatureDir(dir) {
				continue
			}
			f, err := s.readFeature(dir, slug, r.Name)
			if err != nil {
				return nil, err
			}
			f.Body = "" // list responses stay light; GET /api/features/{slug} has the body
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Workspace != out[j].Workspace {
			return out[i].Workspace < out[j].Workspace
		}
		return out[i].Slug < out[j].Slug
	})
	if out == nil {
		out = []Feature{}
	}
	return out, nil
}

// firstHeading matches a spec.md's `# Title` line — the feature's display title.
var firstHeading = regexp.MustCompile(`(?m)^#\s+(.+?)\s*$`)

var ticketFile = regexp.MustCompile(`^(\d+)-.*\.md$`)

// ListTickets returns all tickets in a feature, ordered by (rank, id).
func (s *Store) ListTickets(slug string) ([]Ticket, error) {
	dir, err := s.resolveFeatureDir(slug)
	if err != nil {
		return nil, err
	}
	return s.listTicketsIn(dir, slug)
}

func (s *Store) listTicketsIn(dir, slug string) ([]Ticket, error) {
	issues := filepath.Join(dir, "issues")
	entries, err := os.ReadDir(issues)
	if err != nil {
		if notExist(issues, err) {
			// A proposed feature is a spec.md with no issues/ yet — an empty
			// board, not a missing one. (A genuinely unknown slug is caught
			// earlier, by resolveFeature.)
			return []Ticket{}, nil
		}
		return nil, err
	}
	var out []Ticket
	for _, e := range entries {
		if e.IsDir() || !ticketFile.MatchString(e.Name()) {
			continue
		}
		t, err := s.readTicket(slug, filepath.Join(issues, e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rank != out[j].Rank {
			return out[i].Rank < out[j].Rank
		}
		return out[i].ID < out[j].ID
	})
	if out == nil {
		out = []Ticket{}
	}
	return out, nil
}

// pathForID resolves a ticket id (e.g. "03") to its file path within a feature.
func (s *Store) pathForID(slug, id string) (string, error) {
	dir, err := s.resolveFeatureDir(slug)
	if err != nil {
		return "", err
	}
	return fileForID(filepath.Join(dir, "issues"), slug, id)
}

func fileForID(issues, slug, id string) (string, error) {
	entries, err := os.ReadDir(issues)
	if err != nil {
		return "", fmt.Errorf("feature %q: %w", slug, ErrNotFound)
	}
	for _, e := range entries {
		m := ticketFile.FindStringSubmatch(e.Name())
		if m != nil && normID(m[1]) == normID(id) {
			return filepath.Join(issues, e.Name()), nil
		}
	}
	return "", fmt.Errorf("ticket %q in %q: %w", id, slug, ErrNotFound)
}

// GetTicket returns one ticket by id.
func (s *Store) GetTicket(slug, id string) (Ticket, error) {
	path, err := s.pathForID(slug, id)
	if err != nil {
		return Ticket{}, err
	}
	return s.readTicket(slug, path)
}

func (s *Store) readTicket(slug, path string) (Ticket, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Ticket{}, err
	}
	t := parse(data)
	t.Feature = slug
	t.Version = hashBytes(data)
	if info, err := os.Stat(path); err == nil {
		t.Mtime = info.ModTime().UnixNano()
	}
	return t, nil
}

// ChangedSince returns compact records for every ticket (across all workspaces)
// whose file was modified after the given UnixNano timestamp, most-recent first.
// This is how an agent opening a turn asks "what did the human touch since I last
// looked?" — a computed diff instead of re-reading everything.
func (s *Store) ChangedSince(since int64) ([]Change, error) {
	features, err := s.ListFeatures()
	if err != nil {
		return nil, err
	}
	var out []Change
	for _, f := range features {
		if f.Mtime > since {
			out = append(out, Change{
				Kind: "feature", Workspace: f.Workspace, Feature: f.Slug, ID: "spec",
				Title: f.Title, Status: f.Status, Stage: f.State, Updated: f.Updated, Mtime: f.Mtime,
			})
		}
		tickets, err := s.ListTickets(f.Slug)
		if err != nil {
			return nil, err
		}
		for _, t := range tickets {
			if t.Mtime > since {
				out = append(out, Change{
					Kind: "ticket", Workspace: f.Workspace, Feature: f.Slug, ID: t.ID, Title: t.Title,
					Status: t.Status, Stage: t.Stage, Updated: t.Updated, Mtime: t.Mtime,
					Priority: t.Priority, Releases: t.Releases, Gates: t.Gates,
					BlockedBy: t.BlockedBy, Completed: t.Completed,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mtime > out[j].Mtime })
	if out == nil {
		out = []Change{}
	}
	return out, nil
}

// Patch is a set of optional field updates.
type Patch struct {
	Stage    *string
	Status   *string
	Priority *string
	Tags     *[]string
	Releases *[]string
	// BlockedBy replaces the whole list. It is how a CASE is linked to the
	// ticket that fixes it: `releases:` joins a ticket to a RELEASE and can say
	// nothing about another ticket, so this is the only structured ticket-to-
	// ticket link on the board.
	//
	// Ids are BARE and resolve WITHIN THE FEATURE, which is also how they are
	// allocated — five features on the tracker board each hold a #01, so a bare
	// id only means something next to its feature. Validated below rather than
	// trusted: an id naming nothing renders as "blocked by #999" forever, and
	// the task queue reads a non-existent ticket as "not done", so the ticket
	// sits blocked by nothing, permanently and invisibly.
	BlockedBy *[]string
	Body      *string
	// Gate upserts a SINGLE gate, leaving the others alone. Replacing the whole
	// set would make two people editing different gates clobber each other, and
	// the drawer only ever changes one at a time.
	Gate *Gate
}

// checkBlockedBy normalizes and validates a blocked_by list for ticket `id` in
// `slug`. It returns the cleaned list: each entry stripped of a leading "#",
// de-duplicated, order preserved.
//
// Refuses an id that names no ticket in this feature, a ticket blocking ITSELF,
// and any CYCLE — A blocked by B while B is blocked by A, or any longer loop.
// All three are the same failure: every ticket in the loop waits forever on
// something that is waiting on it, which the board renders as an ordinary block
// and the task queue counts as legitimately not-done. Self-reference is only
// the shortest case, so catching it alone would have been arbitrary.
//
// Validation is deliberately NOT a silent drop: a typo must come back as an
// error the person can see, not vanish so that the link they thought they made
// does not exist.
func (s *Store) checkBlockedBy(slug, id string, want []string) ([]string, error) {
	out := []string{}
	if len(want) == 0 {
		return out, nil
	}
	known, lerr := s.ListTickets(slug)
	if lerr != nil {
		return nil, lerr
	}
	have := map[string]bool{}
	for _, k := range known {
		have[k.ID] = true
	}
	seen := map[string]bool{}
	for _, raw := range want {
		b := strings.TrimPrefix(strings.TrimSpace(raw), "#")
		if b == "" || seen[b] {
			continue
		}
		if b == id {
			return nil, fmt.Errorf("%w: ticket #%s cannot be blocked by itself", ErrInvalid, id)
		}
		if !have[b] {
			return nil, fmt.Errorf("%w: no ticket #%s in %s — blocked_by ids are bare and resolve within the feature", ErrInvalid, b, slug)
		}
		seen[b] = true
		out = append(out, b)
	}

	// Walk the blocked_by graph as it WOULD BE after this write, and refuse if
	// any new blocker can reach this ticket again. `visited` guards the walk
	// against pre-existing loops in the data rather than this one.
	graph := map[string][]string{}
	for _, k := range known {
		for _, b := range k.BlockedBy {
			graph[k.ID] = append(graph[k.ID], strings.TrimPrefix(strings.TrimSpace(b), "#"))
		}
	}
	graph[id] = out
	var reaches func(from string, visited map[string]bool) bool
	reaches = func(from string, visited map[string]bool) bool {
		if from == id {
			return true
		}
		if visited[from] {
			return false
		}
		visited[from] = true
		for _, nxt := range graph[from] {
			if reaches(nxt, visited) {
				return true
			}
		}
		return false
	}
	for _, b := range out {
		if reaches(b, map[string]bool{}) {
			return nil, fmt.Errorf("%w: #%s is already waiting on #%s, directly or through other tickets — blocking it back would leave both waiting forever", ErrInvalid, b, id)
		}
	}
	return out, nil
}

// Update applies the given patch to a ticket. expectVersion must match the
// file's current content hash or ErrConflict is returned. An empty expectVersion
// skips the check (used only internally / for non-conflicting appends).
func (s *Store) Update(slug, id string, expectVersion string, p Patch) (Ticket, error) {
	path, err := s.pathForID(slug, id)
	if err != nil {
		return Ticket{}, err
	}
	lock := s.lockFor(path)
	lock.Lock()
	defer lock.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		return Ticket{}, err
	}
	if expectVersion != "" && hashBytes(data) != expectVersion {
		return Ticket{}, ErrConflict
	}
	t := parse(data)

	if p.Status != nil {
		if !ValidStatuses[*p.Status] {
			return Ticket{}, fmt.Errorf("%w: status %q", ErrInvalid, *p.Status)
		}
		t.Status = *p.Status
	}
	if p.Gate != nil {
		g := *p.Gate
		if err := validateGate(g); err != nil {
			return Ticket{}, err
		}
		// THE CODE-REVIEW GATE HAS ONE OWNER. Once a ticket has recorded
		// reviews, that gate is computed from its open blocking findings
		// (see FindingSet.DerivedGate), and a hand-set value would be a
		// second notion of the same thing — the trap isTerminalStage exists
		// to avoid. It matters because the STORED gate is what blocks Done:
		// a hand-set "pass" would let a ticket close with a blocking finding
		// open, and the next review would silently rewrite it afterwards.
		//
		// The way to change it is to resolve the findings, where a reason and
		// a name are required and the audit checks them. Refused server-side,
		// not by hiding the dropdown: the API is reachable directly.
		if err := s.checkDerivedGate(slug, id, g); err != nil {
			return Ticket{}, err
		}
		if g.State != GateNA && g.At == "" {
			g.At = now()
		}
		t.Gates = upsertGate(t.Gates, g)
	}
	if p.Stage != nil {
		_, ws, werr := s.resolveFeature(slug)
		if werr != nil {
			return Ticket{}, werr
		}
		if !s.validStage(ws, *p.Stage) {
			return Ticket{}, fmt.Errorf("%w: stage %q", ErrInvalid, *p.Stage)
		}
		// Before stampCompleted: a refused move must not leave a completion date
		// behind, which would be worse than having no gate at all.
		terminal := s.isTerminalStage(ws, *p.Stage)
		if err := gateCheck(t, terminal); err != nil {
			return Ticket{}, err
		}
		if *p.Stage != t.Stage {
			if err := s.resolutionCheck(ws, t, *p.Stage); err != nil {
				return Ticket{}, err
			}
		}
		stampCompleted(&t, terminal)
		t.Stage = *p.Stage
	}
	if p.Priority != nil {
		t.Priority = *p.Priority
	}
	if p.Tags != nil {
		// Enforce the tag registry, exactly as stage is checked against the
		// workspace's columns. No-op where no tags.json exists.
		_, ws, werr := s.resolveFeature(slug)
		if werr != nil {
			return Ticket{}, werr
		}
		if err := s.checkTicketTags(ws, *p.Tags); err != nil {
			return Ticket{}, err
		}
		t.Tags = *p.Tags
	}
	if p.Releases != nil {
		t.Releases = *p.Releases
	}
	if p.BlockedBy != nil {
		next, berr := s.checkBlockedBy(slug, id, *p.BlockedBy)
		if berr != nil {
			return Ticket{}, berr
		}
		t.BlockedBy = next
	}
	if p.Body != nil {
		t.Body = *p.Body
	}
	t.Updated = now()

	return s.write(slug, path, t)
}

// isTerminalStage asks the workspace's own column set whether this stage ends
// the board. It is the SINGLE definition of "terminal": both the gate check and
// the completion-date stamp derive from it, so the two cannot disagree.
//
// A stage is terminal when its column says so, OR when it is the TerminalStage
// id and that id is actually one of this workspace's columns.
//
// That second clause is the fix for a real hole. validateColumns forbids a
// terminal column with any id but "done", but readColumns deliberately does NOT
// validate, so a corrupt file never bricks the board — and a hand-edited
// columns.json listing "done" WITHOUT terminal:true used to make this return
// false. The gate then switched off silently while a completion date was still
// stamped. Dropping a flag from a config file must never be a way to disable a
// security gate.
//
// A board that genuinely renames its last column keeps working: "done" is not
// among its columns, so the second clause does not fire.
//
// Unreadable columns fall back to the constant, so a broken file cannot disable
// the gate either.
func (s *Store) isTerminalStage(ws, stage string) bool {
	cols, err := s.Columns(ws)
	if err != nil || len(cols) == 0 {
		return stage == TerminalStage
	}
	var hasDone bool
	for _, c := range cols {
		if c.ID == stage && c.Terminal {
			return true
		}
		if c.ID == TerminalStage {
			hasDone = true
		}
	}
	return stage == TerminalStage && hasDone
}

// Reorder sets stage+rank for tickets in one feature from a per-stage ordered id
// list. It writes only tickets whose stage or rank actually changed, each under
// its own lock. This is the board's drag-and-drop persistence.
func (s *Store) Reorder(slug string, columns map[string][]string) error {
	dir, ws, err := s.resolveFeature(slug)
	if err != nil {
		return err
	}
	issues := filepath.Join(dir, "issues")
	for stage, ids := range columns {
		if !s.validStage(ws, stage) {
			return fmt.Errorf("%w: stage %q", ErrInvalid, stage)
		}
		for rank, id := range ids {
			path, err := fileForID(issues, slug, id)
			if err != nil {
				return err
			}
			if err := s.setStageRank(slug, path, stage, rank); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) setStageRank(slug, path, stage string, rank int) error {
	lock := s.lockFor(path)
	lock.Lock()
	defer lock.Unlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	t := parse(data)
	if t.Stage == stage && t.Rank == rank {
		return nil // no change
	}
	_, ws, werr := s.resolveFeature(slug)
	if werr != nil {
		return werr
	}
	terminal := s.isTerminalStage(ws, stage)
	if err := gateCheck(t, terminal); err != nil {
		return err
	}
	if stage != t.Stage {
		if err := s.resolutionCheck(ws, t, stage); err != nil {
			return err
		}
	}
	stampCompleted(&t, terminal)
	t.Stage = stage
	t.Rank = rank
	t.Updated = now()
	_, err = s.write(slug, path, t)
	return err
}

// commentAuthor checks the name written before a comment's colon. A comment
// line is `- <date> <who>: <text>`, so a name holding a colon or a line break
// would move the boundary and attribute the comment to somebody else. It is
// required: the board used to fill a missing author with one hard-coded name,
// which is how every comment came to be signed by a person who was not there.
func commentAuthor(who string) (string, error) {
	who = strings.TrimSpace(who)
	if who == "" {
		return "", fmt.Errorf("%w: an author is required", ErrInvalid)
	}
	if strings.ContainsAny(who, ":\r\n") || len(who) > 64 {
		return "", fmt.Errorf("%w: author %q must be one line of at most 64 characters with no colon", ErrInvalid, who)
	}
	return who, nil
}

// AppendComment adds a dated line under the ## Comments heading. It is additive
// and re-reads current disk content under lock, so it never needs a version token.
func (s *Store) AppendComment(slug, id, who, text string) (Ticket, error) {
	who, err := commentAuthor(who)
	if err != nil {
		return Ticket{}, err
	}
	path, err := s.pathForID(slug, id)
	if err != nil {
		return Ticket{}, err
	}
	lock := s.lockFor(path)
	lock.Lock()
	defer lock.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		return Ticket{}, err
	}
	t := parse(data)
	line := fmt.Sprintf("- %s %s: %s", now(), who, strings.TrimSpace(text))
	t.Body = appendComment(t.Body, line)
	t.Updated = now()
	return s.write(slug, path, t)
}

// Create writes a new ticket with the next available id, at the end of the todo
// column (highest rank + 1). `who` is written as the ticket's first comment.
func (s *Store) Create(slug, title, status, priority, who string) (Ticket, error) {
	if title = strings.TrimSpace(title); title == "" {
		return Ticket{}, fmt.Errorf("%w: title is required", ErrInvalid)
	}
	who, err := commentAuthor(who)
	if err != nil {
		return Ticket{}, err
	}
	if status == "" {
		status = "needs-triage"
	}
	if !ValidStatuses[status] {
		return Ticket{}, fmt.Errorf("%w: status %q", ErrInvalid, status)
	}
	if priority == "" {
		priority = "medium"
	}
	dir, err := s.resolveFeatureDir(slug)
	if err != nil {
		return Ticket{}, err
	}
	// A feature proposed via the GUI has no issues/ until its first ticket —
	// creating one is exactly the moment the idea becomes committed work.
	issues := filepath.Join(dir, "issues")
	if err := os.MkdirAll(issues, 0o755); err != nil {
		return Ticket{}, err
	}

	next, maxRank := 1, -1
	entries, _ := os.ReadDir(issues)
	for _, e := range entries {
		if m := ticketFile.FindStringSubmatch(e.Name()); m != nil {
			var n int
			fmt.Sscanf(m[1], "%d", &n)
			if n+1 > next {
				next = n + 1
			}
			if t, err := s.readTicket(slug, filepath.Join(issues, e.Name())); err == nil && t.Rank > maxRank {
				maxRank = t.Rank
			}
		}
	}
	id := fmt.Sprintf("%02d", next)
	t := Ticket{
		ID:        id,
		Title:     title,
		Status:    status,
		Stage:     "todo",
		Rank:      maxRank + 1,
		Priority:  priority,
		Tags:      []string{},
		BlockedBy: []string{},
		Created:   now(),
		Updated:   now(),
		Feature:   slug,
		Body:      "## What to build\n\n\n## Acceptance\n- [ ] \n\n## Comments\n- " + now() + " " + who + ": created ticket\n",
	}
	path := filepath.Join(issues, id+"-"+slugify(title)+".md")
	created, err := func() (Ticket, error) {
		lock := s.lockFor(path)
		lock.Lock()
		defer lock.Unlock()
		return s.write(slug, path, t)
	}()
	if err != nil {
		return Ticket{}, err
	}
	// The feature now has real work attached: proposed/accepted -> active.
	s.promoteToActive(slug)
	return created, nil
}

// write serializes a ticket and atomically replaces the file, then returns the
// re-read ticket (fresh version).
func (s *Store) write(slug, path string, t Ticket) (Ticket, error) {
	out := serialize(t)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(out), 0o644); err != nil {
		return Ticket{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return Ticket{}, err
	}
	return s.readTicket(slug, path)
}

// idAsRank converts a ticket id like "03" to an int for a sensible default rank.
func idAsRank(id string) int {
	n, _ := strconv.Atoi(strings.TrimLeft(id, "0"))
	return n
}
