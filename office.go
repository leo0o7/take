package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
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
	"unicode/utf16"
)

// Limits on office documents. Variables so that tests can lower them.
//
// What Quick Look and textutil parse (XML, RTF) is bounded much more tightly
// than pictures and film, which large presentations are mostly made of.
var (
	maxOfficeBytes    int64  = 4 << 30
	maxOfficeExpanded uint64 = 8 << 30
	maxOfficeXML      uint64 = 150 << 20
	maxFlatBytes      int64  = 500 << 20 // the old binary formats
	maxTextutilBytes  int64  = 50 << 20
	maxTextutilXML    uint64 = 20 << 20
	// How much of each XML part of a spreadsheet or presentation is read.
	maxPartBytes int64 = 4 << 20
)

const (
	// How much of a ZIP's directory is read: some tens of thousands of entries.
	maxDirectoryBytes = 4 << 20
	maxColumns        = 50
	maxParts          = 100 // sheets or slides
)

var (
	oleMagic = []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")
	rtfMagic = []byte(`{\rtf`)
	zipMagic = []byte("PK\x03\x04")
)

// What Quick Look is told a file is, whatever it is called. iWork documents
// are told apart by their names alone.
var contentTypes = map[string]string{
	"doc":  "com.microsoft.word.doc",
	"xls":  "com.microsoft.excel.xls",
	"ppt":  "com.microsoft.powerpoint.ppt",
	"docx": "org.openxmlformats.wordprocessingml.document",
	"xlsx": "org.openxmlformats.spreadsheetml.sheet",
	"pptx": "org.openxmlformats.presentationml.presentation",
	"odt":  "org.oasis-open.opendocument.text",
	"ods":  "org.oasis-open.opendocument.spreadsheet",
	"odp":  "org.oasis-open.opendocument.presentation",
	"rtf":  "public.rtf",
}

// Entries with these extensions are pictures, film, sound and fonts.
var mediaExts = []string{".png", ".jpg", ".jpeg", ".gif", ".tif", ".tiff", ".bmp", ".heic", ".heif",
	".webp", ".emf", ".wmf", ".wdp", ".jp2", ".pdf", ".mp4", ".mov", ".m4v", ".avi", ".wmv",
	".mp3", ".m4a", ".wav", ".aif", ".aiff", ".ttf", ".otf", ".fntdata", ".odttf"}

func isMedia(name string) bool {
	return slices.Contains(mediaExts, strings.ToLower(path.Ext(name)))
}

// hasText reports whether a file's text can be had cheaply, so that Ctrl-P can
// show it.
func hasText(file entry) bool {
	switch kindOf(file.Name) {
	case kindPDF:
		return true
	case kindOffice:
		if o, err := openOffice(file.Path); err == nil {
			defer o.Close()
			return o.hasText()
		}
	}
	return false
}

// office is a document, known by its content to be in one of these formats.
type office struct {
	f      *os.File
	size   int64
	format string      // "docx", "xls" and so on
	skip   int64       // blank space before the start of an RTF file
	zip    *zip.Reader // nil unless a ZIP
	budget *budgetReader
}

// textutil is what textutil is told the file is, or "" if it is not to read it.
func (o *office) textutil() string {
	switch o.format {
	case "doc", "docx", "odt", "rtf":
		return o.format
	}
	return ""
}

