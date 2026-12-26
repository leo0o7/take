package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHowToOpen(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct {
		content string
		mode    os.FileMode
		want    opener
	}{
		"notes.md":     {"# hi\n", 0o644, openEditor},
		"empty":        {"", 0o644, openEditor},
		"main.go":      {"package main\n", 0o755, openEditor},
		"a.command":    {"#!/bin/sh\nrm -rf x\n", 0o755, openEditor},
		"b.sh":         {"\x00\x01\x02", 0o755, openEditor},
		"noext":        {"#!/bin/sh\n", 0o755, openEditor},
		"x.terminal":   {"<?xml version=\"1.0\"?>\n", 0o644, openEditor},
		"y.terminal":   {"bplist00\x00\x00\x00", 0o644, openRefused},
		"doc.pdf":      {"%PDF-1.4\nall ascii\n", 0o644, openSystem},
		"pic.png":      {"\x89PNG\r\n\x1a\n\x00\x00\x00", 0o644, openSystem},
		"run.png":      {"\x89PNG\r\n\x1a\n\x00\x00\x00", 0o755, openRefused},
		"program":      {"\xcf\xfa\xed\xfe\x00\x00\x00", 0o644, openRefused},
		"alias":        {"book\x00\x00\x00\x00mark\x00\x00", 0o644, openRefused},
		"setup.pkg":    {"xar!\x00\x00\x00", 0o644, openRefused},
		"program.pdf":  {"\xcf\xfa\xed\xfe\x00\x00\x00", 0o644, openRefused},
		"archive.docx": {"PK\x03\x04\x00\x00", 0o644, openSystem},
	} {
		path := filepath.Join(dir, name)
		write(t, path, c.content)
		if err := os.Chmod(path, c.mode); err != nil {
			t.Fatal(err)
		}
		if got, err := howToOpen(path, c.mode); err != nil || got != c.want {
			t.Errorf("%s: %v, %v; want %v", name, got, err, c.want)
		}
	}
}
