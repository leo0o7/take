package main

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBatchIsUndoneTogether(t *testing.T) {
	from, to := setup(t)
	src1, dst1 := filepath.Join(from, "one"), filepath.Join(to, "new-one")
	src2, dst2 := filepath.Join(from, "two"), filepath.Join(to, "new-two")
	write(t, src1, "one")
	write(t, src2, "two")
	if err := importFile("b1", src1, dst1); err != nil {
		t.Fatal(err)
	}
	if err := importFile("b1", src2, dst2); err != nil {
		t.Fatal(err)
	}
	done, err := undo()
	if err != nil || len(done) != 2 {
		t.Fatalf("undo = %d entries, %v; want both", len(done), err)
	}
	gone(t, dst1)
	gone(t, dst2)
	read(t, src1)
	read(t, src2)
	wantUndoError(t, "nothing to undo")
}

func TestBatchKeepsWhatCannotBeUndone(t *testing.T) {
	from, to := setup(t)
	src1, dst1 := filepath.Join(from, "one"), filepath.Join(to, "new-one")
	src2, dst2 := filepath.Join(from, "two"), filepath.Join(to, "new-two")
	write(t, src1, "one")
	write(t, src2, "two")
	if err := importFile("b1", src1, dst1); err != nil {
		t.Fatal(err)
	}
	if err := importFile("b1", src2, dst2); err != nil {
		t.Fatal(err)
	}
	// The earlier file changed, so the batch is undone as far as possible.
	write(t, dst1, "changed since")
	done, err := undo()
	if err == nil || len(done) != 1 || done[0].To != dst2 || !strings.Contains(err.Error(), "undid 1 of 2") {
		t.Fatalf("undo = %v, %v; want the later file undone and an error", done, err)
	}
	gone(t, dst2)
	read(t, src2)
	if read(t, dst1) != "changed since" {
		t.Fatal("a changed file was touched")
	}
	// The remaining entry is still there and still refused.
	wantUndoError(t, "appears to have changed")
}

func TestSuggestAllRefusesClashes(t *testing.T) {
	dir := t.TempDir()
	s := &session{Dest: dir, Files: []entry{{Path: "/x/a (1).pdf", Name: "a (1).pdf"}, {Path: "/x/a.pdf", Name: "a.pdf"}}}
	if _, err := s.suggestAll([]int{0, 1}, actionMove); err == nil || !strings.Contains(err.Error(), "both be called a.pdf") {
		t.Fatalf("suggestAll = %v; want the clash", err)
	}
	write(t, filepath.Join(dir, "b.pdf"), "x")
	s.Files = []entry{{Path: "/x/b.pdf", Name: "b.pdf"}}
	if names, err := s.suggestAll([]int{0}, actionMove); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("suggestAll = %v, %v; want the existing file refused", names, err)
	}
	s.Files = []entry{{Path: "/x/c.pdf", Name: "c.pdf"}, {Path: "/x/d.pdf", Name: "d.pdf"}}
	if names, err := s.suggestAll([]int{0, 1}, actionMove); err != nil || !reflect.DeepEqual(names, []string{"c.pdf", "d.pdf"}) {
		t.Fatalf("suggestAll = %v, %v; want both suggested", names, err)
	}
}

func TestChosenIndexes(t *testing.T) {
	for args, want := range map[string][]int{
		"0 2":   {0, 2},
		"1":     {1},
		"3":     nil,
		"-1":    nil,
		"":      nil,
		"x":     nil,
		"0 9 1": nil,
	} {
		var in []string
		if args != "" {
			in = strings.Fields(args)
		}
		if got := chosenIndexes(in, 3); !reflect.DeepEqual(got, want) {
			t.Errorf("chosenIndexes(%q) = %v, want %v", args, got, want)
		}
	}
}

func TestRenameHeaderCountsFiles(t *testing.T) {
	dir := t.TempDir()
	s := &session{Files: []entry{{Path: "/x/a.pdf", Name: "a.pdf"}, {Path: "/x/b.pdf", Name: "b.pdf"}},
		Dest: dir, Chosen: []int{0, 1}, Step: 1, Action: actionMove}
	if h := s.header("c.pdf"); !strings.Contains(h, "(2 of 2)") || !strings.HasSuffix(h, "as c.pdf") {
		t.Fatalf("header = %q", h)
	}
	if p := s.namePrompt(); !strings.Contains(p, "2/2") {
		t.Fatalf("prompt = %q", p)
	}
}
