package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func gone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s still exists (%v)", path, err)
	}
}

func TestMoveNeverOverwrites(t *testing.T) {
	for name, mv := range map[string]func(string, string) error{"rename": move, "copy": copyThenRemove} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
			write(t, src, "new")
			write(t, dst, "old")
			if err := mv(src, dst); !errors.Is(err, errExists) {
				t.Fatalf("err = %v, want errExists", err)
			}
			if read(t, src) != "new" || read(t, dst) != "old" {
				t.Error("files were changed")
			}
			// A dangling symlink occupies a name too.
			link := filepath.Join(dir, "link")
			if err := os.Symlink("nowhere", link); err != nil {
				t.Fatal(err)
			}
			if err := mv(src, link); !errors.Is(err, errExists) {
				t.Fatalf("symlink: err = %v, want errExists", err)
			}
			gone(t, filepath.Join(dir, "nowhere"))
		})
	}
}

func TestCopyThenRemoveKeepsMetadata(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	write(t, src, "content")
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(src, old, old); err != nil {
		t.Fatal(err)
	}
	const attr = "com.apple.quarantine"
	if err := exec.Command("xattr", "-w", attr, "0083;6942a000;Safari;", src).Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(src, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := copyThenRemove(src, dst); err != nil {
		t.Fatal(err)
	}
	gone(t, src)
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if read(t, dst) != "content" || info.Mode().Perm() != 0o444 || !info.ModTime().Equal(old) {
		t.Errorf("content, mode or time lost: %v %v", info.Mode(), info.ModTime())
	}
	if got, err := exec.Command("xattr", "-p", attr, dst).Output(); err != nil || string(got) != "0083;6942a000;Safari;\n" {
		t.Errorf("xattr = %q, %v", got, err)
	}
}

// take run inside the source directory may only change the case of a name.
func TestMoveChangesCase(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "README"), "x")
	if err := move(filepath.Join(dir, "README"), filepath.Join(dir, "readme")); err != nil {
		t.Fatal(err)
	}
	names, err := os.ReadDir(dir)
	if err != nil || len(names) != 1 || names[0].Name() != "readme" {
		t.Errorf("entries = %v, %v", names, err)
	}
}
