# Decisions

## 2026-12-26
- Enter opens a name prompt prefilled with a cleaned-up suggestion. Enter again accepts it.
- After a ZIP is extracted successfully, the archive goes to the Trash.
- `take` works both inline and in a tmux popup. The popup matters most (run from a side pane).
- Written in Go.

## Image preview test (branch `spike/preview`), confirmed by eye in Ghostty
- Works: Kitty Unicode placeholders, unwrapped escape sequences, inline and popup.
- Does not work: wrapping in tmux passthrough ourselves (blank in the popup).
- Sending the image bytes on each cursor move stalls. Sending the file path (`t=f`),
  with thumbnails prepared in the background, is fast and sharp.
- chafa and kitten are not needed.

## Architecture (approved)
- One Go program using fzf as its interface; previews drawn by `take` itself.
- Popup inside tmux, inline otherwise; `--inline` overrides.
- Keys: Enter move, Ctrl-Y copy, Ctrl-O move and open, Ctrl-X extract (ZIP), Ctrl-P image/text.
- `take` never changes the shell's directory, so no wrapper function is needed.
  `.zshrc` only needs `unfunction take` after Oh My Zsh. No "extract and enter".
- Build order: (1) pick, move, name, undo; (2) previews; (3) copy, open, extract;
  (4) Office files and polish. One branch per step, merged after it has been tried.
- Later, if missed: multi-select, importing folders.

## Office previews: remote references (tested on macOS 15.6.1)
- Tested with generated documents pointing at a logging server on 127.0.0.1.
- `textutil` left to guess the format renders HTML renamed `.doc` or `.docx` and
  fetches its images and stylesheets. With `-format` forced it did not fetch.
  `take` always forces it, and only after checking the file's content.
- `qlmanage -t` made no requests for docx, xlsx, pptx, odt, rtf, or HTML,
  MHTML, WordML and webarchive content under `.doc`, `.xls` or `.rtf`.
  This is observed behaviour of the system, not something `take` enforces.

## Office previews: memory
`qlmanage -t` renders in its own process, and for docx needs about 20 times the
size of the XML: 20 MB of XML peaked at 0.5 GB, 60 MB at 1.5 GB and 150 MB at
3 GB, none finishing within 8 s. `take` refuses XML over 40 MB (peak about 1 GB), checked by
expanding it. The check follows the
ZIP's central directory, not the local headers, and pictures are not expanded.

## 2026-12-26: Ctrl-T toggles page and text
Ctrl-P and Ctrl-N are kept for moving up and down.

## 2026-12-26: Ctrl-O opens in place
It opens the file in Downloads and keeps the picker open, so that the file can be
looked at before deciding. "Move and open" is dropped: Ctrl-O, then Enter.

## 2027-01-01: several files, and asking for names
- Tab selects (and moves down). Enter, Ctrl-Y and Ctrl-X act on the selection, or on
  the current file if nothing is selected.
- Enter moves straight away under suggested names. Ctrl-R turns rename mode on, and it
  stays on across runs. Each file gets a name prompt in turn. Ctrl-R is free in fzf and
  in take.
- Tried and reverted: naming several files in $EDITOR, one line each. Hard to follow.
- Nothing moves unless every file can: a taken name, or two files with the same name,
  refuses the whole selection.
- One run's imports share a batch ID in the history, so one `take undo` reverses them
  together; undo stops at the first file it cannot reverse and keeps the rest.
- Ctrl-O acts on the current file only.
