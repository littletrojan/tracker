package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The Releases page asks "when was this record last worked on", which the ship
// date cannot answer. Both facts have to arrive on the call the page already
// makes (GET /api/releases) — fetching them per release would be one request
// per row on a page that exists to be skimmed.
//
// They are TWO DIFFERENT KINDS OF FACT and the API keeps them apart:
//
//	updated — recorded in the file when someone wrote the record. Empty means
//	          NOT RECORDED, never "never updated" and never the ship date.
//	mtime   — the file's own timestamp. Informational, as on a Ticket; a hand
//	          `cp -r` restore resets it. It is a fallback for the records that
//	          predate `updated:`, and the page must not render it as the record.
func TestReleasesAPICarriesUpdatedAndMtime(t *testing.T) {
	srv, root := supportServer(t)

	// A release written before the field existed: no `updated:` key at all.
	// 28 live records on the example board are in exactly this state, so this
	// is the case the page has to handle, not an edge case.
	legacy := "---\nproduct: agent-3.x\nversion: 3.2.0.9\nstatus: released\ndate: 2026-09-10\n---\n\nShipped.\n"
	path := filepath.Join(root, ".scratch", ".releases", "agent-3.x@3.2.0.9.md")
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	resp, body := do(t, "GET", srv.URL+"/api/releases?workspace=demo", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/releases: %d %s", resp.StatusCode, body)
	}
	var views []struct {
		Version string `json:"version"`
		Date    string `json:"date"`
		Updated string `json:"updated"`
		Mtime   int64  `json:"mtime"`
	}
	if err := json.Unmarshal(body, &views); err != nil {
		t.Fatalf("decode: %v", err)
	}

	byVersion := map[string]struct {
		Version string `json:"version"`
		Date    string `json:"date"`
		Updated string `json:"updated"`
		Mtime   int64  `json:"mtime"`
	}{}
	for _, v := range views {
		byVersion[v.Version] = v
	}
	if len(byVersion) != 3 {
		t.Fatalf("expected 3 releases, got %d: %s", len(byVersion), body)
	}

	// Created through the API a moment ago, so the record carries a date.
	if got := byVersion["3.3.0.5"]; got.Updated == "" {
		t.Errorf("a release written through the API carries no updated date: %+v", got)
	}

	// The legacy record: no recorded date, but a usable file date. This pairing
	// is the whole point — a reader gets something to go on without the board
	// claiming a record nobody wrote.
	old := byVersion["3.2.0.9"]
	if old.Updated != "" {
		t.Errorf("a file with no updated: key reported %q — absence must not become a date", old.Updated)
	}
	if old.Mtime == 0 {
		t.Error("the legacy record carries no mtime either, so the page has nothing to show")
	}
	if old.Date != "2026-09-10" {
		t.Errorf("the ship date was disturbed: %q", old.Date)
	}

	// A PATCH that says nothing about dates still moves the record's own date,
	// and must not touch the ship date.
	notes := map[string]any{"product": "agent-3.x", "version": "3.2.0.9", "notes": "revisited the support claims"}
	if resp, b := do(t, "PATCH", srv.URL+"/api/releases?workspace=demo", notes); resp.StatusCode != 200 {
		t.Fatalf("PATCH /api/releases: %d %s", resp.StatusCode, b)
	}
	_, body2 := do(t, "GET", srv.URL+"/api/releases?workspace=demo", nil)
	if err := json.Unmarshal(body2, &views); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, v := range views {
		if v.Version != "3.2.0.9" {
			continue
		}
		if v.Updated == "" {
			t.Error("a patched release still reports no updated date")
		}
		if v.Date != "2026-09-10" {
			t.Errorf("the patch moved the ship date to %q", v.Date)
		}
	}
}
