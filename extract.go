package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Limits on what an archive may expand to. Variables so that tests can lower
// them.
var (
	maxZipEntries       = 100_000
	maxZipBytes   int64 = 20 << 30
)

const (
	maxLinkTarget = 4096
	zipEncrypted  = 0x1 // general purpose flag bit
)

// zipEntry is one thing to create.
type zipEntry struct {
	parts []string // path inside the destination folder
	file  *zip.File
}

// Folders with these extensions are one thing to macOS, so their contents are
// not spread into the destination folder.
var bundleExts = []string{".app", ".bundle", ".framework", ".plugin", ".kext", ".xcodeproj",
	".xcworkspace", ".rtfd", ".pages", ".numbers", ".key", ".photoslibrary", ".prefpane", ".saver", ".workflow"}

// The upper half of code page 437, which ZIP names that are not UTF-8 use.
var cp437 = []rune("ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜ¢£¥₧ƒáíóúñÑªº¿⌐¬½¼¡«»░▒▓│┤╡╢╖╕╣║╗╝╜╛┐" +
	"└┴┬├─┼╞╟╚╔╩╦╠═╬╧╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀αßΓπΣσµτΦΘΩδ∞φε∩≡±≥≤⌠⌡÷≈°∙·√ⁿ²■\u00a0")

func zipName(name string) string {
	if utf8.ValidString(name) {
		return name
	}
	var b strings.Builder
	for _, c := range []byte(name) {
		if c < 0x80 {
			b.WriteByte(c)
		} else {
			b.WriteRune(cp437[c-0x80])
		}
	}
	return b.String()
}

// plan checks the whole archive before anything is written, and returns what to
// create and how many bytes it takes.
func plan(files []*zip.File) ([]zipEntry, int64, error) {
	if len(files) > maxZipEntries {
		return nil, 0, fmt.Errorf("it has %d entries; the limit is %d", len(files), maxZipEntries)
	}
	var entries []zipEntry
	total := uint64(0)
	for _, f := range files {
		name := zipName(f.Name)
		if strings.HasPrefix(name, "/") || strings.ContainsRune(name, 0) {
			return nil, 0, fmt.Errorf("it has an unsafe path: %s", printable(name))
		}
		var parts []string
		for part := range strings.SplitSeq(name, "/") {
			switch part {
			case "", ".":
			case "..":
				return nil, 0, fmt.Errorf("it has an unsafe path: %s", printable(name))
			default:
				parts = append(parts, part)
			}
		}
		if len(parts) == 0 || slices.ContainsFunc(parts, func(p string) bool {
			return strings.EqualFold(p, "__MACOSX") || p == ".DS_Store"
		}) {
			continue
		}
		if f.Flags&zipEncrypted != 0 {
			return nil, 0, errors.New("it is encrypted; open it in Finder instead")
		}
		switch mode := f.Mode(); {
		case mode.IsDir():
		case mode&fs.ModeSymlink != 0:
			if f.UncompressedSize64 > maxLinkTarget {
				return nil, 0, fmt.Errorf("the link %s is too long", printable(name))
			}
		case mode.IsRegular():
			if f.Method != zip.Store && f.Method != zip.Deflate {
				return nil, 0, fmt.Errorf("it uses a compression method (%d) that take cannot read", f.Method)
			}
		default:
			return nil, 0, fmt.Errorf("%s is not a file, folder or link", printable(name))
		}
		if !f.Mode().IsDir() {
			if f.UncompressedSize64 > uint64(maxZipBytes) || total+f.UncompressedSize64 > uint64(maxZipBytes) {
				return nil, 0, fmt.Errorf("it would expand to more than %s", size(maxZipBytes))
			}
			total += f.UncompressedSize64
		}
		entries = append(entries, zipEntry{parts: parts, file: f})
	}
	if len(entries) == 0 {
		return nil, 0, errors.New("there is nothing in it")
	}
	return stripTop(entries), int64(total), nil
}

// stripTop drops a single top-level folder, so that it is not nested inside the
// new one.
func stripTop(entries []zipEntry) []zipEntry {
	top := entries[0].parts[0]
	for _, e := range entries {
		if e.parts[0] != top || len(e.parts) == 1 && !e.file.Mode().IsDir() {
			return entries
		}
	}
	if slices.Contains(bundleExts, strings.ToLower(filepath.Ext(top))) {
		return entries
	}
	var inner []zipEntry
	for _, e := range entries {
		if len(e.parts) > 1 {
			inner = append(inner, zipEntry{parts: e.parts[1:], file: e.file})
		}
	}
	return inner
}