func (o *office) hasText() bool {
	return o.textutil() != "" || o.format == "xlsx" || o.format == "pptx"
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

// openOffice finds what a document is by its content, as it may be misnamed.
// Without that, neither Quick Look nor textutil is given the file: textutil
// would guess the format of anything else, and on HTML that means fetching
// what it refers to; Quick Look tends to hang on what it cannot read.
func openOffice(file string) (*office, error) {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	o := &office{f: f}
	if err := o.identify(strings.ToLower(strings.TrimPrefix(filepath.Ext(file), "."))); err != nil {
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
	head := make([]byte, 512)
	n, _ := o.f.ReadAt(head, 0)
	head = head[:n]

	blank := bytes.TrimLeft(bytes.TrimPrefix(head, []byte("\xef\xbb\xbf")), " \t\r\n")
	switch {
	case bytes.HasPrefix(blank, rtfMagic):
		o.format, o.skip = "rtf", int64(len(head)-len(blank))
		if uint64(o.size) > maxOfficeXML {
			return errNoThumbnail
		}
	case bytes.HasPrefix(head, oleMagic):
		if o.format = oleFormat(o.f, head, ext); o.format == "" || o.size > maxFlatBytes {
			return errNoThumbnail
		}
	// At the start: a ZIP may follow anything at all, HTML included.
	case bytes.HasPrefix(head, zipMagic):
		return o.identifyZIP(ext)
	default:
		return errNoThumbnail
	}
	return nil
}

func (o *office) identifyZIP(ext string) (err error) {
	o.budget = &budgetReader{r: o.f, left: maxDirectoryBytes}
	if o.zip, err = zip.NewReader(o.budget, o.size); err != nil {
		return errNoThumbnail
	}
	o.budget.left = -1 // parts have limits of their own
	var total, xml uint64
	found := map[string]bool{}
	for _, f := range o.zip.File {
		n := f.UncompressedSize64
		if n > maxOfficeExpanded || total+n > maxOfficeExpanded {
			return errNoThumbnail
		}
		total += n
		if !isMedia(f.Name) {
			if n > maxOfficeXML || xml+n > maxOfficeXML {
				return errNoThumbnail
			}
			xml += n
		}
		switch top, _, inFolder := strings.Cut(f.Name, "/"); {
		case inFolder && top == "word":
			found["docx"] = true
		case inFolder && top == "xl":
			found["xlsx"] = true
		case inFolder && top == "ppt":
			found["pptx"] = true
		case f.Name == "content.xml":
			found["od"] = true
		case inFolder && (top == "Index" || top == "QuickLook"),
			slices.Contains([]string{"Index.zip", "index.xml", "index.apxl", "preview.jpg"}, f.Name):
			found["iwork"] = true
		}
	}
	switch {
	case found[ext]:
		o.format = ext
	case found["docx"]:
		o.format = "docx"
	case found["xlsx"]:
		o.format = "xlsx"
	case found["pptx"]:
		o.format = "pptx"
	case found["od"]:
		o.format = o.openDocument(ext)
	case found["iwork"] && (ext == "pages" || ext == "numbers" || ext == "key"):
		o.format = ext
	}
	if o.format == "" {
		return errNoThumbnail
	}
	return nil
}

// openDocument tells the OpenDocument formats apart.
func (o *office) openDocument(ext string) string {
	if i := slices.IndexFunc(o.zip.File, func(f *zip.File) bool { return f.Name == "mimetype" }); i >= 0 {
		if r, err := o.zip.File[i].Open(); err == nil {
			defer r.Close()
			mime, _ := io.ReadAll(io.LimitReader(r, 100))
			for kind, format := range map[string]string{"text": "odt", "spreadsheet": "ods", "presentation": "odp"} {
				if string(mime) == "application/vnd.oasis.opendocument."+kind {
					return format
				}
			}
		}
	}
	if ext == "odt" || ext == "ods" || ext == "odp" {
		return ext
	}
	return ""
}

// oleFormat tells the old binary formats apart by the streams named in their
// directory. An encrypted document is none of them.
func oleFormat(r io.ReaderAt, head []byte, ext string) string {
	found := map[string]bool{}
	if len(head) == 512 {
		le := binary.LittleEndian
		shift := le.Uint16(head[30:])
		sector := le.Uint32(head[48:])
		buf := make([]byte, 1<<12)
		for range 64 {
			if shift != 9 && shift != 12 || sector >= 0xfffffffa {
				break
			}
			b := buf[:1<<shift]
			if _, err := r.ReadAt(b, (int64(sector)+1)<<shift); err != nil {
				break
			}
			for e := 0; e+128 <= len(b); e += 128 {
				n := int(le.Uint16(b[e+64:]))
				if n < 2 || n > 64 {
					continue
				}
				name := make([]uint16, n/2-1)
				for i := range name {
					name[i] = le.Uint16(b[e+2*i:])
				}
				switch string(utf16.Decode(name)) {
				case "WordDocument":
					found["doc"] = true
				case "Workbook", "Book":
					found["xls"] = true
				case "PowerPoint Document":
					found["ppt"] = true
				case "EncryptedPackage":
					return ""
				}
			}
			// The next sector is in the FAT, whose first 109 sectors are
			// listed in the header.
			per := uint32(1<<shift) / 4
			if sector/per >= 109 {
				break
			}
			fat := le.Uint32(head[76+4*(sector/per):])
			var next [4]byte
			if _, err := r.ReadAt(next[:], (int64(fat)+1)<<shift+4*int64(sector%per)); err != nil {
				break
			}
			sector = le.Uint32(next[:])
		}
	}
	// A document can hold others, so the extension settles it if it can.
	for _, format := range []string{ext, "doc", "xls", "ppt"} {
		if found[format] {
			return format
		}
	}
	if ext == "doc" || ext == "xls" || ext == "ppt" {
		return ext
	}
	return ""
}

// verify checks that the parts of a ZIP which get parsed really are as small as
// its directory says, by expanding them. It goes before handing the file to
// another program.
func (o *office) verify(ctx context.Context) error {
	if o.zip == nil {
		return nil
	}
	left := int64(maxOfficeXML)
	head := make([]byte, 512)
	for _, f := range o.zip.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return errNoThumbnail
		}
		if isMedia(f.Name) {
			// Unless it is XML under a picture's name.
			n, _ := io.ReadFull(r, head)
			r.Close()
			start := bytes.TrimLeft(head[:n], "\xef\xbb\xbf\xfe\xff\x00 \t\r\n")
			if n == 0 || len(start) > 0 && start[0] != '<' {
				continue
			}
			if r, err = f.Open(); err != nil {
				return errNoThumbnail
			}
		}
		// The reader fails if the size is not the one declared.
		n, err := io.Copy(io.Discard, io.LimitReader(ctxReader{ctx, r}, left+1))
		r.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if left -= n; err != nil || left < 0 {
			return errNoThumbnail
		}
	}
	return nil
}

