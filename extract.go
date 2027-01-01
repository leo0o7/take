package main

import (
	"archive/zip"
	"compress/flate"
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
	maxDepth      = 100  // folders within folders
	maxPathBytes  = 1000 // PATH_MAX is 1024, and the folder has a path too
	maxLinkTarget = 4096
	zipEncrypted  = 0x1 // general purpose flag bit
)

// zipEntry is one thing to create.
type zipEntry struct {
	parts []string // path inside the destination folder
	file  *zip.File
	mode  fs.FileMode
}

// Systems whose archivers may separate folders with backslashes: FAT, NTFS
// (10 by the specification, 11 in common use) and VFAT.
var backslashCreators = []uint16{0, 10, 11, 14}

// Folders with these extensions are one thing to macOS, so their contents are
// not spread into the destination folder.
var bundleExts = []string{".app", ".bundle", ".framework", ".plugin", ".kext", ".xcodeproj",
	".xcworkspace", ".rtfd", ".pages", ".numbers", ".key", ".photoslibrary", ".prefpane", ".saver", ".workflow"}

// The upper half of code page 437, which ZIP names that are not UTF-8 use.
var cp437 = []rune("ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜ¢£¥₧ƒáíóúñÑªº¿⌐¬½¼¡«»░▒▓│┤╡╢╖╕╣║╗╝╜╛┐" +
	"└┴┬├─┼╞╟╚╔╩╦╠═╬╧╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀αßΓπΣσµτΦΘΩδ∞φε∩≡±≥≤⌠⌡÷≈°∙·√ⁿ²■\u00a0")

