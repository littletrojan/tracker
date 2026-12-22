package store

// Feature-level lifecycle. A feature is a .scratch/<slug>/ directory; its
// spec.md is both the PRD and the lifecycle record. The frontmatter carries the
// machine-read fields, the body carries the pitch, whatever analysis decided the
// question, and the ## Comments trace.
//
// The lifecycle answers "should this be built at all?", which the ticket stages
// deliberately do not: every ticket that exists is already committed work.
//
//	intake -> proposed -> accepted -> active -> shipped
//	                   \-> declined
//
// `intake` is where a synced customer report lands: it is raw input, not yet a
// proposal anybody has looked at. It is deliberately BEFORE proposed, because
// "somebody reported this" and "we think this is worth building" are different
// claims, and letting the sync write straight into proposed would put unreviewed
// customer text into the product decision pipeline.
//
// Only `intake`, `proposed`, `accepted` and `declined` are ever set by hand. `active` is
// written for you the moment a feature's first ticket is created (see Create),
// and `shipped` is a deliberate button-press once the tickets are all done.
// Deriving `active` on read instead would fight the user: dragging a card back
// from Active to Accepted would snap forward again on the next poll.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The feature lifecycle states (the Features board's columns).
var ValidFeatureStates = map[string]bool{
	"intake":   true,
	"proposed": true,
	"accepted": true,
	"active":   true,
	"shipped":  true,
	"declined": true,
}

// FeaturePatch is a set of optional feature field updates.
type FeaturePatch struct {
	State  *string
	Status *string
	Body   *string
}

// resolveState fills in the state for a spec that predates this field. A legacy
// feature that already has tickets is `active`; an empty directory is an idea
// nobody has committed to yet.
func resolveState(stored string, total int) string {
	if stored != "" {
		return stored
	}
	if total > 0 {
		return "active"
	}
	return "proposed"
}

// specPath returns the spec.md path for a feature directory.
func specPath(dir string) string { return filepath.Join(dir, "spec.md") }

// readFeature loads one feature from its directory. Missing spec.md is not an
// error — a feature that is only an issues/ dir still shows up on the board.
func (s *Store) readFeature(dir, slug, workspace string) (Feature, error) {
	tickets, err := s.listTicketsIn(dir, slug)
	if err != nil {
		return Feature{}, err
	}
	f := Feature{
		Slug:      slug,
		Workspace: workspace,
		Counts:    map[string]int{"todo": 0, "doing": 0, "review": 0, "done": 0},
		Total:     len(tickets),
	}
	for _, t := range tickets {
		f.Counts[t.Stage]++
	}

	data, err := os.ReadFile(specPath(dir))
	if err == nil {
		parseSpec(&f, data)
		f.Version = hashBytes(data)
		if info, err := os.Stat(specPath(dir)); err == nil {
			f.Mtime = info.ModTime().UnixNano()
		}
	}
	if f.Title == "" {
		f.Title = slug
	}
	if f.Status == "" {
		f.Status = "needs-triage"
	}
	f.State = resolveState(f.State, f.Total)
	return f, nil
}

// GetFeature returns one feature by slug, including its spec.md body.
func (s *Store) GetFeature(slug string) (Feature, error) {
	dir, workspace, err := s.resolveFeature(slug)
	if err != nil {
		return Feature{}, err
	}
	return s.readFeature(dir, slug, workspace)
}

