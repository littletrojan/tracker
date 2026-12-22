package store

// RecordReview is the receiving end for an automated code reviewer: it takes a
// verdict for one ticket, sets that ticket's code-review gate, and attaches the
// findings as a single comment.
//
// It is ONE write under the file lock. Setting the gate and appending the
// comment as two separate operations would leave a window where the gate says
// "pass" and the findings that justify it are not there yet — and a malformed
// second half would strand a half-recorded review on disk.
//
// The reviewer agent itself and the git post-commit hook are out of scope; this
// is only the endpoint they talk to.

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// shaRe guards the one request field that reaches the filesystem: rv.SHA names
// the attached report. safeAttachmentName already refuses traversal, but every
// other field in this payload is validated and this one was not — and it is the
// one that becomes a filename. Found by the reviewer, on the commit that added it.
var shaRe = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

// maxReportBytes bounds the attached report. The findings are already capped, so
// this is a backstop against a pathological payload rather than an expected limit.
const maxReportBytes = 1 << 20 // 1 MiB

// Review is one reviewer's verdict on one ticket.
type Review struct {
	SHA      string          `json:"sha"`     // the commit reviewed; names the attached report
	Verdict  string          `json:"verdict"` // pass | fail
	By       string          `json:"by"`      // agent (default) | tool | human
	Findings []ReviewFinding `json:"findings"`
}

// ReviewFinding is a single issue the reviewer raised.
type ReviewFinding struct {
	Severity   string  `json:"severity"` // info | low | medium | high | critical
	File       string  `json:"file"`
	Line       int     `json:"line"`
	Issue      string  `json:"issue"`
	Suggestion string  `json:"suggestion"`
	Confidence float64 `json:"confidence"` // 0..1
}

var validSeverity = map[string]bool{
	"info": true, "low": true, "medium": true, "high": true, "critical": true,
}

// Bounds on untrusted input. This endpoint writes to a file that is the record
// of the work, so a reviewer that malfunctions must not be able to bloat or
// corrupt a ticket.
const (
	maxFindings      = 50
	maxFindingText   = 500
	maxFindingPath   = 200
	renderedFindings = 20 // the rest are counted, not spelled out
)

// shortSHA keeps attachment names readable without losing uniqueness in practice.
func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// validateReview rejects the whole payload or none of it. Called before anything
// is written.
func (rv *Review) validate() error {
	if rv.Verdict != "pass" && rv.Verdict != "fail" {
		return fmt.Errorf("%w: verdict %q (want pass or fail)", ErrInvalid, rv.Verdict)
	}
	if rv.By == "" {
		rv.By = "agent"
	}
	if !ValidGateBy[rv.By] || rv.By == "" {
		return fmt.Errorf("%w: by %q (want human, agent or tool)", ErrInvalid, rv.By)
	}
	if rv.SHA != "" && !shaRe.MatchString(rv.SHA) {
		return fmt.Errorf("%w: sha %q (want 7–64 hex characters)", ErrInvalid, rv.SHA)
	}
	if len(rv.Findings) > maxFindings {
		return fmt.Errorf("%w: %d findings (max %d)", ErrInvalid, len(rv.Findings), maxFindings)
	}
	for i, f := range rv.Findings {
		if !validSeverity[f.Severity] {
			return fmt.Errorf("%w: finding %d severity %q (want info, low, medium, high or critical)",
				ErrInvalid, i+1, f.Severity)
		}
		if strings.TrimSpace(f.Issue) == "" {
			return fmt.Errorf("%w: finding %d has no issue text", ErrInvalid, i+1)
		}
		if f.Line < 0 {
			return fmt.Errorf("%w: finding %d line %d is negative", ErrInvalid, i+1, f.Line)
		}
		if f.Confidence < 0 || f.Confidence > 1 {
			return fmt.Errorf("%w: finding %d confidence %v (want 0..1)", ErrInvalid, i+1, f.Confidence)
		}
	}
	return nil
}

