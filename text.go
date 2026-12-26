package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Terminal control sequences: CSI, then the string sequences (OSC, DCS, APC and
// friends), then any other escape. None of them may span lines here, so that an
// unterminated one cannot swallow the rest of a file.
var escapes = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|[\\]PX^_][^\x07\x1b\n]*(?:\x07|\x1b\\\\)?|[ -/]*[0-~])")

// cleanText makes untrusted multi-line text safe to print: no escape or control
// sequences, no bidirectional overrides, and no image placeholders.
func cleanText(s string) string {
	s = escapes.ReplaceAllString(strings.ToValidUTF8(s, "\uFFFD"), "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r' || r == '\f' || r == '\u2028' || r == '\u2029':
			return '\n'
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r), r == placeholder:
			return -1
		}
		return r
	}, s)
}

// looksLikeText guesses whether the start of a file is text. It tolerates a few
// bytes of other encodings, such as Latin-1, and a character cut off at the end.
func looksLikeText(head []byte) bool {
	odd := 0
	for i := 0; i < len(head); {
		r, n := utf8.DecodeRune(head[i:])
		switch {
		case r == 0:
			return false
		case r == utf8.RuneError && n == 1:
			odd++
		case unicode.IsControl(r) && !strings.ContainsRune("\t\n\r\f\x1b", r):
			odd++
		}
		i += n
	}
	return odd <= len(head)/20
}

// firstLines returns at most n lines of s, and whether any were left out.
func firstLines(s string, n int) (string, bool) {
	s = strings.TrimRight(s, "\n")
	lines := strings.SplitN(s, "\n", n+1)
	if len(lines) <= n {
		return s, false
	}
	return strings.Join(lines[:n], "\n"), true
}

// size formats a byte count the way Finder does, in decimal units.
func size(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d B", n)
	}
	v, unit := float64(n), ""
	for _, unit = range []string{"KB", "MB", "GB", "TB"} {
		if v /= 1000; v < 999.95 {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", v, unit)
}
