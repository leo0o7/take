package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// Limits on office documents. Variables so that tests can lower them.
var (
	maxOfficeBytes    int64  = 500 << 20
	maxOfficeExpanded uint64 = 1 << 30
	maxTextutilBytes  int64  = 50 << 20
	maxTextutilXML    uint64 = 20 << 20
	// How much of each XML part of a spreadsheet or presentation is read.
	maxPartBytes int64 = 4 << 20
)

const (
	// How much of a ZIP's directory is read: some tens of thousands of entries.
	maxDirectoryBytes = 4 << 20
	maxColumns        = 50
)

var (
	oleMagic = []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")
	rtfMagic = []byte(`{\rtf`)
)

// Extensions whose text can be had cheaply, so that Ctrl-P can show it.
var officeTextExts = []string{".doc", ".docx", ".odt", ".rtf", ".xlsx", ".pptx"}

func hasText(name string) bool {
	return kindOf(name) == kindPDF || slices.Contains(officeTextExts, strings.ToLower(filepath.Ext(name)))
}

// office is a document whose content is what its extension says.
type office struct {
	f    *os.File
	size int64
	// What textutil is told the file is, or "" if it is not to read it.
	textutil string
	zip      *zip.Reader // nil unless a ZIP
	budget   *budgetReader
}

// budgetReader fails once too much has been read, which bounds what
// zip.NewReader makes of a huge directory.
type budgetReader struct {
	r    io.ReaderAt
	left int64 // negative: no limit
}

func (b *budgetReader) ReadAt(p []byte, off int64) (int, error) {
	if b.left >= 0 {
		if int64(len(p)) > b.left {
			return 0, errors.New("the directory is too large")
		}
		b.left -= int64(len(p))
	}
	return b.r.ReadAt(p, off)
}

// openOffice checks that a file holds what its extension says, without which
// neither Quick Look nor textutil is given it. textutil would guess the format
// of anything else, and on HTML that means fetching what it refers to; Quick
// Look tends to hang on what it cannot read.
func openOffice(file string) (*office, error) {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	o := &office{f: f}
	if err := o.identify(strings.ToLower(filepath.Ext(file))); err != nil {
		f.Close()
		return nil, err
	}
	return o, nil
}

func (o *office) identify(ext string) error {
	info, err := o.f.Stat()
	if err != nil {
		return err
	}
	if o.size = info.Size(); !info.Mode().IsRegular() || o.size > maxOfficeBytes {
		return errNoThumbnail
	}
	head := make([]byte, len(oleMagic))
	n, _ := o.f.ReadAt(head, 0)
	head = head[:n]

	var want []string // names, or folders ending in "/", one of which must be there
	switch ext {
	case ".rtf", ".doc":
		// Word documents are sometimes RTF under another name.
		switch {
		case bytes.HasPrefix(head, rtfMagic):
			o.textutil = "rtf"
		case ext == ".doc" && bytes.Equal(head, oleMagic):
			o.textutil = "doc"
		default:
			return errNoThumbnail
		}
		return nil
	case ".xls", ".ppt":
		if !bytes.Equal(head, oleMagic) {
			return errNoThumbnail
		}
		return nil
	case ".docx":
		want, o.textutil = []string{"word/"}, "docx"
	case ".odt":
		want, o.textutil = []string{"content.xml"}, "odt"
	case ".ods", ".odp":
		want = []string{"content.xml"}
	case ".xlsx":
		want = []string{"xl/"}
	case ".pptx":
		want = []string{"ppt/"}
	case ".pages", ".numbers", ".key":
		want = []string{"Index/", "Index.zip", "index.xml", "index.apxl", "QuickLook/", "preview.jpg"}
	default:
		return errNoThumbnail
	}

	o.budget = &budgetReader{r: o.f, left: maxDirectoryBytes}
	if o.zip, err = zip.NewReader(o.budget, o.size); err != nil {
		return errNoThumbnail
	}
	o.budget.left = -1 // parts have limits of their own
	found, total := false, uint64(0)
	for _, f := range o.zip.File {
		if f.UncompressedSize64 > maxOfficeExpanded || total+f.UncompressedSize64 > maxOfficeExpanded {
			return errNoThumbnail
		}
		total += f.UncompressedSize64
		found = found || slices.ContainsFunc(want, func(w string) bool {
			return f.Name == w || strings.HasSuffix(w, "/") && strings.HasPrefix(f.Name, w)
		})
	}
	if !found {
		return errNoThumbnail
	}
	return nil
}

