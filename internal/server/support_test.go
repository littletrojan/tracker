package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tracker/internal/store"
)

// supportServer is the demo workspace plus one product line and two releases:
// 3.3.0.5 released, 3.3.0.6 planned.
func supportServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	srv, root := newTestServer(t)
	if resp, body := do(t, "PUT", srv.URL+"/api/products?workspace=demo", map[string]any{
		"products": []map[string]string{{"id": "agent-3.x", "label": "agent-3.x"}},
	}); resp.StatusCode != 200 {
		t.Fatalf("seed products: %d %s", resp.StatusCode, body)
	}
	for _, r := range []map[string]any{
		{"product": "agent-3.x", "version": "3.3.0.5", "status": "released", "date": "2026-10-22"},
		{"product": "agent-3.x", "version": "3.3.0.6", "status": "planned"},
	} {
		if resp, body := do(t, "POST", srv.URL+"/api/releases?workspace=demo", r); resp.StatusCode != 201 {
			t.Fatalf("seed release %v: %d %s", r, resp.StatusCode, body)
		}
	}
	return srv, root
}

func supportURL(srv *httptest.Server, version string) string {
	return srv.URL + "/api/releases/support?workspace=demo&product=agent-3.x&version=" + version
}

func putRows(t *testing.T, srv *httptest.Server, version string, rows []map[string]any) (*http.Response, []byte) {
	t.Helper()
	return do(t, "PUT", supportURL(srv, version), map[string]any{"rows": rows})
}

func oneGoodRow() []map[string]any {
	return []map[string]any{{
		"dimension": "systemd",
		"claim":     ">= 219",
		"note":      "EL7 floor",
		"verified": []map[string]any{{
			"date": "2026-11-11", "path": "collector",
			"target": "CentOS 7.9, systemd 219", "evidence": "example #144",
		}},
	}}
}

// A known release with no matrix and an unknown release are DIFFERENT answers.
// Conflating them would make a mistyped version read as an untested release.
func TestSupportGetDistinguishesNoMatrixFromNoRelease(t *testing.T) {
	srv, _ := supportServer(t)

	resp, body := do(t, "GET", supportURL(srv, "3.3.0.6"), nil)
	if resp.StatusCode != 200 {
		t.Fatalf("known release with no matrix: %d %s", resp.StatusCode, body)
	}
	var m store.SupportMatrix
	json.Unmarshal(body, &m)
	if m.Recorded || len(m.Rows) != 0 {
		t.Fatalf("want recorded=false and no rows, got %+v", m)
	}

	if resp, body = do(t, "GET", supportURL(srv, "9.9.9.9"), nil); resp.StatusCode != 404 {
		t.Fatalf("unknown release: %d %s, want 404", resp.StatusCode, body)
	}
	if resp, body = do(t, "GET",
		srv.URL+"/api/releases/support?workspace=nope&product=agent-3.x&version=3.3.0.6", nil); resp.StatusCode != 404 {
		t.Fatalf("unknown workspace: %d %s, want 404", resp.StatusCode, body)
	}
}

func TestSupportPutThenGet(t *testing.T) {
	srv, _ := supportServer(t)
	resp, body := putRows(t, srv, "3.3.0.6", oneGoodRow())
	if resp.StatusCode != 200 {
		t.Fatalf("PUT: %d %s", resp.StatusCode, body)
	}

	_, body = do(t, "GET", supportURL(srv, "3.3.0.6"), nil)
	var m store.SupportMatrix
	json.Unmarshal(body, &m)
	if !m.Recorded || len(m.Rows) != 1 {
		t.Fatalf("after PUT: %+v", m)
	}
	// The STATE arrives computed. The frontend must never have to work out
	// whether a verification is stale — the mirror serves this same JSON.
	if m.Rows[0].State != store.SupportVerified {
		t.Fatalf("state = %q, want verified", m.Rows[0].State)
	}
	if m.Rows[0].Verified[0].Result != store.ResultPass {
		t.Fatalf("result not defaulted on the wire: %+v", m.Rows[0].Verified[0])
	}

	// PUT with no rows clears it.
	if resp, body = putRows(t, srv, "3.3.0.6", nil); resp.StatusCode != 200 {
		t.Fatalf("clearing PUT: %d %s", resp.StatusCode, body)
	}
	_, body = do(t, "GET", supportURL(srv, "3.3.0.6"), nil)
	json.Unmarshal(body, &m)
	if m.Recorded {
		t.Fatal("matrix still recorded after being cleared")
	}
}

// Rejected whole, or not at all — and nothing on disk moves.
func TestSupportPutRejectsBadPayloadWithoutWriting(t *testing.T) {
	srv, root := supportServer(t)
	if resp, _ := putRows(t, srv, "3.3.0.6", oneGoodRow()); resp.StatusCode != 200 {
		t.Fatal("seed PUT failed")
	}
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.3.0.6.support.json")
	before, _ := os.ReadFile(path)

	for name, rows := range map[string][]map[string]any{
		"unknown dimension": {{"dimension": "endianness", "claim": "x"}}, // "cpu" is real now (F16-01)
		"no claim":          {{"dimension": "kernel", "claim": ""}},
		"bad date": {{"dimension": "kernel", "claim": "x",
			"verified": []map[string]any{{"date": "yesterday"}}}},
		"unknown path": {{"dimension": "kernel", "claim": "x",
			"verified": []map[string]any{{"date": "2026-11-11", "path": "uprobe"}}}},
		"broken with no reference": {{"dimension": "kernel", "claim": "x",
			"verified": []map[string]any{{"date": "2026-11-11", "result": "broken"}}}},
	} {
		if resp, body := putRows(t, srv, "3.3.0.6", rows); resp.StatusCode != 400 {
			t.Errorf("%s: got %d, want 400 (%s)", name, resp.StatusCode, body)
		}
	}
	if resp, body := putRows(t, srv, "9.9.9.9", oneGoodRow()); resp.StatusCode != 404 {
		t.Errorf("PUT to an unknown release: %d %s, want 404", resp.StatusCode, body)
	}

	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("a rejected PUT changed the stored matrix")
	}
}

