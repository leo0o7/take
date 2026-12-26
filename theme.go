package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Rosé Pine Moon.
const (
	colorOverlay = "#393552"
	colorBorder  = "#44415a"
	colorMuted   = "#6e6a86"
	colorSubtle  = "#908caa"
	colorText    = "#e0def4"
	colorLove    = "#eb6f92"
	colorGold    = "#f6c177"
	colorRose    = "#ea9a97"
	colorPine    = "#3e8fb0"
	colorFoam    = "#9ccfd8"
	colorIris    = "#c4a7e7"
)

// plain turns colour off, for tests.
var plain bool

// paint colours s. Only ever applied to text that has been through printable,
// or that is our own.
func paint(color, s string) string {
	if plain {
		return s
	}
	var r, g, b int
	fmt.Sscanf(color, "#%02x%02x%02x", &r, &g, &b)
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", r, g, b, s)
}

// fzfColors is applied over the user's own colours, so that borders stay
// visible and the background matches the terminal's.
var fzfColors = "--color=" + strings.Join([]string{
	"bg:-1", "preview-bg:-1", "gutter:-1", "bg+:" + colorOverlay,
	"fg:" + colorSubtle, "fg+:" + colorText, "hl:" + colorRose, "hl+:" + colorRose,
	"query:" + colorText, "ghost:" + colorMuted, "prompt:" + colorIris, "pointer:" + colorIris,
	"info:" + colorMuted, "separator:" + colorOverlay, "header:" + colorSubtle, "footer:" + colorMuted,
	"border:" + colorBorder, "preview-border:" + colorBorder, "footer-border:" + colorOverlay,
	"preview-label:" + colorIris,
}, ",")

// icon is the Nerd Font symbol for a file, in the colour of its type.
func icon(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".pdf":
		return paint(colorLove, "\uf1c1")
	case ".doc", ".docx", ".odt", ".rtf", ".pages":
		return paint(colorPine, "\uf1c2")
	case ".xls", ".xlsx", ".ods", ".numbers", ".csv", ".tsv":
		return paint(colorFoam, "\uf1c3")
	case ".ppt", ".pptx", ".odp", ".key":
		return paint(colorGold, "\uf1c4")
	case ".md", ".markdown":
		return paint(colorIris, "\uf48a")
	case ".mp3", ".m4a", ".wav", ".flac":
		return paint(colorRose, "\uf1c7")
	case ".mp4", ".mov", ".mkv", ".webm":
		return paint(colorRose, "\uf1c8")
	case ".dmg", ".pkg", ".iso":
		return paint(colorSubtle, "\uf0a0")
	case ".c", ".h", ".cpp", ".go", ".rs", ".py", ".js", ".ts", ".java", ".lua", ".sh", ".html", ".css", ".json", ".sql":
		return paint(colorGold, "\uf1c9")
	}
	switch kindOf(name) {
	case kindImage:
		return paint(colorRose, "\uf1c5")
	case kindArchive:
		return paint(colorGold, "\uf1c6")
	}
	return paint(colorSubtle, "\uf15b")
}

// shorten keeps the end of a path that is too long for width, since the last
// folders are the ones that tell places apart.
func shorten(path string, width int) string {
	n := utf8.RuneCountInString(path)
	if n <= width || width < 2 {
		return path
	}
	r := []rune(path)
	tail := string(r[n-width+1:])
	if i := strings.IndexByte(tail, '/'); i >= 0 && i < len(tail)-1 {
		tail = tail[i:]
	}
	return "…" + tail
}

// success prefixes a result line with a tick when a person is reading it.
func success(line string) string {
	info, err := os.Stdout.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 || os.Getenv("NO_COLOR") != "" {
		return line
	}
	return paint(colorFoam, "✓ ") + line
}