func (o *office) Close() error { return o.f.Close() }

// officeText returns the text of a document, cleaned and cut to the preview's
// limits. It may return some text along with an error.
func officeText(ctx context.Context, o *office, file string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	var raw string
	var err error
	switch ext := strings.ToLower(filepath.Ext(file)); {
	case ext == ".xlsx" || ext == ".pptx":
		out := &limitedText{}
		if ext == ".xlsx" {
			err = o.sheets(ctx, out)
		} else {
			err = o.slides(ctx, out)
		}
		raw = out.b.String()
	case o.textutil != "":
		if o.size > maxTextutilBytes || o.zip != nil && o.xmlBytes() > maxTextutilXML {
			return "", errors.New("too large to read as text")
		}
		var out []byte
		// Always with -format: see openOffice.
		out, _, err = runTool(ctx, toolTimeout, textBytes, nil, "textutil",
			"-convert", "txt", "-format", o.textutil, "-encoding", "UTF-8", "-stdout", file)
		raw = string(out)
	default:
		return "", errors.New("no text can be had from this format")
	}
	text, _ := firstLines(cleanText(raw), previewLines)
	return text, err
}

// xmlBytes is what the XML holding a document's text expands to.
func (o *office) xmlBytes() (n uint64) {
	for _, f := range o.zip.File {
		if strings.HasSuffix(f.Name, ".xml") {
			n += f.UncompressedSize64
		}
	}
	return n
}

// limitedText collects the text of a preview.
type limitedText struct {
	b     strings.Builder
	lines int
}

func (t *limitedText) full() bool { return t.lines >= previewLines || t.b.Len() >= textBytes }

func (t *limitedText) line(s string) {
	if t.full() {
		return
	}
	// One line each, so that the line limit holds.
	s = strings.NewReplacer("\n", " ", "\r", " ").Replace(s)
	s = s[:min(len(s), textBytes-t.b.Len())]
	t.b.WriteString(s)
	t.b.WriteByte('\n')
	t.lines++
}