// safeLink reports whether a symlink at the given depth below the folder, with
// this target, stays inside it. ".." is allowed only at the start, where the
// parents are known to be real folders; after that the path only descends, and
// any link met on the way was checked by the same rule.
func safeLink(target string, depth int) bool {
	if target == "" || strings.HasPrefix(target, "/") || strings.ContainsRune(target, 0) {
		return false
	}
	leading := true
	for part := range strings.SplitSeq(target, "/") {
		switch part {
		case "", ".":
		case "..":
			if depth--; !leading || depth < 0 {
				return false
			}
		default:
			leading = false
		}
	}
	return true
}

// unpacker writes entries into an empty folder.
type unpacker struct {
	ctx        context.Context
	root       *os.Root // nothing is written outside it
	quarantine []byte
}

// folder creates the folder at parts, one level at a time, and refuses to go
// through anything but a real folder.
func (u *unpacker) folder(parts []string) error {
	for i := range parts {
		path := filepath.Join(parts[:i+1]...)
		err := u.root.Mkdir(path, 0o755)
		if err == nil {
			if err = u.mark(path); err != nil {
				return err
			}
			continue
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		info, err := u.root.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is both a folder and something else", printable(path))
		}
	}
	return nil
}

func (u *unpacker) mark(path string) error {
	f, err := u.root.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return setQuarantine(f, u.quarantine)
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func (u *unpacker) file(e zipEntry) error {
	path := filepath.Join(e.parts...)
	if err := u.folder(e.parts[:len(e.parts)-1]); err != nil {
		return err
	}
	in, err := e.file.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	perm := fs.FileMode(0o644)
	if e.file.Mode()&0o111 != 0 {
		perm = 0o755
	}
	out, err := u.root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("two entries are named %s", printable(path))
	} else if err != nil {
		return err
	}
	defer out.Close()
	// The reader fails if the content does not have the declared size, which
	// the limits were checked against.
	if _, err := io.Copy(out, ctxReader{u.ctx, in}); err != nil {
		return fmt.Errorf("%s: %w", printable(path), err)
	}
	if err := setQuarantine(out, u.quarantine); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if t := e.file.Modified; t.Year() > 1980 {
		return u.root.Chtimes(path, time.Time{}, t)
	}
	return nil
}

func (u *unpacker) link(e zipEntry) error {
	path := filepath.Join(e.parts...)
	in, err := e.file.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	target, err := io.ReadAll(io.LimitReader(in, maxLinkTarget+1))
	if err != nil {
		return err
	}
	if !safeLink(string(target), len(e.parts)-1) {
		return fmt.Errorf("the link %s points outside the folder", printable(path))
	}
	if err := u.folder(e.parts[:len(e.parts)-1]); err != nil {
		return err
	}
	return u.root.Symlink(string(target), path)
}

func (u *unpacker) unpack(entries []zipEntry) error {
	var links []zipEntry
	for _, e := range entries {
		if err := u.ctx.Err(); err != nil {
			return err
		}
		var err error
		switch mode := e.file.Mode(); {
		case mode.IsDir():
			err = u.folder(e.parts)
		case mode&fs.ModeSymlink != 0:
			links = append(links, e) // last, so that nothing is written through them
		default:
			err = u.file(e)
		}
		if err != nil {
			return err
		}
	}
	for _, e := range links {
		if err := u.link(e); err != nil {
			return err
		}
	}
	return nil
}

// extract unpacks the ZIP src into the new folder dst. It returns the
// fingerprint of what it made. On failure nothing is left behind.
func extract(ctx context.Context, src, dst string) (tree string, err error) {
	f, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	archive, err := zip.NewReader(f, info.Size())
	if errors.Is(err, zip.ErrFormat) {
		return "", errors.New("it is not a ZIP, or it is damaged")
	} else if err != nil {
		return "", err
	}
	entries, total, err := plan(archive.File)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(dst); err == nil {
		return "", errExists
	}
	parent := filepath.Dir(dst)
	var disk syscall.Statfs_t
	if syscall.Statfs(parent, &disk) == nil && uint64(total) > disk.Bavail*uint64(disk.Bsize) {
		return "", fmt.Errorf("it needs %s, more than the free space", size(total))
	}
	mark, err := quarantine(f)
	if err != nil {
		return "", fmt.Errorf("reading its quarantine flag: %w", err)
	}

	tmp, err := os.MkdirTemp(parent, ".take-*.extracting")
	if err != nil {
		return "", err
	}
	// Removes only what was just made; after the rename there is nothing here.
	defer os.RemoveAll(tmp)
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return "", err
	}
	defer root.Close()

	u := &unpacker{ctx: ctx, root: root, quarantine: mark}
	if err := u.unpack(entries); err != nil {
		if errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) || errors.Is(err, io.ErrUnexpectedEOF) {
			err = fmt.Errorf("it is damaged (%w)", err)
		}
		return "", err
	}
	if err := u.mark("."); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	if tree, err = fingerprint(tmp); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return tree, renameFolder(tmp, dst)
}

