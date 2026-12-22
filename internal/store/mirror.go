package store

// A mirror is a pushed copy of someone else's board. It is served read-only, and
// because the push is manual it WILL be stale — the only question is whether the
// reader can tell. A board that silently shows week-old state is worse than one
// that says it is week-old state, so the push leaves a stamp and the UI shows it.
//
// The stamp lives at <root>/.scratch/.mirror.json and is written by the push
// script, never by this server: the server on a mirror writes nothing at all.

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// MirrorInfo is what the push recorded about itself. Zero value = no stamp,
// which the UI reports as "unknown" rather than inventing a time.
type MirrorInfo struct {
	PushedAt string `json:"pushedAt,omitempty"` // RFC3339, from the pushing machine
	Source   string `json:"source,omitempty"`   // host the board was pushed from
	Note     string `json:"note,omitempty"`
}

// MirrorInfo reads the stamp from the first workspace root. Absent or malformed
// is not an error: a mirror without a stamp still serves, it just cannot say how
// fresh it is.
func (s *Store) MirrorInfo() MirrorInfo {
	if len(s.roots) == 0 {
		return MirrorInfo{}
	}
	data, err := os.ReadFile(filepath.Join(s.roots[0].Path, ".scratch", ".mirror.json"))
	if err != nil {
		return MirrorInfo{}
	}
	var m MirrorInfo
	if err := json.Unmarshal(data, &m); err != nil {
		return MirrorInfo{}
	}
	return m
}
