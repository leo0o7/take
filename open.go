package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

type opener int

const (
	openEditor  opener = iota // in $EDITOR, in this terminal
	openSystem                // with macOS `open`
	openRefused               // `open` might run it
)

var (
	// Scripts are edited, whatever they contain.
	scriptExts = []string{".command", ".tool", ".sh", ".bash", ".zsh", ".fish", ".csh", ".ksh",
		".py", ".rb", ".pl", ".js", ".applescript"}
	// Text underneath, but documents all the same.
	documentExts = []string{".pdf", ".rtf"}
	// Things `open` would run, install or follow, that do not look like text.
	runnableExts = []string{".command", ".tool", ".terminal", ".app", ".jar", ".jnlp", ".pkg", ".mpkg",
		".scpt", ".scptd", ".workflow", ".action", ".wflow", ".fileloc", ".inetloc", ".webloc", ".url",
		".shortcut", ".mobileconfig", ".configprofile", ".provisionprofile", ".prefpane", ".saver",
		".qlgenerator", ".kext", ".dylib", ".air"}
	// Programs (Mach-O, thin and universal) and Finder aliases, which `open`
	// follows to whatever they point at.
	runnableMagic = []string{"\xfe\xed\xfa\xce", "\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xcf\xfa\xed\xfe",
		"\xca\xfe\xba\xbe", "\xca\xfe\xba\xbf", "#!", "\x7fELF", "book\x00\x00\x00\x00mark"}
)

// howToOpen decides how a file may be opened. Text comes first, so that a
// downloaded script is edited and never run. mode is the file's mode as it was
// downloaded: the volume it has since been moved to may mark everything
// executable.
func howToOpen(path string, mode fs.FileMode) (opener, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return openRefused, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return openRefused, err
	}
	if !info.Mode().IsRegular() {
		return openRefused, nil
	}
	head, err := io.ReadAll(io.LimitReader(f, textBytes))
	if err != nil {
		return openRefused, err
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case slices.Contains(scriptExts, ext):
		return openEditor, nil
	case !slices.Contains(documentExts, ext) && (len(head) == 0 || looksLikeText(head)):
		return openEditor, nil
	case mode&0o111 != 0 || slices.Contains(runnableExts, ext) ||
		slices.ContainsFunc(runnableMagic, func(m string) bool { return bytes.HasPrefix(head, []byte(m)) }):
		return openRefused, nil
	}
	return openSystem, nil
}

// openFile opens a file that was just moved. It does not return if it starts an
// editor. TAKE_OPENER replaces `open` (tests rely on this).
func openFile(path string, mode fs.FileMode) error {
	how, err := howToOpen(path, mode)
	if err != nil {
		return fmt.Errorf("moved, but not opened: %w", err)
	}
	switch how {
	case openEditor:
		editor := os.Getenv("EDITOR")
		if editor == "" {
			editor = "nvim"
		}
		// Through the shell, as $EDITOR may carry arguments. The path is an
		// argument, never part of the script. The editor replaces take.
		err = syscall.Exec("/bin/sh", []string{"sh", "-c", editor + ` "$@"`, "sh", path}, os.Environ())
	case openSystem:
		program := os.Getenv("TAKE_OPENER")
		if program == "" {
			program = "/usr/bin/open"
		}
		cmd := exec.Command(program, path)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		err = cmd.Run()
	default:
		return errors.New("moved, but not opened: it could run as a program (" + short(path) + ")")
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("moved, but not opened: %s is not installed", printable(err.Error()))
	} else if err != nil {
		return fmt.Errorf("moved, but not opened: %w", err)
	}
	return nil
}
