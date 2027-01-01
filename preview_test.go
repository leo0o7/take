package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func need(t *testing.T, tool string) {
	t.Helper()
	if _, err := exec.LookPath(tool); err != nil {
		t.Skip(tool + " is not installed")
	}
}

func shown(t *testing.T, path string, p previewer) string {
	t.Helper()
	var out bytes.Buffer
	p.out = &out
	if p.cols == 0 {
		p.cols, p.rows = 40, 20
	}
	if p.cache == "" {
		p.cache = t.TempDir()
	}
	p.show(context.Background(), entry{Path: path, Name: filepath.Base(path), Added: time.Now()})
	return out.String()
}

func writePNG(t *testing.T, path string, w, h int) {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	write(t, path, b.String())
}

func TestCleanText(t *testing.T) {
	in := "a\x1b[31mred\x1b[0m\x1b]0;title\x07b\x1b_Ga=T;xx\x1b\\c\r\nd\x00\x08\u202e\U0010EEEE\te\x1b]unterminated\nf\x9b"
	want := "aredbc\nd\te\nf\uFFFD"
	if got := cleanText(in); got != want {
		t.Errorf("cleanText = %q, want %q", got, want)
	}
}

func TestTextPreview(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.txt")
	write(t, path, "hello\x1b]52;c;ZXZpbA==\x07 world\n"+strings.Repeat("line\n", 2*previewLines))
	got := shown(t, path, previewer{})
	if strings.Contains(got, "\x1b]") || !strings.Contains(got, "world") || !strings.HasSuffix(got, "…") {
		t.Errorf("unexpected preview %.80q", got)
	}
	if n := strings.Count(got, "\n"); n > previewLines {
		t.Errorf("%d lines", n)
	}
}

