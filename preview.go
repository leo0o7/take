package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type kind int

const (
	kindOther kind = iota // text if it looks like it, otherwise details
	kindPDF
	kindImage
	kindArchive
	kindOffice
	kindVideo
	kindAudio
)

var kinds = map[string]kind{
	".pdf": kindPDF,

	".png": kindImage, ".jpg": kindImage, ".jpeg": kindImage, ".heic": kindImage,
	".gif": kindImage, ".webp": kindImage, ".tif": kindImage, ".tiff": kindImage,

	".zip": kindArchive, ".tar": kindArchive, ".tgz": kindArchive, ".tbz": kindArchive,
	".tbz2": kindArchive, ".txz": kindArchive, ".pkpass": kindArchive,

	".mp4": kindVideo, ".m4v": kindVideo, ".mov": kindVideo,

	".mp3": kindAudio, ".m4a": kindAudio, ".m4b": kindAudio, ".aac": kindAudio,
	".wav": kindAudio, ".aif": kindAudio, ".aiff": kindAudio, ".flac": kindAudio,

	".doc": kindOffice, ".docx": kindOffice, ".xls": kindOffice, ".xlsx": kindOffice,
	".ppt": kindOffice, ".pptx": kindOffice, ".odt": kindOffice, ".ods": kindOffice,
	".odp": kindOffice, ".pages": kindOffice, ".numbers": kindOffice, ".key": kindOffice,
	".rtf": kindOffice,
}

func kindOf(name string) kind {
	if _, ext := splitExt(name); ext != "" {
		for _, tar := range tarExts {
			if strings.EqualFold(ext, tar) {
				return kindArchive
			}
		}
	}
	return kinds[strings.ToLower(filepath.Ext(name))]
}

const (
	textBytes    = 64 << 10
	previewLines = 500
	toolTimeout  = 3 * time.Second
)

// How long a document with text waits for its page before showing the text. A
// variable so that tests can lower it.
var foregroundTimeout = 3 * time.Second

// previewer draws one file into the preview window.
type previewer struct {
	out        io.Writer
	cols, rows int
	graphics   bool
	textMode   bool // show the text of documents rather than the page
	cache      string
}

// show previews a file. It only ever reads it.
func (p *previewer) show(ctx context.Context, file entry) {
	info, err := os.Lstat(file.Path)
	if err != nil || !info.Mode().IsRegular() {
		fmt.Fprint(p.out, paint(colorLove, "the file is gone"))
		return
	}
	switch kindOf(file.Name) {
	case kindPDF:
		p.pdf(ctx, file, info.Size())
		return
	case kindImage:
		if p.image(ctx, file, p.rows) {
			return
		}
	case kindVideo:
		if p.video(ctx, file, info.Size()) {
			return
		}
	case kindAudio:
		p.details(file)
		if length := mediaLength(ctx, file.Path); length != "" {
			fmt.Fprintf(p.out, "%s%s\n", paint(colorMuted, fmt.Sprintf("%-10s", "Length")), length)
		}
		return
	case kindArchive:
		if p.archive(ctx, file) {
			return
		}
	case kindOffice:
		// What is not the document its name claims, such as CSV called .xls
		// or a private key called .key, may still be text.
		if p.office(ctx, file, info.Size()) || p.text(ctx, file) {
			return
		}
	case kindOther:
		if p.text(ctx, file) {
			return
		}
	}
	p.details(file)
}

func (p *previewer) image(ctx context.Context, file entry, rows int) bool {
	if !p.graphics {
		return false
	}
	thumb, err := thumbnail(ctx, p.cache, file.Path)
	return err == nil && drawImage(p.out, thumb, p.cols, rows) == nil
}

// page draws the first page of a document whose text can be shown instead, and
// so does not wait as long for it. Running out of this time is not remembered
// as a failure.
func (p *previewer) page(ctx context.Context, file entry) bool {
	ctx, cancel := context.WithTimeout(ctx, foregroundTimeout)
	defer cancel()
	return p.image(ctx, file, p.rows-1)
}