// renameFolder gives a folder its name without replacing anything.
func renameFolder(from, to string) error {
	err := renameExcl(from, to)
	if errors.Is(err, syscall.ENOTSUP) {
		// Claim the name first; renaming onto our empty folder is then safe,
		// and fails if anything has been put in it.
		if err = os.Mkdir(to, 0o755); err == nil {
			if err = os.Rename(from, to); err != nil {
				os.Remove(to)
			}
		}
	}
	if errors.Is(err, fs.ErrExist) {
		return errExists
	}
	return err
}

// fingerprint sums up the names, sizes, times and link targets in a folder, to
// notice whether anything was changed, added or removed. Times are compared as
// coarsely as FAT volumes store them. Finder's .DS_Store files do not count.
func fingerprint(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir || d.Name() == ".DS_Store" {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %v", path[len(dir):], info.Mode().Type())
		switch {
		case info.Mode().IsRegular():
			fmt.Fprintf(h, " %d %d", info.Size(), info.ModTime().Unix()/int64(timeSlack/time.Second))
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, " %q", target)
		}
		fmt.Fprintln(h)
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

// extractImport extracts src into dst, moves src to the Trash and records both.
func extractImport(src, dst string) error {
	return logImport(func() (record, error) {
		// An interrupt stops the extraction, which then cleans up. Once the
		// folder is in place it is ignored until the history is written.
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
		before, err := os.Lstat(src)
		if err != nil {
			return record{}, err
		}
		tree, err := extract(ctx, src, dst)
		switch {
		case errors.Is(err, context.Canceled):
			return record{}, errors.New("interrupted; nothing was extracted")
		case errors.Is(err, errExists):
			return record{}, errExists
		case err != nil:
			return record{}, fmt.Errorf("not extracted: %s: %s", short(src), printable(err.Error()))
		}
		r := record{Kind: recordExtract, From: src, To: dst, Size: before.Size(), ModTime: before.ModTime(), Tree: tree}
		now, err := os.Lstat(src)
		if err == nil && !r.unchanged(now) {
			err = errors.New("it changed while it was being extracted")
		}
		if err == nil {
			r.Trashed, err = trash(src)
		}
		if err != nil {
			err = fmt.Errorf("extracted to %s, but the ZIP was not moved to the Trash: %w", short(dst), err)
		}
		return r, err
	})
}

// undoExtract restores the ZIP and moves the folder to the Trash.
func (r record) undoExtract() error {
	if info, err := os.Lstat(r.To); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is not there (moved, deleted, or on a volume that is not mounted)", short(r.To))
	} else if err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%s is no longer a folder", short(r.To))
	}
	if tree, err := fingerprint(r.To); err != nil {
		return err
	} else if tree != r.Tree {
		return fmt.Errorf("something in %s was changed, added or removed", short(r.To))
	}

	// Without Trashed, the ZIP never left.
	zipAt := r.Trashed
	if zipAt == "" {
		zipAt = r.From
	}
	info, err := os.Lstat(zipAt)
	switch {
	case errors.Is(err, fs.ErrPermission):
		return trashDenied(err)
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("the ZIP is no longer at %s (was the Trash emptied?)", short(zipAt))
	case err != nil:
		return err
	case !r.unchanged(info):
		return fmt.Errorf("%s has changed", short(zipAt))
	}
	if r.Trashed != "" {
		switch err := move(r.Trashed, r.From); {
		case errors.Is(err, errExists):
			return fmt.Errorf("%s is occupied", short(r.From))
		case errors.Is(err, fs.ErrPermission):
			return trashDenied(err)
		case err != nil:
			return err
		}
	}
	if _, err := trash(r.To); err != nil {
		if r.Trashed != "" {
			if back := move(r.From, r.Trashed); back != nil {
				return fmt.Errorf("the ZIP is restored, but %s could not be moved to the Trash: %w", short(r.To), err)
			}
		}
		return fmt.Errorf("could not move %s to the Trash: %w", short(r.To), err)
	}
	return nil
}

func trashDenied(err error) error {
	return fmt.Errorf("macOS does not allow taking the ZIP out of the Trash (%w).\n"+
		"Give your terminal Full Disk Access in System Settings, or drag the ZIP out of the Trash in Finder", err)
}
