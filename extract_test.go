package main

import (
	"archive/zip"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type item struct {
	name, body string
	mode       fs.FileMode
	flags      uint16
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
			mode = fs.ModeDir | 0o755
		}
		h.SetMode(mode)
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
	if err := extractImport(src, dst); err != nil {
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
	if err := extractImport(src, dst); err != nil {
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
		"via link":  {[]item{{name: "a", body: ".", mode: link}, {name: "a/b", body: "..", mode: link}}, "both a folder"},
		"clash":     {[]item{{name: "a", body: "x"}, {name: "a/b", body: "x"}}, "both a folder"},
		"same":      {[]item{{name: "a", body: "x"}, {name: "a", body: "y"}}, "two entries"},
		"encrypted": {[]item{{name: "a", body: "x", flags: 1}}, "encrypted"},
		"pipe":      {[]item{{name: "a", mode: fs.ModeNamedPipe | 0o644}}, "not a file"},
		"empty":     {[]item{{name: "__MACOSX/a", body: "x"}}, "nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			from, to := setup(t)
			src := filepath.Join(from, "a.zip")
			writeZip(t, src, c.items...)
			err := extractImport(src, filepath.Join(to, "out"))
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
		if err := extractImport(src, dst); err == nil || !strings.Contains(err.Error(), want) {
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
	if err := extractImport(src, dst); err != errExists {
		t.Fatalf("err = %v", err)
	}
	holds(t, dst)
	holds(t, from, "a.zip")
}

func TestExtractKeepsBundle(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a.zip"), filepath.Join(to, "out")
	writeZip(t, src, item{name: "My.app/Contents/Info.plist", body: "x"})
	if err := extractImport(src, dst); err != nil {
		t.Fatal(err)
	}
	holds(t, dst, "My.app")
}