// UpdateFeature applies a patch to a feature's spec.md. expectVersion must match
// the file's current content hash or ErrConflict is returned, exactly as for
// tickets — the human's GUI and Claude's terminal edit the same file.
func (s *Store) UpdateFeature(slug, expectVersion string, p FeaturePatch) (Feature, error) {
	dir, workspace, err := s.resolveFeature(slug)
	if err != nil {
		return Feature{}, err
	}
	path := specPath(dir)
	lock := s.lockFor(path)
	lock.Lock()
	defer lock.Unlock()

	f, err := s.readFeature(dir, slug, workspace)
	if err != nil {
		return Feature{}, err
	}
	// An absent spec.md has no version to check; anything else must match.
	if expectVersion != "" && f.Version != "" && f.Version != expectVersion {
		return Feature{}, ErrConflict
	}

	if p.State != nil {
		if !ValidFeatureStates[*p.State] {
			return Feature{}, fmt.Errorf("%w: state %q", ErrInvalid, *p.State)
		}
		f.State = *p.State
	}
	if p.Status != nil {
		if !ValidStatuses[*p.Status] {
			return Feature{}, fmt.Errorf("%w: status %q", ErrInvalid, *p.Status)
		}
		f.Status = *p.Status
	}
	if p.Body != nil {
		f.Body = *p.Body
	}
	f.Updated = now()

	return s.writeSpec(dir, slug, workspace, f)
}

// AppendFeatureComment adds a dated line under the spec's ## Comments heading.
func (s *Store) AppendFeatureComment(slug, who, text string) (Feature, error) {
	who, err := commentAuthor(who)
	if err != nil {
		return Feature{}, err
	}
	dir, workspace, err := s.resolveFeature(slug)
	if err != nil {
		return Feature{}, err
	}
	path := specPath(dir)
	lock := s.lockFor(path)
	lock.Lock()
	defer lock.Unlock()

	f, err := s.readFeature(dir, slug, workspace)
	if err != nil {
		return Feature{}, err
	}
	line := fmt.Sprintf("- %s %s: %s", now(), who, strings.TrimSpace(text))
	f.Body = appendComment(f.Body, line)
	f.Updated = now()
	return s.writeSpec(dir, slug, workspace, f)
}

// CreateFeature writes a new .scratch/<slug>/spec.md in the named workspace and
// returns it in the `proposed` state, with `who` as the proposer. It
// deliberately does NOT create issues/ — the absence of that directory is what
// marks an idea as not-yet-committed work.
func (s *Store) CreateFeature(workspace, title, pitch, who string) (Feature, error) {
	if title = strings.TrimSpace(title); title == "" {
		return Feature{}, fmt.Errorf("%w: title is required", ErrInvalid)
	}
	who, err := commentAuthor(who)
	if err != nil {
		return Feature{}, err
	}
	root := s.roots[0]
	if workspace != "" {
		found := false
		for _, r := range s.roots {
			if r.Name == workspace {
				root, found = r, true
				break
			}
		}
		if !found {
			return Feature{}, fmt.Errorf("%w: unknown workspace %q", ErrInvalid, workspace)
		}
	}

	slug := slugify(title)
	dir := filepath.Join(root.Path, ".scratch", slug)
	if _, err := os.Stat(dir); err == nil {
		return Feature{}, fmt.Errorf("%w: feature %q already exists", ErrInvalid, slug)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Feature{}, err
	}

	body := "# " + title + "\n\n"
	if p := strings.TrimSpace(pitch); p != "" {
		body += p + "\n"
	} else {
		body += "_One paragraph: what is the problem, and why might it be worth solving?_\n"
	}
	body += "\n## Decision\n\n_How did we decide whether to build this? Record it here before moving the card to Accepted or Declined._\n"
	body += "\n## Comments\n- " + now() + " " + who + ": proposed\n"

	f := Feature{
		Slug:      slug,
		Ref:       s.nextFeatureRef(),
		Title:     title,
		Workspace: root.Name,
		State:     "proposed",
		Status:    "needs-triage",
		Created:   now(),
		Updated:   now(),
		Body:      body,
		Counts:    map[string]int{"todo": 0, "doing": 0, "review": 0, "done": 0},
	}
	path := specPath(dir)
	lock := s.lockFor(path)
	lock.Lock()
	defer lock.Unlock()
	return s.writeSpec(dir, slug, root.Name, f)
}

