package store

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// parse turns a ticket file's bytes into a Ticket. It understands our contract
// (YAML-ish frontmatter between --- fences) and tolerates the fallback of a bare
// "Status:" line near the top with no frontmatter.
func parse(data []byte) Ticket {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	var t Ticket
	t.Tags = []string{}
	t.BlockedBy = []string{}
	t.Releases = []string{}
	t.Gates = []Gate{}
	t.Rank = -1 // sentinel: "no rank in file" -> defaulted below

	if strings.HasPrefix(text, "---\n") {
		rest := text[len("---\n"):]
		end := strings.Index(rest, "\n---")
		if end >= 0 {
			front := rest[:end]
			body := rest[end+len("\n---"):]
			body = strings.TrimPrefix(body, "\n")
			body = strings.TrimLeft(body, "\n")
			applyFrontmatter(&t, front)
			t.Body = body
			defaultRank(&t)
			return t
		}
	}

	// Fallback: no frontmatter. Look for a bare "Status:" line near the top.
	for i, line := range strings.SplitN(text, "\n", 12) {
		if i > 12 {
			break
		}
		if v, ok := cut(line, "Status:"); ok {
			t.Status = strings.TrimSpace(v)
		}
	}
	t.Body = text
	defaultRank(&t)
	return t
}

// defaultRank gives rank-less tickets a stable default derived from their id, so
// existing files sort sensibly until first reordered.
func defaultRank(t *Ticket) {
	if t.Rank < 0 {
		t.Rank = idAsRank(t.ID)
	}
}

func applyFrontmatter(t *Ticket, front string) {
	for _, line := range strings.Split(front, "\n") {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = stripComment(strings.TrimSpace(val))
		switch strings.ToLower(key) {
		case "id":
			t.ID = unquote(val)
		case "title":
			t.Title = unquote(val)
		case "status":
			t.Status = unquote(val)
		case "stage":
			t.Stage = unquote(val)
		case "rank":
			if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
				t.Rank = n
			}
		case "priority":
			t.Priority = unquote(val)
		case "tags":
			t.Tags = parseList(val)
		case "blocked_by":
			t.BlockedBy = parseList(val)
		case "created":
			t.Created = unquote(val)
		case "updated":
			t.Updated = unquote(val)
		case "completed":
			t.Completed = unquote(val)
		case "releases":
			t.Releases = parseList(val)
		case "gates":
			t.Gates = parseGates(parseList(val))
		}
	}
}

// stripComment removes a trailing " # comment", but not inside a [list] or quotes.
// quoteIfComment wraps a value the comment stripper would otherwise cut short.
func quoteIfComment(v string) string {
	if !strings.Contains(v, " #") || strings.HasPrefix(v, `"`) || strings.HasPrefix(v, "'") {
		return v
	}
	// unquote() strips a surrounding pair and does NOT unescape, so a backslash
	// escape would survive into the title. Pick the quote character the value
	// does not already contain instead of escaping.
	if !strings.Contains(v, `"`) {
		return `"` + v + `"`
	}
	if !strings.Contains(v, "'") {
		return "'" + v + "'"
	}
	return v
}

func stripComment(v string) string {
	if strings.HasPrefix(v, "[") || strings.HasPrefix(v, `"`) || strings.HasPrefix(v, "'") {
		return v
	}
	if i := strings.Index(v, " #"); i >= 0 {
		return strings.TrimSpace(v[:i])
	}
	return v
}

func unquote(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

// parseList parses "[a, b, c]" (or "[]") into a slice, trimming and dropping empties.
func parseList(v string) []string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "[")
	v = strings.TrimSuffix(v, "]")
	out := []string{}
	for _, p := range strings.Split(v, ",") {
		p = unquote(strings.TrimSpace(p))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cut(line, prefix string) (string, bool) {
	if strings.HasPrefix(strings.TrimSpace(line), prefix) {
		return strings.TrimPrefix(strings.TrimSpace(line), prefix), true
	}
	return "", false
}

// serialize renders a Ticket back to the on-disk format with a fixed field order.
func serialize(t Ticket) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %s\n", t.ID)
	// Quote a title containing " #", or the frontmatter reader treats the rest as
	// a YAML comment and silently truncates it. Two titles have already been lost
	// that way — #59 became "install.sh", and a test-matrix ticket ended at
	// "...and the" where " #55" began. stripComment short-circuits on a leading
	// quote, so quoting is what makes the round trip safe.
	fmt.Fprintf(&b, "title: %s\n", quoteIfComment(t.Title))
	fmt.Fprintf(&b, "status: %s\n", t.Status)
	fmt.Fprintf(&b, "stage: %s\n", t.Stage)
	fmt.Fprintf(&b, "rank: %d\n", t.Rank)
	fmt.Fprintf(&b, "priority: %s\n", t.Priority)
	fmt.Fprintf(&b, "tags: %s\n", renderList(t.Tags))
	fmt.Fprintf(&b, "blocked_by: %s\n", renderList(t.BlockedBy))
	fmt.Fprintf(&b, "created: %s\n", t.Created)
	fmt.Fprintf(&b, "updated: %s\n", t.Updated)
	if t.Completed != "" {
		fmt.Fprintf(&b, "completed: %s\n", t.Completed)
	}
	if len(t.Releases) > 0 {
		fmt.Fprintf(&b, "releases: %s\n", renderList(t.Releases))
	}
	// Only written when a gate is actually in play. A gate at n/a is absent, so
	// a ticket nobody has gated keeps the exact frontmatter it has today.
	if len(t.Gates) > 0 {
		fmt.Fprintf(&b, "gates: %s\n", renderGates(t.Gates))
	}
	b.WriteString("---\n\n")
	body := strings.TrimLeft(t.Body, "\n")
	b.WriteString(body)
	if !strings.HasSuffix(body, "\n") {
		b.WriteString("\n")
	}
	return b.String()
}

