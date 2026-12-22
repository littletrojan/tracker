package server

// F27-01: who may talk to the board from a browser. Each test is one acceptance
// item on the ticket, and each write test also proves NO WRITE HAPPENED — a
// refusal status with the ticket created anyway would be the worst outcome.

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tracker/internal/store"
)

const evil = "https://evil.example"

func accessFixture(t *testing.T, a Access) (*Handler, *store.Store, string, string) {
	t.Helper()
	root := t.TempDir()
	slug := "feat"
	if err := os.MkdirAll(filepath.Join(root, ".scratch", slug, "issues"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := store.New([]store.Root{{Name: "ws", Path: root}})
	if _, err := st.Create(slug, "a ticket", "ready-for-agent", "medium", "tester"); err != nil {
		t.Fatal(err)
	}
	return New(st, nil).WithAccess(a), st, slug, root
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func ticketCount(t *testing.T, st *store.Store, slug string) int {
	t.Helper()
	ts, err := st.ListTickets(slug)
	if err != nil {
		t.Fatal(err)
	}
	return len(ts)
}

func TestAccess_foreignOriginGetsNoCORSAndNoPreflight(t *testing.T) {
	h, _, slug, _ := accessFixture(t, Access{})

	r := newReq("GET", "/api/features/"+slug+"/tickets", nil)
	r.Header.Set("Origin", evil)
	w := serve(h, r)
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("a foreign origin was given Access-Control-Allow-Origin %q", got)
	}

	p := newReq("OPTIONS", "/api/features/"+slug+"/tickets/01", nil)
	p.Header.Set("Origin", evil)
	p.Header.Set("Access-Control-Request-Method", "PATCH")
	w = serve(h, p)
	if w.Code == http.StatusNoContent || w.Code == http.StatusOK {
		t.Fatalf("preflight from %s answered %d", evil, w.Code)
	}
	if m := w.Header().Get("Access-Control-Allow-Methods"); strings.Contains(m, "PATCH") {
		t.Fatalf("preflight from %s allowed PATCH: %q", evil, m)
	}
}

// The writes a browser can SEND cross-site with no preflight at all: a JSON body
// labelled text/plain. CORS never sees these, so they must be refused here.
func TestAccess_crossSiteTextPlainWritesAreRefusedAndWriteNothing(t *testing.T) {
	h, st, slug, _ := accessFixture(t, Access{})
	before := ticketCount(t, st, slug)
	tk, _ := st.GetTicket(slug, "01")

	cases := []struct{ name, path, body string }{
		{"create", "/api/features/" + slug + "/tickets", `{"title":"pwned","status":"needs-triage","priority":"low"}`},
		{"comment", "/api/features/" + slug + "/tickets/01/comments", `{"who":"x","text":"pwned"}`},
		{"review", "/api/features/" + slug + "/tickets/01/review", `{"sha":"abc123def456789","verdict":"pass","by":"agent","findings":[]}`},
	}
	for _, c := range cases {
		r := newReq("POST", c.path, strings.NewReader(c.body))
		r.Header.Set("Content-Type", "text/plain")
		r.Header.Set("Origin", evil)
		r.RemoteAddr = "127.0.0.1:50000" // a browser on this PC is a loopback peer
		if w := serve(h, r); w.Code != http.StatusForbidden {
			t.Errorf("%s: got %d, want 403: %s", c.name, w.Code, w.Body.String())
		}
	}
	if n := ticketCount(t, st, slug); n != before {
		t.Fatalf("a refused create still wrote: %d tickets, was %d", n, before)
	}
	after, _ := st.GetTicket(slug, "01")
	if strings.Contains(after.Body, "pwned") || len(after.Gates) != len(tk.Gates) {
		t.Fatalf("a refused comment or review still wrote: gates %+v", after.Gates)
	}
}

// Without an Origin (an old browser), Fetch Metadata still marks it cross-site.
func TestAccess_secFetchSiteCrossSiteIsRefused(t *testing.T) {
	h, st, slug, _ := accessFixture(t, Access{})
	before := ticketCount(t, st, slug)
	r := newReq("POST", "/api/features/"+slug+"/tickets", strings.NewReader(`{"title":"x","status":"needs-triage","priority":"low"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if w := serve(h, r); w.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", w.Code)
	}
	if ticketCount(t, st, slug) != before {
		t.Fatal("refused request still created a ticket")
	}
}

// multipart/form-data is the one UPLOAD a browser can send cross-site with no
// preflight, and uploadAttachment accepts it.
func TestAccess_crossSiteMultipartUploadIsRefused(t *testing.T) {
	h, _, slug, root := accessFixture(t, Access{})
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "evil.html")
	fw.Write([]byte("<script>alert(1)</script>"))
	mw.Close()

	r := newReq("POST", "/api/features/"+slug+"/tickets/01/attachments", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Origin", evil)
	if w := serve(h, r); w.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403: %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, ".scratch", slug, "attachments", "01", "evil.html")); err == nil {
		t.Fatal("the refused upload was stored")
	}
}

// A hand-typed `curl -d` sends form-urlencoded. It must fail SAYING what to add.
func TestAccess_contentTypeRefusalNamesTheHeader(t *testing.T) {
	h, st, slug, _ := accessFixture(t, Access{})
	before := ticketCount(t, st, slug)
	r := newReq("POST", "/api/features/"+slug+"/tickets", strings.NewReader(`{"title":"x","status":"needs-triage","priority":"low"}`))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := serve(h, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Content-Type: application/json") {
		t.Fatalf("the refusal does not name the header: %s", w.Body.String())
	}
	if ticketCount(t, st, slug) != before {
		t.Fatal("a refused create still wrote")
	}
}

func TestAccess_hostRuleByShape(t *testing.T) {
	h, _, _, _ := accessFixture(t, Access{Hosts: []string{"tracker.lan"}})
	for host, want := range map[string]int{
		"evil.example":        http.StatusMisdirectedRequest, // a DNS name nobody configured: rebinding
		"evil.example:8787":   http.StatusMisdirectedRequest,
		"127.0.0.1:8787":      http.StatusOK,
		"203.0.113.5":          http.StatusOK, // the mirror, by IP, port 80
		"127.0.0.1:8899": http.StatusOK, // the career board
		"[::1]:8787":          http.StatusOK,
		"localhost:8787":      http.StatusOK,
		"tracker.lan:8787":    http.StatusOK, // configured with -allow-host
		"tracker.lan.:8787":   http.StatusOK, // the same name, fully qualified
		"localhost.:8787":     http.StatusOK,
		"evil.example.":       http.StatusMisdirectedRequest,
	} {
		r := newReq("GET", "/api/health", nil)
		r.Host = host
		if w := serve(h, r); w.Code != want {
			t.Errorf("Host %q: got %d, want %d", host, w.Code, want)
		}
	}
}

// The dev setup: `next dev` on :3000 calling the Go API on :8787.
func TestAccess_allowlistedDevOriginWorks(t *testing.T) {
	dev := "http://localhost:3000"
	h, st, slug, _ := accessFixture(t, Access{Origins: []string{dev}})

	p := newReq("OPTIONS", "/api/features/"+slug+"/tickets/01", nil)
	p.Header.Set("Origin", dev)
	p.Header.Set("Access-Control-Request-Method", "PATCH")
	w := serve(h, p)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != dev ||
		!strings.Contains(w.Header().Get("Access-Control-Allow-Methods"), "PATCH") {
		t.Fatalf("dev preflight: %d %v", w.Code, w.Header())
	}

	before := ticketCount(t, st, slug)
	r := newReq("POST", "/api/features/"+slug+"/tickets", strings.NewReader(`{"title":"from dev","status":"needs-triage","priority":"low"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", dev)
	if w := serve(h, r); w.Code != http.StatusCreated {
		t.Fatalf("dev write: %d %s", w.Code, w.Body.String())
	}
	if ticketCount(t, st, slug) != before+1 {
		t.Fatal("dev write did not create")
	}
}

// The SPA served by this binary: Origin is the board itself.
func TestAccess_sameOriginAndOriginlessWritesStillWork(t *testing.T) {
	h, st, slug, _ := accessFixture(t, Access{})
	before := ticketCount(t, st, slug)
	for _, origin := range []string{"http://127.0.0.1:8787", ""} {
		r := newReq("POST", "/api/features/"+slug+"/tickets", strings.NewReader(`{"title":"ok","status":"needs-triage","priority":"low"}`))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if w := serve(h, r); w.Code != http.StatusCreated {
			t.Fatalf("origin %q: %d %s", origin, w.Code, w.Body.String())
		}
	}
	if ticketCount(t, st, slug) != before+2 {
		t.Fatal("same-origin / curl writes did not both create")
	}
}

// "null" is what sandboxed frames and file:// pages send. It is not this board.
func TestAccess_nullOriginIsRefused(t *testing.T) {
	h, _, slug, _ := accessFixture(t, Access{})
	r := newReq("POST", "/api/features/"+slug+"/tickets", strings.NewReader(`{"title":"x","status":"needs-triage","priority":"low"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "null")
	if w := serve(h, r); w.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", w.Code)
	}
}