// The page renders the matrix from the call it already makes.
func TestReleasesListCarriesTheMatrix(t *testing.T) {
	srv, _ := supportServer(t)
	if resp, _ := putRows(t, srv, "3.3.0.6", oneGoodRow()); resp.StatusCode != 200 {
		t.Fatal("seed PUT failed")
	}
	_, body := do(t, "GET", srv.URL+"/api/releases?workspace=demo", nil)
	var views []store.ReleaseView
	if err := json.Unmarshal(body, &views); err != nil {
		t.Fatal(err)
	}
	var seen bool
	for _, v := range views {
		if v.Version == "3.3.0.6" {
			seen = true
			if !v.Support.Recorded || len(v.Support.Rows) != 1 ||
				v.Support.Rows[0].State != store.SupportVerified {
				t.Fatalf("matrix missing from the release view: %+v", v.Support)
			}
		}
		if v.Version == "3.3.0.5" && v.Support.Recorded {
			t.Fatal("a release with no matrix reports one")
		}
	}
	if !seen {
		t.Fatalf("3.3.0.6 missing from %d views", len(views))
	}
}

// The mirror is a copy of someone else's board. A verification written there is
// lost at the next push, silently — which is worse than being refused.
func TestMirrorRefusesASupportWrite(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".scratch", "demo", "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := store.New([]store.Root{{Name: "demo", Path: root}})
	ro := httptest.NewServer(NewWithOptions(st, nil, true))
	defer ro.Close()

	resp, body := do(t, "PUT",
		ro.URL+"/api/releases/support?workspace=demo&product=agent-3.x&version=3.3.0.6",
		map[string]any{"rows": oneGoodRow()})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only mirror accepted a support write: %d %s", resp.StatusCode, body)
	}
}

func TestSupportCarryOverOverHTTP(t *testing.T) {
	srv, _ := supportServer(t)
	if resp, _ := putRows(t, srv, "3.3.0.5", oneGoodRow()); resp.StatusCode != 200 {
		t.Fatal("seed PUT failed")
	}
	carry := srv.URL + "/api/releases/support/carry-over?workspace=demo&product=agent-3.x" +
		"&version=3.3.0.6&from=3.3.0.5"

	resp, body := do(t, "POST", carry, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("carry-over: %d %s", resp.StatusCode, body)
	}
	var m store.SupportMatrix
	json.Unmarshal(body, &m)
	if len(m.Rows) != 1 || m.Rows[0].State != store.SupportCarried {
		t.Fatalf("carried row is not marked stale: %+v", m.Rows)
	}
	if len(m.Rows[0].CarriedFrom) != 1 || m.Rows[0].CarriedFrom[0] != "3.3.0.5" {
		t.Fatalf("carriedFrom = %v, want [3.3.0.5]", m.Rows[0].CarriedFrom)
	}

	// Twice is a conflict, not a silent replacement.
	if resp, body = do(t, "POST", carry, nil); resp.StatusCode != 409 {
		t.Fatalf("second carry-over: %d %s, want 409", resp.StatusCode, body)
	}
}

// F16-01, over the wire: the two new dimensions are accepted, come back in
// order with their state computed, and an unknown one is still refused.
func TestSupportArchAndCPUOverHTTP(t *testing.T) {
	srv, _ := supportServer(t)
	rows := []map[string]any{
		{"dimension": "kernel", "claim": "5.15+"},
		{"dimension": "cpu", "claim": "x86-64 baseline (v1)"},
		{"dimension": "arch", "claim": "x86_64", "note": "arm64 not built",
			"verified": []map[string]any{{"date": "2026-11-14", "path": "n/a", "target": "every walkthrough host"}}},
	}
	if resp, body := putRows(t, srv, "3.3.0.6", rows); resp.StatusCode != 200 {
		t.Fatalf("PUT with arch/cpu: %d %s", resp.StatusCode, body)
	}
	_, body := do(t, "GET", supportURL(srv, "3.3.0.6"), nil)
	var m store.SupportMatrix
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range m.Rows {
		got = append(got, r.Dimension)
	}
	if strings.Join(got, ",") != "arch,cpu,kernel" {
		t.Fatalf("order on the wire = %v, want arch,cpu,kernel", got)
	}
	if m.Rows[0].State != store.SupportVerified || m.Rows[1].State != store.SupportClaimed {
		t.Fatalf("states = %q/%q, want verified/claimed", m.Rows[0].State, m.Rows[1].State)
	}
	if resp, _ := putRows(t, srv, "3.3.0.6", []map[string]any{{"dimension": "microcode", "claim": "x"}}); resp.StatusCode != 400 {
		t.Errorf("an unknown dimension was accepted: %d", resp.StatusCode)
	}
}
