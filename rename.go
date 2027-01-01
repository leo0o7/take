package main

import (
	"os"
	"path/filepath"
)

// renameFlag is where rename mode is kept between runs.
func renameFlag() (string, error) {
	dir, err := stateDir()
	return filepath.Join(dir, "rename"), err
}

// loadRename reports whether rename mode was left on.
func loadRename() bool {
	path, err := renameFlag()
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// saveRename remembers whether rename mode is on. Failing to do so only means it
// is off again next time.
func saveRename(on bool) {
	path, err := renameFlag()
	if err != nil {
		return
	}
	if !on {
		os.Remove(path)
		return
	}
	if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		os.WriteFile(path, nil, 0o600)
	}
}