// video draws a frame of a film. It reports false, having printed nothing, if
// there is none to draw.
func (p *previewer) video(ctx context.Context, file entry, bytes int64) bool {
	if !p.graphics {
		return false
	}
	thumb, err := thumbnail(ctx, p.cache, file.Path)
	if err != nil {
		return false
	}
	header := size(bytes)
	if length := mediaLength(ctx, file.Path); length != "" {
		header = length + " · " + header
	}
	fmt.Fprintln(p.out, paint(colorMuted, header))
	return drawImage(p.out, thumb, p.cols, p.rows-1) == nil
}

var duration = regexp.MustCompile(`(?m)^kMDItemDurationSeconds\s*=\s*([0-9]+(?:\.[0-9]+)?)$`)

// mediaLength is how long a film or recording plays, as Spotlight has it, or ""
// if Spotlight does not know.
func mediaLength(ctx context.Context, path string) string {
	out, _, err := runTool(ctx, toolTimeout, 4096, nil, "mdls", "-name", "kMDItemDurationSeconds", path)
	m := duration.FindSubmatch(out)
	if err != nil || m == nil {
		return ""
	}
	seconds, err := strconv.ParseFloat(string(m[1]), 64)
	if err != nil {
		return ""
	}
	return clock(int(seconds + 0.5))
}

// clock formats seconds as a player does.
func clock(s int) string {
	if s < 3600 {
		return fmt.Sprintf("%d:%02d", s/60, s%60)
	}
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

var pageCount = regexp.MustCompile(`(?m)^Pages:\s+(\d+)$`)

func (p *previewer) pdf(ctx context.Context, file entry, bytes int64) {
	header := size(bytes)
	info, _, _ := runTool(ctx, toolTimeout, textBytes, nil, "pdfinfo", file.Path)
	// The document's own metadata is printed first and could mimic the line.
	if m := pageCount.FindAllSubmatch(info, -1); m != nil {
		n := string(m[len(m)-1][1])
		if n == "1" {
			header = "1 page · " + header
		} else {
			header = n + " pages · " + header
		}
	}
	if p.graphics {
		if p.textMode {
			header += " · ctrl-t: page"
		} else {
			header += " · ctrl-t: text"
		}
	}
	fmt.Fprintln(p.out, paint(colorMuted, header))
	if !p.textMode && p.page(ctx, file) {
		return
	}

	out, _, err := runTool(ctx, toolTimeout, textBytes, nil, "pdftotext", "-q", "-enc", "UTF-8", "-l", "10", file.Path, "-")
	text, _ := firstLines(cleanText(string(out)), previewLines)
	switch {
	case strings.TrimSpace(text) != "":
		fmt.Fprint(p.out, text)
	case err != nil:
		p.details(file)
	default:
		fmt.Fprint(p.out, paint(colorMuted, "no text in this PDF"))
	}
}

// office shows a document's first page or its text. It reports false, having
// printed nothing, if the file is not what its extension says.
func (p *previewer) office(ctx context.Context, file entry, bytes int64) bool {
	doc, err := openOffice(file.Path)
	if err != nil {
		return false
	}
	defer doc.Close()
	header := strings.ToUpper(doc.format) + " · " + size(bytes)
	hasText := doc.hasText()
	if p.graphics && hasText {
		if p.textMode {
			header += " · ctrl-t: page"
		} else {
			header += " · ctrl-t: text"
		}
	}
	fmt.Fprintln(p.out, paint(colorMuted, header))
	switch {
	case !hasText:
		if !p.image(ctx, file, p.rows-1) && !p.text(ctx, file) {
			p.details(file)
		}
		return true
	case !p.textMode && p.page(ctx, file):
		return true
	}

	text, err := officeText(ctx, doc, file.Path)
	switch {
	case strings.TrimSpace(text) != "":
		fmt.Fprint(p.out, text)
	case err == nil:
		fmt.Fprint(p.out, paint(colorMuted, "no text in this file"))
	// Better the page than nothing, if it was the text that was asked for.
	case p.textMode && p.page(ctx, file):
	case !p.text(ctx, file):
		p.details(file)
	}
	return true
}

// text shows the start of a file, if it is a text file.
func (p *previewer) text(ctx context.Context, file entry) bool {
	// Not blocking: the file may have been swapped for a pipe since Lstat.
	f, err := os.OpenFile(file.Path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return false
	}
	head, err := io.ReadAll(io.LimitReader(f, textBytes))
	if err != nil || len(head) == 0 || !looksLikeText(head) {
		return false
	}
	clean := cleanText(string(head))
	text, cut := firstLines(clean, previewLines)

	// bat sees only the cleaned text, so its colours are the only escapes.
	out, truncated, err := runTool(ctx, toolTimeout, 2<<20, strings.NewReader(text), "bat",
		"--color=always", "--style=plain", "--paging=never", "--wrap=never",
		"--file-name="+printable(file.Name))
	if err == nil && !truncated && len(out) > 0 {
		text = string(bytes.TrimRight(out, "\n"))
	}
	fmt.Fprint(p.out, text)
	if cut || len(head) == textBytes {
		fmt.Fprint(p.out, "\n…")
	}
	return true
}

func (p *previewer) archive(ctx context.Context, file entry) bool {
	out, truncated, err := runTool(ctx, toolTimeout, textBytes, nil, "bsdtar", "-tf", file.Path)
	text, cut := firstLines(cleanText(string(out)), previewLines)
	if text == "" {
		return false
	}
	_, ext := splitExt(file.Name)
	header := strings.ToUpper(printable(strings.TrimPrefix(ext, ".")))
	if info, err := os.Lstat(file.Path); err == nil {
		header += " · " + size(info.Size())
	}
	fmt.Fprintln(p.out, paint(colorMuted, header))
	for i, name := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if i > 0 {
			fmt.Fprintln(p.out)
		}
		symbol := icon(name)
		if strings.HasSuffix(name, "/") {
			symbol = paint(colorFoam, "\uf07b")
		}
		fmt.Fprint(p.out, symbol+"  "+name)
	}
	if truncated || cut || err != nil {
		fmt.Fprint(p.out, "\n…")
	}
	return true
}

