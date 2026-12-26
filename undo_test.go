package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setup(t *testing.T) (from, to string) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	return t.TempDir(), t.TempDir()
}

func take(t *testing.T, from, to, name string) (src, dst string) {
	t.Helper()
	src, dst = filepath.Join(from, name), filepath.Join(to, "new-"+name)
	write(t, src, name)
	if err := importFile(src, dst); err != nil {
		t.Fatal(err)
	}
	return src, dst
}

func wantUndoError(t *testing.T, substr string) {
	t.Helper()
	if _, err := undo(); err == nil || !strings.Contains(err.Error(), substr) {
		t.Fatalf("undo = %v, want an error containing %q", err, substr)
	}
}

func TestUndoWalksBack(t *testing.T) {
	from, to := setup(t)
	src1, dst1 := take(t, from, to, "one")
	src2, dst2 := take(t, from, to, "two")
	for _, want := range [][2]string{{src2, dst2}, {src1, dst1}} {
		if _, err := undo(); err != nil {
			t.Fatal(err)
		}
		gone(t, want[1])
		read(t, want[0])
	}
	wantUndoError(t, "nothing to undo")
}

func TestUndoNeverOverwrites(t *testing.T) {
	from, to := setup(t)
	src, dst := take(t, from, to, "one")
	write(t, src, "someone else")
	wantUndoError(t, "occupied")
	if read(t, src) != "someone else" || read(t, dst) != "one" {
		t.Fatal("files were changed")
	}
	// Freeing the path makes the same import undoable.
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if _, err := undo(); err != nil {
		t.Fatal(err)
	}
}

func TestUndoRefusesChangedAndGone(t *testing.T) {
	from, to := setup(t)
	src0, _ := take(t, from, to, "zero")
	_, dst1 := take(t, from, to, "one")
	src2, dst2 := take(t, from, to, "two")
	write(t, dst2, "edited")
	wantUndoError(t, "changed")
	gone(t, src2)
	if err := os.Remove(dst1); err != nil {
		t.Fatal(err)
	}
	wantUndoError(t, "gone")
	if _, err := undo(); err != nil {
		t.Fatal(err)
	}
	read(t, src0)
}

func TestImportRefusesExisting(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a"), filepath.Join(to, "a")
	write(t, src, "new")
	write(t, dst, "old")
	if err := importFile(src, dst); err != errExists {
		t.Fatalf("err = %v", err)
	}
	wantUndoError(t, "nothing to undo")
}