func (o *office) Close() error { return o.f.Close() }

// officeText returns the text of a document, cleaned and cut to the preview's
// limits, ending in "…" if something was left out. It may return some text
// along with an error.
func officeText(ctx context.Context, o *office, file string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	var raw string
	var err error
	truncated := false
	switch {
	case o.format == "xlsx" || o.format == "pptx":
		out := &limitedText{}
		if o.format == "xlsx" {
			err = o.sheets(ctx, out)
		} else {
			err = o.slides(ctx, out)
		}
		raw, truncated = out.b.String(), out.cut && out.b.Len() > 0
	case o.textutil() != "":
		if o.size > maxTextutilBytes || o.zip != nil && o.xmlBytes() > maxTextutilXML {
			return "", errors.New("too large to read as text")
		}
		if err := o.verify(ctx); err != nil {
			return "", err
		}
		// Always with -format: see openOffice.
		args := []string{"-convert", "txt", "-format", o.textutil(), "-encoding", "UTF-8", "-stdout"}
		var stdin io.Reader
		if o.skip > 0 {
			// It does not read RTF that starts with blank space.
			args, stdin = append(args, "-stdin"), io.NewSectionReader(o.f, o.skip, o.size-o.skip)
		} else {
			args = append(args, file)
		}
		var out []byte
		out, truncated, err = runTool(ctx, toolTimeout, textBytes, stdin, "textutil", args...)
		raw = string(out)
	default:
		return "", errors.New("no text can be had from this format")
	}
	text, cut := firstLines(cleanText(raw), previewLines)
	if cut || truncated {
		text += "\n…"
	}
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
	cut   bool // something was left out
}

func (t *limitedText) line(s string) {
	if t.lines >= previewLines || t.b.Len() >= textBytes {
		t.cut = true
		return
	}
	// One line each, so that the line limit holds.
	s = strings.NewReplacer("\n", " ", "\r", " ").Replace(s)
	if room := textBytes - t.b.Len(); len(s) > room {
		s, t.cut = s[:room], true
	}
	t.b.WriteString(s)
	t.b.WriteByte('\n')
	t.lines++
}