func TestBinaryAndOfficeShowDetails(t *testing.T) {
	for _, name := range []string{"blob.bin", "deck.pptx", "empty", "broken.zip", "broken.png"} {
		path := filepath.Join(t.TempDir(), name)
		data := "PK\x00\x01\x02"
		if name == "empty" {
			data = ""
		}
		write(t, path, data)
		if got := shown(t, path, previewer{graphics: true}); !strings.Contains(got, "Kind ") || !strings.Contains(got, "Size ") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestSpecialFilesAreNotOpened(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe.txt")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := shown(t, path, previewer{}); got != "the file is gone" {
		t.Errorf("%q", got)
	}
}

func TestArchiveListing(t *testing.T) {
	need(t, "bsdtar")
	path := filepath.Join(t.TempDir(), "a.zip")
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range []string{"dir/日本.txt", "evil\x1b[2Jname"} {
		if _, err := z.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	z.Close()
	write(t, path, b.String())
	got := shown(t, path, previewer{})
	if !strings.Contains(got, "dir/日本.txt") || strings.Contains(got, "\x1b") {
		t.Errorf("%q", got)
	}
}

func TestImagePreview(t *testing.T) {
	need(t, "sips")
	path := filepath.Join(t.TempDir(), "pic.png")
	writePNG(t, path, 400, 200)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	got := shown(t, path, previewer{graphics: true, cache: cache, cols: 40, rows: 20})
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	thumb := thumbPath(cache, path, info)
	// 40 columns of a 2:1 picture are 10 rows, sent by path.
	if !strings.Contains(got, "t=f") || !strings.Contains(got, "c=40,r=10") ||
		!strings.Contains(got, base64.StdEncoding.EncodeToString([]byte(thumb))) {
		t.Errorf("%.200q", got)
	}
	if n := strings.Count(got, "\n"); n != 9 {
		t.Errorf("%d line breaks", n)
	}
	if left, _ := filepath.Glob(filepath.Join(cache, tmpPrefix+"*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Error("the source changed")
	}
	// A changed file gets a new thumbnail.
	writePNG(t, path, 100, 100)
	info, _ = os.Lstat(path)
	if thumbPath(cache, path, info) == thumb {
		t.Error("the key did not change")
	}
	if got := shown(t, path, previewer{cache: cache}); strings.Contains(got, "\x1b") || !strings.Contains(got, "PNG file") {
		t.Errorf("without graphics: %q", got)
	}
}

// Every EXIF orientation, checked on where the corners of the picture land.
func TestOrientationIsApplied(t *testing.T) {
	need(t, "sips")
	dir := t.TempDir()
	colors := []color.RGBA{{255, 0, 0, 255}, {0, 255, 0, 255}, {0, 0, 255, 255}, {255, 255, 255, 255}}
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for y := range 32 {
		for x := range 64 {
			img.Set(x, y, colors[y/16*2+x/32])
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	plain, jpg := filepath.Join(dir, "plain.png"), filepath.Join(dir, "a.jpg")
	write(t, plain, b.String())
	if err := exec.Command("sips", "-s", "format", "jpeg", "-s", "formatOptions", "best", plain, "--out", jpg).Run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(jpg)
	if err != nil {
		t.Fatal(err)
	}

	// The corners as they should appear: top left, top right, bottom left,
	// bottom right, as indexes into colors.
	want := [][4]int{1: {0, 1, 2, 3}, {1, 0, 3, 2}, {3, 2, 1, 0}, {2, 3, 0, 1},
		{0, 2, 1, 3}, {2, 0, 3, 1}, {3, 1, 2, 0}, {1, 3, 0, 2}}
	for o := 1; o <= 8; o++ {
		exif := "\xff\xe1\x00\x22Exif\x00\x00MM\x00*\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00" +
			string(rune(o)) + "\x00\x00\x00\x00\x00\x00"
		path := filepath.Join(dir, fmt.Sprintf("%d.jpg", o))
		write(t, path, string(data[:2])+exif+string(data[2:]))
		thumb, err := thumbnail(context.Background(), dir, path)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(thumb)
		if err != nil {
			t.Fatal(err)
		}
		got, err := png.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		w, h := got.Bounds().Dx(), got.Bounds().Dy()
		if (w > h) != (o < 5) {
			t.Errorf("orientation %d: %dx%d", o, w, h)
		}
		for corner, c := range want[o] {
			r, g, bl, _ := got.At(w/8+corner%2*w*3/4, h/8+corner/2*h*3/4).RGBA()
			near := func(v uint32, w uint8) bool { return (v > 0x8000) == (w > 128) }
			if !near(r, colors[c].R) || !near(g, colors[c].G) || !near(bl, colors[c].B) {
				t.Errorf("orientation %d, corner %d: got %x %x %x, want colour %d", o, corner, r, g, bl, c)
			}
		}
	}
}

func TestPruneOnlyRemovesThumbnails(t *testing.T) {
	dir := t.TempDir()
	name := func(c string) string { return filepath.Join(dir, "take-"+strings.Repeat(c, 32)+".png") }
	for i, c := range []string{"a", "b", "c"} {
		write(t, name(c), "1234567890")
		at := time.Now().Add(time.Duration(i-10) * time.Hour)
		os.Chtimes(name(c), at, at)
	}
	other := filepath.Join(dir, "holiday.png")
	write(t, other, "mine")
	prune(dir, 2, 1<<20)
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 3 {
		t.Errorf("by count: %v", left)
	}
	prune(dir, 2, 15)
	left, _ = filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 2 || left[1] != name("c") && left[0] != name("c") {
		t.Errorf("by size: %v", left)
	}
}

func TestRunToolLimits(t *testing.T) {
	ctx := context.Background()
	out, truncated, err := runTool(ctx, time.Second*5, 10, nil, "yes")
	if len(out) != 10 || !truncated || err != nil {
		t.Errorf("%q %v %v", out, truncated, err)
	}
	start := time.Now()
	if _, _, err := runTool(ctx, 100*time.Millisecond, 10, nil, "sleep", "10"); err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("not stopped: %v after %v", err, time.Since(start))
	}
}

func TestPreviewStaysOnTheChosenFile(t *testing.T) {
	dir := t.TempDir()
	s := &session{Chosen: nil}
	for _, n := range []string{"one.txt", "two.txt"} {
		write(t, filepath.Join(dir, n), "this is "+n)
		s.Files = append(s.Files, entry{Path: filepath.Join(dir, n), Name: n})
	}
	t.Setenv("PATH", "") // no bat
	t.Setenv("TAKE_CACHE_DIR", t.TempDir())
	preview := func(args ...string) string {
		var out bytes.Buffer
		if err := s.preview(filepath.Join(dir, "session.json"), args, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := preview("1"); got != "this is two.txt" {
		t.Errorf("%q", got)
	}
	if got := preview(); got != "" {
		t.Errorf("no match: %q", got)
	}
	s.Chosen = []int{0}
	if got := preview("1"); got != "this is one.txt" {
		t.Errorf("naming: %q", got)
	}
}

// fakeTool puts a shell script in place of a tool on the PATH.
func fakeTool(t *testing.T, bin, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestThumbnailsOfPDFs(t *testing.T) {
	const succeed = `: > "$5/x.pdf.png"`
	for _, c := range []struct {
		name, pdfinfo string
		made          bool
	}{
		{"readable", "exit 0", true},
		{"broken", `echo "Syntax Error: Couldn't read xref table" >&2; exit 1`, false},
		{"password", `echo "Command Line Error: Incorrect password" >&2; exit 1`, true},
		{"no pdfinfo", "", true},
	} {
		bin, dir := t.TempDir(), t.TempDir()
		t.Setenv("PATH", bin)
		if c.pdfinfo != "" {
			fakeTool(t, bin, "pdfinfo", c.pdfinfo)
		}
		ran := filepath.Join(dir, "ran")
		fakeTool(t, bin, "qlmanage", "echo >> '"+ran+"'; "+succeed)
		path := filepath.Join(dir, "a.pdf")
		write(t, path, "x")
		_, err := thumbnail(context.Background(), filepath.Join(dir, "cache"), path)
		if _, statErr := os.Stat(ran); (err == nil) != c.made || (statErr == nil) != c.made {
			t.Errorf("%s: %v, qlmanage %v", c.name, err, statErr)
		}
	}
}

func TestFailedThumbnailsAreRemembered(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	ran, path, cache := filepath.Join(dir, "ran"), filepath.Join(dir, "a.pdf"), filepath.Join(dir, "cache")
	write(t, path, "x")
	try := func() int {
		if _, err := thumbnail(context.Background(), cache, path); err == nil {
			t.Fatal("no error")
		}
		data, _ := os.ReadFile(ran)
		return len(data)
	}
	// Neither a missing tool nor one killed from outside is remembered.
	try()
	fakeTool(t, bin, "qlmanage", "echo >> '"+ran+"'; kill -INT $$")
	try()
	if n := try(); n != 2 {
		t.Errorf("after being killed: ran %d times", n)
	}
	fakeTool(t, bin, "qlmanage", "echo >> '"+ran+"'")
	try()
	if n := try(); n != 3 {
		t.Errorf("after failing: ran %d times", n)
	}
	// A changed file is tried again.
	write(t, path, "changed")
	if n := try(); n != 4 {
		t.Errorf("changed file: ran %d times", n)
	}
	markers, _ := filepath.Glob(filepath.Join(cache, "take-*"+failedExt))
	if len(markers) != 2 || !cacheName.MatchString(filepath.Base(markers[0])) {
		t.Errorf("markers: %v", markers)
	}
	prune(cache, 0, 0)
	if left, _ := filepath.Glob(filepath.Join(cache, "*")); len(left) != 0 {
		t.Errorf("not pruned: %v", left)
	}
}

func TestPruneLeavesOtherDirectoriesAlone(t *testing.T) {
	dir := t.TempDir()
	keep := []string{
		"take-tmp-photos/image.png", // not a name MkdirTemp makes
		"take-tmp-123/holiday.png",  // such a name, holding something else
	}
	drop := []string{"take-tmp-456/image.png", "take-tmp-456/doc.pdf.png", "take-tmp-456/a.DOCX.png"}
	old := time.Now().Add(-2 * time.Hour)
	for _, name := range append(keep, drop...) {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o700)
		write(t, filepath.Join(dir, name), "x")
		os.Chtimes(filepath.Join(dir, filepath.Dir(name)), old, old)
	}
	prune(dir, 10, 1<<20)
	for _, name := range keep {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "take-tmp-456")); err == nil {
		t.Error("the leftover directory stayed")
	}
}

func TestImageSizeLimits(t *testing.T) {
	need(t, "sips")
	dir := t.TempDir()
	for _, c := range []struct{ w, h, wantW, wantH int }{
		{300, 100, 300, 100},    // not enlarged
		{2400, 1200, 1200, 600}, // shrunk
	} {
		path := filepath.Join(dir, fmt.Sprintf("%d.png", c.w))
		writePNG(t, path, c.w, c.h)
		thumb, err := thumbnail(context.Background(), dir, path)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(thumb)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(f)
		f.Close()
		if err != nil || cfg.Width != c.wantW || cfg.Height != c.wantH {
			t.Errorf("%dx%d gave %dx%d, %v", c.w, c.h, cfg.Width, cfg.Height, err)
		}
	}

	// One of more than maxPixels is refused.
	path := filepath.Join(dir, "huge.png")
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, image.NewGray(image.Rect(0, 0, 13000, 13000))); err != nil {
		t.Fatal(err)
	}
	write(t, path, b.String())
	if got := shown(t, path, previewer{graphics: true}); !strings.Contains(got, "PNG file") {
		t.Errorf("%q", got)
	}
}

func TestToggleOnlyOnPDFs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	s := &session{Chosen: nil, Files: []entry{{Name: "a.txt"}, {Name: "b.pdf"}}}
	toggled := func(args ...string) bool {
		if err := s.toggleText(path, args); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(textFlag(path))
		return err == nil
	}
	if toggled("0") || toggled() {
		t.Error("toggled away from a PDF")
	}
	if !toggled("1") || !toggled("0") || toggled("1") {
		t.Error("toggling a PDF")
	}
	s.Chosen = []int{1}
	if !toggled("0") {
		t.Error("toggling while naming a PDF")
	}
}
