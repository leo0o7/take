# Decisions

## 2026-12-26
- Enter opens a name prompt prefilled with a cleaned-up suggestion. Enter again accepts it.
- After a ZIP is extracted successfully, the archive goes to the Trash.
- `take` works both inline and in a tmux popup. The popup matters most (run from a side pane).
- Written in Go.

Still open: overall architecture (pending the image preview test).

## Image preview test (branch `spike/preview`), confirmed by eye in Ghostty
- Works: Kitty Unicode placeholders, unwrapped escape sequences, inline and popup.
- Does not work: wrapping in tmux passthrough ourselves (blank in the popup).
- Sending the image bytes on each cursor move stalls. Sending the file path (`t=f`),
  with thumbnails prepared in the background, is fast and sharp.
- chafa and kitten are not needed.
