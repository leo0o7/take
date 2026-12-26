package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestHowToOpen(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct {
		content string
		want    opener
	}{
		"notes.md":     {"# hi\n", openEditor},
		"empty":        {"", openEditor},
		"page.html":    {"<script>x()</script>\n", openEditor},
		"main.go":      {"package main\n", openEditor},
		"a.command":    {"#!/bin/sh\nrm -rf x\n", openEditor},
		"b.sh":         {"\x00\x01\x02", openEditor},
		"noext":        {"#!/bin/sh\n", openEditor},
		"x.terminal":   {"<?xml version=\"1.0\"?>\n", openEditor},
		"y.terminal":   {"bplist00\x00\x00\x00", openRefused},
		"wide.html":    {"<\x00h\x00t\x00m\x00l\x00", openRefused},
		"doc.pdf":      {"%PDF-1.4\nall ascii\n", openSystem},
		"pic.PNG":      {"\x89PNG\r\n\x1a\n\x00\x00\x00", openSystem},
		"song.mp3":     {"ID3\x00\x00\x00", openSystem},
		"disk.dmg":     {"\x00\x00\x00\x00", openSystem},
		"program":      {"\xcf\xfa\xed\xfe\x00\x00\x00", openRefused},
		"program.pdf":  {"\xcf\xfa\xed\xfe\x00\x00\x00", openRefused},
		"alias.pdf":    {"book\x00\x00\x00\x00mark\x00\x00", openRefused},
		"setup.pkg":    {"xar!\x00\x00\x00", openRefused},
		"tool.jar":     {"PK\x03\x04\x00\x00", openRefused},
		"macro.docm":   {"PK\x03\x04\x00\x00", openRefused},
		"unknown.blob": {"\x00\x01\x02", openRefused},
		"archive.docx": {"PK\x03\x04\x00\x00", openSystem},
	} {
		// The answer does not depend on the permissions: FAT sets them all.
		for _, mode := range []os.FileMode{0o644, 0o777} {
			path := filepath.Join(dir, name)
			write(t, path, c.content)
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			if got, err := howToOpen(path); err != nil || got != c.want {
				t.Errorf("%s (%v): %v, %v; want %v", name, mode, got, err, c.want)
			}
		}
	}
}

func TestBlankEditor(t *testing.T) {
	// A blank $EDITOR means nvim, here a stand-in; the file itself is not run.
	if os.Getenv("TAKE_TEST_EDIT") != "" {
		editCommand(os.Getenv("TAKE_TEST_EDIT")).Run()
		os.Exit(0)
	}
	dir := t.TempDir()
	file, nvim := filepath.Join(dir, "a.sh"), filepath.Join(dir, "nvim")
	write(t, file, "echo ran\n")
	write(t, nvim, "#!/bin/sh\necho \"edited $1\"\n")
	for _, p := range []string{file, nvim} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBlankEditor$")
	cmd.Env = append(os.Environ(), "TAKE_TEST_EDIT="+file, "EDITOR=  ", "PATH="+dir)
	out, err := cmd.Output()
	if err != nil || string(out) != "edited "+file+"\n" {
		t.Errorf("out = %q, %v", out, err)
	}
}
