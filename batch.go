package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// planned is one file to import, and the path it will have.
type planned struct {
	file entry
	dst  string
}

// naming reports whether a single file is being given its name.
func (s *session) naming() bool { return len(s.Chosen) > 0 }

// namingFile is the chosen file whose name is being typed.
func (s *session) namingFile() entry { return s.Files[s.Chosen[0]] }

// suggest is the name a file gets when it is taken without being asked for one.
func suggest(action, original string) (string, error) {
	if action == actionExtract {
		return validName(suggestFolder(original))
	}
	return validName(suggestName(original))
}

// suggestAll gives each of the files at idx its suggested name, and checks them
// all. It returns an error if any cannot be taken, so that nothing moves unless
// every file can.
func (s *session) suggestAll(idx []int, action string) ([]string, error) {
	names := make([]string, len(idx))
	for i, file := range idx {
		names[i], _ = suggest(action, s.Files[file].Name)
	}
	return s.checkNames(idx, names, action)
}

// checkNames validates a name for each of the files at idx, and returns them
// trimmed. It returns an error if any of them cannot be taken, or two would get
// the same name.
func (s *session) checkNames(idx []int, names []string, action string) ([]string, error) {
	out := make([]string, len(names))
	var err error
	for i, typed := range names {
		file := s.Files[idx[i]]
		name, nerr := validName(typed)
		if nerr != nil {
			if err == nil {
				err = fmt.Errorf("%s: %w", printable(file.Name), nerr)
			}
			continue
		}
		out[i] = name
		if err != nil {
			continue
		}
		for _, earlier := range out[:i] {
			if strings.EqualFold(earlier, name) {
				err = fmt.Errorf("two files would both be called %s", printable(name))
				break
			}
		}
		if err == nil {
			err = s.vacant(file, filepath.Join(s.Dest, name), action)
		}
	}
	return out, err
}

// vacant reports why file cannot be imported to dst, or returns nil if it can.
func (s *session) vacant(file entry, dst, action string) error {
	info, err := os.Lstat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case errors.Is(err, syscall.ENAMETOOLONG):
		return errors.New("the name is too long")
	case err != nil:
		return errors.New(printable(err.Error()))
	}
	// On a case-insensitive volume, changing only the case of a file's name
	// finds the file itself.
	if src, err := os.Lstat(file.Path); action == actionMove && err == nil && os.SameFile(src, info) &&
		file.Path != dst && strings.EqualFold(file.Path, dst) {
		return nil
	}
	return fmt.Errorf("%s already exists", printable(filepath.Base(dst)))
}

// chosenIndexes reads the indexes fzf passed for the files to act on, which is
// the selection or, if there is none, the current file. Nil if they do not fit.
func chosenIndexes(args []string, n int) []int {
	var out []int
	for _, f := range strings.Fields(strings.Join(args, " ")) {
		i, err := strconv.Atoi(f)
		if err != nil || i < 0 || i >= n {
			return nil
		}
		out = append(out, i)
	}
	return out
}

// newBatchID returns the ID shared by the imports of one run.
func newBatchID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
