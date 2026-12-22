// First-class releases. A release is one product-line + version bump, keyed by
// that pair (its primary key), carrying a status (planned|released|retired|closed), a date, and
// free-form notes. Releases are stored as markdown files under
// <workspace-root>/.scratch/.releases/<product>@<version>.md (the dot-prefixed
// dir keeps them out of the feature-board scan).
//
// Ticket membership is NOT stored here — a ticket declares the releases it ships
// in via its own `releases:` frontmatter (single source of truth). ReleasesView
// inverts that to answer "what shipped in version X", grouped by feature.
package store

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	StatusPlanned  = "planned"
	StatusReleased = "released"
	// StatusRetired is a version number that was reserved and will never ship —
	// typically because a different binary already reported it somewhere (dev
	// portal, ES), so reusing it would make one version name two builds. It is
	// history, not a plan: it sorts with the shipped group and never counts as
	// released anywhere (support matrix, findings import, Phase 4).
	StatusRetired = "retired"
	// StatusClosed is a release that ENDED WITHOUT DELIVERING: every ticket in it
	// was resolved by a decision (a resolution column, e.g. risk accepted), none
	// was delivered. Accepted only when that is true of its scope right now, so
	// it cannot be used to hide unfinished work. History, like retired.
	StatusClosed = "closed"
)

// validStatus is the one list of accepted release statuses (create and update).
func validStatus(st string) bool {
	return st == StatusPlanned || st == StatusReleased || st == StatusRetired || st == StatusClosed
}

// isPast reports whether a release belongs to the history group of the page
// (shipped or retired) rather than the open plans above it.
func isPast(st string) bool {
	return st == StatusReleased || st == StatusRetired || st == StatusClosed
}

var versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

// Release is the metadata for one product-line version (its PK is Product+Version).
// The git block is a manual record of where this version sits in the PRODUCT's own
// repo (not the tracker's): commit, tag, the release branch it's merged to, and
// whether it's pushed to the remote. It is filled by whoever cuts the version.
type Release struct {
	Product string `json:"product"`
	Version string `json:"version"`
	Status  string `json:"status"`
	// Date is the SHIP OR TARGET date — when this version reached (or is meant
	// to reach) customers. It says nothing about when anyone last worked on the
	// record, which is what Updated is for; the two drift apart the moment a
	// shipped release's notes or support matrix are revisited.
	Date  string `json:"date"`
	Notes string `json:"notes"`
	// Updated is the date this record was last written, stamped by touch() from
	// CreateRelease and UpdateRelease — NOT by writeRelease, which must stay a
	// pure serializer; see touch() for why moving it there breaks the audit.
	// A ticket and a feature have carried one since the board existed; the
	// release record was the only record type without it, which made "which of
	// these have I already revisited" unanswerable.
	//
	// ABSENT MEANS NOT RECORDED, exactly as with Pushed — never "never
	// updated", and never quietly the ship date. Every release file written
	// before this field existed has no `updated:` key, and it stays that way
	// until someone actually edits it. Mtime below is what those records offer
	// a reader in the meantime, and it is a different kind of fact.
	Updated string `json:"updated"`
	// Mtime is the release file's ModTime (UnixNano) — INFORMATIONAL, for
	// change detection, the same role it plays on a Ticket. It is a property of
	// the file, not of the record: a hand `cp -r` restore resets it, so it is
	// served beside Updated rather than folded into it, and the page has to
	// present the two differently. It is never written into `updated:`; a
	// backfill would put a filesystem fact into the record as though a person
	// had recorded it.
	Mtime    int64  `json:"mtime"`
	Commit   string `json:"commit"`   // product-repo commit hash
	Tag      string `json:"tag"`      // product-repo tag, if any
	MergedTo string `json:"mergedTo"` // release branch it landed on (e.g. release/main)
	// Pushed is TRI-STATE on purpose: true = verified pushed, false = explicitly not pushed,
	// nil = never recorded. A plain bool conflated "nobody filled this in" with "the push failed",
	// so nine already-pushed releases rendered as "⚠ unpushed" purely because the frontmatter key
	// was absent. A missing record must never look like a failure.
	Pushed *bool `json:"pushed"` // nil = unknown/unrecorded
	// Components records WHICH GIT VERSION of each repo went into this release.
	// A product release is assembled from several repos (sensor, agent, shipper,
	// logserver) whose tags are independent: 3.3.0.1 exists in BOTH the agent
	// and the sensor repo pointing at different commits. Commit/Tag above name
	// only the product repo, so without this there is no way to answer "which
	// sensor build shipped in this release" after the fact.
	Components []Component `json:"components,omitempty"`
	// Phases is the release's own EXECUTION ORDER: an ordered list of named
	// steps, each naming tickets in the order they should be done. It exists
	// because nothing else on the board could express one.
	//
	//   - `priority` is SEVERITY (how bad if nobody fixes it), not "when".
	//     #170 "TLS checks disabled" is high severity and deliberately last in
	//     the plan; sorting by priority gets the plan's order exactly wrong.
	//   - `rank` is the manual drag order inside a board column. It is shared
	//     by every release, and agents write `rank: <id>` when filing, so it
	//     carries no plan either.
	//
	// ABSENCE IS NOT AN ORDER: no `phases:` key means this release has no
	// recorded plan and renders grouped by feature, exactly as before phases
	// existed. It must never read as "one empty phase".
	//
	// Phases ORDER the scope; they never define it. Scope is the ticket's own
	// `releases:` field (the workflow rule), so a phase naming a ticket outside
	// it is reported as a warning and never silently admitted.
	Phases []Phase `json:"phases,omitempty"`
}

// Phase is one named step of a release's plan, holding ticket ids in the order
// they should be worked. Both orders are data: the phase list's order and the
// order inside each phase.
type Phase struct {
	Name    string   `json:"name"`
	Tickets []string `json:"tickets"`
}

