package server

import (
	"net/http"

	"tracker/internal/store"
)

// Meeting minutes.
//
// Modelled on /api/releases rather than on tickets, because a minute is a dated
// record and not a unit of work — see internal/store/meetings.go.
//
// PUBLISHING IS ITS OWN ENDPOINT. Moving a record from private/ to shared/ puts
// a meeting in front of colleagues at the next mirror push, so it is a separate
// call rather than a field on the patch. Making it structural is the point: a
// caller cannot publish by accident while editing text, and a reader of this
// file cannot mistake it for an ordinary field either.

type createMinuteReq struct {
	Date       string   `json:"date"`
	Title      string   `json:"title"`
	Visibility string   `json:"visibility"`
	Source     string   `json:"source"`
	SourceURL  string   `json:"sourceUrl"`
	Attendees  []string `json:"attendees"`
	Received   string   `json:"received"`
	Notes      string   `json:"notes"`
}

// patchMinuteReq is a SEPARATE struct from createMinuteReq, and deliberately
// does not mention visibility.
//
// The releases API uses one struct for both verbs with `...Patch` field names,
// and if minutes did the same, `visibility` would still be a known field on a
// PATCH — so decode would accept `{"visibility":"shared"}`, the handler would
// ignore it, and the caller would get a 200 and believe it had published the
// record. A silent no-op is bad on any field; on the one that decides whether
// colleagues can read a meeting it is the whole failure mode this feature was
// built to avoid. With the field absent here, DisallowUnknownFields refuses the
// request outright and the caller is told to use the visibility endpoint.
//
// Pointers so "not supplied" and "set to empty" stay distinguishable — the same
// absence rule the store enforces on disk.
type patchMinuteReq struct {
	Title     *string   `json:"titlePatch"`
	Confirmed *bool     `json:"confirmedPatch"`
	SourceURL *string   `json:"sourceUrlPatch"`
	Attendees *[]string `json:"attendeesPatch"`
	Notes     *string   `json:"notesPatch"`
}

type visibilityReq struct {
	Visibility string `json:"visibility"`
}

func (h *Handler) listMinutes(w http.ResponseWriter, r *http.Request) {
	ms, err := h.store.Minutes(r.URL.Query().Get("workspace"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	// The list drops the body: a page showing twenty meetings does not need
	// twenty transcripts, and the text is the bulk of a record.
	out := make([]store.Minute, 0, len(ms))
	for _, m := range ms {
		m.Notes = ""
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) getMinute(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.Minute(r.URL.Query().Get("workspace"), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) createMinute(w http.ResponseWriter, r *http.Request) {
	var req createMinuteReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	m, err := h.store.CreateMinute(r.URL.Query().Get("workspace"), store.Minute{
		Date: req.Date, Title: req.Title, Visibility: req.Visibility,
		Source: req.Source, SourceURL: req.SourceURL,
		Attendees: req.Attendees, Received: req.Received, Notes: req.Notes,
	})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, m)
}

func (h *Handler) patchMinute(w http.ResponseWriter, r *http.Request) {
	var req patchMinuteReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	m, err := h.store.UpdateMinute(r.URL.Query().Get("workspace"), r.PathValue("id"),
		store.MinutePatch{
			Title: req.Title, Confirmed: req.Confirmed, SourceURL: req.SourceURL,
			Attendees: req.Attendees, Notes: req.Notes,
		})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// setMinuteVisibility is the publish / un-publish transition.
//
// It takes the TARGET rather than toggling, so a retry is idempotent and two
// callers cannot flip a record past each other into a state neither asked for.
func (h *Handler) setMinuteVisibility(w http.ResponseWriter, r *http.Request) {
	var req visibilityReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	m, err := h.store.SetMinuteVisibility(r.URL.Query().Get("workspace"), r.PathValue("id"), req.Visibility)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) deleteMinute(w http.ResponseWriter, r *http.Request) {
	if err := h.store.DeleteMinute(r.URL.Query().Get("workspace"), r.PathValue("id")); err != nil {
		writeStoreErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
