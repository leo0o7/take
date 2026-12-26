package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoppingTheWarmerDoesNotWaitForTools(t *testing.T) {
	bin := t.TempDir()
	write(t, filepath.Join(bin, "sips"), "#!/bin/sh\nexec /bin/sleep 30\n")
	os.Chmod(filepath.Join(bin, "sips"), 0o755)
	t.Setenv("PATH", bin)
	src, cache := t.TempDir(), t.TempDir()
	var files []entry
	for _, n := range []string{"a.png", "b.png", "c.png", "d.png"} {
		write(t, filepath.Join(src, n), "x")
		files = append(files, entry{Path: filepath.Join(src, n), Name: n})
	}
	stop := startWarming(context.Background(), cache, files)
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	stop()
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("stopping took %v", d)
	}
	if left, _ := filepath.Glob(filepath.Join(cache, "*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