func renderList(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	return "[" + strings.Join(items, ", ") + "]"
}

var commentsHeading = regexp.MustCompile(`(?m)^##\s+Comments\s*$`)

// appendComment inserts a line at the end of the ## Comments section, creating
// the section if the body lacks one.
func appendComment(body, line string) string {
	body = strings.TrimRight(body, "\n")
	if commentsHeading.MatchString(body) {
		return body + "\n" + line + "\n"
	}
	return body + "\n\n## Comments\n" + line + "\n"
}

// parseSpec fills a Feature's lifecycle fields and body from a spec.md. The
// frontmatter is optional: a legacy spec (plain markdown, no fences) parses as a
// body with no state, which resolveState then fills in.
//
// The title is deliberately NOT a frontmatter field — it stays derived from the
// body's first `# ` heading, so there is only one place to edit it.
func parseSpec(f *Feature, data []byte) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")

	if strings.HasPrefix(text, "---\n") {
		rest := text[len("---\n"):]
		if end := strings.Index(rest, "\n---"); end >= 0 {
			applySpecFrontmatter(f, rest[:end])
			body := rest[end+len("\n---"):]
			text = strings.TrimLeft(strings.TrimPrefix(body, "\n"), "\n")
		}
	}
	f.Body = text
	if m := firstHeading.FindStringSubmatch(text); m != nil {
		f.Title = strings.TrimSpace(m[1])
	}
}

func applySpecFrontmatter(f *Feature, front string) {
	for _, line := range strings.Split(front, "\n") {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val = unquote(stripComment(strings.TrimSpace(val)))
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "id", "ref":
			f.Ref = val
		case "state":
			f.State = val
		case "status":
			f.Status = val
		case "created":
			f.Created = val
		case "updated":
			f.Updated = val
		}
	}
}

// serializeSpec renders a Feature back to spec.md: lifecycle frontmatter, then
// the untouched markdown body.
func serializeSpec(f Feature) string {
	var b strings.Builder
	b.WriteString("---\n")
	// `id` leads the frontmatter, matching a ticket file, so the handle is the
	// first thing visible when the spec is opened in an editor or a diff.
	if f.Ref != "" {
		fmt.Fprintf(&b, "id: %s\n", f.Ref)
	}
	fmt.Fprintf(&b, "state: %s\n", f.State)
	fmt.Fprintf(&b, "status: %s\n", f.Status)
	if f.Created != "" {
		fmt.Fprintf(&b, "created: %s\n", f.Created)
	}
	// Omitted when unknown, like `created`. A bare `updated:` is not a date, it
	// is a claim that we lost one — and it appeared in six specs the moment the
	// ref backfill rewrote files that had never carried the field.
	if f.Updated != "" {
		fmt.Fprintf(&b, "updated: %s\n", f.Updated)
	}
	b.WriteString("---\n\n")
	body := strings.TrimLeft(f.Body, "\n")
	b.WriteString(body)
	if !strings.HasSuffix(body, "\n") {
		b.WriteString("\n")
	}
	return b.String()
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(title string) string {
	s := strings.ToLower(title)
	s = nonSlug.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 50 {
		s = strings.Trim(s[:50], "-")
	}
	if s == "" {
		s = "ticket"
	}
	return s
}

// normID normalizes an id for comparison ("1" == "01" == "001").
func normID(id string) string {
	id = strings.TrimLeft(strings.TrimSpace(id), "0")
	if id == "" {
		return "0"
	}
	return id
}