// renderReview builds the comment text.
//
// IT MUST BE A SINGLE LINE. parseComments keeps only lines beginning with "- ",
// so a continuation line would vanish from the rendered view — and worse, a
// later body edit round-trips through bodyWithoutComments/joinBody, which would
// drop it from the file for good. Long is fine; the renderer wraps it. Multi-line
// is data loss.
func renderReviewSummary(rv Review, href string) string {
	var b strings.Builder
	if rv.Verdict == "pass" {
		b.WriteString("**Code review: PASS.**")
	} else {
		b.WriteString("**Code review: FAIL.**")
	}
	if len(rv.Findings) == 0 {
		b.WriteString(" No findings.")
	} else {
		counts := map[string]int{}
		for _, f := range rv.Findings {
			counts[f.Severity]++
		}
		parts := []string{}
		for _, sev := range []string{"critical", "high", "medium", "low", "info"} {
			if counts[sev] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", counts[sev], sev))
			}
		}
		fmt.Fprintf(&b, " %d finding(s) — %s.", len(rv.Findings), strings.Join(parts, ", "))
	}
	if href != "" {
		fmt.Fprintf(&b, " [Full report](%s)", href)
	}
	return strings.ReplaceAll(strings.ReplaceAll(b.String(), "\r", " "), "\n", " ")
}

func renderReview(rv Review) string {
	var b strings.Builder
	if rv.Verdict == "pass" {
		b.WriteString("**Code review: PASS.**")
	} else {
		b.WriteString("**Code review: FAIL.**")
	}
	if len(rv.Findings) == 0 {
		b.WriteString(" No findings.")
		return b.String()
	}
	fmt.Fprintf(&b, " %d finding(s).", len(rv.Findings))

	shown := rv.Findings
	if len(shown) > renderedFindings {
		shown = shown[:renderedFindings]
	}
	for _, f := range shown {
		b.WriteString(" · **" + f.Severity + "**")
		if f.File != "" {
			loc := clip(f.File, maxFindingPath)
			if f.Line > 0 {
				loc = fmt.Sprintf("%s:%d", loc, f.Line)
			}
			b.WriteString(" `" + loc + "`")
		}
		b.WriteString(" " + clip(f.Issue, maxFindingText))
		if s := clip(f.Suggestion, maxFindingText); s != "" {
			b.WriteString(" — _" + s + "_")
		}
		if f.Confidence > 0 {
			fmt.Fprintf(&b, " (confidence %.2f)", f.Confidence)
		}
	}
	if len(rv.Findings) > len(shown) {
		fmt.Fprintf(&b, " · …and %d more.", len(rv.Findings)-len(shown))
	}
	// Belt and braces: a newline smuggled in through any field would split the
	// comment and lose everything after it.
	return strings.ReplaceAll(strings.ReplaceAll(b.String(), "\r", " "), "\n", " ")
}

