package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// No test may reach the real Trash.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "take-test-trash-")
	if err != nil {
		panic(err)
	}
	os.Setenv("TAKE_TRASH_DIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestCopyKeepsSourceAndMetadata(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a"), filepath.Join(to, "b")
	write(t, src, "content")
	const attr = "com.apple.quarantine"
	if err := exec.Command("xattr", "-w", attr, "0083;6942a000;Safari;", src).Run(); err != nil {
		t.Fatal(err)
	}
	// A locked source can be copied; the copy is not locked.
	if err := exec.Command("chflags", "uchg", src).Run(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { exec.Command("chflags", "nouchg", src).Run() })
	before, _ := os.Stat(src)
	if err := copyFile("", src, dst); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if read(t, src) != "content" || read(t, dst) != "content" || !after.ModTime().Equal(before.ModTime()) {
		t.Error("the copy or the source is wrong")
	}
	if out, err := exec.Command("xattr", "-p", attr, dst).Output(); err != nil || !strings.Contains(string(out), "Safari") {
		t.Errorf("quarantine = %q, %v", out, err)
	}
	if err := copyFile("", src, dst); !errors.Is(err, errExists) {
		t.Fatalf("err = %v, want errExists", err)
	}
	rs, err := undo()
	if err != nil || len(rs) != 1 || rs[0].Kind != recordCopy {
		t.Fatalf("undo = %+v, %v", rs, err)
	}
	gone(t, dst)
	read(t, src)
	read(t, filepath.Join(os.Getenv("TAKE_TRASH_DIR"), "b"))
	wantUndoError(t, "nothing to undo")
}

func TestUndoKeepsChangedCopy(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a"), filepath.Join(to, "a")
	write(t, src, "content")
	if err := copyFile("", src, dst); err != nil {
		t.Fatal(err)
	}
	write(t, dst, "edited")
	wantUndoError(t, "changed")
	if read(t, dst) != "edited" || read(t, src) != "content" {
		t.Fatal("files were changed")
	}
}

// Entries written before there were kinds are moves.
func TestOldLogEntry(t *testing.T) {
	from, to := setup(t)
	src, dst := take(t, from, to, "one")
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "log.jsonl")
	if strings.Contains(read(t, log), "kind") {
		t.Fatal("a move is not logged as before")
	}
	if _, err := undo(); err != nil {
		t.Fatal(err)
	}
	gone(t, dst)
	read(t, src)
}

func TestSystemTrashReportsErrors(t *testing.T) {
	// Only a path that does not exist: nothing may reach the real Trash.
	if _, err := systemTrash(filepath.Join(t.TempDir(), "nothing")); err == nil {
		t.Fatal("no error")
	}
}
