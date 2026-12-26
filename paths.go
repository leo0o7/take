package main

import (
	"os"
	"strings"
)

// short returns a path for display, with the home directory as "~".
func short(path string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "/" {
		if rest, ok := strings.CutPrefix(path, home); ok && (rest == "" || rest[0] == '/') {
			path = "~" + rest
		}
	}
	return printable(path)
}
