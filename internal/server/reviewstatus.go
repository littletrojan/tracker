package server

// Read-only view of the commit-review pipeline.
//
// The tracker DISPLAYS this; it does not own it. commit-review writes a composed
// status file every poll and the tracker just serves it back. That keeps a
// machine-scoped thing out of the workspace-scoped config in .scratch/ — which
// is also what push-mirror.sh publishes, and these bounds have no meaning on a
// mirror that runs no worker.
//
// THERE IS NO WRITE COUNTERPART, deliberately. The tracker has no authentication
// and binds 0.0.0.0, so a pause button or an editable timeout here would let
// anyone on the network switch off code review. Control lives in commit-review-ctl,
// on the box, behind shell access. A loopback guard would not rescue it either:
// the board is driven from a browser on the Windows host, never from 127.0.0.1.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
)

// reviewStatusPath is a FIXED path, never taken from the request. Letting a
// client name the file would turn a status endpoint into an arbitrary-file read.
func reviewStatusPath() string {
	if p := os.Getenv("CCR_STATUS"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	// Where the reviewer writes its status. This is a convention, not a
	// protocol: if your reviewer lives elsewhere, this is the one line to change.
	return filepath.Join(home, ".local", "share", "commit-review", "status.json")
}

func (h *Handler) reviewStatus(w http.ResponseWriter, r *http.Request) {
	path := reviewStatusPath()
	if path == "" {
		writeJSON(w, http.StatusOK, map[string]any{"installed": false, "reason": "no home directory"})
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		// Absent is the normal answer on a machine with no reviewer — including
		// the mirror. Not an error, and not something to alarm the panel with.
		writeJSON(w, http.StatusOK, map[string]any{"installed": false, "path": path})
		return
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"installed": false, "error": "status file is not valid JSON"})
		return
	}
	doc["installed"] = true
	writeJSON(w, http.StatusOK, doc)
}