// zipName returns an entry's name in UTF-8 and with "/" between folders. It
// must be applied before the path is checked.
func zipName(f *zip.File) string {
	name := decodeName(f.Name)
	if slices.Contains(backslashCreators, f.CreatorVersion>>8) {
		name = strings.ReplaceAll(name, `\`, "/")
	}
	return name
}

func decodeName(name string) string {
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
	tooMany := fmt.Errorf("it has more than %d entries and folders", maxZipEntries)
	if len(files) > maxZipEntries {
		return nil, 0, tooMany
	}
	var entries []zipEntry
	// Folders count too, whether or not they have entries of their own.
	folders, others := map[string]bool{}, 0
	total := uint64(0)
	for _, f := range files {
		name := zipName(f)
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
		if len(parts) > maxDepth {
			return nil, 0, fmt.Errorf("it has folders nested more than %d deep", maxDepth)
		}
		path := strings.Join(parts, "/")
		if len(path) > maxPathBytes {
			return nil, 0, fmt.Errorf("it has a path longer than %d bytes", maxPathBytes)
		}
		if f.Flags&zipEncrypted != 0 {
			return nil, 0, errors.New("it is encrypted; open it in Finder instead")
		}
		mode := f.Mode()
		// Not every archiver says so in the attributes.
		if strings.HasSuffix(name, "/") {
			mode = mode&fs.ModePerm | fs.ModeDir
		}
		switch {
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
		folder := path
		if !mode.IsDir() {
			others++
			folder = path[:max(strings.LastIndexByte(path, '/'), 0)]
			if f.UncompressedSize64 > uint64(maxZipBytes) || total+f.UncompressedSize64 > uint64(maxZipBytes) {
				return nil, 0, fmt.Errorf("it would expand to more than %s", size(maxZipBytes))
			}
			total += f.UncompressedSize64
		}
		// A folder already counted has had its parents counted.
		for folder != "" && !folders[folder] {
			folders[folder] = true
			folder = folder[:max(strings.LastIndexByte(folder, '/'), 0)]
		}
		if len(folders)+others > maxZipEntries {
			return nil, 0, tooMany
		}
		entries = append(entries, zipEntry{parts: parts, file: f, mode: mode})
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
		if e.parts[0] != top || len(e.parts) == 1 && !e.mode.IsDir() {
			return entries
		}
	}
	if slices.Contains(bundleExts, strings.ToLower(filepath.Ext(top))) {
		return entries
	}
	var inner []zipEntry
	for _, e := range entries {
		// The top folder's own entry stays, with no parts: it has the mode.
		e.parts = e.parts[1:]
		inner = append(inner, e)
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
	made       map[string]bool // folders known to be real folders
}

// folder creates the folder at parts, one level at a time, and refuses to go
// through anything but a real folder.
func (u *unpacker) folder(parts []string) error {
	for i := range parts {
		if err := u.ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(parts[:i+1]...)
		if u.made[path] {
			continue
		}
		err := u.root.Mkdir(path, 0o755)
		if err == nil {
			u.made[path] = true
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
			return clash(path)
		}
		u.made[path] = true
	}
	return nil
}

// clash says that two entries need the same name.
func clash(path string) error {
	return fmt.Errorf("two entries need the name %s (names differing only in case are the same here)", printable(path))
}

// perm returns the permissions for an entry. What the archive keeps from group
// and others stays kept from them.
func perm(mode fs.FileMode) fs.FileMode {
	p := fs.FileMode(0o644)
	if mode.IsDir() || mode&0o111 != 0 {
		p = 0o755
	}
	// No bits at all means the archive did not say.
	if mode&0o077 == 0 && mode&fs.ModePerm != 0 {
		p &= 0o700
	}
	return p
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
	out, err := u.root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm(e.mode))
	if errors.Is(err, fs.ErrExist) {
		return clash(path)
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
	err = u.root.Symlink(string(target), path)
	if errors.Is(err, fs.ErrExist) {
		return clash(path)
	}
	return err
}

func (u *unpacker) unpack(entries []zipEntry) error {
	var links, private []zipEntry
	for _, e := range entries {
		if err := u.ctx.Err(); err != nil {
			return err
		}
		var err error
		switch mode := e.mode; {
		case mode.IsDir():
			err = u.folder(e.parts)
			if perm(mode) != 0o755 {
				private = append(private, e)
			}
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
	// Only now, as the folders had to be written to. They stay ours to write.
	for _, e := range private {
		// With no parts, this is the destination folder itself.
		if err := u.root.Chmod(filepath.Join(".", filepath.Join(e.parts...)), perm(e.mode)); err != nil {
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

	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	u := &unpacker{ctx: ctx, root: root, quarantine: mark, made: map[string]bool{}}
	if err := u.unpack(entries); err != nil {
		var corrupt flate.CorruptInputError
		if errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.As(err, &corrupt) {
			err = fmt.Errorf("it is damaged (%w)", err)
		}
		return "", err
	}
	if err := u.mark("."); err != nil {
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
			// os.Rename refuses any existing folder, even an empty one.
			if err = syscall.Rename(from, to); err != nil {
				os.Remove(to)
			}
		}
	}
	if errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.ENOTEMPTY) {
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

// extractImport extracts src into dst, moves src to the Trash and records both
// as part of batch.
func extractImport(batch, src, dst string) error {
	return logImport(batch, func() (record, error) {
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

	// The ZIP is in the Trash, unless it never went there, or has been put back
	// by hand (which macOS may require).
	zipAt := r.Trashed
	if zipAt != "" {
		if _, err := os.Lstat(zipAt); err != nil {
			if back, berr := os.Lstat(r.From); berr == nil && r.unchanged(back) {
				zipAt = ""
			}
		}
	}
	inTrash := zipAt != ""
	if !inTrash {
		zipAt = r.From
	}
	info, err := os.Lstat(zipAt)
	switch {
	case errors.Is(err, fs.ErrPermission):
		return r.trashDenied(err)
	case errors.Is(err, fs.ErrNotExist) && inTrash:
		return fmt.Errorf("the ZIP is no longer at %s (was the Trash emptied?)\n"+
			"If you still have it, put it back at %s, then run `take undo` again", short(zipAt), short(r.From))
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("the ZIP is no longer at %s", short(zipAt))
	case err != nil:
		return err
	case !r.unchanged(info):
		return fmt.Errorf("%s has changed", short(zipAt))
	}
	if inTrash {
		if _, err := os.Stat(filepath.Dir(r.From)); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("the original folder %s no longer exists", short(filepath.Dir(r.From)))
		}
		switch err := move(r.Trashed, r.From); {
		case errors.Is(err, errExists):
			return fmt.Errorf("%s is occupied", short(r.From))
		case errors.Is(err, fs.ErrPermission):
			return r.trashDenied(err)
		case err != nil:
			return err
		}
	}
	if _, err := trash(r.To); err != nil {
		if inTrash {
			if back := move(r.From, r.Trashed); back != nil {
				return fmt.Errorf("the ZIP is restored, but %s could not be moved to the Trash: %w", short(r.To), err)
			}
		}
		return fmt.Errorf("could not move %s to the Trash: %w", short(r.To), err)
	}
	return nil
}

func (r record) trashDenied(err error) error {
	return fmt.Errorf("macOS does not allow taking the ZIP out of the Trash (%w).\n"+
		"Drag it from the Trash back to %s, then run `take undo` again\n"+
		"(or give your terminal Full Disk Access in System Settings)", err, short(r.From))
}
