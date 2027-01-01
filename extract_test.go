package main

import (
	"archive/zip"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type item struct {
	name, body string
	mode       fs.FileMode
	flags      uint16
	creator    uint16 // 0 for Unix; otherwise the system, with no Unix mode
}

func writeZip(t *testing.T, path string, items ...item) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for _, it := range items {
		h := &zip.FileHeader{Name: it.name, Method: zip.Deflate, Flags: it.flags,
			Modified: time.Date(2021, 3, 4, 5, 6, 8, 0, time.UTC)}
		mode := it.mode
		if mode == 0 {
			mode = 0o644
		}
		if strings.HasSuffix(it.name, "/") {
			if it.mode == 0 {
				mode = 0o755
			}
			mode |= fs.ModeDir
		}
		h.SetMode(mode)
		if it.creator != 0 {
			h.CreatorVersion, h.ExternalAttrs = (it.creator-1)<<8, 0
		}
		out, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.Write([]byte(it.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// empty fails unless dir holds exactly the named entries.
func holds(t *testing.T, dir string, names ...string) {
	t.Helper()
	dirents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range dirents {
		got = append(got, d.Name())
	}
	if strings.Join(got, " ") != strings.Join(names, " ") {
		t.Errorf("%s holds %q, want %q", dir, got, names)
	}
}

const link = fs.ModeSymlink | 0o755

func TestExtractAndUndo(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a.zip"), filepath.Join(to, "out")
	writeZip(t, src,
		item{name: "top/"},
		item{name: "top/sub/file.txt", body: "hello"},
		item{name: "top/run.sh", body: "#!/bin/sh\n", mode: 0o755},
		item{name: "top/link", body: "sub/file.txt", mode: link},
		item{name: "top/sub/up", body: "../run.sh", mode: link},
		item{name: "__MACOSX/top/._file", body: "junk"},
		item{name: "top/.DS_Store", body: "junk"},
		item{name: "\x82t\x82.txt", body: "cp437"},
	)
	// The extra top-level file means "top" is kept.
	if err := extractImport("", src, dst); err != nil {
		t.Fatal(err)
	}
	holds(t, dst, "top", "été.txt")
	holds(t, filepath.Join(dst, "top"), "link", "run.sh", "sub")
	if _, err := undo(); err != nil {
		t.Fatal(err)
	}
	gone(t, dst)
	holds(t, to)

	writeZip(t, src,
		item{name: "top/sub/file.txt", body: "hello"},
		item{name: "top/run.sh", body: "#!/bin/sh\n", mode: 0o755},
		item{name: "top/link", body: "sub/file.txt", mode: link},
		item{name: "__MACOSX/x", body: "junk"},
	)
	const attr = "com.apple.quarantine"
	if err := exec.Command("xattr", "-w", attr, "0083;6942a000;Safari;", src).Run(); err != nil {
		t.Fatal(err)
	}
	original := read(t, src)
	if err := extractImport("", src, dst); err != nil {
		t.Fatal(err)
	}
	gone(t, src)
	holds(t, to, "out")
	holds(t, dst, "link", "run.sh", "sub")
	if read(t, filepath.Join(dst, "link")) != "hello" {
		t.Error("the link is wrong")
	}
	if info, _ := os.Stat(filepath.Join(dst, "run.sh")); info.Mode()&0o111 == 0 || info.ModTime().Year() != 2021 {
		t.Errorf("run.sh: %v %v", info.Mode(), info.ModTime())
	}
	for _, p := range []string{dst, filepath.Join(dst, "sub"), filepath.Join(dst, "sub/file.txt"), filepath.Join(dst, "run.sh")} {
		if out, err := exec.Command("xattr", "-p", attr, p).Output(); err != nil || !strings.Contains(string(out), "Safari") {
			t.Errorf("quarantine of %s = %q, %v", p, out, err)
		}
	}

	// Anything added or changed keeps the folder.
	added := filepath.Join(dst, "sub", "new")
	write(t, added, "mine")
	wantUndoError(t, "changed, added or removed")
	if err := os.Remove(added); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dst, "sub", "file.txt")
	info, _ := os.Stat(file)
	write(t, file, "HELLO")
	wantUndoError(t, "changed, added or removed")
	write(t, file, "hello")
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	// An occupied original path is left alone.
	write(t, src, "other")
	wantUndoError(t, "occupied")
	if read(t, src) != "other" {
		t.Fatal("overwritten")
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	// Finder's own files do not count.
	write(t, filepath.Join(dst, ".DS_Store"), "x")
	if _, err := undo(); err != nil {
		t.Fatal(err)
	}
	gone(t, dst)
	if read(t, src) != original {
		t.Error("the ZIP is not as it was")
	}
}

func TestExtractRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		items []item
		want  string
	}{
		"dotdot":    {[]item{{name: "ok", body: "x"}, {name: "a/../../evil", body: "x"}}, "unsafe path"},
		"absolute":  {[]item{{name: "/etc/evil", body: "x"}}, "unsafe path"},
		"abs link":  {[]item{{name: "l", body: "/etc", mode: link}}, "outside"},
		"up link":   {[]item{{name: "l", body: "..", mode: link}}, "outside"},
		"mid dots":  {[]item{{name: "d/s", body: "..", mode: link}, {name: "l", body: "d/s/..", mode: link}}, "outside"},
		"via link":  {[]item{{name: "a", body: ".", mode: link}, {name: "a/b", body: "..", mode: link}}, "two entries need"},
		"clash":     {[]item{{name: "a", body: "x"}, {name: "a/b", body: "x"}}, "two entries need"},
		"same":      {[]item{{name: "a", body: "x"}, {name: "a", body: "y"}}, "two entries"},
		"case":      {[]item{{name: "A/x", body: "x"}, {name: "a", body: "x", mode: link}}, "differing only in case"},
		"backslash": {[]item{{name: `ok`, body: "x"}, {name: `..\..\evil`, body: "x", creator: 1}}, "unsafe path"},
		"root":      {[]item{{name: `\etc\evil`, body: "x", creator: 11}}, "unsafe path"},
		"deep":      {[]item{{name: strings.Repeat("d/", 101) + "f", body: "x"}}, "nested more than"},
		"long":      {[]item{{name: strings.Repeat("n", 200) + strings.Repeat("/"+strings.Repeat("n", 200), 5), body: "x"}}, "longer than"},
		"encrypted": {[]item{{name: "a", body: "x", flags: 1}}, "encrypted"},
		"pipe":      {[]item{{name: "a", mode: fs.ModeNamedPipe | 0o644}}, "not a file"},
		"empty":     {[]item{{name: "__MACOSX/a", body: "x"}}, "nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			from, to := setup(t)
			src := filepath.Join(from, "a.zip")
			writeZip(t, src, c.items...)
			err := extractImport("", src, filepath.Join(to, "out"))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			holds(t, to)
			holds(t, from, "a.zip")
			wantUndoError(t, "nothing to undo")
		})
	}
}

func TestExtractDamagedHugeAndInterrupted(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a.zip"), filepath.Join(to, "out")
	fails := func(want string) {
		t.Helper()
		if err := extractImport("", src, dst); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
		holds(t, to)
		holds(t, from, "a.zip")
	}
	write(t, src, "not a zip")
	fails("damaged")

	writeZip(t, src, item{name: "a", body: strings.Repeat("abc", 1000)})
	data := []byte(read(t, src))
	data[40] ^= 0xff // inside the compressed data
	write(t, src, string(data))
	fails("not extracted")

	writeZip(t, src, item{name: "a", body: "12345"}, item{name: "b", body: "67890"})
	defer func(n int, b int64) { maxZipEntries, maxZipBytes = n, b }(maxZipEntries, maxZipBytes)
	maxZipBytes = 9
	fails("expand to more than")
	maxZipBytes, maxZipEntries = 100, 1
	fails("entries")
	maxZipEntries = 2

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := extract(ctx, src, dst); err == nil {
		t.Fatal("not interrupted")
	}
	holds(t, to)

	// Never into something that exists, even an empty folder.
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := extractImport("", src, dst); err != errExists {
		t.Fatalf("err = %v", err)
	}
	holds(t, dst)
	holds(t, from, "a.zip")
}

func TestExtractKeepsBundle(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a.zip"), filepath.Join(to, "out")
	writeZip(t, src, item{name: "My.app/Contents/Info.plist", body: "x"})
	if err := extractImport("", src, dst); err != nil {
		t.Fatal(err)
	}
	holds(t, dst, "My.app")
}

func TestExtractCountsFolders(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a.zip"), filepath.Join(to, "out")
	writeZip(t, src, item{name: "a/b/c/f", body: "x"}, item{name: "a/b/g", body: "x"}, item{name: "a/b/"})
	defer func(n int) { maxZipEntries = n }(maxZipEntries)
	maxZipEntries = 4 // two files and the folders a, a/b, a/b/c
	if err := extractImport("", src, dst); err == nil || !strings.Contains(err.Error(), "entries and folders") {
		t.Fatalf("err = %v", err)
	}
	holds(t, to)
	maxZipEntries = 5
	if err := extractImport("", src, dst); err != nil {
		t.Fatal(err)
	}
}

// As on exFAT, which cannot rename without overwriting.
func TestExtractWithoutExclusiveRename(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a.zip"), filepath.Join(to, "out")
	writeZip(t, src, item{name: "a", body: "x"})
	defer func() { renameExcl = renameExclusive }()
	renameExcl = func(string, string) error { return syscall.ENOTSUP }
	if _, err := extract(context.Background(), src, dst); err != nil {
		t.Fatal(err)
	}
	holds(t, to, "out")
	holds(t, dst, "a")
	// An existing folder is not replaced, even an empty one.
	empty := filepath.Join(to, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := renameFolder(dst, empty); err != errExists {
		t.Fatalf("err = %v", err)
	}
	holds(t, empty)
	holds(t, dst, "a")
}

func TestExtractPermissionsAndBackslashes(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a.zip"), filepath.Join(to, "out")
	writeZip(t, src,
		item{name: "top/", mode: 0o700},
		item{name: "top/secret", body: "x", mode: 0o600},
		item{name: "top/tool", body: "x", mode: 0o700},
		item{name: "top/plain", body: "x", mode: 0o640},
		item{name: "top/private/f", body: "x"},
		item{name: "top/private/", mode: 0o700},
		item{name: `top\win\`, creator: 1},
		item{name: `top\win\f`, body: "x", creator: 11},
		item{name: `top/a\b`, body: "x"}, // a legal name on Unix
	)
	// Python and others mark directories by the name's "/" alone.
	if err := extractImport("", src, dst); err != nil {
		t.Fatal(err)
	}
	holds(t, dst, `a\b`, "plain", "private", "secret", "tool", "win")
	holds(t, filepath.Join(dst, "win"), "f")
	for name, want := range map[string]fs.FileMode{
		".": 0o700, "secret": 0o600, "tool": 0o700, "plain": 0o644, "private": 0o700, "win": 0o755, "win/f": 0o644,
	} {
		info, err := os.Stat(filepath.Join(dst, name))
		if err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v; want %v", name, info.Mode().Perm(), err, want)
		}
	}
}

func TestCorruptDeflateIsDamage(t *testing.T) {
	from, to := setup(t)
	src := filepath.Join(from, "a.zip")
	writeZip(t, src, item{name: "a", body: strings.Repeat("abc", 1000)})
	data := []byte(read(t, src))
	r, err := zip.OpenReader(src)
	if err != nil {
		t.Fatal(err)
	}
	at, err := r.File[0].DataOffset()
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	data[at] = 0x07 // a deflate block of a reserved type
	write(t, src, string(data))
	if err := extractImport("", src, filepath.Join(to, "out")); err == nil || !strings.Contains(err.Error(), "it is damaged") {
		t.Fatalf("err = %v", err)
	}
	holds(t, to)
}

func TestUndoExtractAfterPuttingTheZipBack(t *testing.T) {
	from, to := setup(t)
	sub := filepath.Join(from, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	src, dst := filepath.Join(sub, "a.zip"), filepath.Join(to, "out")
	writeZip(t, src, item{name: "a", body: "x"})
	if err := extractImport("", src, dst); err != nil {
		t.Fatal(err)
	}
	trashed := filepath.Join(os.Getenv("TAKE_TRASH_DIR"), "a.zip")
	if err := os.Remove(sub); err != nil {
		t.Fatal(err)
	}
	wantUndoError(t, "the original folder "+sub+" no longer exists")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// Elsewhere, as if the Trash were emptied: refused.
	away := filepath.Join(from, "away")
	if err := os.Rename(trashed, away); err != nil {
		t.Fatal(err)
	}
	wantUndoError(t, "run `take undo` again")
	read(t, filepath.Join(dst, "a"))
	// Put back by hand.
	if err := os.Rename(away, src); err != nil {
		t.Fatal(err)
	}
	if _, err := undo(); err != nil {
		t.Fatal(err)
	}
	gone(t, dst)
	read(t, src)
}
