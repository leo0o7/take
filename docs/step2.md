# Step 2: previews

Read docs/decisions.md, docs/research.md and the working test on branch
`spike/preview` (spike/preview/). Same rules as docs/step1.md.

## Behaviour
- Preview pane beside the list, inline and popup. A narrow terminal puts it below.
- PDF: first page as an image; Ctrl-P toggles to extracted text (pdftotext) and back.
  A header line in the preview gives page count and size.
- Images (png, jpg, jpeg, heic, gif, webp, tiff): the picture, via sips.
- Text and code: the start of the file, highlighted with bat if installed.
- ZIP and tar archives: the file listing (bsdtar), without extracting.
- Anything else, including Office files (step 4): type, size and date.
- The preview stays on the chosen file during name entry.

## Images (confirmed by eye in Ghostty, see the spike)
- Kitty graphics, Unicode placeholders, unwrapped escapes, `t=f` (send the path).
- Outside Ghostty/kitty, or if rendering fails, fall back to text or file details.

## Speed
- Thumbnails persist in `~/Library/Caches/take` (`TAKE_CACHE_DIR` overrides), keyed by
  path, size and mtime. Write atomically so a killed preview leaves nothing partial.
- Prepare the newest ~30 in the background when the picker opens, a few at a time.
  They must not outlive `take` or delay its exit.
- Bound the cache (prune old entries).

## Safety
- Files are untrusted. Strip escape and control sequences from all text taken from
  them (contents, PDF text, archive entry names) before printing.
- Time-limit external tools. Missing tools degrade to file details, never an error.
- Previewing never modifies the source file.
