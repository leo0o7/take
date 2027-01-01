package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Several files are renamed together in $EDITOR, one per line: the new name,
// a tab, then "# " and the original name, which is how each line is matched.
// Lines that are blank or start with # are ignored. A line that is deleted
// leaves its file where it is.
const namesHeader = `# take: one file per line. Change the name before the tab; delete a line to leave that file alone.
# Save and quit to move them. Quit without changing anything to cancel.
`

// editNames opens the files being renamed in $EDITOR, and keeps going until the
// names fit, or the user cancels. What it decides is saved to the session.
func (s *session) editNames(path string) error {
	file := filepath.Join(filepath.Dir(path), "names.txt")
	var body []string
	for _, i := range s.Chosen {
		suggested, err := suggest(s.Action, s.Files[i].Name)
		if err != nil {
			suggested = printable(s.Files[i].Name)
		}
		body = append(body, suggested+"\t# "+printable(s.Files[i].Name))
	}
	refusal := ""
	for {
		text := namesHeader
		if refusal != "" {
			text += "# ✗ " + refusal + "\n"
		}
		text += strings.Join(body, "\n") + "\n"
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			return s.cancel(path, printable(err.Error()))
		}
		before := strings.Join(body, "\n")
		if err := editCommand(file).Run(); err != nil {
			return s.cancel(path, "the editor failed: "+printable(err.Error()))
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return s.cancel(path, printable(err.Error()))
		}
		body = bodyLines(string(data))
		if strings.Join(body, "\n") == before {
			return s.cancel(path, "")
		}
		idx, names, err := s.matchNames(body)
		if err != nil {
			refusal = err.Error()
			continue
		}
		if len(idx) == 0 {
			return s.cancel(path, "nothing to move")
		}
		names, err = s.checkNames(idx, names, s.Action)
		if err != nil {
			refusal = err.Error()
			continue
		}
		s.Chosen, s.Names, s.Notice = idx, names, ""
		return s.save(path)
	}
}

// cancel leaves the list, saying why if there is a reason.
func (s *session) cancel(path, why string) error {
	s.Chosen, s.Names, s.Notice = nil, nil, why
	return s.save(path)
}

// bodyLines returns the lines that name files, without comments or blanks.
func bodyLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}

// matchNames pairs each line with the chosen file it names. Files with no line
// are left out.
func (s *session) matchNames(lines []string) (idx []int, names []string, err error) {
	byOriginal := map[string]int{}
	for _, i := range s.Chosen {
		byOriginal[printable(s.Files[i].Name)] = i
	}
	seen := map[int]bool{}
	for _, line := range lines {
		name, original, ok := strings.Cut(line, "\t")
		if !ok {
			return nil, nil, fmt.Errorf("%q has no tab and original name after the new name", line)
		}
		i, known := byOriginal[strings.TrimPrefix(original, "# ")]
		if !known {
			return nil, nil, fmt.Errorf("the line after the tab must stay as it was: %q", original)
		}
		if seen[i] {
			return nil, nil, fmt.Errorf("%s is listed twice", printable(s.Files[i].Name))
		}
		seen[i] = true
		idx = append(idx, i)
		names = append(names, name)
	}
	return idx, names, nil
}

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
