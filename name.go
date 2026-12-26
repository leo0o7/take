package main

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
)

// Compound extensions that are kept whole.
var tarExts = []string{".tar.gz", ".tar.bz2", ".tar.xz", ".tar.zst"}

// Trailing " (1)"-style copy markers. Longer numbers are left alone, so that
// "report (2024)" keeps its year.
var copyMarker = regexp.MustCompile(`(\s*\(\d{1,3}\))+\s*$`)

// splitExt splits a file name into stem and extension (with its dot). A suffix
// only counts as an extension if it is short, alphanumeric and has a letter, so
// that "notes 1.2" has none. A leading dot never starts an extension.
func splitExt(name string) (stem, ext string) {
	for _, e := range tarExts {
		if n := len(name) - len(e); n > 0 && strings.EqualFold(name[n:], e) {
			return name[:n], name[n:]
		}
	}
	i := strings.LastIndexByte(name, '.')
	if i <= 0 {
		return name, ""
	}
	suffix := name[i+1:]
	letter := false
	for _, r := range suffix {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return name, ""
		}
		letter = letter || unicode.IsLetter(r)
	}
	if !letter || len(suffix) > 12 {
		return name, ""
	}
	return name[:i], name[i:]
}

// suggestName returns a cleaned-up version of a file name: lowercase and
// hyphen-separated, keeping non-ASCII letters.
func suggestName(name string) string {
	stem, ext := splitExt(name)
	stem = copyMarker.ReplaceAllString(stem, "")

	var b strings.Builder
	gap := false
	for _, r := range stem {
		// Marks are part of letters in decomposed (NFD) names.
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) {
			gap = true
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteByte('-')
		}
		gap = false
		b.WriteRune(unicode.ToLower(r))
	}
	if b.Len() == 0 {
		b.WriteString("file")
	}
	return b.String() + strings.ToLower(ext)
}

// finalName turns what the user typed into the name to use for a file that was
// called original.
func finalName(original, typed string) (string, error) {
	switch {
	case typed == "":
		return "", errors.New("the name is empty")
	case typed == "." || typed == "..":
		return "", errors.New(`"." and ".." are not file names`)
	case strings.Contains(typed, "/"):
		return "", errors.New(`the name cannot contain "/"`)
	case strings.ContainsFunc(typed, unicode.IsControl):
		return "", errors.New("the name cannot contain control characters")
	}
	if _, ext := splitExt(typed); ext != "" {
		return typed, nil
	}
	_, ext := splitExt(original)
	if strings.HasSuffix(typed, ".") {
		ext = strings.TrimPrefix(ext, ".")
	}
	return typed + ext, nil
}

// printable strips control characters, including the bidirectional overrides
// that can disguise a name, from untrusted text before it is displayed.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
}
