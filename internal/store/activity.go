package store

// The activity log — the "accounting" in sign-in (added 2026-12-22).
//
// Once more than one person can write to a board, "who changed this?" has to
// have an answer that does not depend on everyone writing a comment. Comments
// already carry their author; field edits (a stage move, a gate, a release
// record) carry nobody. So a server with sign-in appends one JSON line per
// sign-in, sign-out, refused sign-in and write request.
//
// Reads are not logged: they change nothing, and logging every poll of the
// board would bury the writes.
//
// Like the account file, it lives OUTSIDE every workspace, for the same reason:
// boards are committed and pushed, and this file names people and addresses.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Activity is one line of the log.
type Activity struct {
	Time   string `json:"time"`
	Event  string `json:"event"` // signin | signin-refused | signout | password | write
	User   string `json:"user,omitempty"`
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
	Status int    `json:"status,omitempty"`
	Remote string `json:"remote,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// ActivityLog appends Activity lines to one file.
type ActivityLog struct {
	path string
	mu   sync.Mutex
}

// OpenActivityLog checks that path can be appended to, creating it if needed,
// so a bad path fails at start-up rather than on the first write.
func OpenActivityLog(path string) (*ActivityLog, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(abs, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return &ActivityLog{path: abs}, nil
}

// Path is the log's absolute path.
func (l *ActivityLog) Path() string { return l.path }

// Record appends one line, stamping the time if the caller did not.
func (l *ActivityLog) Record(a Activity) error {
	if a.Time == "" {
		a.Time = time.Now().Format(time.RFC3339)
	}
	line, err := json.Marshal(a)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(line, '\n'))
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}