// promoteToActive moves a feature to `active` once it has real work attached.
// Called after a ticket is created; a feature already active/shipped/declined is
// left alone, and so is a failure to write — this is a convenience, not a
// precondition of creating the ticket.
func (s *Store) promoteToActive(slug string) {
	dir, workspace, err := s.resolveFeature(slug)
	if err != nil {
		return
	}
	path := specPath(dir)
	lock := s.lockFor(path)
	lock.Lock()
	defer lock.Unlock()

	// `intake` counts too: splitting a synced customer report into tickets IS
	// the moment it becomes real work, and leaving it in intake would make the
	// column read as "untriaged" for something already being worked.
	f, err := s.readFeature(dir, slug, workspace)
	if err != nil || (f.State != "intake" && f.State != "proposed" && f.State != "accepted") {
		return
	}
	f.State = "active"
	f.Updated = now()
	_, _ = s.writeSpec(dir, slug, workspace, f)
}

// writeSpec serializes a feature's spec.md and atomically replaces the file,
// then returns the re-read feature (fresh version).
func (s *Store) writeSpec(dir, slug, workspace string, f Feature) (Feature, error) {
	path := specPath(dir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(serializeSpec(f)), 0o644); err != nil {
		return Feature{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return Feature{}, err
	}
	return s.readFeature(dir, slug, workspace)
}

// ---------- feature refs (the short handle: "F07") ----------
//
// A feature is addressed three ways and only one of them is safe to say in a
// sentence six months later: the slug is long and gets paraphrased, the title
// gets reworded, and the directory can be renamed. Ref is allocated once, stored
// in spec.md as `id:`, and never reused — so "F07" in a worknote, a commit
// message or a conversation still resolves.
//
// Numbering is global across every workspace, not per workspace: the whole point
// is that the handle alone is unambiguous, and a per-workspace counter would make
// F03 mean two different features.
//
// Note this does NOT make a ticket id globally unique — ticket ids are allocated
// per feature, so "#02" exists in several features. The unambiguous form of a
// ticket is "F07-02".

var featureRefRe = regexp.MustCompile(`^[Ff](\d+)$`)

// featureRefNum returns the numeric part of a ref, or 0 if it is not one.
func featureRefNum(ref string) int {
	m := featureRefRe.FindStringSubmatch(strings.TrimSpace(ref))
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return n
}

func formatFeatureRef(n int) string { return fmt.Sprintf("F%02d", n) }

// BackfillRefs assigns a ref to every feature that lacks one and returns what it
// assigned. Idempotent: a feature that already has a ref is never touched, so the
// handle survives re-runs, restores and hand-made feature directories.
//
// Oldest feature first (by created date, then slug), so the numbers run roughly
// in the order the work appeared instead of in directory order.
func (s *Store) BackfillRefs() ([]string, error) {
	features, err := s.ListFeatures()
	if err != nil {
		return nil, err
	}
	next := 0
	var missing []Feature
	for _, f := range features {
		if n := featureRefNum(f.Ref); n > 0 {
			if n > next {
				next = n
			}
			continue
		}
		missing = append(missing, f)
	}
	sort.Slice(missing, func(i, j int) bool {
		if missing[i].Created != missing[j].Created {
			return missing[i].Created < missing[j].Created
		}
		return missing[i].Slug < missing[j].Slug
	})

	var assigned []string
	for _, f := range missing {
		next++
		ref := formatFeatureRef(next)
		dir, err := s.resolveFeatureDir(f.Slug)
		if err != nil {
			return assigned, err
		}
		full, err := s.GetFeature(f.Slug)
		if err != nil {
			return assigned, err
		}
		full.Ref = ref
		path := specPath(dir)
		lock := s.lockFor(path)
		lock.Lock()
		_, werr := s.writeSpec(dir, f.Slug, f.Workspace, full)
		lock.Unlock()
		if werr != nil {
			return assigned, werr
		}
		assigned = append(assigned, ref+" "+f.Slug)
	}
	return assigned, nil
}

// nextFeatureRef allocates the next free ref across all workspaces.
func (s *Store) nextFeatureRef() string {
	features, err := s.ListFeatures()
	if err != nil {
		return ""
	}
	max := 0
	for _, f := range features {
		if n := featureRefNum(f.Ref); n > max {
			max = n
		}
	}
	return formatFeatureRef(max + 1)
}
