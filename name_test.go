package main

import "testing"

func TestSuggestName(t *testing.T) {
	for in, want := range map[string]string{
		"My Report (1).PDF":                     "my-report.pdf",
		"a_b  c--d.txt":                         "a-b-c-d.txt",
		"Screenshot 2026-12-26 at 10.01.02.png": "screenshot-2026-12-26-at-10-01-02.png",
		"photo (1) (2).JPG":                     "photo.jpg",
		"Annual (2024).pdf":                     "annual-2024.pdf",
		"Backup.TAR.GZ":                         "backup.tar.gz",
		"My Src (3).tar.gz":                     "my-src.tar.gz",
		"Überblick – Année.docx":                "überblick-année.docx",
		"README":                                "readme",
		"notes 1.2":                             "notes-1-2",
		"###.pdf":                               "file.pdf",
		"  [final]!! v2 .zip":                   "final-v2.zip",
	} {
		if got := suggestName(in); got != want {
			t.Errorf("suggestName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFinalName(t *testing.T) {
	for _, c := range []struct{ original, typed, want string }{
		{"a.pdf", "My Name", "My Name.pdf"},
		{"a.PDF", "x", "x.PDF"},
		{"a.pdf", "x.txt", "x.txt"},
		{"a.tar.gz", "x", "x.tar.gz"},
		{"a.pdf", "v 1.2", "v 1.2.pdf"},
		{"a.pdf", "x.", "x.pdf"},
		{"README", "x", "x"},
	} {
		got, err := finalName(c.original, c.typed)
		if err != nil || got != c.want {
			t.Errorf("finalName(%q, %q) = %q, %v, want %q", c.original, c.typed, got, err, c.want)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", "/", "a\x1bb"} {
		if got, err := finalName("a.pdf", bad); err == nil {
			t.Errorf("finalName(%q) = %q, want an error", bad, got)
		}
	}
}

func TestPrintable(t *testing.T) {
	if got := printable("a\x1b[31m\n\tb\u202egpj.exe"); got != "a[31mbgpj.exe" {
		t.Errorf("printable = %q", got)
	}
}
