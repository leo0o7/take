package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func threeFiles() *session {
	return &session{Dest: "/nowhere", Chosen: []int{0, 1, 2}, Files: []entry{
		{Name: "Report (1).pdf"}, {Name: "notes.md"}, {Name: "Extra Copy.txt"},
	}}
}

func TestBodyLinesIgnoresCommentsAndBlanks(t *testing.T) {
	got := bodyLines("# a comment\n\nreport.pdf\t# Report (1).pdf\n  # indented\nnotes.md\t# notes.md\n")
	want := []string{"report.pdf\t# Report (1).pdf", "notes.md\t# notes.md"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("bodyLines = %q", got)
	}
}

func TestMatchNamesFollowsTheOriginalNotTheOrder(t *testing.T) {
	s := threeFiles()
	idx, names, err := s.matchNames([]string{"notes-2.md\t# notes.md", "report.pdf\t# Report (1).pdf"})
	if err != nil || !reflect.DeepEqual(idx, []int{1, 0}) || !reflect.DeepEqual(names, []string{"notes-2.md", "report.pdf"}) {
		t.Fatalf("matchNames = %v %v %v", idx, names, err)
	}
}

func TestMatchNamesRefusesWhatItCannotMatch(t *testing.T) {
	s := threeFiles()
	for lines, want := range map[string]string{
		"new.pdf":                              "no tab",
		"new.pdf\t# Unknown.pdf":               "must stay as it was",
		"a.pdf\t# notes.md\nb.pdf\t# notes.md": "listed twice",
	} {
		_, _, err := s.matchNames(strings.Split(lines, "\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("matchNames(%q) = %v, want %q", lines, err, want)
		}
	}
}

func TestEditNamesSavesWhatTheEditorLeftAndSkipsDeleted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.json")
	// A stand-in editor: keeps notes.md, renames the PDF, deletes the text file.
	script := filepath.Join(dir, "editor.sh")
	write(t, script, "#!/bin/sh\nprintf 'report.pdf\\t# Report (1).pdf\\nnotes.md\\t# notes.md\\n' > \"$1\"\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", script)
	s := threeFiles()
	s.Dest = dir
	if err := s.editNames(path); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.Chosen, []int{0, 1}) || !reflect.DeepEqual(s.Names, []string{"report.pdf", "notes.md"}) {
		t.Fatalf("chosen %v, names %v", s.Chosen, s.Names)
	}
}

func TestEditNamesCancelsWithoutChanges(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EDITOR", "true")
	s := threeFiles()
	s.Dest = dir
	if err := s.editNames(filepath.Join(dir, "session.json")); err != nil {
		t.Fatal(err)
	}
	if len(s.Chosen) != 0 || len(s.Names) != 0 || s.Notice != "" {
		t.Fatalf("not cancelled: chosen %v names %v notice %q", s.Chosen, s.Names, s.Notice)
	}
}

func TestRenameFlagIsRemembered(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if loadRename() {
		t.Fatal("rename mode is on before anything was set")
	}
	saveRename(true)
	if !loadRename() {
		t.Fatal("rename mode was not remembered")
	}
	saveRename(false)
	if loadRename() {
		t.Fatal("rename mode was not turned off")
	}
}
