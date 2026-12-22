// Package server exposes the ticket store over a small JSON REST API and serves
// the embedded static frontend. It is transport only; all ticket logic is in
// package store.
package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"tracker/internal/store"
)

// Handler is the app's http.Handler: /api/* is the REST API, everything else is
// the static SPA (with fallback to index.html for client-side routes).
type Handler struct {
	mux    *http.ServeMux
	store  *store.Store
	static http.Handler
	// readOnly serves a MIRROR: a copy of someone else's board, pushed here. Every
	// mutating request is refused, because a write on a mirror is not merely
	// unauthorised — it is lost at the next push, silently. Refusing is the honest
	// answer, not a restriction.
	readOnly bool
	// origins and hosts are the browser policy (access.go, F27-01). Nil maps
	// mean the safe default: no cross-origin caller, IP/localhost Hosts only.
	origins map[string]bool
	hosts   map[string]bool
	// auth is nil unless the server was started with -users (auth.go).
	auth *authState
	// activity is the -activity-log, or nil.
	activity *store.ActivityLog
	// operator is the author of writes on a board WITHOUT sign-in, when the
	// request does not say who it is from (-user, else the OS account).
	operator string
}

// New builds the handler. staticFS is the built frontend (frontend/out); pass a
// nil or empty FS in tests that only exercise the API.
func New(s *store.Store, staticFS fs.FS) *Handler {
	return NewWithOptions(s, staticFS, false)
}

