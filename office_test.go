package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// writeParts makes a ZIP of the given names and contents.
func writeParts(t *testing.T, path string, parts ...string) {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for i := 0; i < len(parts); i += 2 {
		w, err := z.Create(parts[i])
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(parts[i+1]))
	}
	z.Close()
	write(t, path, b.String())
}

const relNS = `xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`

func writeXLSX(t *testing.T, path, sheet string) {
	t.Helper()
	writeParts(t, path,
		"xl/workbook.xml", `<workbook `+relNS+`><sheets><sheet name="Budget" sheetId="1" r:id="rId7"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="rId7" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/sharedStrings.xml", `<sst><si><t>Item</t></si><si><r><t>Co</t></r><r><t>st</t></r><rPh><t>no</t></rPh></si></sst>`,
		"xl/worksheets/sheet1.xml", `<worksheet><sheetData>`+sheet+`</sheetData></worksheet>`)
}

func TestSpreadsheetText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.xlsx")
	writeXLSX(t, path, `<row><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>`+
		`<row><c r="A2" t="inlineStr"><is><t>Pens&#x9B;[2J&#10;red</t></is></c><c r="C2"><f>1+1</f><v>2</v></c>`+
		`<c r="ZZZZZZZZZZZZ2"><v>far</v></c><c r="D2" t="s"><v>99</v></c></row>`)
	got := shown(t, path, previewer{})
	want := "── Budget ──\nItem | Cost\nPens[2J red |  | 2 | … | …"
	if _, text, _ := strings.Cut(got, "\n"); text != want || !strings.HasPrefix(got, "XLSX · ") {
		t.Errorf("%q", got)
	}
}

func TestPresentationText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.pptx")
	slide := func(s string) string {
		return `<p:sld xmlns:p="p" xmlns:a="a"><a:p><a:r><a:t>` + s + `</a:t></a:r><a:r><a:t>!</a:t></a:r></a:p></p:sld>`
	}
	writeParts(t, path,
		// The order is the presentation's, not that of the file names.
		"ppt/presentation.xml", `<p:presentation xmlns:p="p" `+relNS+`><p:sldIdLst><p:sldId id="256" r:id="b"/><p:sldId id="257" r:id="a"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels", `<Relationships><Relationship Id="a" Target="slides/slide1.xml"/><Relationship Id="b" Target="/ppt/slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide1.xml", slide("last"),
		"ppt/slides/slide2.xml", slide("first"))
	got := shown(t, path, previewer{})
	if _, text, _ := strings.Cut(got, "\n"); text != "── slide 1 ──\nfirst!\n── slide 2 ──\nlast!" {
		t.Errorf("%q", got)
	}
}

func TestHugeSpreadsheetIsBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.xlsx")
	writeXLSX(t, path, strings.Repeat(`<row><c r="A1" t="inlineStr"><is><t>x</t></is></c></row>`, 1_000_000))
	start := time.Now()
	got := shown(t, path, previewer{})
	if n := strings.Count(got, "\n"); n > previewLines+1 || time.Since(start) > toolTimeout {
		t.Errorf("%d lines in %v", n, time.Since(start))
	}
	// A part cut off by the read limit shows what came before.
	defer func(n int64) { maxPartBytes = n }(maxPartBytes)
	maxPartBytes = 600
	if got := shown(t, path, previewer{}); !strings.Contains(got, "\nx\nx") || strings.Contains(got, "Kind ") {
		t.Errorf("%q", got)
	}
}

