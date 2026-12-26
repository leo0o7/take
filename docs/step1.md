# Step 1: pick, name, move, undo

Read docs/decisions.md and docs/research.md first. Go, standard library only
(cgo is allowed), module `take` at the repo root. macOS and fzf 0.74.3.

## Commands
- `take [--inline]`: import a file into the current directory.
- `take undo`: reverse the most recent import.
- Hidden subcommands as needed for fzf bindings.

## Listing
- Source is `~/Downloads`; `TAKE_DIR` overrides it (tests rely on this).
- Top-level regular files only. Skip hidden files and *.crdownload, *.part, *.download.
- Newest first by Date Added (getattrlist ATTR_CMN_ADDEDTIME), falling back to mtime.
- Show name and relative age.
- Names are untrusted: strip control characters from what is displayed, and pass an
  index (not the name) through fzf so no filename reaches a shell command.

## Picker and name prompt
- Inside tmux use `--tmux=center,90%,85%` unless `--inline`; otherwise inline.
- The user's FZF_DEFAULT_OPTS stays in effect. Run bindings with SHELL=/bin/sh.
- Enter on a file switches the SAME fzf window to name entry (search disabled,
  query prefilled with the suggestion, header showing the destination directory).
  The chosen file is fixed at that moment; cursor movement must not change it.
- Enter accepts. Esc returns to the list. Esc on the list quits.
- Invalid or already-taken names keep the prompt open and say why.

## Suggested name
Lowercase, hyphen-separated: spaces, underscores and punctuation become one hyphen;
trailing copy markers such as " (1)" are dropped; extension lowercased (keep .tar.gz
whole); non-ASCII letters kept. A typed name is used verbatim, except that the original
extension is appended if it has none. Reject empty, ".", "..", and names with "/".

## Moving
- Never overwrite, including under a race (renamex_np RENAME_EXCL or equivalent).
- Across volumes: copy with O_EXCL, verify, and only then remove the source.
- Print one line saying what was done.

## Undo
- Log imports under `$XDG_STATE_HOME/take/` (default `~/.local/state/take/`).
- Refuse, with a reason, if the imported file is gone or changed, or if the original
  path is occupied. Never overwrite. Repeated undo walks back through history.

## Done means
- `go vet`, `gofmt`, `go test ./...` clean, with tests for naming, no-overwrite and undo.
- An end-to-end run in a private tmux server (`tmux -L <name> -f /dev/null`) with
  TAKE_DIR and XDG_STATE_HOME pointing at temporary directories. Never move or modify
  anything in the real ~/Downloads.
- A short README with install and the `unfunction take` line. Do not edit dotfiles.
