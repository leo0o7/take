package main

import "testing"

func TestClock(t *testing.T) {
	for seconds, want := range map[int]string{0: "0:00", 21: "0:21", 449: "7:29", 3600: "1:00:00", 3725: "1:02:05"} {
		if got := clock(seconds); got != want {
			t.Errorf("clock(%d) = %q, want %q", seconds, got, want)
		}
	}
}

func TestMediaKinds(t *testing.T) {
	for name, want := range map[string]kind{"a.MP4": kindVideo, "a.mov": kindVideo, "a.m4a": kindAudio,
		"a.mp3": kindAudio, "a.pkpass": kindArchive} {
		if got := kindOf(name); got != want {
			t.Errorf("kindOf(%q) = %d, want %d", name, got, want)
		}
	}
}
