// Per-workspace product lines — the user-editable set of independently-versioned
// products (e.g. agent-3.x, agent-4.x, logserver). A product line is half of a
// release's primary key (the other half is the version). Stored in
// <workspace-root>/.scratch/products.json; absent that file the list is empty and
// the Releases page prompts the user to create one.
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Product is one product line. ID is the stable key used in a release's PK and in
// ticket `releases:` entries; Label is the display name; Color tints its badge.
type Product struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Color string `json:"color,omitempty"`
	// Tags are the ticket tags that mean "this ticket belongs to this product
	// line". Needed because a ticket's line is not otherwise recorded: only 19
	// of 87 tickets carry a release key, while 108 carry a line tag like "3.x"
	// or "logserver". Making the mapping DATA rather than deriving it from
	// the id ("agent-3.x" -> "3.x") means a line can be renamed, or pick up a
	// second tag spelling, without a code change — and nothing is guessed.
	Tags []string `json:"tags,omitempty"`
	// Kind is WHAT THIS LINE IS, and it decides which questions the Releases
	// page asks of it. A software line ships versions, so it has a git commit,
	// component versions and a support matrix. A "cases" line (Customer Support
	// Cases) ships nothing: its versions are PERIODS, its scope is client
	// reports, and the product fixes those reports lead to live in their own
	// line and reference back.
	//
	// ABSENT MEANS "software" — the board's absence rule, never "unknown" and
	// never a third kind. Every product entry written before this field existed
	// has no `kind` and reads as software, which is what all of them are.
	//
	// It is validated rather than free text because the failure of a typo would
	// be the hardest kind to notice: "case" or "Cases" would read as software
	// and the page would simply go on asking a case line for a git tag, which
	// is the bug this field exists to remove.
	//
	// WHERE IT SHOWS (docs/agents/issue-tracker.md, "A new field must say where
	// it shows"): the RELEASE PAGE only. It selects which sections a release
	// renders, and how the line reads in the Product lines roll-up. Not the
	// card, the drawer, the task queue or Code review — it is a property of a
	// LINE rather than of a ticket, and it answers "which questions does this
	// line even have", which only that page asks.
	Kind string `json:"kind,omitempty"`
	// Perf is HOW THIS LINE IS MEASURED: the reference host and method a cost
	// run uses, and which metrics lead the summary. A performance number only
	// means something against a fixed reference — comparing a run on this
	// workstation with one on a client's laptop measures the laptop.
	//
	// ABSENT MEANS "no reference declared", which is NOT the same as "nothing is
	// comparable": with no reference, a record's comparability is `unknown`
	// rather than `not-comparable`, because we do not know what it would differ
	// from. See perf.go rule 6.
	//
	// WHERE IT SHOWS (docs/agents/issue-tracker.md, "A new field must say where
	// it shows"): the PERFORMANCE page only — as the series banner, and as the
	// test that decides whether a record joins the reference series. Not the
	// card, the drawer, the board or Code review: like Kind, it is a property of
	// a LINE, answering "what would a comparison here even mean".
	Perf *PerfLineSettings `json:"perf,omitempty"`
}

// PerfLineSettings is a product line's performance reference (see Product.Perf).
//
// It is a POINTER on Product so that "no reference declared" and "a reference
// with empty fields" cannot be confused — the zero struct would read as a
// declared reference naming nowhere.
type PerfLineSettings struct {
	// Host is the reference machine. It is the field comparability turns on,
	// because the host is what actually invalidates a comparison.
	Host string `json:"host,omitempty"`
	// Method is the load, phases and harness, as prose. A record whose method
	// differs is FLAGGED, not ejected from the series: diffing prose would turn
	// a reworded sentence into a false "not comparable". See PerfRecordView.
	Method string `json:"method,omitempty"`
	// Headline names the metrics that lead a one-line summary, in order. Without
	// it a record holding twenty metrics leaves the page to choose, and whichever
	// it chose would be arbitrary and would change when a metric was added.
	Headline []string `json:"headline,omitempty"`
}

// The product kinds. KindSoftware is what absence means and may also be written
// explicitly; absence and "software" are the same claim, not two.
const (
	KindSoftware = "software"
	KindCases    = "cases"
)

// IsCases reports whether this line records client cases rather than shipped
// software. It is the ONE place that test lives, so the release detail, the
// roll-up and checkClosable cannot drift apart about what a cases line is —
// the same reason isTerminalStage is a single predicate.
func (p Product) IsCases() bool { return p.Kind == KindCases }

// productIDRe allows dots so ids like "agent-3.x" are valid keys.
var productIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

func (s *Store) productsPath(ws string) (string, error) {
	r, err := s.rootFor(ws)
	if err != nil {
		return "", err
	}
	return filepath.Join(r.Path, ".scratch", "products.json"), nil
}

