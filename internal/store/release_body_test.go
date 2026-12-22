package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A release body must carry a fenced code block through the round trip with its
// WHITESPACE INTACT.
//
// `network-routing-config` (added 2026-12-22) records each org's installer
// `config.txt` verbatim in its release notes, so that two releases can be
// diffed to see what routing changed. That file mixes tabs and spaces, and a
// diff is worthless if the store re-indents it. Nothing normalises a body
// today; this fails if anything starts to.
//
// The ONE transformation that is expected: the trailing newline at the very end
// of the document is trimmed. That is the document's own terminator, not part
// of any block, and a fence still closes without it.
func TestAReleaseBodyKeepsCodeBlockWhitespaceVerbatim(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, ".scratch")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "products.json"),
		[]byte(`{"products":[{"id":"network-routing-config","label":"n"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := New([]Root{{Name: "ws", Path: root}})

	// The real shape of config.txt: tab-indented, with the space-indented line
	// the build actually emits.
	cfg := "{\n\t\"itsversion\": \"1.0.0.0\",\n\t\"collectors\": [],\n" +
		"\t\"organizationid\": 36,\n\t\"agentid\": \"\",\n" +
		"    \"portals\": [\"https://mdr.example.com:443\"],\n" +
		"\t\"logservers\": [\"host.example.internal:5044\"],\n\t\"debug\": false\n}\n"
	notes := "## config.txt\n\n```json\n" + cfg + "```\n"

	if _, err := s.CreateRelease("ws", Release{
		Product: "network-routing-config", Version: "org36-2026-12-22",
		Status: "released", Notes: notes,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Releases("ws")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("releases = %d, want 1", len(got))
	}

	if want := strings.TrimRight(notes, "\n"); got[0].Notes != want {
		t.Errorf("the body changed beyond its final newline.\nwrote: %q\nread:  %q", want, got[0].Notes)
	}
	// Said plainly, because the assertion above would also pass if BOTH sides
	// lost their tabs through some shared helper.
	if n, w := strings.Count(got[0].Notes, "\t"), strings.Count(cfg, "\t"); n != w {
		t.Errorf("tabs: wrote %d, read back %d — a config diff would be noise", w, n)
	}
	if !strings.Contains(got[0].Notes, "\n    \"portals\"") {
		t.Error("the space-indented line was re-indented; two releases no longer diff cleanly")
	}
}