// NewWithOptions builds the handler, optionally in read-only mirror mode.
func NewWithOptions(s *store.Store, staticFS fs.FS, readOnly bool) *Handler {
	h := &Handler{mux: http.NewServeMux(), store: s, readOnly: readOnly, operator: DefaultOperator()}
	if staticFS != nil {
		h.static = spaFileServer(staticFS)
	}

	h.mux.HandleFunc("GET /api/health", h.health)
	h.mux.HandleFunc("GET /api/config", h.config)
	// Sign-in (auth.go). Registered always; each answers 404 when sign-in is off.
	h.mux.HandleFunc("POST /api/signin", h.signin)
	h.mux.HandleFunc("POST /api/signout", h.signout)
	h.mux.HandleFunc("POST /api/account/password", h.changePassword)
	h.mux.HandleFunc("GET /api/workspaces", h.listWorkspaces)
	h.mux.HandleFunc("GET /api/columns", h.getColumns)
	h.mux.HandleFunc("PUT /api/columns", h.setColumns)
	h.mux.HandleFunc("GET /api/tags", h.getTags)
	h.mux.HandleFunc("PUT /api/tags", h.setTags)
	h.mux.HandleFunc("GET /api/products", h.getProducts)
	h.mux.HandleFunc("PUT /api/products", h.setProducts)
	h.mux.HandleFunc("GET /api/releases", h.listReleases)
	h.mux.HandleFunc("POST /api/releases", h.createRelease)
	h.mux.HandleFunc("PATCH /api/releases", h.patchRelease)
	h.mux.HandleFunc("DELETE /api/releases", h.deleteRelease)
	h.mux.HandleFunc("GET /api/releases/support", h.getSupport)
	h.mux.HandleFunc("PUT /api/releases/support", h.setSupport)
	h.mux.HandleFunc("POST /api/releases/support/carry-over", h.carryOverSupport)
	// What a release COSTS (F28), the support matrix's twin. Same three verbs,
	// plus a series read: the Performance page asks for a whole product line at
	// once rather than one request per release.
	h.mux.HandleFunc("GET /api/releases/perf", h.getPerf)
	h.mux.HandleFunc("PUT /api/releases/perf", h.setPerf)
	h.mux.HandleFunc("POST /api/releases/perf/carry-over", h.carryOverPerf)
	h.mux.HandleFunc("GET /api/perf", h.getPerfSeries)
	// Meeting minutes. Visibility has its own endpoint because publishing one
	// to the mirror is a different act from editing it — see meetings.go.
	h.mux.HandleFunc("GET /api/meetings", h.listMinutes)
	h.mux.HandleFunc("POST /api/meetings", h.createMinute)
	h.mux.HandleFunc("GET /api/meetings/{id}", h.getMinute)
	h.mux.HandleFunc("PATCH /api/meetings/{id}", h.patchMinute)
	h.mux.HandleFunc("DELETE /api/meetings/{id}", h.deleteMinute)
	h.mux.HandleFunc("PUT /api/meetings/{id}/visibility", h.setMinuteVisibility)
	h.mux.HandleFunc("GET /api/changes", h.changes)
	h.mux.HandleFunc("GET /api/review-status", h.reviewStatus)
	h.mux.HandleFunc("GET /api/review-findings", h.listFindings)
	h.mux.HandleFunc("GET /api/fleet", h.getFleet)
	h.mux.HandleFunc("GET /api/fleet/perf", h.getFleetPerf)
	h.mux.HandleFunc("GET /api/fleet/history", h.getFleetHistory)
	h.mux.HandleFunc("GET /api/fields", h.getFields)
	h.mux.HandleFunc("GET /api/features", h.listFeatures)
	h.mux.HandleFunc("POST /api/features", h.createFeature)
	h.mux.HandleFunc("GET /api/features/{slug}", h.getFeature)
	h.mux.HandleFunc("PATCH /api/features/{slug}", h.patchFeature)
	h.mux.HandleFunc("POST /api/features/{slug}/comments", h.addFeatureComment)
	h.mux.HandleFunc("POST /api/features/{slug}/reorder", h.reorder)
	h.mux.HandleFunc("GET /api/features/{slug}/tickets", h.listTickets)
	h.mux.HandleFunc("POST /api/features/{slug}/tickets", h.createTicket)
	h.mux.HandleFunc("GET /api/features/{slug}/tickets/{id}", h.getTicket)
	h.mux.HandleFunc("PATCH /api/features/{slug}/tickets/{id}", h.patchTicket)
	h.mux.HandleFunc("POST /api/features/{slug}/tickets/{id}/comments", h.addComment)
	h.mux.HandleFunc("POST /api/features/{slug}/tickets/{id}/review", h.recordReview)
	h.mux.HandleFunc("GET /api/features/{slug}/tickets/{id}/findings", h.getFindings)
	h.mux.HandleFunc("POST /api/features/{slug}/tickets/{id}/findings/{fid}/state", h.setFindingState)
	h.mux.HandleFunc("GET /api/features/{slug}/tickets/{id}/attachments", h.listAttachments)
	h.mux.HandleFunc("POST /api/features/{slug}/tickets/{id}/attachments", h.uploadAttachment)
	h.mux.HandleFunc("GET /api/features/{slug}/tickets/{id}/attachments/{name}", h.downloadAttachment)
	h.mux.HandleFunc("GET /api/features/{slug}/versions", h.versions)

	// Static SPA catch-all (only if a frontend was provided).
	if h.static != nil {
		h.mux.Handle("/", h.static)
	}
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Browser policy, before anything else (access.go, F27-01). This used to be
	// `Access-Control-Allow-Origin: *` for every request, which let any web page
	// open on a machine that can reach the board read it and write to it.
	if !h.hostAllowed(r.Host) {
		writeErr(w, http.StatusMisdirectedRequest, fmt.Errorf(
			"host %q is not one this board answers to: use its IP address or localhost, "+
				"or start the server with -allow-host %s", r.Host, hostOnly(r.Host)))
		return
	}
	cors := h.corsHeaders(w, r)
	if r.Method == http.MethodOptions {
		if !cors {
			writeErr(w, http.StatusForbidden, errors.New(
				"cross-origin requests are not allowed from this origin (see -allow-origin)"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if isWrite(r.Method) && !h.originAllowed(r) {
		writeErr(w, http.StatusForbidden, fmt.Errorf(
			"write refused: Origin %q is not this board or an allowed origin (see -allow-origin)",
			r.Header.Get("Origin")))
		return
	}
	// Enforced by METHOD, on the server, before routing. Hiding the buttons in the
	// UI would stop a colleague clicking; it would not stop `curl -X PATCH`, and
	// the thing being protected is the data, not the interface.
	// Sign-in, when it is on (auth.go): attach the caller's identity, and refuse
	// an anonymous or under-privileged request before it reaches a handler.
	if h.auth != nil {
		var ok bool
		if r, ok = h.gate(w, r); !ok {
			return
		}
	}
	// Signing in and out, and changing a password, write the account file and
	// never the workspace, so a read-only mirror with sign-in still allows them.
	if h.readOnly && r.Method != http.MethodGet && r.Method != http.MethodHead && !isAccountRequest(r) {
		writeErr(w, http.StatusForbidden,
			errors.New("this is a read-only mirror — edit on the machine that owns the board, then push"))
		return
	}
	if h.activity != nil && isWrite(r.Method) && !isAccountRequest(r) {
		rec := &statusRecorder{ResponseWriter: w}
		h.mux.ServeHTTP(rec, r)
		h.record(r, store.Activity{Event: "write", User: h.actor(r, ""),
			Method: r.Method, Path: r.URL.RequestURI(), Status: rec.status})
		return
	}
	h.mux.ServeHTTP(w, r)
}

// isAccountRequest is a request about the caller's own sign-in rather than the
// board: it logs itself, and it is allowed on a read-only mirror.
func isAccountRequest(r *http.Request) bool {
	switch r.URL.Path {
	case "/api/signin", "/api/signout", "/api/account/password":
		return true
	}
	return false
}

// config tells the frontend which mode it is in. The UI needs this to stop
// offering actions the server will refuse — an interface full of buttons that
// return 403 reads as broken, not as protected.
func (h *Handler) config(w http.ResponseWriter, r *http.Request) {
	// Read PER REQUEST, not cached at construction.
	//
	// `push-mirror.sh --data-only` rewrites .scratch/.mirror.json and does NOT
	// restart the service -- restarting needs sudo on the box, which only alice
	// has. A stamp read once at New() therefore froze at the last FULL push:
	// from 2026-12-16 to 2026-12-17 the mirror served that day's fleet data
	// under the previous day's time.
	//
	// This file's own header says a board that silently shows week-old state is
	// worse than one that says it is week-old state. The stamp was the part
	// doing the lying, which is the worst place for it.
	//
	// One small file read on a route nothing polls hard, and the read-only
	// invariant is untouched: the server still only reads.
	mirror := store.MirrorInfo{}
	if h.readOnly {
		// Still gated on readOnly, as the cached version was. A board that is
		// not a mirror must not report a push time just because a stray
		// .mirror.json is lying in its tree.
		//
		// Absent or malformed stays the zero value, which the UI reports as
		// "unknown" -- never a time it made up.
		mirror = h.store.MirrorInfo()
	}
	// Sign-in state, so the page knows whether to show the sign-in form and who
	// to greet. Without sign-in, `user` is absent: the page then shows no
	// account menu, because there is no account.
	auth := map[string]any{"enabled": h.auth != nil}
	if id := identityOf(r); id != nil {
		auth["user"] = id
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"readOnly": h.readOnly,
		"mirror":   mirror,
		"auth":     auth,
	})
}

func (h *Handler) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "app": "tracker"})
}

