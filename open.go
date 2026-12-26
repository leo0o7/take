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
	openRefused               // not known to be safe to `open`
)

var (
	// Scripts are edited, whatever they contain.
	scriptExts = []string{".command", ".tool", ".sh", ".bash", ".zsh", ".fish", ".csh", ".ksh",
		".py", ".rb", ".pl", ".js", ".applescript"}
	// Text underneath, but documents all the same.
	textDocumentExts = []string{".pdf", ".rtf"}
	// The only things handed to `open`: documents, which their applications show
	// rather than run. HTML is not one: as text it is edited, and otherwise it
	// is left alone, since a browser would run its scripts. Office formats that
	// hold macros are left out too.
	documentExts = []string{
		".pdf", ".rtf", ".epub",
		".png", ".jpg", ".jpeg", ".gif", ".heic", ".heif", ".webp", ".avif", ".tif", ".tiff", ".bmp", ".ico", ".psd",
		".mp3", ".m4a", ".m4b", ".aac", ".wav", ".aif", ".aiff", ".flac", ".ogg", ".opus",
		".mp4", ".m4v", ".mov", ".mkv", ".avi", ".webm",
		".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".odt", ".ods", ".odp",
		".pages", ".numbers", ".key",
		".zip", ".tar", ".gz", ".tgz", ".bz2", ".tbz", ".tbz2", ".xz", ".txz", ".zst", ".7z", ".rar", ".dmg",
	}
	// Content that is not the document its name claims: programs (Mach-O, thin
	// and universal, ELF, scripts) and Finder aliases, which `open` follows to
	// whatever they point at.
	disguises = []string{"\xfe\xed\xfa\xce", "\xfe\xed\xfa\xcf", "\xce\xfa\xed\xfe", "\xcf\xfa\xed\xfe",
		"\xca\xfe\xba\xbe", "\xca\xfe\xba\xbf", "#!", "\x7fELF", "book\x00\x00\x00\x00mark"}
)

// howToOpen decides how a file may be opened. Text comes first, so that a
// downloaded script is edited and never run. Permissions are not consulted: FAT
// volumes mark everything executable, and what `open` does with a document is
// settled by its extension.
func howToOpen(path string) (opener, error) {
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
	case !slices.Contains(textDocumentExts, ext) && (len(head) == 0 || looksLikeText(head)):
		return openEditor, nil
	case !slices.Contains(documentExts, ext) ||
		slices.ContainsFunc(disguises, func(m string) bool { return bytes.HasPrefix(head, []byte(m)) }):
		return openRefused, nil
	}
	return openSystem, nil
}

// openFile opens a file that was just moved. It does not return if it starts an
// editor. TAKE_OPENER replaces `open` (tests rely on this).
func openFile(path string) error {
	how, err := howToOpen(path)
	if err != nil {
		return fmt.Errorf("moved, but not opened: %w", err)
	}
	switch how {
	case openEditor:
		editor := strings.TrimSpace(os.Getenv("EDITOR"))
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
		return errors.New("moved, but not opened: take only opens text and known documents, " +
			"and " + short(path) + " is neither")
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("moved, but not opened: %s is not installed", printable(err.Error()))
	} else if err != nil {
		return fmt.Errorf("moved, but not opened: %w", err)
	}
	return nil
}