// each calls fn for every token of a part of the ZIP, reading at most
// maxPartBytes of it. fn returns false to stop early.
func (o *office) each(ctx context.Context, name string, fn func(xml.Token) bool) error {
	i := slices.IndexFunc(o.zip.File, func(f *zip.File) bool { return f.Name == name })
	if i < 0 {
		return fmt.Errorf("%s is missing", name)
	}
	r, err := o.zip.File[i].Open()
	if err != nil {
		return err
	}
	defer r.Close()
	d := xml.NewDecoder(io.LimitReader(ctxReader{ctx, r}, maxPartBytes))
	for {
		t, err := d.Token()
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if !fn(t) {
			return nil
		}
	}
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

type part struct{ name, path string }

// listed returns the parts that the document at main lists, in its order: the
// elements called element, whose r:id leads to a part.
func (o *office) listed(ctx context.Context, main, element string) []part {
	dir, base := path.Split(main)
	targets := map[string]string{}
	o.each(ctx, dir+"_rels/"+base+".rels", func(t xml.Token) bool {
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == "Relationship" && attr(e, "TargetMode") != "External" {
			target := attr(e, "Target")
			if !strings.HasPrefix(target, "/") {
				target = path.Join(dir, target)
			}
			targets[attr(e, "Id")] = strings.TrimPrefix(target, "/")
		}
		return len(targets) < 1000
	})
	var parts []part
	o.each(ctx, main, func(t xml.Token) bool {
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == element {
			// sldId has both an id and an r:id.
			for _, a := range e.Attr {
				if a.Name.Local == "id" && a.Name.Space != "" && targets[a.Value] != "" {
					parts = append(parts, part{attr(e, "name"), targets[a.Value]})
				}
			}
		}
		return len(parts) < 100
	})
	return parts
}

// slides writes the text of a presentation, a line per paragraph.
func (o *office) slides(ctx context.Context, out *limitedText) error {
	slides := o.listed(ctx, "ppt/presentation.xml", "sldId")
	if len(slides) == 0 {
		return errors.New("no slides found")
	}
	found := false
	for i, slide := range slides {
		out.line(fmt.Sprintf("── slide %d ──", i+1))
		var p strings.Builder
		inText := false
		err := o.each(ctx, slide.path, func(t xml.Token) bool {
			switch t := t.(type) {
			case xml.StartElement:
				inText = t.Name.Local == "t"
			case xml.CharData:
				if inText && p.Len() < textBytes {
					p.Write(t)
				}
			case xml.EndElement:
				inText = false
				if t.Name.Local == "p" && strings.TrimSpace(p.String()) != "" {
					out.line(p.String())
					found = true
					p.Reset()
				}
			}
			return !out.full()
		})
		if err != nil {
			return err
		}
		if out.full() {
			break
		}
	}
	if !found {
		out.b.Reset()
	}
	return nil
}

// column returns the zero-based column of a cell reference such as "AB12", or -1.
func column(ref string) int {
	n := 0
	for _, c := range ref {
		if c < 'A' || c > 'Z' || n > maxColumns {
			break
		}
		n = n*26 + int(c-'A') + 1
	}
	return n - 1
}

// sharedStrings returns the strings that cells refer to by number: those within
// the first maxPartBytes.
func (o *office) sharedStrings(ctx context.Context) []string {
	var all []string
	var s strings.Builder
	inText, phonetic := false, false
	// A missing or cut off table only leaves cells unfilled.
	o.each(ctx, "xl/sharedStrings.xml", func(t xml.Token) bool {
		switch t := t.(type) {
		case xml.StartElement:
			inText = t.Name.Local == "t" && !phonetic
			phonetic = phonetic || t.Name.Local == "rPh"
		case xml.CharData:
			if inText {
				s.Write(t)
			}
		case xml.EndElement:
			inText = false
			switch t.Name.Local {
			case "rPh":
				phonetic = false
			case "si":
				all = append(all, s.String())
				s.Reset()
			}
		}
		return true
	})
	return all
}

// sheets writes the cells of a workbook, a line per row. Numbers are shown as
// stored: without their formats, a date is a count of days.
func (o *office) sheets(ctx context.Context, out *limitedText) error {
	sheets := o.listed(ctx, "xl/workbook.xml", "sheet")
	if len(sheets) == 0 {
		return errors.New("no sheets found")
	}
	shared := o.sharedStrings(ctx)
	found := false
	for _, sheet := range sheets {
		out.line("── " + sheet.name + " ──")
		var row []string
		var value strings.Builder
		kind, col, inValue := "", 0, false
		err := o.each(ctx, sheet.path, func(t xml.Token) bool {
			switch t := t.(type) {
			case xml.StartElement:
				inValue = t.Name.Local == "v" || t.Name.Local == "t"
				switch t.Name.Local {
				case "row":
					row = row[:0]
				case "c":
					kind, col = attr(t, "t"), column(attr(t, "r"))
					value.Reset()
				}
			case xml.CharData:
				if inValue && value.Len() < textBytes {
					value.Write(t)
				}
			case xml.EndElement:
				inValue = false
				switch t.Name.Local {
				case "c":
					v := value.String()
					if kind == "s" {
						if n, err := strconv.Atoi(v); err == nil && n >= 0 && n < len(shared) {
							v = shared[n]
						} else {
							v = "…"
						}
					}
					if col < 0 { // no reference: the next one along
						col = len(row)
					}
					if v != "" && col >= len(row) && col < maxColumns {
						row = append(row, make([]string, col-len(row))...)
						row = append(row, v)
					}
					value.Reset()
				case "row":
					if len(row) > 0 {
						out.line(strings.Join(row, " | "))
						found = true
					}
				}
			}
			return !out.full()
		})
		if err != nil {
			// A sheet cut off at the read limit still shows its start.
			return err
		}
		if out.full() {
			break
		}
	}
	if !found {
		out.b.Reset()
	}
	return nil
}
