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

// Parts of multi-volume archives: "x.7z.001", "x.part1.rar".
var (
	volumeNumber = regexp.MustCompile(`^\.(0\d\d|\d{3})$`)
	rarPart      = regexp.MustCompile(`(?i)\.part\d+$`)
)

// splitExt splits a file name into stem and extension (with its dot), keeping
// compound and split-archive extensions whole. A leading dot never starts one.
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
	stem, ext = name[:i], name[i:]
	if volumeNumber.MatchString(ext) {
		if s, inner := splitExt(stem); inner != "" {
			return s, inner + ext
		}
		if ext[1] == '0' {
			return stem, ext
		}
		return name, ""
	}
	if !isExtension(ext[1:]) {
		return name, ""
	}
	if part := rarPart.FindString(stem); part != "" && len(part) < len(stem) && strings.EqualFold(ext, ".rar") {
		return stem[:len(stem)-len(part)], part + ext
	}
	return stem, ext
}

// isExtension accepts short words of letters and digits, possibly hyphenated
// ("code-workspace"), whose first part has a letter. So "notes 1.2" has no
// extension, and neither has "v1.2-final".
func isExtension(s string) bool {
	if len(s) > 24 {
		return false
	}
	for i, part := range strings.Split(s, "-") {
		if part == "" || strings.ContainsFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			return false
		}
		if i == 0 && !strings.ContainsFunc(part, unicode.IsLetter) {
			return false
		}
	}
	return true
}

// suggestName returns a cleaned-up version of a file name: lowercase and
// hyphen-separated, keeping non-ASCII letters.
func suggestName(name string) string {
	stem, ext := splitExt(name)
	return cleanStem(stem) + strings.ToLower(ext)
}

// suggestFolder returns the name to suggest for an archive's contents.
func suggestFolder(name string) string {
	stem, _ := splitExt(name)
	return cleanStem(stem)
}

func cleanStem(stem string) string {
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
	return b.String()
}

// validName checks a typed name and trims the spaces around it.
func validName(typed string) (string, error) {
	typed = strings.TrimSpace(typed)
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
	return typed, nil
}

// finalName turns what the user typed into the name to use for a file that was
// called original.
func finalName(original, typed string) (string, error) {
	typed, err := validName(typed)
	if err != nil {
		return "", err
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
