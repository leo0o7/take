package main

import "testing"

// Tests compare text, not colours.
func init() { plain = true }

func TestShortenKeepsTheLastFolders(t *testing.T) {
	for _, c := range []struct {
		path  string
		width int
		want  string
	}{
		{"~/uni/", 20, "~/uni/"},
		{"~/university/year-2/algorithms/", 20, "…/year-2/algorithms/"},
	} {
		if got := shorten(c.path, c.width); got != c.want {
			t.Errorf("shorten(%q, %d) = %q, want %q", c.path, c.width, got, c.want)
		}
	}
}