func TestTextutilFormats(t *testing.T) {
	need(t, "textutil")
	dir := t.TempDir()
	rtf := filepath.Join(dir, "a.rtf")
	write(t, rtf, `{\rtf1\ansi Hello \'1b[2J world\par}`)
	for _, format := range []string{"doc", "docx", "odt"} {
		path := filepath.Join(dir, "a."+format)
		if out, _, err := runTool(context.Background(), 10*time.Second, 4096, nil, "textutil",
			"-convert", format, "-output", path, rtf); err != nil {
			t.Fatal(format, err, string(out))
		}
	}
	for _, name := range []string{"a.rtf", "a.doc", "a.docx", "a.odt"} {
		got := shown(t, filepath.Join(dir, name), previewer{})
		if !strings.Contains(got, "Hello") || !strings.Contains(got, "world") || strings.Contains(got, "\x1b") ||
			strings.Contains(got, `\rtf`) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// textutil left to guess renders HTML, and fetches what it refers to.
func TestDisguisedHTMLIsNotRendered(t *testing.T) {
	need(t, "textutil")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer server.Close()
	html := `<html><head><link rel="stylesheet" href="` + server.URL + `/a.css"></head><body><img src="` + server.URL + `/a.png">hi</body></html>`
	dir := t.TempDir()
	// A ZIP may follow other things, and still be read as one.
	appended := filepath.Join(dir, "zipped.docx")
	writeParts(t, appended, "word/document.xml", "<x/>")
	zipped, err := os.ReadFile(appended)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.doc", "a.docx", "a.odt", "a.rtf", "a.xls", "a.key", "zip.docx", "zip.odt"} {
		path := filepath.Join(dir, name)
		if strings.HasPrefix(name, "zip.") {
			write(t, path, html+string(zipped))
		} else {
			write(t, path, html)
		}
		// Shown as the text it is, or with a ZIP on the end as details.
		want := "<html>"
		if strings.HasPrefix(name, "zip.") {
			want = "Kind "
		}
		if got := cleanText(shown(t, path, previewer{graphics: true})); !strings.Contains(got, want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests", n)
	}
}

func TestOfficeThumbnails(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	ran := filepath.Join(dir, "ran")
	fakeTool(t, bin, "qlmanage", "echo >> '"+ran+"'")
	cache := filepath.Join(dir, "cache")
	runs := func() int {
		data, _ := os.ReadFile(ran)
		return len(data)
	}
	try := func(name string) {
		thumbnail(context.Background(), cache, filepath.Join(dir, name))
	}

	writeParts(t, filepath.Join(dir, "a.pages"), "preview.jpg", "x")
	writeParts(t, filepath.Join(dir, "a.docx"), "word/document.xml", "x")
	write(t, filepath.Join(dir, "a.xls"), string(oleMagic))
	for _, name := range []string{"a.pages", "a.docx", "a.xls"} {
		try(name)
	}
	if runs() != 3 {
		t.Errorf("ran %d times", runs())
	}

	write(t, filepath.Join(dir, "broken.docx"), "PK\x03\x04junk")
	writeParts(t, filepath.Join(dir, "other.pptx"), "readme.txt", "x")
	write(t, filepath.Join(dir, "server.key"), "-----BEGIN PRIVATE KEY-----\n")
	writeParts(t, filepath.Join(dir, "bomb.docx"), "word/document.xml", strings.Repeat("x", 2000))
	writeParts(t, filepath.Join(dir, "many.docx"), "word/document.xml", "x")
	defer func(n uint64) { maxOfficeXML = n }(maxOfficeXML)
	maxOfficeXML = 1000
	for _, name := range []string{"broken.docx", "other.pptx", "server.key", "bomb.docx"} {
		try(name)
	}
	if runs() != 3 {
		t.Errorf("unreadable files reached qlmanage: %d runs", runs())
	}
	if got := shown(t, filepath.Join(dir, "server.key"), previewer{graphics: true}); !strings.HasPrefix(got, "-----BEGIN") {
		t.Errorf("%q", got)
	}
}

func TestHugeZipDirectoryIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.docx")
	parts := []string{"word/document.xml", "x"}
	for i := range 100 {
		parts = append(parts, strings.Repeat("n", 60_000)+string(rune('A'+i)), "")
	}
	writeParts(t, path, parts...)
	if _, err := openOffice(path); err == nil {
		t.Error("accepted")
	}
}

func TestOfficeImageAndToggle(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	png := filepath.Join(dir, "page.png")
	writePNG(t, png, 100, 100)
	fakeTool(t, bin, "qlmanage", `/bin/cp '`+png+`' "$5/x.png"`)
	path := filepath.Join(dir, "a.xlsx")
	writeXLSX(t, path, `<row><c r="A1" t="s"><v>0</v></c></row>`)

	got := shown(t, path, previewer{graphics: true})
	if !strings.HasPrefix(got, "XLSX · ") || !strings.Contains(got, "ctrl-p: text\n") || !strings.Contains(got, "t=f") {
		t.Errorf("image: %.200q", got)
	}
	got = shown(t, path, previewer{graphics: true, textMode: true})
	if !strings.Contains(got, "ctrl-p: page\n") || !strings.Contains(got, "Item") || strings.Contains(got, "t=f") {
		t.Errorf("text: %.200q", got)
	}
	// Without text to show, it stays on the image.
	pages := filepath.Join(dir, "a.pages")
	writeParts(t, pages, "preview.jpg", "x")
	got = shown(t, pages, previewer{graphics: true, textMode: true})
	if strings.Contains(got, "ctrl-p") || !strings.Contains(got, "t=f") {
		t.Errorf("pages: %.200q", got)
	}

	// A failed thumbnail falls back to text, then details.
	fakeTool(t, bin, "qlmanage", "exit 0")
	write(t, filepath.Join(dir, "b.xlsx"), "")
	writeXLSX(t, filepath.Join(dir, "b.xlsx"), `<row><c r="A1" t="s"><v>1</v></c></row>`)
	if got := shown(t, filepath.Join(dir, "b.xlsx"), previewer{graphics: true}); !strings.Contains(got, "Cost") {
		t.Errorf("fallback to text: %q", got)
	}
	if got := shown(t, pages, previewer{graphics: true}); !strings.Contains(got, "Kind ") {
		t.Errorf("fallback to details: %q", got)
	}

	docx := filepath.Join(dir, "a.docx")
	writeParts(t, docx, "word/document.xml", "x")
	s := &session{Chosen: -1, Files: []entry{{Name: "a.docx", Path: docx}, {Name: "a.pages", Path: pages}}}
	session := filepath.Join(dir, "session.json")
	s.toggleText(session, []string{"1"})
	if _, err := os.Stat(textFlag(session)); err == nil {
		t.Error("toggled on a format without text")
	}
	s.toggleText(session, []string{"0"})
	if _, err := os.Stat(textFlag(session)); err != nil {
		t.Error("did not toggle on docx")
	}
}

// The content, not the name, says what a document is.
func TestMisnamedDocuments(t *testing.T) {
	need(t, "textutil")
	dir := t.TempDir()
	rtf := filepath.Join(dir, "src.rtf")
	write(t, rtf, `{\rtf1\ansi Hello\par}`)
	convert := func(format, name string) {
		if _, _, err := runTool(context.Background(), 10*time.Second, 4096, nil, "textutil",
			"-convert", format, "-output", filepath.Join(dir, name), rtf); err != nil {
			t.Fatal(err)
		}
	}
	convert("docx", "docx.doc")
	convert("docx", "docx.xls")
	convert("doc", "doc.docx")
	convert("doc", "doc.ppt")
	convert("odt", "odt.docx")
	write(t, filepath.Join(dir, "blank.rtf"), "\ufeff\n\t  \r\n{\\rtf1\\ansi Hello\\par}")
	writeXLSX(t, filepath.Join(dir, "xlsx.xls"), `<row><c r="A1" t="inlineStr"><is><t>Hello</t></is></c></row>`)
	for name, format := range map[string]string{
		"docx.doc": "DOCX", "docx.xls": "DOCX", "doc.docx": "DOC", "doc.ppt": "DOC", "odt.docx": "ODT",
		"blank.rtf": "RTF", "xlsx.xls": "XLSX",
	} {
		path := filepath.Join(dir, name)
		got := shown(t, path, previewer{})
		if !strings.HasPrefix(got, format+" · ") || !strings.Contains(got, "Hello") || strings.Contains(got, `\rtf`) {
			t.Errorf("%s: %q", name, got)
		}
		if !hasText(entry{Name: name, Path: path}) {
			t.Errorf("%s: no toggle", name)
		}
	}

	// Quick Look is told what each one is, and gets RTF without the blank space.
	bin, cache := t.TempDir(), t.TempDir()
	log := filepath.Join(dir, "args")
	t.Setenv("PATH", bin)
	fakeTool(t, bin, "qlmanage", `echo "$7" >> '`+log+`'; for last; do :; done; /usr/bin/head -c 5 "$last" >> '`+log+`'; echo >> '`+log+`'`)
	for _, name := range []string{"docx.xls", "blank.rtf"} {
		thumbnail(context.Background(), cache, filepath.Join(dir, name))
	}
	data, _ := os.ReadFile(log)
	want := "org.openxmlformats.wordprocessingml.document\nPK\x03\x04\x14\npublic.rtf\n{\\rtf\n"
	if string(data) != want {
		t.Errorf("%q", data)
	}
	if left, _ := filepath.Glob(filepath.Join(cache, tmpPrefix+"*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestXMLAndMediaLimits(t *testing.T) {
	defer func(n uint64) { maxOfficeXML = n }(maxOfficeXML)
	maxOfficeXML = 10_000
	dir := t.TempDir()
	big := strings.Repeat("x", 50_000)
	check := func(name string, ok bool, parts ...string) {
		path := filepath.Join(dir, name)
		writeParts(t, path, parts...)
		o, err := openOffice(path)
		if err == nil {
			err = o.verify(context.Background())
			o.Close()
		}
		if (err == nil) != ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	check("media.pptx", true, "ppt/presentation.xml", "x", "ppt/media/film.mp4", big)
	check("xml.pptx", false, "ppt/presentation.xml", big)
	check("renamed.pptx", false, "ppt/presentation.xml", "x", "ppt/media/image.png", "\n <a>"+big)
	check("sum.pptx", false, "ppt/a.xml", big[:6000], "ppt/b.bin", big[:6000])

	// A directory that understates the size of a part is found out.
	path := filepath.Join(dir, "lies.docx")
	writeParts(t, path, "word/document.xml", big)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(data, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(data[i+24:], 100)
	write(t, path, string(data))
	o, err := openOffice(path)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if err := o.verify(context.Background()); err == nil {
		t.Error("the lie passed")
	}
}

func TestOnlyOneOfficeThumbnailAtATime(t *testing.T) {
	bin, src := t.TempDir(), t.TempDir()
	lock, log := filepath.Join(src, "lock"), filepath.Join(src, "log")
	fakeTool(t, bin, "qlmanage", `/bin/mkdir '`+lock+`' || echo overlap >> '`+log+`'; /bin/sleep 0.2; /bin/rmdir '`+lock+`'; echo ran >> '`+log+`'`)
	t.Setenv("PATH", bin)
	var files []entry
	for _, n := range []string{"a.docx", "b.docx", "c.docx"} {
		writeParts(t, filepath.Join(src, n), "word/document.xml", "x")
		files = append(files, entry{Path: filepath.Join(src, n), Name: n})
	}
	stop := startWarming(context.Background(), t.TempDir(), files)
	defer stop()
	var data []byte
	for range 100 {
		time.Sleep(100 * time.Millisecond)
		if data, _ = os.ReadFile(log); strings.Count(string(data), "ran") == 3 {
			break
		}
	}
	if string(data) != "ran\nran\nran\n" {
		t.Errorf("%q", data)
	}
}

func TestSlowPageGivesWayToText(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	fakeTool(t, bin, "qlmanage", "exec /bin/sleep 30")
	t.Setenv("PATH", bin)
	defer func(d time.Duration) { foregroundTimeout = d }(foregroundTimeout)
	foregroundTimeout = 200 * time.Millisecond
	path, cache := filepath.Join(dir, "a.xlsx"), t.TempDir()
	writeXLSX(t, path, `<row><c r="A1" t="s"><v>0</v></c></row>`)
	start := time.Now()
	got := shown(t, path, previewer{graphics: true, cache: cache})
	if !strings.Contains(got, "Item") || time.Since(start) > 2*time.Second {
		t.Errorf("after %v: %q", time.Since(start), got)
	}
	if left, _ := filepath.Glob(filepath.Join(cache, "*")); len(left) != 0 {
		t.Errorf("remembered or left behind: %v", left)
	}
}

func TestSlideBreaksAndTabs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.pptx")
	writeParts(t, path,
		"ppt/presentation.xml", `<p:presentation xmlns:p="p" `+relNS+`><p:sldId id="256" r:id="a"/></p:presentation>`,
		"ppt/_rels/presentation.xml.rels", `<Relationships><Relationship Id="a" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml", `<s xmlns:a="a"><a:p><a:br/></a:p><a:p><a:pPr><a:tabLst><a:tab/></a:tabLst></a:pPr>`+
			`<a:r><a:t>one</a:t></a:r><a:br/><a:r><a:t>two</a:t></a:r><a:tab/><a:r><a:t>three</a:t></a:r></a:p></s>`)
	got := shown(t, path, previewer{})
	if _, text, _ := strings.Cut(got, "\n"); text != "── slide 1 ──\none two three" {
		t.Errorf("%q", got)
	}
}

func TestCutSpreadsheetsSaySo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.xlsx")
	text := func() string {
		_, text, _ := strings.Cut(shown(t, path, previewer{}), "\n")
		return text
	}
	cell := `<c r="A1" t="inlineStr"><is><t>x</t></is></c>`
	writeXLSX(t, path, `<row><c r="BZ1"><v>1</v></c></row>`)
	if got := text(); got != "── Budget ──\n…" {
		t.Errorf("columns: %q", got)
	}
	writeXLSX(t, path, strings.Repeat("<row>"+cell+"</row>", previewLines+5))
	if got := text(); !strings.HasSuffix(got, "x\n…") {
		t.Errorf("rows: %q", got[len(got)-20:])
	}
	writeXLSX(t, path, strings.Repeat("<row>"+cell+"</row>", previewLines-1))
	if got := text(); strings.Contains(got, "…") {
		t.Error("marked though whole")
	}

	// Sheets that cannot be read, or not whole, do not hide later ones.
	defer func(n int64) { maxPartBytes = n }(maxPartBytes)
	maxPartBytes = 2000
	sheet := func(rows string) string { return "<worksheet><sheetData>" + rows + "</sheetData></worksheet>" }
	writeParts(t, path,
		"xl/workbook.xml", `<workbook `+relNS+`><sheet name="big" r:id="a"/><sheet name="bad" r:id="b"/><sheet name="gone" r:id="c"/><sheet name="good" r:id="d"/></workbook>`,
		"xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="a" Target="a.xml"/><Relationship Id="b" Target="b.xml"/><Relationship Id="c" Target="c.xml"/><Relationship Id="d" Target="d.xml"/></Relationships>`,
		"xl/a.xml", sheet(strings.Repeat("<row>"+cell+"</row>", 100)),
		"xl/b.xml", "<worksheet><",
		"xl/d.xml", sheet("<row>"+cell+"</row>"))
	got := text()
	if !strings.Contains(got, "x\n…\n── bad ──\n…\n── gone ──\n…\n── good ──\nx") {
		t.Errorf("%q", got)
	}
}
