package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"tracker/internal/store"
)

func statusHandler(t *testing.T) http.Handler {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".scratch"), 0o755)
	return New(store.New([]store.Root{{Name: "ws", Path: root}}), nil)
}

func getStatus(h http.Handler) map[string]any {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newReq("GET", "/api/review-status", nil))
	var doc map[string]any
	json.Unmarshal(w.Body.Bytes(), &doc)
	return doc
}

// A machine with no reviewer — and that includes the mirror — must get a calm
// "not installed", not an error the panel has to explain away.
func TestReviewStatusAbsentIsNotAnError(t *testing.T) {
	t.Setenv("CCR_STATUS", filepath.Join(t.TempDir(), "nope.json"))
	h := statusHandler(t)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newReq("GET", "/api/review-status", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", w.Code)
	}
	if doc := getStatus(h); doc["installed"] != false {
		t.Fatalf("installed = %v, want false", doc["installed"])
	}
}

func TestReviewStatusServesTheFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "status.json")
	os.WriteFile(p, []byte(`{"queue":{"depth":3,"cap":50},"paused":true}`), 0o644)
	t.Setenv("CCR_STATUS", p)
	doc := getStatus(statusHandler(t))
	if doc["installed"] != true || doc["paused"] != true {
		t.Fatalf("unexpected: %v", doc)
	}
	if q, _ := doc["queue"].(map[string]any); q["depth"].(float64) != 3 {
		t.Fatalf("queue not passed through: %v", doc["queue"])
	}
}

func TestReviewStatusCorruptFileIsNotAnError(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "status.json")
	os.WriteFile(p, []byte("{not json"), 0o644)
	t.Setenv("CCR_STATUS", p)
	if doc := getStatus(statusHandler(t)); doc["installed"] != false {
		t.Fatalf("a corrupt status file must read as not-installed, got %v", doc)
	}
}

// There must be no way to change anything through this surface.
func TestReviewStatusHasNoWritePath(t *testing.T) {
	h := statusHandler(t)
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, newReq(m, "/api/review-status", nil))
		if w.Code == http.StatusOK {
			t.Fatalf("%s /api/review-status returned 200 — there must be no write path", m)
		}
	}
}