// renderReviewReport is the FULL report, as markdown, attached to the ticket.
//
// The comment itself has to be a single line — parseComments drops continuation
// lines and a later body edit makes that loss permanent — which is far too
// little room for findings carrying a file, a line, an explanation and a
// suggestion each. So the comment stays a one-line summary that LINKS here, and
// the detail lives in an attachment under .scratch/, which means it is backed up
// with the board and reaches the read-only mirror like any other ticket data.
func renderReviewReport(rv Review, sha, gate string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Code review — `%s`\n\n", sha[:min(12, len(sha))])
	fmt.Fprintf(&b, "**Verdict: %s.** Gate set to **%s** by `%s` on %s.\n\n",
		strings.ToUpper(rv.Verdict), gate, rv.By, now())

	if len(rv.Findings) == 0 {
		b.WriteString("No findings.\n")
		return b.String()
	}

	counts := map[string]int{}
	for _, f := range rv.Findings {
		counts[f.Severity]++
	}
	b.WriteString("| severity | count |\n|---|---|\n")
	for _, sev := range []string{"critical", "high", "medium", "low", "info"} {
		if counts[sev] > 0 {
			fmt.Fprintf(&b, "| %s | %d |\n", sev, counts[sev])
		}
	}
	b.WriteString("\n## Findings\n\n")

	for i, f := range rv.Findings {
		loc := f.File
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		fmt.Fprintf(&b, "### %d. %s — `%s`\n\n", i+1, strings.ToUpper(f.Severity), loc)
		fmt.Fprintf(&b, "%s\n\n", clip(f.Issue, maxFindingText))
		if s := clip(f.Suggestion, maxFindingText); s != "" {
			fmt.Fprintf(&b, "**Suggested.** %s\n\n", s)
		}
		if f.Confidence > 0 {
			fmt.Fprintf(&b, "_Confidence %.2f._\n\n", f.Confidence)
		}
	}

	b.WriteString("---\n\n")
	b.WriteString("A gate fails only on a high-confidence critical or major finding. " +
		"Lower-confidence findings are recorded here and never block a ticket.\n")
	return b.String()
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// RecordReview validates the whole payload, then sets the code-review gate and
// appends the findings comment in a SINGLE write under the file lock.
func (s *Store) RecordReview(slug, id string, rv Review) (Ticket, error) {
	if err := rv.validate(); err != nil {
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

	// No expectVersion: a reviewer posts asynchronously and has no token to
	// echo. This touches one gate and appends one comment — neither races with
	// a human editing other fields, which is the same reasoning AppendComment
	// already relies on.
	// The report is written BEFORE the ticket, so the comment can never link to
	// an attachment that does not exist. The reverse order would leave a dead
	// link on a real ticket whenever the attachment write failed.
	//
	// Idempotent by name: re-running the same sha overwrites its report rather
	// than accumulating copies, which is what makes `retry` safe.
	href := ""
	name := fmt.Sprintf("review-%s.md", id+"-"+shortSHA(rv.SHA))
	if rv.SHA != "" {
		report := renderReviewReport(rv, rv.SHA, rv.Verdict)
		if _, err := s.SaveAttachment(slug, id, name, strings.NewReader(report), maxReportBytes); err != nil {
			return Ticket{}, fmt.Errorf("attaching the review report: %w", err)
		}
		href = fmt.Sprintf("/api/features/%s/tickets/%s/attachments/%s", slug, id, name)
	}

	// The findings also go into the ticket's own sidecar, BEFORE the ticket is
	// written — the same ordering as the attachment, and for the same reason: a
	// gate must never point at findings that were not recorded. Two reviews of
	// the same sha replace each other there; see addReviewLocked.
	//
	// A review with no sha is still recorded, as one shaless row that the next
	// shaless review replaces. There is nothing to tell two of them apart with,
	// and inventing an identity would be worse than collapsing them.
	sidecar, err := s.findingsPath(slug, id)
	if err != nil {
		return Ticket{}, err
	}
	fs, err := readFindings(sidecar, id)
	if err != nil {
		return Ticket{}, err
	}
	fs = addReviewLocked(fs, rv, now())
	if err := writeFindingsLocked(sidecar, fs); err != nil {
		return Ticket{}, fmt.Errorf("recording the findings: %w", err)
	}

	// THE GATE IS DERIVED, not copied from this verdict. A passing review of a
	// small follow-up commit used to overwrite a failing review of the main
	// work — example #158 read PASS with six findings still open. Derived
	// from the open findings across every review of the ticket, it cannot.
	t.Gates = upsertGate(t.Gates, Gate{
		Name:  "code-review",
		State: derivedOrVerdict(fs, rv.Verdict),
		By:    rv.By,
		At:    now(),
	})
	t.Body = appendComment(t.Body, "- "+now()+" "+rv.By+": "+renderReviewSummary(rv, href))
	t.Updated = now()

	return s.write(slug, path, t)
}

// derivedOrVerdict prefers the state computed from the recorded findings, and
// falls back to the verdict as posted when there is nothing to derive from
// (which cannot normally happen here — the review was just added).
func derivedOrVerdict(fs FindingSet, verdict string) string {
	if d := fs.DerivedGate(); d != "" {
		return d
	}
	return verdict
}