// Caps on a release's phase block. Generous enough for a real plan (the round
// that prompted this had 3 phases over 8 tickets) and small enough that a
// corrupt or hostile file cannot turn one page render into a memory problem.
const (
	maxPhases       = 30
	maxPhaseTickets = 300
	maxPhaseNameLen = 80
)

// phaseTicketRe is what a phase may name. Deliberately the same shape as a
// ticket id on disk, so a typo is rejected at write time rather than rendering
// as a mystery row.
var phaseTicketRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,23}$`)

// validatePhases checks a phase list before it is written. It runs server-side,
// in the store, because the file is also hand-edited and the API is reachable
// directly — a check that lives only in the page is not a check.
func validatePhases(ps []Phase) error {
	if len(ps) > maxPhases {
		return fmt.Errorf("%w: %d phases (max %d)", ErrInvalid, len(ps), maxPhases)
	}
	seenName := map[string]bool{}
	seenTicket := map[string]string{} // ticket id -> the phase that already claimed it
	for i, p := range ps {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			return fmt.Errorf("%w: phase %d has no name", ErrInvalid, i+1)
		}
		if len(name) > maxPhaseNameLen {
			return fmt.Errorf("%w: phase name %q is longer than %d characters", ErrInvalid, name, maxPhaseNameLen)
		}
		// A newline would break the block out of its own key and silently
		// re-parse as something else on the next read.
		if strings.ContainsAny(name, "\n\r") {
			return fmt.Errorf("%w: phase name must be one line", ErrInvalid)
		}
		// `---` inside a name would END the frontmatter on the next read:
		// parseRelease splits the file on it, so every key after this point —
		// and the rest of the plan — would be lost into the notes.
		if strings.Contains(name, "---") {
			return fmt.Errorf("%w: phase name must not contain ---", ErrInvalid)
		}
		// A name the reader would unquote does not round-trip: it is written
		// raw and comes back one character shorter at each end.
		if unquote(name) != name {
			return fmt.Errorf("%w: phase name must not be wrapped in quotes", ErrInvalid)
		}
		if seenName[name] {
			return fmt.Errorf("%w: two phases named %q", ErrInvalid, name)
		}
		seenName[name] = true
		if len(p.Tickets) > maxPhaseTickets {
			return fmt.Errorf("%w: phase %q lists %d tickets (max %d)", ErrInvalid, name, len(p.Tickets), maxPhaseTickets)
		}
		for _, id := range p.Tickets {
			id = normalizeTicketRef(id)
			if !phaseTicketRe.MatchString(id) {
				return fmt.Errorf("%w: phase %q names %q, which is not a ticket id", ErrInvalid, name, id)
			}
			// One ticket in two phases makes "which comes first" unanswerable,
			// and makes per-phase progress double-count it.
			if other, dup := seenTicket[id]; dup {
				return fmt.Errorf("%w: ticket %s is in both %q and %q", ErrInvalid, id, other, name)
			}
			seenTicket[id] = name
		}
	}
	return nil
}

// normalizeTicketRef accepts what a human writes ("#164", " 164 ") and stores
// what the board uses ("164").
func normalizeTicketRef(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), "#")
}

// normalizePhases trims and normalizes in place-safe fashion, returning the
// canonical form that gets written. An empty list comes back nil, not an empty
// slice, so "no phases" has exactly one representation.
func normalizePhases(ps []Phase) []Phase {
	out := make([]Phase, 0, len(ps))
	for _, p := range ps {
		q := Phase{Name: strings.TrimSpace(p.Name)}
		for _, id := range p.Tickets {
			if id = normalizeTicketRef(id); id != "" {
				q.Tickets = append(q.Tickets, id)
			}
		}
		out = append(out, q)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Component is one repo's contribution to a release. Version is its tag (or
// branch/version string); Commit is the hash that tag resolved to at release
// time — recorded because a tag can be moved, while a hash cannot.
type Component struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

// String renders "name=version@commit", the on-disk form. Empty parts are
// omitted so "sensor=3.3.0.1" and "sensor=@eacf226" are both expressible.
func (c Component) String() string {
	out := c.Name
	if c.Version != "" {
		out += "=" + c.Version
	}
	if c.Commit != "" {
		out += "@" + c.Commit
	}
	return out
}

// parseComponent reads "name=version@commit" back. Anything unparseable is kept
// as a bare name rather than dropped — losing a record silently is worse than
// showing it oddly.
func parseComponent(s string) Component {
	s = strings.TrimSpace(s)
	if s == "" {
		return Component{}
	}
	var c Component
	if i := strings.LastIndex(s, "@"); i >= 0 {
		c.Commit = strings.TrimSpace(s[i+1:])
		s = s[:i]
	}
	if i := strings.Index(s, "="); i >= 0 {
		c.Version = strings.TrimSpace(s[i+1:])
		s = s[:i]
	}
	c.Name = strings.TrimSpace(s)
	return c
}

func (r Release) Key() string { return r.Product + "@" + r.Version }

// ReleaseView is a release joined with its member tickets, grouped by feature —
// what the Releases page renders.
type ReleaseView struct {
	Product string `json:"product"`
	Version string `json:"version"`
	Status  string `json:"status"`
	Date    string `json:"date"`
	Notes   string `json:"notes"`
	// Updated and Mtime answer "when was this record last worked on", which
	// Date does not — see Release.Updated for the absence rule. Empty Updated
	// means nobody has written this record since the field existed; the page
	// may fall back to Mtime, but must present it as the file fact it is.
	Updated  string `json:"updated"`
	Mtime    int64  `json:"mtime"`
	Commit   string `json:"commit"`
	Tag      string `json:"tag"`
	MergedTo string `json:"mergedTo"`
	Pushed   *bool  `json:"pushed"` // nil = unknown/unrecorded (see Release.Pushed)
	// Carried through from Release so the page can show which git version of
	// each repo shipped — the list view is the only place anyone looks.
	Components []Component      `json:"components,omitempty"`
	Features   []ReleaseFeature `json:"features"`
	// Phases is the same scope, grouped by the release's recorded plan instead
	// of by feature, and ONLY when the release records one. Empty = no plan
	// recorded; the page then renders Features exactly as it always has.
	//
	// Features stays populated either way, so a client that knows nothing about
	// phases (and the read-only mirror's consumers) keeps working unchanged.
	Phases []ReleasePhaseView `json:"phases,omitempty"`
	Done   int                `json:"done"`
	// Resolved counts in-scope tickets closed by a resolution column, per
	// resolution ("risk-accepted": 7). They are in Total and NOT in Done.
	// Absent/empty = none.
	Resolved map[string]int `json:"resolved,omitempty"`
	Total    int            `json:"total"`
	// Support travels with the release so the page renders the matrix from the
	// call it already makes. Fetching it per release would be one request per
	// row, on a page that exists to be skimmed.
	Support SupportMatrix `json:"support"`
}

type ReleaseFeature struct {
	Slug    string          `json:"slug"`
	Name    string          `json:"name"`
	Tickets []ReleaseTicket `json:"tickets"`
}

// ReleasePhaseView is one phase of the plan with its tickets resolved, plus the
// synthetic trailing group for in-scope tickets no phase lists.
type ReleasePhaseView struct {
	Name     string          `json:"name"`
	Tickets  []ReleaseTicket `json:"tickets"`
	Done     int             `json:"done"`
	Resolved map[string]int  `json:"resolved,omitempty"`
	Total    int             `json:"total"`
	// Unphased marks the synthetic group. It is NOT a phase anybody wrote: it
	// is how an in-scope ticket that the plan forgot stays visible instead of
	// disappearing from the page the moment a plan exists.
	Unphased bool `json:"unphased,omitempty"`
}

// Scope anomalies on a phase row. Both are EMPTY in the normal case, because a
// phase overwhelmingly names tickets that are in scope, and absence must mean
// "nothing unusual" rather than carrying a claim of its own.
const (
	// ScopeNotInScope: the phase names a ticket whose own `releases:` does not
	// include this release. Shown as a warning, never counted as scope, never
	// silently added — the field is the scope.
	ScopeNotInScope = "not-in-scope"
	// ScopeAmbiguous: the phase names an id that TWO in-scope tickets answer to,
	// from different features. A bare id is only unique within a feature, and
	// picking one of them would silently order the wrong ticket, so the row says
	// so instead.
	ScopeAmbiguous = "ambiguous"
)

type ReleaseTicket struct {
	// Resolution is set when this ticket is closed by a decision FOR THIS
	// release's line (see Column.Resolution); empty = open or delivered.
	Resolution string   `json:"resolution,omitempty"`
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Stage      string   `json:"stage"`
	Feature    string   `json:"feature"`
	Also       []string `json:"also"` // other release keys this ticket ships in
	// Priority is SEVERITY, carried so the page can show it as text. Empty
	// means the ticket records none, which is NOT "medium" — it sorts last and
	// renders as "—", because a ticket nobody has triaged must not read as one
	// somebody judged middling.
	Priority string `json:"priority"`
	Status   string `json:"status"`
	Gates    []Gate `json:"gates,omitempty"`
	// What the code reviewer has said about this ticket and nobody has dealt
	// with yet: the question asked before a build, which used to mean opening
	// every ticket in turn. Zero and "no reviews at all" are different states
	// and the page renders them differently — see FindingSet.
	OpenFindings int `json:"openFindings"`
	BlockingOpen int `json:"blockingOpen"`
	// FindingsUnknown: the sidecar exists and could not be read, so the two
	// counts above mean nothing for this row. Zero would read as "clean", and
	// a page that says "nothing blocks Done" because a file was unreadable is
	// the lie this field exists to prevent.
	FindingsUnknown bool `json:"findingsUnknown,omitempty"`
	// Scope is empty for an ordinary row and names the anomaly otherwise. See
	// ScopeNotInScope.
	Scope string `json:"scope,omitempty"`
	// Tags are carried verbatim so a row can show what a ticket IS, not only
	// how far along it is — today the origin capsule on a support case.
	//
	// Carried RAW rather than reduced to an "origin" here on purpose. The
	// vocabulary lives in tags.json, which is data a workspace edits, and the
	// store has no business deciding which tag is a display signal. The page
	// makes that call, where it is tested (frontend/lib/lines.js originOf).
	//
	// Absent means the ticket carries no tags, which is the whole truth about
	// a ticket's tags — unlike FindingsUnknown above, there is no third state
	// to confuse it with.
	Tags []string `json:"tags,omitempty"`
}

// priorityRank orders tickets by severity, worst first. An UNSET priority sorts
// last, behind "low": the board defaults new tickets to "medium", so an empty
// field means the file does not carry one at all, and guessing "medium" for it
// would invent a judgement nobody made.
//
// "critical" is accepted but not yet offered in the UI — the example board
// writes "critical" in prose for defects `high` under-states, so reading it
// here costs nothing and mis-sorting it would be a real error.
func priorityRank(p string) int {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	case "":
		return 5
	default:
		return 4 // an unrecognised value is still a value: ahead of "unset"
	}
}

// scopeKey identifies a ticket inside a release's scope. A bare id is unique
// only WITHIN a feature — five features on this board each hold a #01 — so
// anything that indexes the scope by id alone loses one of them.
func scopeKey(feature, id string) string { return feature + "\x00" + id }

// sortReleaseTickets orders a group by severity, then the manual rank, then id,
// then feature. Rank is carried separately because it is not part of the row the
// API returns, and it is keyed by scopeKey for the same reason.
func sortReleaseTickets(ts []ReleaseTicket, rank map[string]int) {
	sort.SliceStable(ts, func(i, j int) bool {
		a, b := ts[i], ts[j]
		if ra, rb := priorityRank(a.Priority), priorityRank(b.Priority); ra != rb {
			return ra < rb
		}
		if ra, rb := rank[scopeKey(a.Feature, a.ID)], rank[scopeKey(b.Feature, b.ID)]; ra != rb {
			return ra < rb
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Feature < b.Feature // two features can hold the same id
	})
}

func (s *Store) releasesDir(ws string) (string, error) {
	r, err := s.rootFor(ws)
	if err != nil {
		return "", err
	}
	return filepath.Join(r.Path, ".scratch", ".releases"), nil
}

// Releases returns all release metadata in the workspace, newest date first.
func (s *Store) Releases(ws string) ([]Release, error) {
	dir, err := s.releasesDir(ws)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []Release{}, nil // no dir yet = no releases
	}
	out := []Release{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		rel := parseRelease(data)
		// The file's own timestamp, for the 28 records that predate `updated:`.
		// A failed Info() leaves it zero, which the page reads as "no file date
		// either" — never as a date. parseRelease does not set this, so the
		// round-trip audit is untouched by it.
		if info, ierr := e.Info(); ierr == nil {
			rel.Mtime = info.ModTime().UnixNano()
		}
		out = append(out, rel)
	}
	sortReleases(out)
	return out, nil
}

// sortReleases orders the page newest-first, reading top to bottom as a
// timeline that runs from the future back through what has shipped:
//
//	not yet released   (the plan — next version at the top)
//	released           (newest date first)
//
// STATUS decides the two groups, not the presence of a date. A planned release
// has no date yet, and an empty date sorted last, which put the next version
// BELOW every version that had already shipped — the opposite of what the page
// is for. Deciding on status also keeps a plan carrying a provisional date in
// the past where it belongs, at the top.
//
// Within a group: date descending, then product (so one line's versions stay
// together), then version descending — never the string key, which would order
// 3.2.0.10 before 3.2.0.9.
func sortReleases(rs []Release) {
	sort.SliceStable(rs, func(i, j int) bool {
		a, b := rs[i], rs[j]
		if isPast(a.Status) != isPast(b.Status) {
			return isPast(b.Status) // open plans sit above everything shipped or retired
		}
		if a.Date != b.Date {
			return a.Date > b.Date
		}
		if a.Product != b.Product {
			return a.Product < b.Product
		}
		return compareVersions(a.Version, b.Version) > 0
	})
}

// compareVersions orders two version strings the way a human reads them:
// segment by segment, numerically where both segments are numbers. A plain
// string compare is wrong for exactly the versions this project ships —
// "3.2.0.10" sorts before "3.2.0.9" because "1" < "9".
//
// It deliberately does NOT interpret pre-release suffixes: "1.0.0-rc1" sorts
// after "1.0.0" because it has one more segment. Nothing here uses them, and a
// half-correct semver implementation would be worse than an obvious rule.
func compareVersions(a, b string) int {
	as, bs := versionSegments(a), versionSegments(b)
	for i := 0; i < len(as) || i < len(bs); i++ {
		if i >= len(as) {
			return -1 // a is a prefix of b, so b is the later version
		}
		if i >= len(bs) {
			return 1
		}
		x, y := as[i], bs[i]
		xn, xerr := strconv.Atoi(x)
		yn, yerr := strconv.Atoi(y)
		if xerr == nil && yerr == nil {
			if xn != yn {
				if xn < yn {
					return -1
				}
				return 1
			}
			continue
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// versionSegments splits on the separators a version string uses. versionRe
// already restricts them to "." , "_" and "-".
func versionSegments(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool {
		return r == '.' || r == '-' || r == '_'
	})
}

func (s *Store) releaseFile(ws, product, version string) (string, error) {
	dir, err := s.releasesDir(ws)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, product+"@"+version+".md"), nil
}

// touch records that a release was just written, and is the ONE place that
// decides so — both mutation paths call it immediately before writeRelease.
//
// It is deliberately NOT inside writeRelease. That function is the pure
// serializer, and the round-trip audit re-serializes every existing release
// file through it to prove the bytes and the values come back identical
// (TestAudit…, audit_port_test.go). A stamp in there would add an `updated:`
// key the original never had, so the audit would report value loss on all 31
// live records — breaking exactly the invariant it exists to check. Writing a
// file and recording that a person changed something are different claims.
func touch(r *Release) { r.Updated = now() }

// CreateRelease writes a new release. The product line must exist and the
// (product, version) pair must be unique in the workspace.
func (s *Store) CreateRelease(ws string, r Release) (Release, error) {
	if err := s.validateReleaseInput(ws, r); err != nil {
		return Release{}, err
	}
	if r.Status == StatusClosed {
		return Release{}, fmt.Errorf("%w: a new release has no tickets yet; create it planned, resolve its scope, then close it", ErrRefused)
	}
	path, err := s.releaseFile(ws, r.Product, r.Version)
	if err != nil {
		return Release{}, err
	}
	colMu.Lock()
	defer colMu.Unlock()
	if _, statErr := os.Stat(path); statErr == nil {
		return Release{}, fmt.Errorf("%w: release %s already exists", ErrInvalid, r.Key())
	}
	if derr := os.MkdirAll(filepath.Dir(path), 0o755); derr != nil {
		return Release{}, derr
	}
	r.Phases = normalizePhases(r.Phases)
	touch(&r)
	return r, writeRelease(path, r)
}

// checkClosable refuses status "closed" unless the release's scope, right now,
// justifies it. What justifies it depends on WHAT KIND OF LINE this is, because
// "closed" is the record of two different true things:
//
//	software line — it ENDED WITHOUT DELIVERING: every ticket was resolved by a
//	                decision and nothing shipped. Anything delivered means this
//	                was a release, so Done > 0 refuses.
//	cases line    — the PERIOD IS OVER: every case in it is finished, whether it
//	                was handled (Done) or dismissed by a decision (Resolved).
//	                Nothing is ever delivered UNDER a cases line — the product
//	                fixes a case leads to ship under their own line — so a month
//	                of handled cases is the normal end state, not a release.
//
// Without the second rule a support month could never be closed at all: its
// cases finish in the terminal column, so it failed both the Done > 0 test and
// the "every ticket resolved by a decision" test, and `planned` is the only
// status it could keep — a plan, for a month already past.
//
// Both kinds keep the two tests that mean the same thing either way: never
// close a period with nothing in it, and never close one with work still open.
// That second test is why this reads real state rather than trusting the kind.
//
// Read through ReleasesView so it uses exactly the numbers the page shows.
// Called BEFORE UpdateRelease takes colMu — the view takes it transiently via
// Columns, and productIsCases takes it too, so neither may run with it held
// (colMu is a plain sync.Mutex and is not reentrant).
func (s *Store) checkClosable(ws, product, version string) error {
	cases := s.productIsCases(ws, product)
	views, err := s.ReleasesView(ws)
	if err != nil {
		return err
	}
	for _, v := range views {
		if v.Product != product || v.Version != version {
			continue
		}
		resolved := 0
		for _, n := range v.Resolved {
			resolved += n
		}
		if v.Total == 0 {
			if cases {
				return fmt.Errorf("%w: cannot close %s@%s: no cases are recorded in it — closing a period says every case in it is finished", ErrRefused, product, version)
			}
			return fmt.Errorf("%w: cannot close %s@%s: it has no tickets — closed means every ticket was resolved by a decision", ErrRefused, product, version)
		}
		if cases {
			// Finished is finished: handled (Done) or dismissed by a decision
			// (Resolved). The two are disjoint and both counted inside Total.
			if open := v.Total - v.Done - resolved; open > 0 {
				return fmt.Errorf("%w: cannot close %s@%s: %d of %d case(s) are still open", ErrRefused, product, version, open, v.Total)
			}
			return nil
		}
		switch {
		case v.Done > 0:
			return fmt.Errorf("%w: cannot close %s@%s: %d ticket(s) were delivered — that is a release (status released), not a closed one", ErrRefused, product, version, v.Done)
		case resolved < v.Total:
			return fmt.Errorf("%w: cannot close %s@%s: %d of %d ticket(s) are still open", ErrRefused, product, version, v.Total-resolved, v.Total)
		}
		return nil
	}
	return fmt.Errorf("release %s@%s: %w", product, version, ErrNotFound)
}

// ReleasePatch is a set of optional field updates for a release (the PK — product
// and version — is fixed; to rename a version, delete and recreate).
type ReleasePatch struct {
	Components *[]Component
	Status     *string
	Date       *string
	Notes      *string
	Commit     *string
	Tag        *string
	MergedTo   *string
	Pushed     *bool
	// Phases replaces the whole plan. An empty (non-nil) list REMOVES it, which
	// is how "this release has no plan" is said deliberately; nil leaves what is
	// on disk alone.
	Phases *[]Phase
}

// UpdateRelease applies a patch to an existing release's mutable fields.
func (s *Store) UpdateRelease(ws, product, version string, p ReleasePatch) (Release, error) {
	path, err := s.releaseFile(ws, product, version)
	if err != nil {
		return Release{}, err
	}
	if p.Status != nil && *p.Status == StatusClosed {
		if cerr := s.checkClosable(ws, product, version); cerr != nil {
			return Release{}, cerr
		}
	}
	colMu.Lock()
	defer colMu.Unlock()
	data, rerr := os.ReadFile(path)
	if rerr != nil {
		return Release{}, fmt.Errorf("release %s: %w", product+"@"+version, ErrNotFound)
	}
	r := parseRelease(data)
	if p.Status != nil {
		if !validStatus(*p.Status) {
			return Release{}, fmt.Errorf("%w: status %q", ErrInvalid, *p.Status)
		}
		r.Status = *p.Status
	}
	if p.Date != nil {
		r.Date = *p.Date
	}
	if p.Notes != nil {
		r.Notes = *p.Notes
	}
	if p.Commit != nil {
		r.Commit = *p.Commit
	}
	if p.Tag != nil {
		r.Tag = *p.Tag
	}
	if p.MergedTo != nil {
		r.MergedTo = *p.MergedTo
	}
	if p.Pushed != nil {
		r.Pushed = p.Pushed
	}
	if p.Components != nil {
		r.Components = *p.Components
	}
	if p.Phases != nil {
		if verr := validatePhases(*p.Phases); verr != nil {
			return Release{}, verr
		}
		r.Phases = normalizePhases(*p.Phases)
	}
	touch(&r)
	return r, writeRelease(path, r)
}

// DeleteRelease removes a release and strips its key from any ticket that
// referenced it, so no dangling membership remains.
func (s *Store) DeleteRelease(ws, product, version string) error {
	path, err := s.releaseFile(ws, product, version)
	if err != nil {
		return err
	}
	colMu.Lock()
	if _, statErr := os.Stat(path); statErr != nil {
		colMu.Unlock()
		return fmt.Errorf("release %s: %w", product+"@"+version, ErrNotFound)
	}
	// The support matrix goes FIRST, under the same lock, and its failure stops
	// the delete. A sidecar that outlives its release is inherited by the next
	// release of that version — a file whose own product and version then match,
	// so it reads as verified with nothing to suggest the checks are years old.
	// Failing here leaves both files in place, which is recoverable; the other
	// order leaves the orphan behind and reports success.
	if supErr := s.removeSupportLocked(ws, product, version); supErr != nil {
		colMu.Unlock()
		return supErr
	}
	rmErr := os.Remove(path)
	colMu.Unlock()
	if rmErr != nil {
		return rmErr
	}
	return s.stripReleaseKey(ws, product+"@"+version)
}

func (s *Store) validateReleaseInput(ws string, r Release) error {
	if !s.validProduct(ws, r.Product) {
		return fmt.Errorf("%w: unknown product line %q", ErrInvalid, r.Product)
	}
	if !versionRe.MatchString(r.Version) {
		return fmt.Errorf("%w: version %q (use letters, digits, ., -, _)", ErrInvalid, r.Version)
	}
	if !validStatus(r.Status) {
		return fmt.Errorf("%w: status %q (planned|released|retired|closed)", ErrInvalid, r.Status)
	}
	return validatePhases(r.Phases)
}

// stripReleaseKey removes a release key from every ticket in the workspace.
func (s *Store) stripReleaseKey(ws, key string) error {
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
		for _, t := range tickets {
			if !contains(t.Releases, key) {
				continue
			}
			next := without(t.Releases, key)
			if _, uerr := s.Update(f.Slug, t.ID, "", Patch{Releases: &next}); uerr != nil {
				return uerr
			}
		}
	}
	return nil
}

// ReleasesView assembles every release with its member tickets grouped by feature.
func (s *Store) ReleasesView(ws string) ([]ReleaseView, error) {
	rels, err := s.Releases(ws)
	if err != nil {
		return nil, err
	}
	features, err := s.ListFeatures()
	if err != nil {
		return nil, err
	}
	// Release progress must use the WORKSPACE's own column semantics, not the hardcoded
	// TerminalStage: a workspace may define columns that mean "shipped, follow-up pending"
	// (see Column.DeliversFor). Falling back to the terminal stage alone made every release
	// report 0/N here, because all delivered tickets sit in a custom "migrate4x" column.
	//
	// The answer is PER PRODUCT LINE, so it cannot be precomputed once: a "migrate to 4.x"
	// column delivers for 3.x and not for 4.x, and the same ticket must count differently
	// in the two releases it belongs to.
	cols, cerr := s.Columns(ws)
	if cerr != nil {
		cols = nil
	}
	deliversFor := func(product, stage string) bool {
		if stage == TerminalStage {
			return true
		}
		for _, c := range cols {
			if c.ID == stage {
				return c.Terminal || c.DeliversFor(product)
			}
		}
		return false
	}
	// A resolution column closes a ticket without delivering it; reported apart
	// from Done (see Column.Resolution). Delivery wins if both could apply,
	// which validateColumns already makes impossible within one column.
	resolvesFor := func(product, stage string) string {
		if deliversFor(product, stage) {
			return ""
		}
		for _, c := range cols {
			if c.ID == stage {
				return c.ResolvesFor(product)
			}
		}
		return ""
	}

	title := map[string]string{}
	members := map[string][]Ticket{} // release key -> tickets
	for _, f := range features {
		if f.Workspace != ws {
			continue
		}
		title[f.Slug] = f.Title
		tickets, terr := s.ListTickets(f.Slug)
		if terr != nil {
			return nil, terr
		}
		for _, t := range tickets {
			for _, k := range t.Releases {
				members[k] = append(members[k], t)
			}
		}
	}

	views := make([]ReleaseView, 0, len(rels))
	for _, r := range rels {
		key := r.Key()
		byFeat := map[string][]ReleaseTicket{}
		order := []string{}
		rank := map[string]int{}              // scopeKey -> its board drag order
		inScope := map[string]ReleaseTicket{} // scopeKey -> the row, for the phase pass
		byID := map[string][]string{}         // bare id -> the scopeKeys answering to it
		done, total := 0, 0
		var resolved map[string]int // nil = none, so the JSON omits it
		for _, t := range members[key] {
			if _, ok := byFeat[t.Feature]; !ok {
				order = append(order, t.Feature)
			}
			row := ReleaseTicket{
				ID: t.ID, Title: t.Title, Stage: t.Stage, Feature: t.Feature,
				Also: without(t.Releases, key),
				// Priority is passed through verbatim, empty included. The page
				// needs to tell "nobody triaged this" from "medium", and the
				// store is where that distinction is preserved.
				Priority: t.Priority, Status: t.Status, Gates: t.Gates,
				// Copied, not aliased. NO CALLER CAN OBSERVE THE DIFFERENCE
				// TODAY — ListTickets re-reads from disk on every call, so
				// the ticket this row is built from dies with this loop. The
				// copy is here for the day something caches a view: a row
				// that shares the ticket's backing array would then let a
				// sort or an append reach back into it. One allocation per
				// row in scope, and deliberately NOT accompanied by a test,
				// because no honest test can fail without that cache.
				//
				// nil vs empty does not escape: the field is `omitempty`, so
				// a ticket with no tags omits the key either way and never
				// serializes as `null`. (commit-review 002073a, cfd0702)
				Tags:       append([]string(nil), t.Tags...),
				Resolution: resolvesFor(r.Product, t.Stage),
			}
			// One sidecar read per ticket IN SCOPE — not per ticket on the
			// board. "Is this release ready" is exactly the question these
			// numbers answer, so they are worth a stat per row here.
			if fs, err := s.Findings(t.Feature, t.ID); err != nil {
				// Reads fail safe here as everywhere else on this board: an
				// unreadable record is reported as unknown, never as zero.
				row.FindingsUnknown = true
			} else {
				for _, f := range fs.Findings {
					if f.Resolved() {
						continue
					}
					row.OpenFindings++
					if f.Blocking() {
						row.BlockingOpen++
					}
				}
			}
			byFeat[t.Feature] = append(byFeat[t.Feature], row)
			k := scopeKey(t.Feature, t.ID)
			rank[k] = t.Rank
			inScope[k] = row
			byID[t.ID] = append(byID[t.ID], k)
			total++
			if deliversFor(r.Product, t.Stage) {
				done++
			} else if res := resolvesFor(r.Product, t.Stage); res != "" {
				if resolved == nil {
					resolved = map[string]int{}
				}
				resolved[res]++
			}
		}
		sort.Strings(order)
		feats := make([]ReleaseFeature, 0, len(order))
		for _, slug := range order {
			ts := byFeat[slug]
			sortReleaseTickets(ts, rank)
			name := title[slug]
			if name == "" {
				name = slug
			}
			feats = append(feats, ReleaseFeature{Slug: slug, Name: name, Tickets: ts})
		}
		phases := phaseViews(r, inScope, byID, rank, func(stage string) bool {
			return deliversFor(r.Product, stage)
		}, func(stage string) string {
			return resolvesFor(r.Product, stage)
		})
		// A matrix that cannot be read must not fail the whole page — but it must
		// not read as "nobody has filled this in" either. Support() reports a bad
		// FILE as unrecorded-with-a-problem itself; an error here is something
		// else (the release vanished between the listing and the stat, say), so
		// the problem is carried explicitly rather than silently swallowed.
		sup, serr := s.Support(ws, r.Product, r.Version)
		if serr != nil {
			sup = SupportMatrix{Product: r.Product, Version: r.Version, Rows: []SupportRowView{},
				Problem: "the support matrix could not be read: " + serr.Error()}
		}
		views = append(views, ReleaseView{
			Product: r.Product, Version: r.Version, Status: r.Status, Date: r.Date, Notes: r.Notes,
			Updated: r.Updated, Mtime: r.Mtime,
			Commit: r.Commit, Tag: r.Tag, MergedTo: r.MergedTo, Pushed: r.Pushed,
			Components: r.Components,
			Features:   feats, Phases: phases, Done: done, Resolved: resolved, Total: total,
			Support: sup,
		})
	}
	return views, nil
}

// phaseViews groups a release's scope by its recorded plan.
//
// It returns nil when the release records no plan — NOT an empty slice and not
// one catch-all phase. "No plan recorded" and "a plan with nothing in it" are
// different statements, and the page renders the first as it always did.
//
// Three rules, each of which was a way to get this wrong:
//
//   - Scope is the ticket's `releases:` field. A phase ORDERS the scope; a phase
//     naming anything else is flagged ScopeNotInScope and counts towards
//     nothing. It is shown rather than dropped, because a plan referring to a
//     ticket that is not in the release is a real disagreement someone should
//     see, and silently admitting it would let the plan edit the scope.
//
//   - A flagged row carries NO title. Phases name bare ids, and a bare id is
//     unique only WITHIN a feature (five features here each hold a #01), so an
//     id is resolved against this release's scope and only when exactly one
//     ticket in it answers to that id. Two matches is ScopeAmbiguous, said out
//     loud; guessing which #01 was meant is the one thing worse than showing
//     none.
//
//   - Every in-scope ticket the plan forgot lands in a trailing "unphased"
//     group. The moment a release gains a plan, anything missing from it must
//     become MORE visible, not disappear. The leftovers are therefore computed
//     from the scope index, which is keyed by feature AND id — keying it by id
//     alone silently dropped one of two same-numbered tickets from the page
//     entirely.
func phaseViews(r Release, inScope map[string]ReleaseTicket, byID map[string][]string, rank map[string]int, delivers func(stage string) bool, resolves func(stage string) string) []ReleasePhaseView {
	if len(r.Phases) == 0 {
		return nil
	}
	placed := map[string]bool{}
	seenFlag := map[string]bool{} // a hand-edited file may list the same stray id twice
	out := make([]ReleasePhaseView, 0, len(r.Phases)+1)
	for _, ph := range r.Phases {
		view := ReleasePhaseView{Name: ph.Name, Tickets: []ReleaseTicket{}}
		for _, id := range ph.Tickets {
			keys := byID[id]
			if len(keys) != 1 {
				scope := ScopeNotInScope
				if len(keys) > 1 {
					scope = ScopeAmbiguous
				}
				if seenFlag[id] {
					continue
				}
				seenFlag[id] = true
				view.Tickets = append(view.Tickets, ReleaseTicket{ID: id, Scope: scope})
				continue
			}
			k := keys[0]
			if placed[k] {
				continue // validatePhases rejects this; a hand-edited file can still carry it
			}
			placed[k] = true
			view.Tickets = append(view.Tickets, inScope[k])
			view.Total++
			if delivers(inScope[k].Stage) {
				view.Done++
			} else if res := resolves(inScope[k].Stage); res != "" {
				view.Resolved = bump(view.Resolved, res)
			}
		}
		out = append(out, view)
	}
	// The order INSIDE a phase is the plan's own, deliberately left as written —
	// re-sorting it by severity would discard the very thing the phase records.
	// The leftovers have no plan to preserve, so they get the ordinary order.
	leftover := []ReleaseTicket{}
	for k, row := range inScope {
		if !placed[k] {
			leftover = append(leftover, row)
		}
	}
	if len(leftover) > 0 {
		sortReleaseTickets(leftover, rank)
		un := ReleasePhaseView{Name: "unphased", Tickets: leftover, Unphased: true, Total: len(leftover)}
		for _, row := range leftover {
			if delivers(row.Stage) {
				un.Done++
			} else if res := resolves(row.Stage); res != "" {
				un.Resolved = bump(un.Resolved, res)
			}
		}
		out = append(out, un)
	}
	return out
}

// bump increments a lazily created count map (nil stays nil until used, so an
// empty count is omitted from the JSON rather than sent as {}).
func bump(m map[string]int, k string) map[string]int {
	if m == nil {
		m = map[string]int{}
	}
	m[k]++
	return m
}

/* ---------- release file (de)serialization ---------- */

func writeRelease(path string, r Release) error {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "product: %s\n", r.Product)
	fmt.Fprintf(&b, "version: %s\n", r.Version)
	fmt.Fprintf(&b, "status: %s\n", r.Status)
	fmt.Fprintf(&b, "date: %s\n", r.Date)
	// Emitted only when recorded, and placed straight after the date it is so
	// easily confused with. Every release file written before this field
	// existed has no `updated:` key, so leaving it out keeps those files
	// byte-identical through a parse/serialize round trip — the invariant this
	// parser has been wrong about twice.
	if r.Updated != "" {
		fmt.Fprintf(&b, "updated: %s\n", r.Updated)
	}
	if r.Commit != "" {
		fmt.Fprintf(&b, "commit: %s\n", r.Commit)
	}
	if r.Tag != "" {
		fmt.Fprintf(&b, "tag: %s\n", r.Tag)
	}
	if r.MergedTo != "" {
		fmt.Fprintf(&b, "merged_to: %s\n", r.MergedTo)
	}
	// Only emit when recorded — absence is meaningful (unknown), and writing "pushed: false"
	// for an unrecorded release would fabricate a negative claim.
	if r.Pushed != nil {
		fmt.Fprintf(&b, "pushed: %t\n", *r.Pushed)
	}
	if len(r.Components) > 0 {
		parts := make([]string, 0, len(r.Components))
		for _, c := range r.Components {
			if c.Name != "" {
				parts = append(parts, c.String())
			}
		}
		if len(parts) > 0 {
			fmt.Fprintf(&b, "components: %s\n", renderList(parts))
		}
	}
	// Phases go LAST in the frontmatter, and are the only multi-line key: the
	// reader consumes the block until a line that is not one of its own, so
	// keeping it at the end means no other key can ever be swallowed by it.
	if len(r.Phases) > 0 {
		b.WriteString("phases:\n")
		for _, ph := range r.Phases {
			fmt.Fprintf(&b, "  - name: %s\n", ph.Name)
			fmt.Fprintf(&b, "    tickets: %s\n", renderList(ph.Tickets))
		}
	}
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimLeft(r.Notes, "\n"))
	if !strings.HasSuffix(b.String(), "\n") {
		b.WriteString("\n")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func parseRelease(data []byte) Release {
	r := Release{Status: StatusPlanned}
	// CRLF reads as LF, as it does for tickets and specs. A board checked out by
	// Git for Windows arrives with CRLF line endings by default; without this the
	// notes keep their \r and the next write mixes them with LF.
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if strings.HasPrefix(text, "---") {
		parts := strings.SplitN(text, "---", 3)
		if len(parts) == 3 {
			lines := strings.Split(parts[1], "\n")
			for i := 0; i < len(lines); i++ {
				line := lines[i]
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				val := strings.TrimSpace(v)
				switch strings.TrimSpace(k) {
				case "phases":
					// The one multi-line key. Consume the block that follows,
					// stopping at the first line that is not part of it, and
					// leave `i` on that line so it is still read as a key.
					//
					// A `phases:` with a value on the same line is not this
					// format; it is skipped rather than guessed at, because a
					// wrong guess would invent an order nobody wrote.
					if val != "" {
						continue
					}
					ph, next := parsePhaseBlock(lines, i+1)
					r.Phases = ph
					i = next - 1
				case "product":
					r.Product = unquote(val)
				case "version":
					r.Version = unquote(val)
				case "status":
					r.Status = unquote(val)
				case "date":
					r.Date = unquote(val)
				case "updated":
					r.Updated = unquote(val)
				case "commit":
					r.Commit = unquote(val)
				case "tag":
					r.Tag = unquote(val)
				case "merged_to":
					r.MergedTo = unquote(val)
				case "pushed":
					b := unquote(val) == "true"
					r.Pushed = &b
				case "components":
					for _, item := range parseList(unquote(val)) {
						if c := parseComponent(item); c.Name != "" {
							r.Components = append(r.Components, c)
						}
					}
				}
			}
			r.Notes = strings.TrimSpace(parts[2])
			return r
		}
	}
	r.Notes = strings.TrimSpace(text)
	return r
}

// parsePhaseBlock reads the indented list that follows a bare `phases:` key and
// returns it with the index of the first line that was NOT part of the block.
//
// The shape it accepts is the one writeRelease emits:
//
//	phases:
//	  - name: P1 correctness
//	    tickets: [165, 164, 166]
//
// It is deliberately forgiving about whitespace and strict about everything
// else. A `tickets:` line before any `- name:` is dropped rather than attached
// to an invented phase, and anything unrecognised ends the block — a release's
// other fields must survive a malformed plan, since the file is hand-edited.
func parsePhaseBlock(lines []string, start int) ([]Phase, int) {
	var out []Phase
	i := start
	for ; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue // a blank line inside the block is not a terminator
		}
		if item, ok := cut(t, "- "); ok {
			name := ""
			if k, v, found := strings.Cut(item, ":"); found && strings.TrimSpace(k) == "name" {
				name = unquote(strings.TrimSpace(v))
			} else {
				// `- P1 correctness` (no `name:`) is the obvious abbreviation and
				// means exactly one thing, so it is read rather than refused.
				name = unquote(item)
			}
			out = append(out, Phase{Name: name})
			continue
		}
		if k, v, found := strings.Cut(t, ":"); found && strings.TrimSpace(k) == "tickets" {
			if len(out) == 0 {
				continue // no phase to attach to; dropping beats fabricating one
			}
			for _, id := range parseList(unquote(strings.TrimSpace(v))) {
				if id = normalizeTicketRef(id); id != "" {
					out[len(out)-1].Tickets = append(out[len(out)-1].Tickets, id)
				}
			}
			continue
		}
		break // not ours — hand this line back to the frontmatter reader
	}
	return out, i
}

func contains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

func without(xs []string, v string) []string {
	out := []string{}
	for _, x := range xs {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}