func (h *Handler) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.store.Workspaces())
}

func (h *Handler) getColumns(w http.ResponseWriter, r *http.Request) {
	cols, err := h.store.Columns(r.URL.Query().Get("workspace"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cols)
}

type setColumnsReq struct {
	Columns []store.Column `json:"columns"`
}

func (h *Handler) setColumns(w http.ResponseWriter, r *http.Request) {
	var req setColumnsReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cols, err := h.store.SetColumns(r.URL.Query().Get("workspace"), req.Columns)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cols)
}

func (h *Handler) getTags(w http.ResponseWriter, r *http.Request) {
	ts, err := h.store.Tags(r.URL.Query().Get("workspace"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	// nil means "no registry, nothing enforced" — send null, not [], so the UI
	// can tell an absent registry from one that forbids every tag.
	writeJSON(w, http.StatusOK, ts)
}

type setTagsReq struct {
	Tags []store.Tag `json:"tags"`
}

func (h *Handler) setTags(w http.ResponseWriter, r *http.Request) {
	var req setTagsReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ts, err := h.store.SetTags(r.URL.Query().Get("workspace"), req.Tags)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ts)
}

func (h *Handler) getProducts(w http.ResponseWriter, r *http.Request) {
	ps, err := h.store.Products(r.URL.Query().Get("workspace"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ps)
}

type setProductsReq struct {
	Products []store.Product `json:"products"`
}

func (h *Handler) setProducts(w http.ResponseWriter, r *http.Request) {
	var req setProductsReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ps, err := h.store.SetProducts(r.URL.Query().Get("workspace"), req.Products)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ps)
}

func (h *Handler) listReleases(w http.ResponseWriter, r *http.Request) {
	views, err := h.store.ReleasesView(r.URL.Query().Get("workspace"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, views)
}

type releaseReq struct {
	Product    string            `json:"product"`
	Version    string            `json:"version"`
	Status     string            `json:"status"`
	Date       string            `json:"date"`
	Notes      string            `json:"notes"`
	Commit     string            `json:"commit"`
	Tag        string            `json:"tag"`
	MergedTo   string            `json:"mergedTo"`
	Pushed     *bool             `json:"pushed"`
	Components []store.Component `json:"components"`
	Phases     []store.Phase     `json:"phases"`
	// PATCH-only optional fields
	StatusP     *string            `json:"statusPatch"`
	DateP       *string            `json:"datePatch"`
	NotesP      *string            `json:"notesPatch"`
	CommitP     *string            `json:"commitPatch"`
	TagP        *string            `json:"tagPatch"`
	MergedToP   *string            `json:"mergedToPatch"`
	PushedP     *bool              `json:"pushedPatch"`
	ComponentsP *[]store.Component `json:"componentsPatch"`
	// PhasesP replaces the release's plan. `[]` removes it; omitting the key
	// leaves it alone — absence is not an instruction.
	PhasesP *[]store.Phase `json:"phasesPatch"`
}

func (h *Handler) createRelease(w http.ResponseWriter, r *http.Request) {
	var req releaseReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rel, err := h.store.CreateRelease(r.URL.Query().Get("workspace"), store.Release{
		Product: req.Product, Version: req.Version, Status: req.Status, Date: req.Date, Notes: req.Notes,
		Commit: req.Commit, Tag: req.Tag, MergedTo: req.MergedTo, Pushed: req.Pushed,
		Components: req.Components, Phases: req.Phases,
	})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, rel)
}

func (h *Handler) patchRelease(w http.ResponseWriter, r *http.Request) {
	var req releaseReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rel, err := h.store.UpdateRelease(r.URL.Query().Get("workspace"), req.Product, req.Version,
		store.ReleasePatch{
			Status: req.StatusP, Date: req.DateP, Notes: req.NotesP,
			Commit: req.CommitP, Tag: req.TagP, MergedTo: req.MergedToP, Pushed: req.PushedP,
			Components: req.ComponentsP, Phases: req.PhasesP,
		})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rel)
}

