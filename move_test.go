package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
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

// hook runs f between the copy and its verification.
func hook(t *testing.T, f func(partial string) error) {
	t.Helper()
	old := afterCopy
	afterCopy = f
	t.Cleanup(func() { afterCopy = old })
}

// noExclusiveRename makes the volume look like one without it.
func noExclusiveRename(t *testing.T) {
	t.Helper()
	old := renameExcl
	renameExcl = func(string, string) error { return syscall.ENOTSUP }
	t.Cleanup(func() { renameExcl = old })
}

func entries(t *testing.T, dir string) (names []string) {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func pair(t *testing.T) (src, dst string) {
	t.Helper()
	src, dst = filepath.Join(t.TempDir(), "src"), filepath.Join(t.TempDir(), "dst")
	write(t, src, "content")
	return src, dst
}

// Both ways of copying: through a temporary file, and straight into dst.
func bothCopies(t *testing.T, test func(t *testing.T)) {
	t.Run("temporary", test)
	t.Run("no exclusive rename", func(t *testing.T) {
		noExclusiveRename(t)
		test(t)
	})
}

func TestCopyKeepsCopyWhenSourceVanishes(t *testing.T) {
	bothCopies(t, func(t *testing.T) {
		src, dst := pair(t)
		hook(t, func(string) error { return os.Remove(src) })
		if err := copyThenRemove(src, dst); err != nil {
			t.Fatal(err)
		}
		if got := entries(t, filepath.Dir(dst)); !slices.Equal(got, []string{"dst"}) || read(t, dst) != "content" {
			t.Errorf("destination holds %v", got)
		}
	})
}

func TestCopyWritesElsewhereFirst(t *testing.T) {
	src, dst := pair(t)
	hook(t, func(p string) error {
		if p == dst || filepath.Dir(p) != filepath.Dir(dst) {
			t.Errorf("copying to %s", p)
		}
		gone(t, dst)
		return nil
	})
	if err := copyThenRemove(src, dst); err != nil {
		t.Fatal(err)
	}
	if got := entries(t, filepath.Dir(dst)); !slices.Equal(got, []string{"dst"}) {
		t.Errorf("destination holds %v", got)
	}
}

func TestCopyDoesNotOverwriteALateArrival(t *testing.T) {
	src, dst := pair(t)
	hook(t, func(string) error { write(t, dst, "theirs"); return nil })
	if err := copyThenRemove(src, dst); !errors.Is(err, errExists) {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, filepath.Dir(dst)); !slices.Equal(got, []string{"dst"}) || read(t, dst) != "theirs" || read(t, src) != "content" {
		t.Errorf("destination holds %v", got)
	}
}

func TestCopyFailureRemovesOnlyItsOwnFile(t *testing.T) {
	bothCopies(t, func(t *testing.T) {
		src, dst := pair(t)
		hook(t, func(string) error { return errors.New("boom") })
		if err := copyThenRemove(src, dst); err == nil {
			t.Fatal("no error")
		}
		if got := entries(t, filepath.Dir(dst)); len(got) != 0 {
			t.Errorf("left behind %v", got)
		}
		// Someone else's file under the same name stays.
		var partial string
		hook(t, func(p string) error {
			partial = p
			if err := os.Rename(p, p+".moved"); err != nil {
				return err
			}
			write(t, p, "theirs")
			return errors.New("boom")
		})
		if err := copyThenRemove(src, dst); err == nil {
			t.Fatal("no error")
		}
		if read(t, partial) != "theirs" || read(t, src) != "content" {
			t.Error("removed a file it did not create")
		}
	})
}

func TestCopyInterrupted(t *testing.T) {
	if s := os.Getenv("TEST_SIGNAL"); s != "" {
		// The child process.
		n, _ := strconv.Atoi(s)
		if os.Getenv("TEST_DIRECT") != "" {
			noExclusiveRename(t)
		}
		hook(t, func(string) error {
			syscall.Kill(os.Getpid(), syscall.Signal(n))
			time.Sleep(10 * time.Second)
			return nil
		})
		copyThenRemove(os.Getenv("TEST_SRC"), os.Getenv("TEST_DST"))
		return
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		for _, direct := range []string{"", "1"} {
			src, dst := pair(t)
			cmd := exec.Command(os.Args[0], "-test.run=^TestCopyInterrupted$")
			cmd.Env = append(os.Environ(), "TEST_SIGNAL="+strconv.Itoa(int(sig)),
				"TEST_SRC="+src, "TEST_DST="+dst, "TEST_DIRECT="+direct)
			var exit *exec.ExitError
			if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 128+int(sig) {
				t.Fatalf("%v: child ended with %v", sig, err)
			}
			if got := entries(t, filepath.Dir(dst)); len(got) != 0 || read(t, src) != "content" {
				t.Errorf("%v: left behind %v", sig, got)
			}
		}
	}
}

func TestCopyRefusesLockedSource(t *testing.T) {
	src, dst := pair(t)
	if err := syscall.Chflags(src, ufImmutable); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Chflags(src, 0) })
	hook(t, func(string) error { t.Error("copied a locked file"); return nil })
	if err := copyThenRemove(src, dst); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("err = %v", err)
	}
	if got := entries(t, filepath.Dir(dst)); len(got) != 0 {
		t.Errorf("left behind %v", got)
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
