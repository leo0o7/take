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

// naming reports whether the chosen files are being given names, one at a time.
func (s *session) naming() bool { return len(s.Chosen) > 0 }

// namingFile is the chosen file whose name is being typed.
func (s *session) namingFile() entry { return s.Files[s.Chosen[s.Step]] }

// namePrompt names the action at the prompt, with the step for several files.
func (s *session) namePrompt() string {
	if len(s.Chosen) <= 1 {
		return actionPrompts[s.Action]
	}
	return fmt.Sprintf("%s %d/%d ❯ ", actionVerbs[s.Action], s.Step+1, len(s.Chosen))
}

// suggest is the name a file gets when it is taken without being asked for one.
func suggest(action, original string) (string, error) {
	if action == actionExtract {
		return validName(suggestFolder(original))
	}
	return validName(suggestName(original))
}

// suggestAll gives each of the files at idx its suggested name. It returns an
// error if any of them cannot be taken, so that nothing moves unless all can.
func (s *session) suggestAll(idx []int, action string) ([]string, error) {
	names := make([]string, 0, len(idx))
	var err error
	for _, i := range idx {
		file := s.Files[i]
		name, nerr := suggest(action, file.Name)
		names = append(names, name)
		if err != nil {
			continue
		}
		if nerr != nil {
			err = fmt.Errorf("%s: %w", printable(file.Name), nerr)
			continue
		}
		for _, earlier := range names[:len(names)-1] {
			if strings.EqualFold(earlier, name) {
				err = fmt.Errorf("two files would both be called %s", printable(name))
				break
			}
		}
		if err == nil {
			err = s.vacant(file, filepath.Join(s.Dest, name), action)
		}
	}
	return names, err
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
