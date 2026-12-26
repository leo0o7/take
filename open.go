package main

import (
	"bytes"
	"errors"
	"io"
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

var errNotOpenable = errors.New("not opened: only text and known documents can be")

// editCommand edits path in $EDITOR. It goes through the shell, as $EDITOR may
// carry arguments; the path is an argument, never part of the script.
func editCommand(path string) *exec.Cmd {
	editor := strings.TrimSpace(os.Getenv("EDITOR"))
	if editor == "" {
		editor = "nvim"
	}
	cmd := exec.Command("/bin/sh", "-c", editor+` "$@"`, "sh", path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}

// openWithSystem hands path to macOS `open`, which returns at once.
// TAKE_OPENER replaces it (tests rely on this).
func openWithSystem(path string) error {
	program := os.Getenv("TAKE_OPENER")
	if program == "" {
		program = "/usr/bin/open"
	}
	// Its output is discarded: the caller's is read by fzf as actions.
	return exec.Command(program, path).Run()
}