func (p *previewer) details(file entry) {
	info, err := os.Lstat(file.Path)
	if err != nil {
		return
	}
	_, ext := splitExt(file.Name)
	kind := "file"
	if ext != "" {
		kind = strings.ToUpper(printable(ext[1:])) + " file"
	}
	const date = "2 Jan 2006 15:04"
	fmt.Fprintf(p.out, "%s  %s\n\n", icon(file.Name), printable(file.Name))
	for _, row := range [][2]string{{"Kind", kind}, {"Size", size(info.Size())},
		{"Modified", info.ModTime().Format(date)}, {"Added", file.Added.Local().Format(date)}} {
		fmt.Fprintf(p.out, "%s%s\n", paint(colorMuted, fmt.Sprintf("%-10s", row[0])), row[1])
	}
}

// textFlag exists while documents are shown as text. It is a file of its own so that
// toggling cannot race with the session being saved.
func textFlag(sessionPath string) string {
	return filepath.Join(filepath.Dir(sessionPath), "text")
}

func (s *session) toggleText(sessionPath string, args []string) error {
	if file, ok := s.current(args); !ok || !hasText(file) {
		return nil
	}
	flag := textFlag(sessionPath)
	if err := os.Remove(flag); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(flag, nil, 0o600)
}

// current is the file being previewed: the chosen one while naming, wherever
// the cursor is, and otherwise the one at the index fzf passed.
func (s *session) current(args []string) (entry, bool) {
	n := s.Chosen
	if n < 0 {
		// {n} is empty when nothing matches.
		if len(args) != 1 {
			return entry{}, false
		}
		var err error
		if n, err = strconv.Atoi(args[0]); err != nil || n < 0 || n >= len(s.Files) {
			return entry{}, false
		}
	}
	return s.Files[n], true
}

// preview implements __preview.
func (s *session) preview(sessionPath string, args []string, out io.Writer) error {
	file, ok := s.current(args)
	if !ok {
		return nil
	}
	p := &previewer{out: out, graphics: os.Getenv(graphicsEnv) == "1"}
	p.cols, _ = strconv.Atoi(os.Getenv("FZF_PREVIEW_COLUMNS"))
	p.rows, _ = strconv.Atoi(os.Getenv("FZF_PREVIEW_LINES"))
	_, err := os.Stat(textFlag(sessionPath))
	p.textMode = err == nil
	if p.cache, err = cacheDir(); err != nil {
		p.graphics = false
	}
	p.show(context.Background(), file)
	return nil
}
