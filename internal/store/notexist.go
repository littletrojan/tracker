package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// notExist reports whether err, returned by reading path, means that NOTHING
// IS AT path — and only that. Every caller turns a yes into "none recorded",
// so a false yes hides a real failure behind an empty answer: the exact
// confusion this board refuses everywhere else.
//
// os.IsNotExist alone over-answers on Windows. Reading a path that is itself a
// FILE where a directory belongs, or whose parent is one, fails there with
// ERROR_PATH_NOT_FOUND, which os.IsNotExist accepts; Linux fails the same read
// with ENOTDIR, which it does not. So a not-exist error is confirmed against
// the filesystem: walk up to the nearest thing that exists, and it is absence
// only when that is a directory other than path itself. On Linux the walk
// agrees with os.IsNotExist; it only runs when a read has already failed.
func notExist(path string, err error) bool {
	if !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	target := filepath.Clean(path)
	for p := target; ; {
		fi, statErr := os.Stat(p)
		if statErr == nil {
			return p != target && fi.IsDir()
		}
		parent := filepath.Dir(p)
		if parent == p {
			return true // nothing exists anywhere up the path
		}
		p = parent
	}
}
