package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedFields(t *testing.T, root string, withRuleUsage bool) {
	t.Helper()
	dir := filepath.Join(root, ".scratch", ".fields", "lines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{
      "line": "linux-ebpf", "asOf": "2026-12-15", "indexPattern": "mdr-linux-*",
      "agentType": "forwarder", "ecsVersion": "9.6.0",
      "counts": {"fields": 1, "ecs": 1, "notEcs": 0, "readByRules": 1},
      "fields": [{"field": "event.code", "type": "long", "ecs": {"status": "ecs"},
                  "opsUse": {"rulesLinux": 24, "rulesWindows": 279}}]
    }`
	if err := os.WriteFile(filepath.Join(dir, "linux-ebpf.json"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	if !withRuleUsage {
		return
	}
	usage := `{"asOf": "2026-12-14", "source": {"rules": 312},
	           "byField": {"event.code": [{"id": "ffcc58e1", "title": "a rule title", "as": "match"}]}}`
	p := filepath.Join(root, ".scratch", ".fields", "ops-rule-usage.json")
	if err := os.WriteFile(p, []byte(usage), 0o644); err != nil {
		t.Fatal(err)
	}
}

func getJSON(t *testing.T, srv *httptest.Server, path string) (int, map[string]any) {
	t.Helper()
	resp, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("GET %s: body is not JSON: %v", path, err)
	}
	return resp.StatusCode, out
}

// A board with no field reference is the normal case, and it answers 200 — a 404
// would put the page in its error state and claim something is broken.
func TestGetFields_absentIs200AndNotPresent(t *testing.T) {
	srv, _ := newTestServer(t)

	code, body := getJSON(t, srv, "/api/fields?workspace=demo")
	if code != 200 || body["present"] != false {
		t.Fatalf("index: expected 200 present=false, got %d %v", code, body)
	}
	code, body = getJSON(t, srv, "/api/fields?workspace=demo&line=linux-ebpf")
	if code != 200 || body["present"] != false {
		t.Fatalf("line: expected 200 present=false, got %d %v", code, body)
	}
	if _, ok := body["fields"]; ok {
		t.Fatalf("an absent line must not carry a field list: %v", body)
	}
}

func TestGetFields_servesIndexAndLine(t *testing.T) {
	srv, root := newTestServer(t)
	seedFields(t, root, true)

	code, body := getJSON(t, srv, "/api/fields?workspace=demo")
	if code != 200 || body["present"] != true {
		t.Fatalf("index: %d %v", code, body)
	}
	lines, _ := body["lines"].([]any)
	if len(lines) != 1 {
		t.Fatalf("expected one line, got %v", body["lines"])
	}

	code, body = getJSON(t, srv, "/api/fields?workspace=demo&line=linux-ebpf")
	if code != 200 || body["present"] != true || body["agentType"] != "forwarder" {
		t.Fatalf("line: %d %v", code, body)
	}
	use, _ := body["ruleUse"].(map[string]any)
	if use["checked"] != true || use["local"] != true || use["rules"] != float64(312) {
		t.Fatalf("rule use should be checked and local here: %v", use)
	}
}

// The mirror gets the line files but NOT ops-rule-usage.json, so the same handler
// must answer "not checked" there — never a silent zero, and never a title.
func TestGetFields_withoutTheLocalFileThereAreNoTitles(t *testing.T) {
	srv, root := newTestServer(t)
	seedFields(t, root, false)

	resp, err := http.Get(srv.URL + "/api/fields?workspace=demo&line=linux-ebpf")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(raw), "a rule title") {
		t.Fatal("a rule title reached the response without the local-only file")
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	use, _ := body["ruleUse"].(map[string]any)
	if use["checked"] != false {
		t.Fatalf("rule use must read as NOT checked: %v", use)
	}
	if _, ok := use["byField"]; ok {
		t.Fatalf("unchecked rule use must carry no byField: %v", use)
	}
	// The per-field counts still arrive: they live in the line file, which the
	// mirror does get. This is what the mirror's page renders.
	if !strings.Contains(string(raw), `"rulesWindows":279`) {
		t.Fatalf("counts should survive on the mirror: %s", raw)
	}
}

// A crafted line name is a malformed request, not a missing record.
func TestGetFields_badLineNameIsRefused(t *testing.T) {
	srv, root := newTestServer(t)
	seedFields(t, root, false)

	for _, bad := range []string{"../../secret", "/etc/passwd", "Linux-EBPF", "a%20b"} {
		resp, err := http.Get(srv.URL + "/api/fields?workspace=demo&line=" + bad)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatalf("line %q should not be served, got 200", bad)
		}
	}
}
