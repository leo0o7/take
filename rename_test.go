package main

import "testing"

func TestRenameFlagIsRemembered(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if loadRename() {
		t.Fatal("rename mode is on before anything was set")
	}
	saveRename(true)
	if !loadRename() {
		t.Fatal("rename mode was not remembered")
	}
	saveRename(false)
	if loadRename() {
		t.Fatal("rename mode was not turned off")
	}
}
