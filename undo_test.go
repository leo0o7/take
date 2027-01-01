package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setup(t *testing.T) (from, to string) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("TAKE_TRASH_DIR", t.TempDir())
	return t.TempDir(), t.TempDir()
}

func take(t *testing.T, from, to, name string) (src, dst string) {
	t.Helper()
	src, dst = filepath.Join(from, name), filepath.Join(to, "new-"+name)
	write(t, src, name)
	if err := importFile("", src, dst); err != nil {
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

func TestUndoKeepsWhatItCannotUndo(t *testing.T) {
	from, to := setup(t)
	src0, _ := take(t, from, to, "zero")
	src1, dst1 := take(t, from, to, "one")

	// Gone, as on an unmounted volume: refused every time, then possible.
	away := dst1 + ".away"
	if err := os.Rename(dst1, away); err != nil {
		t.Fatal(err)
	}
	wantUndoError(t, "not there")
	wantUndoError(t, "--skip")
	if err := os.Rename(away, dst1); err != nil {
		t.Fatal(err)
	}
	// A new inode alone, as after some remounts, is not a change.
	info, _ := os.Stat(dst1)
	if err := os.Rename(dst1, away); err != nil {
		t.Fatal(err)
	}
	write(t, dst1, "one")
	later := info.ModTime().Add(time.Second)
	if err := os.Chtimes(dst1, later, later); err != nil {
		t.Fatal(err)
	}
	if _, err := undo(); err != nil {
		t.Fatal(err)
	}
	read(t, src1)

	src2, dst2 := take(t, from, to, "two")
	write(t, dst2, "edited")
	wantUndoError(t, "changed")
	wantUndoError(t, "changed")
	gone(t, src2)
	if rs, err := skipUndo(); err != nil || len(rs) != 1 || rs[0].To != dst2 {
		t.Fatalf("skipUndo = %+v, %v", rs, err)
	}
	read(t, dst2)
	if _, err := undo(); err != nil {
		t.Fatal(err)
	}
	read(t, src0)
	if _, err := skipUndo(); err == nil {
		t.Fatal("skipped with an empty history")
	}
}

func TestUndoNamesMissingFolder(t *testing.T) {
	from, to := setup(t)
	sub := filepath.Join(from, "folder")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	_, dst := take(t, sub, to, "one")
	if err := os.Remove(sub); err != nil {
		t.Fatal(err)
	}
	wantUndoError(t, "the original folder "+sub+" no longer exists")
	read(t, dst)
}

func TestUndoSaysWhenTheLogCannotBeUpdated(t *testing.T) {
	from, to := setup(t)
	src, dst := take(t, from, to, "one")
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	wantUndoError(t, "restored "+dst+" to "+src+", but the history could not be updated")
	read(t, src)
}

func TestDamagedLog(t *testing.T) {
	from, to := setup(t)
	take(t, from, to, "one")
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "log.jsonl")
	good := read(t, log)
	for _, bad := range []string{good + "}", good + `{"from":`, "garbage", "{}"} {
		write(t, log, bad)
		wantUndoError(t, log+" is damaged")
		wantUndoError(t, "move it aside")
	}
}

func TestImportRefusesExisting(t *testing.T) {
	from, to := setup(t)
	src, dst := filepath.Join(from, "a"), filepath.Join(to, "a")
	write(t, src, "new")
	write(t, dst, "old")
	if err := importFile("", src, dst); err != errExists {
		t.Fatalf("err = %v", err)
	}
	wantUndoError(t, "nothing to undo")
}