var errPartCut = errors.New("the part is too large to read whole")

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
	limited := &io.LimitedReader{R: ctxReader{ctx, r}, N: maxPartBytes}
	d := xml.NewDecoder(limited)
	for {
		t, err := d.Token()
		switch {
		case err != nil && limited.N <= 0:
			return errPartCut
		case err == io.EOF:
			return nil
		case err != nil:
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
// elements called element, whose r:id leads to a part. more reports that there
// were too many.
func (o *office) listed(ctx context.Context, main, element string) (parts []part, more bool) {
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
	o.each(ctx, main, func(t xml.Token) bool {
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == element {
			// sldId has both an id and an r:id.
			for _, a := range e.Attr {
				if a.Name.Local == "id" && a.Name.Space != "" && targets[a.Value] != "" {
					if more = len(parts) == maxParts; !more {
						parts = append(parts, part{attr(e, "name"), targets[a.Value]})
					}
				}
			}
		}
		return !more
	})
	return parts, more
}

// readParts reads each part in turn. One that cannot be read whole is marked
// and does not stop those after it. It returns the last such failure.
func readParts(ctx context.Context, out *limitedText, parts []part, more bool, read func(int, part) error) (failed error) {
	for i, p := range parts {
		if err := read(i, p); err != nil {
			failed = err
			out.line("…")
		}
		if ctx.Err() != nil {
			out.cut = true
		}
		if out.cut {
			return failed
		}
	}
	out.cut = more
	return failed
}

// slides writes the text of a presentation, a line per paragraph.
func (o *office) slides(ctx context.Context, out *limitedText) error {
	slides, more := o.listed(ctx, "ppt/presentation.xml", "sldId")
	if len(slides) == 0 {
		return errors.New("no slides found")
	}
	found := false
	failed := readParts(ctx, out, slides, more, func(i int, slide part) error {
		out.line(fmt.Sprintf("── slide %d ──", i+1))
		var p strings.Builder
		inText, inTabStops := false, false
		return o.each(ctx, slide.path, func(t xml.Token) bool {
			switch t := t.(type) {
			case xml.StartElement:
				inText = t.Name.Local == "t"
				switch t.Name.Local {
				case "tabLst":
					inTabStops = true
				case "br", "tab":
					if !inTabStops && p.Len() < textBytes {
						p.WriteByte(' ')
					}
				}
			case xml.CharData:
				if inText && p.Len() < textBytes {
					p.Write(t)
				}
			case xml.EndElement:
				inText = false
				switch t.Name.Local {
				case "tabLst":
					inTabStops = false
				case "p":
					if strings.TrimSpace(p.String()) != "" {
						out.line(p.String())
						found = true
					}
					p.Reset()
				}
			}
			return !out.cut
		})
	})
	if !found {
		out.b.Reset()
		return failed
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
	sheets, more := o.listed(ctx, "xl/workbook.xml", "sheet")
	if len(sheets) == 0 {
		return errors.New("no sheets found")
	}
	shared := o.sharedStrings(ctx)
	found := false
	failed := readParts(ctx, out, sheets, more, func(_ int, sheet part) error {
		out.line("── " + sheet.name + " ──")
		var row []string
		var value strings.Builder
		kind, col, inValue, wider := "", 0, false, false
		return o.each(ctx, sheet.path, func(t xml.Token) bool {
			switch t := t.(type) {
			case xml.StartElement:
				inValue = t.Name.Local == "v" || t.Name.Local == "t"
				switch t.Name.Local {
				case "row":
					row, wider = row[:0], false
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
					switch {
					case v == "":
					case col >= maxColumns:
						wider = true
					case col >= len(row):
						row = append(row, make([]string, col-len(row))...)
						row = append(row, v)
					}
					value.Reset()
				case "row":
					if wider {
						row = append(row, "…")
					}
					if len(row) > 0 {
						out.line(strings.Join(row, " | "))
						found = true
					}
				}
			}
			return !out.cut
		})
	})
	if !found {
		out.b.Reset()
		return failed
	}
	return nil
}
