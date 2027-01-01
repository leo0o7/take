package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestHeaderShowsResultingName(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "taken.pdf"), "x")
	s := &session{Files: []entry{{Path: "/nowhere/a.PDF", Name: "a.PDF"}}, Dest: dir, Chosen: []int{0}}
	for typed, want := range map[string]string{
		"  report ": "\nas report.PDF",
		"x.txt":     "\nas x.txt",
		"a/b":       `✗ the name cannot contain "/"`,
		"taken.pdf": "✗ taken.pdf already exists",
	} {
		if got := s.header(typed); !strings.HasSuffix(got, want) {
			t.Errorf("header(%q) = %q, want suffix %q", typed, got, want)
		}
	}
}