// Products returns the workspace's product lines (empty slice if none configured).
func (s *Store) Products(ws string) ([]Product, error) {
	path, err := s.productsPath(ws)
	if err != nil {
		return nil, err
	}
	colMu.Lock()
	defer colMu.Unlock()
	return readProducts(path), nil
}

func readProducts(path string) []Product {
	data, err := os.ReadFile(path)
	if err != nil {
		return []Product{}
	}
	var doc struct {
		Products []Product `json:"products"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.Products == nil {
		return []Product{}
	}
	return doc.Products
}

func validateProducts(ps []Product) error {
	seen := map[string]bool{}
	for _, p := range ps {
		if !productIDRe.MatchString(p.ID) {
			return fmt.Errorf("%w: product id %q (use a-z, 0-9, ., -, _)", ErrInvalid, p.ID)
		}
		if seen[p.ID] {
			return fmt.Errorf("%w: duplicate product id %q", ErrInvalid, p.ID)
		}
		seen[p.ID] = true
		if p.Label == "" {
			return fmt.Errorf("%w: product %q needs a label", ErrInvalid, p.ID)
		}
		if p.Kind != "" && p.Kind != KindSoftware && p.Kind != KindCases {
			return fmt.Errorf("%w: product %q kind %q (use %q or %q; absent means %q)",
				ErrInvalid, p.ID, p.Kind, KindSoftware, KindCases, KindSoftware)
		}
		// A declared reference that names nothing is worse than none: the page
		// would show a reference banner with nothing in it, and every record
		// would read as `not-comparable` against a host that does not exist.
		if p.Perf != nil {
			if strings.TrimSpace(p.Perf.Host) == "" && strings.TrimSpace(p.Perf.Method) == "" &&
				len(p.Perf.Headline) == 0 {
				return fmt.Errorf("%w: product %q declares `perf` with nothing in it — omit it to mean no reference",
					ErrInvalid, p.ID)
			}
			if len(p.Perf.Host) > maxPerfText || len(p.Perf.Method) > maxPerfText {
				return fmt.Errorf("%w: product %q perf host/method is longer than %d characters",
					ErrInvalid, p.ID, maxPerfText)
			}
			seenHeadline := map[string]bool{}
			for _, h := range p.Perf.Headline {
				h = strings.TrimSpace(h)
				if h == "" {
					return fmt.Errorf("%w: product %q has an empty headline metric name", ErrInvalid, p.ID)
				}
				if seenHeadline[strings.ToLower(h)] {
					return fmt.Errorf("%w: product %q lists headline metric %q twice", ErrInvalid, p.ID, h)
				}
				seenHeadline[strings.ToLower(h)] = true
			}
		}
	}
	return nil
}

func (s *Store) validProduct(ws, id string) bool {
	ps, err := s.Products(ws)
	if err != nil {
		return false
	}
	for _, p := range ps {
		if p.ID == id {
			return true
		}
	}
	return false
}

// productIsCases reports whether ws's line `id` records cases rather than
// shipped software.
//
// An unknown or unreadable line reads as SOFTWARE, which is the conservative
// answer: every caller uses this to RELAX a check that software must pass, so
// failing closed means a misconfiguration can never quietly admit something.
// validateReleaseInput already refuses a release on an unconfigured line.
//
// Takes colMu by way of Products, so it must be called with colMu NOT held —
// the mutex is a plain sync.Mutex and is not reentrant.
func (s *Store) productIsCases(ws, id string) bool {
	ps, err := s.Products(ws)
	if err != nil {
		return false
	}
	for _, p := range ps {
		if p.ID == id {
			return p.IsCases()
		}
	}
	return false
}

// SetProducts validates and stores the workspace's product-line list. Removing a
// line is allowed even if releases reference it (those releases simply lose their
// tint); it does not cascade-delete releases.
func (s *Store) SetProducts(ws string, ps []Product) ([]Product, error) {
	if err := validateProducts(ps); err != nil {
		return nil, err
	}
	path, err := s.productsPath(ws)
	if err != nil {
		return nil, err
	}
	colMu.Lock()
	defer colMu.Unlock()
	if derr := os.MkdirAll(filepath.Dir(path), 0o755); derr != nil {
		return nil, derr
	}
	doc, _ := json.MarshalIndent(map[string]any{"products": ps}, "", "  ")
	tmp := path + ".tmp"
	if werr := os.WriteFile(tmp, append(doc, '\n'), 0o644); werr != nil {
		return nil, werr
	}
	if rerr := os.Rename(tmp, path); rerr != nil {
		return nil, rerr
	}
	return ps, nil
}