// getSupport serves one release's support matrix: what it claims to support and,
// per claim, what was actually verified.
//
// An unknown release is a 404, while a known release with no matrix is a 200
// carrying recorded:false. Those are different answers and must not be
// conflated — "no such release" is a typo, "nothing recorded" is a gap in the
// record, and neither means "unsupported".
func (h *Handler) getSupport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	m, err := h.store.Support(q.Get("workspace"), q.Get("product"), q.Get("version"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

type supportReq struct {
	Product string             `json:"product"`
	Version string             `json:"version"`
	Rows    []store.SupportRow `json:"rows"`
}

// setSupport replaces a release's matrix wholesale.
//
// Whole-file, not per row: the rows have no stable identity to patch against,
// and the file is small and single-writer. Validation is in the store, so the
// same rules apply to anything that writes — this handler only decides status
// codes. On a mirror the request never reaches here: the read-only check runs by
// METHOD in ServeHTTP, before routing.
func (h *Handler) setSupport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var req supportReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	product, version := q.Get("product"), q.Get("version")
	if product == "" {
		product = req.Product
	}
	if version == "" {
		version = req.Version
	}
	m, err := h.store.SetSupport(q.Get("workspace"), product, version, req.Rows)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// carryOverSupport copies the previous version's matrix onto this one, with
// every verification marked as carried from the version it was run against.
//
// 409 when the target already has a matrix: replacing real verifications with
// borrowed ones, silently, is the one thing this endpoint must never do.
func (h *Handler) carryOverSupport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	m, err := h.store.CarryOverSupport(q.Get("workspace"), q.Get("product"),
		q.Get("version"), q.Get("from"))
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// getPerf serves one release's performance records.
//
// An unknown release is a 404; a known release with no record is a 200 carrying
// recorded:false. Those are different answers: "no such release" is a typo,
// "nothing recorded" is a gap — and neither means the release is free.
func (h *Handler) getPerf(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rep, err := h.store.Perf(q.Get("workspace"), q.Get("product"), q.Get("version"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

type perfReq struct {
	Product string             `json:"product"`
	Version string             `json:"version"`
	Records []store.PerfRecord `json:"records"`
}

// setPerf replaces a release's records wholesale, for the reason setSupport
// does: the records have no stable identity to patch against, and the file is
// small and single-writer.
//
// Validation lives in the store, so the same rules bind anything that writes.
// Note which status a refusal gets: a record missing its method, host, build or
// evidence is store.ErrRefused -> 422, not 400. The payload is well formed; the
// RECORD is the thing being declined, exactly as with a finding marked fixed
// with no commit.
func (h *Handler) setPerf(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var req perfReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	product, version := q.Get("product"), q.Get("version")
	if product == "" {
		product = req.Product
	}
	if version == "" {
		version = req.Version
	}
	rep, err := h.store.SetPerf(q.Get("workspace"), product, version, req.Records)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// carryOverPerf copies one release's records onto another, every record marked
// carried from the version it was measured against.
//
// 409 when the target already has a record: silently replacing a real
// measurement with a borrowed one is the one thing this endpoint must never do.
func (h *Handler) carryOverPerf(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rep, err := h.store.CarryOverPerf(q.Get("workspace"), q.Get("product"),
		q.Get("version"), q.Get("from"))
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// getPerfSeries serves a whole product line: every release, recorded or not,
// oldest version first, with the line's declared reference.
//
// It includes releases with NO record on purpose. "Which releases has nobody
// measured" is one of the questions the page exists to answer, and dropping
// them would make the gaps invisible instead of visible.
func (h *Handler) getPerfSeries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	series, err := h.store.Perfs(q.Get("workspace"), q.Get("product"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, series)
}

func (h *Handler) deleteRelease(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if err := h.store.DeleteRelease(q.Get("workspace"), q.Get("product"), q.Get("version")); err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// changes reports tickets modified since a UnixNano timestamp. The response
// echoes a fresh "now" so the caller can pass it as "since" on the next poll.
func (h *Handler) changes(w http.ResponseWriter, r *http.Request) {
	var since int64
	if v := r.URL.Query().Get("since"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			since = n
		}
	}
	changed, err := h.store.ChangedSince(since)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"now":     time.Now().UnixNano(),
		"since":   since,
		"changed": changed,
	})
}

type reorderReq struct {
	Columns map[string][]string `json:"columns"`
}

func (h *Handler) reorder(w http.ResponseWriter, r *http.Request) {
	var req reorderReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	slug := r.PathValue("slug")
	if err := h.store.Reorder(slug, req.Columns); err != nil {
		writeStoreErr(w, err)
		return
	}
	tickets, err := h.store.ListTickets(slug)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tickets)
}

func (h *Handler) listFeatures(w http.ResponseWriter, r *http.Request) {
	features, err := h.store.ListFeatures()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, features)
}

func (h *Handler) getFeature(w http.ResponseWriter, r *http.Request) {
	f, err := h.store.GetFeature(r.PathValue("slug"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

type featurePatchReq struct {
	Version string  `json:"version"`
	State   *string `json:"state"`
	Status  *string `json:"status"`
	Body    *string `json:"body"`
}

func (h *Handler) patchFeature(w http.ResponseWriter, r *http.Request) {
	var req featurePatchReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Version == "" {
		writeErr(w, http.StatusBadRequest, errors.New("version is required for updates"))
		return
	}
	slug := r.PathValue("slug")
	f, err := h.store.UpdateFeature(slug, req.Version, store.FeaturePatch{
		State: req.State, Status: req.Status, Body: req.Body,
	})
	if errors.Is(err, store.ErrConflict) {
		current, _ := h.store.GetFeature(slug)
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "conflict: spec changed on disk — reload and reapply", "current": current,
		})
		return
	}
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

type createFeatureReq struct {
	Workspace string `json:"workspace"`
	Title     string `json:"title"`
	Pitch     string `json:"pitch"`
}

func (h *Handler) createFeature(w http.ResponseWriter, r *http.Request) {
	var req createFeatureReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	f, err := h.store.CreateFeature(req.Workspace, req.Title, req.Pitch, h.actor(r, ""))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, f)
}

func (h *Handler) addFeatureComment(w http.ResponseWriter, r *http.Request) {
	var req commentReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("comment text is required"))
		return
	}
	f, err := h.store.AppendFeatureComment(r.PathValue("slug"), h.actor(r, req.Who), req.Text)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (h *Handler) listTickets(w http.ResponseWriter, r *http.Request) {
	tickets, err := h.store.ListTickets(r.PathValue("slug"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tickets)
}

func (h *Handler) getTicket(w http.ResponseWriter, r *http.Request) {
	t, err := h.store.GetTicket(r.PathValue("slug"), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

type patchReq struct {
	Version  string    `json:"version"`
	Stage    *string   `json:"stage"`
	Status   *string   `json:"status"`
	Priority *string   `json:"priority"`
	Tags     *[]string `json:"tags"`
	Releases *[]string `json:"releases"`
	// BlockedBy — the ticket-to-ticket link. See store.Patch.BlockedBy.
	BlockedBy *[]string `json:"blocked_by"`
	Body      *string   `json:"body"`
	// Gate sets ONE gate; the others are untouched. Setting state "n/a" clears it.
	Gate *store.Gate `json:"gate"`
}

func (h *Handler) patchTicket(w http.ResponseWriter, r *http.Request) {
	var req patchReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Version == "" {
		writeErr(w, http.StatusBadRequest, errors.New("version is required for updates"))
		return
	}
	slug, id := r.PathValue("slug"), r.PathValue("id")
	t, err := h.store.Update(slug, id, req.Version, store.Patch{
		Stage: req.Stage, Status: req.Status, Priority: req.Priority, Tags: req.Tags,
		Releases: req.Releases, BlockedBy: req.BlockedBy, Body: req.Body, Gate: req.Gate,
	})
	if errors.Is(err, store.ErrConflict) {
		// Include the current server-side ticket so the client can reconcile.
		current, _ := h.store.GetTicket(slug, id)
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "conflict: ticket changed on disk — reload and reapply", "current": current,
		})
		return
	}
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

type createReq struct {
	Title    string `json:"title"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
}

func (h *Handler) createTicket(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	t, err := h.store.Create(r.PathValue("slug"), req.Title, req.Status, req.Priority, h.actor(r, ""))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

type commentReq struct {
	Who  string `json:"who"`
	Text string `json:"text"`
}

func (h *Handler) addComment(w http.ResponseWriter, r *http.Request) {
	var req commentReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("comment text is required"))
		return
	}
	t, err := h.store.AppendComment(r.PathValue("slug"), r.PathValue("id"), h.actor(r, req.Who), req.Text)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *Handler) versions(w http.ResponseWriter, r *http.Request) {
	tickets, err := h.store.ListTickets(r.PathValue("slug"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	out := map[string]string{}
	for _, t := range tickets {
		out[t.ID] = t.Version
	}
	writeJSON(w, http.StatusOK, out)
}

// --- helpers ---

// errNotJSON names the missing header on purpose: a hand-typed `curl -d` sends
// application/x-www-form-urlencoded, and the fix should be in the message.
var errNotJSON = errors.New("request body must be sent with Content-Type: application/json " +
	"(curl: add -H 'Content-Type: application/json')")

func decode(r *http.Request, v any) error {
	// A JSON body labelled anything else is refused (F27-01). text/plain is a
	// CORS-"simple" type a browser sends cross-site WITHOUT a preflight, so
	// accepting it would let any web page write here.
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return errNotJSON
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func writeStoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, err)
	case errors.Is(err, store.ErrInvalid):
		writeErr(w, http.StatusBadRequest, err)
	// 409: an upload would have replaced an attachment already on the ticket
	// (F26-04). The caller picks another name; nothing was written.
	case errors.Is(err, store.ErrExists):
		writeErr(w, http.StatusConflict, err)
	// 422, not 409: the file did not change under us, the move was refused on
	// policy. 409 would make the UI say "changed on disk — reload", which is a
	// different and wrong story.
	case errors.Is(err, store.ErrGateBlocked):
		writeErr(w, http.StatusUnprocessableEntity, err)
	// Also 422, and for the same reason: the request is well formed, the policy
	// declines it. "Mark this fixed" with no commit is not a syntax error, it is
	// a record nobody could check afterwards.
	case errors.Is(err, store.ErrRefused):
		writeErr(w, http.StatusUnprocessableEntity, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

// spaFileServer serves static files, falling back to index.html for unknown
// paths so client-side routing works.
func spaFileServer(fsys fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(fsys, p); err != nil {
			// Unknown path: serve index.html (SPA fallback).
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			http.ServeFileFS(w, r2, fsys, "index.html")
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

// isLoopback reports whether the request's TCP peer is on this machine.
//
// DECIDED 2026-10-23 (F06 #07): the review endpoint is loopback-only. There is
// no token to store, rotate or leak — the strongest credential is the one that
// does not exist.
//
// It reads r.RemoteAddr and DELIBERATELY ignores X-Forwarded-For and X-Real-IP.
// Those are client-supplied, so honouring them would hand the gate to anyone who
// can set a header. There is no reverse proxy in front of the tracker, so the
// peer address is the real one — and a board served with sign-in terminates TLS
// itself (-tls-cert) so that this stays true. If a proxy is ever added, this
// must be revisited rather than quietly made to trust a header.
func isLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

type reviewReq struct {
	SHA      string                `json:"sha"`
	Verdict  string                `json:"verdict"`
	By       string                `json:"by"`
	Findings []store.ReviewFinding `json:"findings"`
}

// recordReview is the receiving end for an automated code reviewer. The
// read-only gate in ServeHTTP refuses it on a mirror before this runs, so a
// verdict can never be posted to mirror.example.internal.
func (h *Handler) recordReview(w http.ResponseWriter, r *http.Request) {
	if !isLoopback(r) {
		writeErr(w, http.StatusForbidden,
			errors.New("the review endpoint only accepts connections from this machine — run the reviewer where the tracker runs"))
		return
	}
	var req reviewReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	t, err := h.store.RecordReview(r.PathValue("slug"), r.PathValue("id"), store.Review{
		SHA: req.SHA, Verdict: req.Verdict, By: req.By, Findings: req.Findings,
	})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// ---------------------------------------------------------------- findings

// getFleet serves the workspace's fleet inventory snapshot — what customers'
// machines actually run, as of the last capture.
//
// An absent snapshot answers 200 with {"present": false}, not 404: "no scan
// recorded" is a normal state of this board, and a 404 would push the page into
// its error path and say something went wrong when nothing did. A snapshot that
// exists but will not parse DOES fail, because that is a broken record.
func (h *Handler) getFleet(w http.ResponseWriter, r *http.Request) {
	snap, err := h.store.Fleet(r.URL.Query().Get("workspace"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// getFleetPerf serves what each version costs on the endpoints in the field.
//
// Separate from /api/fleet because it is a separate file with a separate schema,
// and separate from /api/perf because the two must never be joined: one is a run
// we made on a known host, the other is 2,317 machines we do not control.
//
// Absence answers 200 with {"present": false}, like the snapshot and the field
// reference — "no field capture" is the normal state of every board that has not
// run one, and a 404 would push the page into its error path and report a missing
// capture as a broken one.
// getFleetHistory serves the trend: the same aggregates per capture date, for
// BOTH platforms. The snapshot is Linux-only and single-dated, so without this
// the page cannot answer "what changed since the last capture" or "how far has
// this release spread" — the two questions a fleet page is opened for.
func (h *Handler) getFleetHistory(w http.ResponseWriter, r *http.Request) {
	hist, err := h.store.FleetHistory(r.URL.Query().Get("workspace"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, hist)
}

func (h *Handler) getFleetPerf(w http.ResponseWriter, r *http.Request) {
	perf, err := h.store.FleetPerf(r.URL.Query().Get("workspace"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, perf)
}

// getFields serves the field reference: without a `line`, which lines have a
// record; with one, that line's fields joined to the hand-written notes and, where
// the local-only file is present, which rules read each field.
//
// Absence answers 200 with {"present": false} for the same reason the fleet
// snapshot does — "no reference recorded" is a normal state of every board but
// one, and a 404 would push the page into its error path. A line asked for by a
// name that is not a line name is a 400: that is a malformed request, not a
// missing record, and saying so is what keeps this endpoint from being probed as
// a file reader.
func (h *Handler) getFields(w http.ResponseWriter, r *http.Request) {
	ws := r.URL.Query().Get("workspace")
	line := r.URL.Query().Get("line")
	if line == "" {
		idx, err := h.store.FieldsIndex(ws)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, idx)
		return
	}
	rec, err := h.store.Fields(ws, line)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// listFindings serves every recorded finding in a workspace, joined to its
// ticket: the table behind the Code review page's Findings view.
//
// Filtering is left to the client ON PURPOSE. The whole board's findings are a
// few hundred rows at most, the page wants to switch filters without a
// round-trip, and a server-side filter vocabulary is one more thing that can
// disagree with what the page shows.
func (h *Handler) listFindings(w http.ResponseWriter, r *http.Request) {
	rows, err := h.store.WorkspaceFindings(r.URL.Query().Get("workspace"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": rows})
}

// getFindings serves one ticket's findings, the reviews they came from, and
// both gates: the one stored on the ticket and the one derived from the
// findings. Showing them side by side is what makes a disagreement visible
// instead of theoretical.
func (h *Handler) getFindings(w http.ResponseWriter, r *http.Request) {
	slug, id := r.PathValue("slug"), r.PathValue("id")
	fs, err := h.store.Findings(slug, id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	stored := ""
	if t, err := h.store.GetTicket(slug, id); err == nil {
		for _, g := range t.Gates {
			if g.Name == "code-review" {
				stored = g.State
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":       fs.Ticket,
		"feature":      slug,
		"reviews":      fs.Reviews,
		"findings":     store.Viewable(fs.Findings),
		"blockingOpen": fs.OpenBlocking(),
		"gateStored":   stored,
		"gateDerived":  fs.DerivedGate(),
	})
}

// setFindingState records a human decision about one finding.
//
// NOT loopback-only, unlike the review endpoint: this is a human editing their
// own board from a browser on another host, which is how every other write
// here already works. The reviewer, which IS loopback-only, can raise a finding
// and has no route to a state — a reviewer that could close its own findings
// would make the whole record worthless.
func (h *Handler) setFindingState(w http.ResponseWriter, r *http.Request) {
	var d store.FindingDecision
	if err := decode(r, &d); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// With sign-in, the person deciding is the signed-in account, whatever the
	// form's "by" field says. Without it, the field is kept as typed.
	if h.auth != nil {
		d.By = h.actor(r, d.By)
	}
	fs, t, err := h.store.SetFindingState(r.PathValue("slug"), r.PathValue("id"), r.PathValue("fid"), d)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":       t,
		"findings":     store.Viewable(fs.Findings),
		"reviews":      fs.Reviews,
		"blockingOpen": fs.OpenBlocking(),
		"gateDerived":  fs.DerivedGate(),
	})
}
