// Per-workspace tag registry: the vocabulary a ticket's tags may be drawn from.
//
// Tags started as free text and drifted, which is the whole reason this exists:
// the same concept ended up spelled several ways (`agent` 4 vs
// `app-linux-agent` 21; `sensor` 7 vs `probe` 9 vs `ebpf-sensor` 5;
// `ci-cd` 5 vs `cicd` 1). A filter for one spelling silently misses the others,
// so evidence that exists cannot be found — the failure this board is supposed
// to prevent.
//
// TWO KINDS OF ENTRY, because not every tag can be enumerated:
//
//	{"name": "verified:ci"}    exact match — a curated, human-chosen tag
//	{"prefix": "portal:"}      family — machine-written, unbounded values
//
// the external sync writes `portal:85`, `portal-ref:87`, `org-7`: one per issue and
// per customer org, so they can never be pre-registered individually. Registering
// the PREFIX keeps the sync working while still refusing a typo like `prtal:85`.
//
// ABSENT FILE MEANS UNRESTRICTED. A workspace with no tags.json behaves exactly
// as before, so enforcement is opt-in and no existing board breaks by upgrading.
// Enforcement begins the moment the file exists.
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Tag is one entry in the registry. Exactly one of Name or Prefix is set.
type Tag struct {
	Name   string `json:"name,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	// Description is where the convention lives — notably "what else to record".
	// A tag cannot carry a date or an environment, so `verified:poc` says to put
	// the distro / glibc / kernel / date in the ticket body. Writing that here
	// means the rule travels with the tag instead of living in someone's head.
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"`
	// Managed marks a family written by tooling rather than by hand, so the UI
	// can discourage editing it manually.
	Managed bool `json:"managed,omitempty"`
}

func (t Tag) Key() string {
	if t.Prefix != "" {
		return t.Prefix + "*"
	}
	return t.Name
}

var tagNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/+-]{0,63}$`)

var tagMu sync.Mutex

func (s *Store) tagsPath(ws string) (string, error) {
	r, err := s.rootFor(ws)
	if err != nil {
		return "", err
	}
	return filepath.Join(r.Path, ".scratch", "tags.json"), nil
}

// Tags returns the workspace's registry. A nil slice means "no registry" —
// which is NOT the same as an empty one: nil disables enforcement, empty forbids
// every tag. Callers must keep that distinction.
func (s *Store) Tags(ws string) ([]Tag, error) {
	path, err := s.tagsPath(ws)
	if err != nil {
		return nil, err
	}
	tagMu.Lock()
	defer tagMu.Unlock()
	return readTags(path), nil
}

func readTags(path string) []Tag {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil // absent = unrestricted
	}
	var doc struct {
		Tags []Tag `json:"tags"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		// A corrupt registry must not brick the board, and must not silently
		// start rejecting every tag either. Fall back to unrestricted.
		return nil
	}
	if doc.Tags == nil {
		return []Tag{}
	}
	return doc.Tags
}

func validateTags(ts []Tag) error {
	seen := map[string]bool{}
	for _, t := range ts {
		if (t.Name == "") == (t.Prefix == "") {
			return fmt.Errorf("%w: a tag needs exactly one of name or prefix (got name=%q prefix=%q)",
				ErrInvalid, t.Name, t.Prefix)
		}
		v := t.Name
		if t.Prefix != "" {
			v = t.Prefix
		}
		if !tagNameRe.MatchString(v) {
			return fmt.Errorf("%w: tag %q (use letters, digits, . _ : / + -)", ErrInvalid, v)
		}
		if seen[t.Key()] {
			return fmt.Errorf("%w: duplicate tag %q", ErrInvalid, t.Key())
		}
		seen[t.Key()] = true
	}
	return nil
}

// SetTags replaces the registry.
func (s *Store) SetTags(ws string, ts []Tag) ([]Tag, error) {
	if err := validateTags(ts); err != nil {
		return nil, err
	}
	path, err := s.tagsPath(ws)
	if err != nil {
		return nil, err
	}
	tagMu.Lock()
	defer tagMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	doc, err := json.MarshalIndent(map[string]any{"tags": ts}, "", "  ")
	if err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(doc, '\n'), 0o644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, err
	}
	return ts, nil
}

// tagAllowed reports whether one tag is in the registry.
func tagAllowed(registry []Tag, tag string) bool {
	for _, t := range registry {
		if t.Prefix != "" {
			if strings.HasPrefix(tag, t.Prefix) && len(tag) > len(t.Prefix) {
				return true
			}
			continue
		}
		if t.Name == tag {
			return true
		}
	}
	return false
}

// checkTicketTags rejects tags outside the registry. A nil registry (no
// tags.json) permits everything, so this is a no-op until a workspace opts in.
//
// The error names every offender and says how to fix it: a validation failure
// that only says "invalid" sends people guessing, and guessing is how `cicd`
// came to exist alongside `ci-cd`.
func (s *Store) checkTicketTags(ws string, tags []string) error {
	if ws == "" {
		return nil
	}
	registry, err := s.Tags(ws)
	if err != nil || registry == nil {
		return nil
	}
	var bad []string
	for _, tag := range tags {
		if tag = strings.TrimSpace(tag); tag == "" {
			continue
		}
		if !tagAllowed(registry, tag) {
			bad = append(bad, tag)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	known := make([]string, 0, len(registry))
	for _, t := range registry {
		known = append(known, t.Key())
	}
	sort.Strings(known)
	if len(known) > 12 {
		known = append(known[:12], "…")
	}
	return fmt.Errorf("%w: unregistered tag(s) %s — register them first (Manage tags), or use one of: %s",
		ErrInvalid, strings.Join(bad, ", "), strings.Join(known, ", "))
}
