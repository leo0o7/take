package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"old.txt", ".hidden", "a.crdownload", "b.part", "c.download", "new.txt"} {
		write(t, filepath.Join(dir, name), name)
		time.Sleep(5 * time.Millisecond)
	}
	// Sorting is by Date Added, so an old modification time must not matter.
	long := time.Now().Add(-1000 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "new.txt"), long, long); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("old.txt", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, ok := addedTime(filepath.Join(dir, "old.txt")); !ok {
		t.Fatal("no Date Added")
	}
	files, err := listFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Name != "new.txt" || files[1].Name != "old.txt" {
		t.Errorf("listFiles = %+v", files)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
