# Step 3: copy, open, extract

Read docs/decisions.md, docs/step1.md and the code. Same safety and testing rules.
No "extract and enter": `take` never changes the shell's directory.

## Keys (all go through the existing name prompt, which says which action is pending)
- Ctrl-Y: copy. The source stays in Downloads; metadata kept; never overwrite.
- Ctrl-O: move, then open. Text, Markdown and code open in `$EDITOR` (default nvim)
  in the pane `take` was run from, after the picker has closed. Only known document, media and
  archive types open with macOS `open`; anything else is moved and not opened. Text detection comes first, so downloaded scripts
  (.command, .sh, ...) are edited, never run. Never `open` anything executable.
- Ctrl-X: extract a ZIP into a new folder here (name prompt prefilled from the
  archive name), then move the ZIP to the Trash, only after complete success.
- Enter stays "move". A header line lists the keys.

## Extraction
- ZIP only. Never overwrite: the destination folder must not exist.
- Extract into a temporary directory beside the destination, then rename into place.
  On any failure or interrupt remove the temporary directory and keep the ZIP.
- Nothing may be written outside the folder (`..`, absolute paths, symlinks).
- If the archive has a single top-level folder, do not nest it inside another.
- Drop `__MACOSX` and `.DS_Store`. Encrypted or corrupt archives fail with a clear
  message. Refuse absurd expanded sizes or entry counts. Keep quarantine on the
  extracted files.

## Undo
- Move and move+open: as now.
- Copy: move the copy to the Trash, only if unchanged.
- Extract: restore the ZIP to its original path and move the folder to the Trash,
  only if nothing in the folder was changed or added. Never delete permanently.
- Existing log entries must keep working.
