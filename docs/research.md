# take: research notes (2026-12-26)

Findings from before the design was settled; see [decisions.md](decisions.md).

## Environment
macOS 15.6.1 (arm64), Ghostty 1.4.0, tmux 3.7c (`allow-passthrough on`), fzf 0.74.3.
Present: poppler, qlmanage, sips, textutil, bat, fd, eza, bsdtar/zipinfo, trash, Go, Rust, Swift.
Also present: pandoc. Missing: kitten, LibreOffice.
Broken: chafa 1.18.2_1 fails to load libjxl.0.12.dylib.

## Preview timings (6 PDFs, one run each)
| Tool | Time |
|---|---|
| pdftotext, pages 1-2 | 10-40 ms |
| qlmanage thumbnail, 1200 px | 74-155 ms |
| pdftoppm page 1, 1200 px | 133-1063 ms |

One PDF yielded almost no text, so text alone is not enough.
HEIC to PNG with sips: 300 ms. XLSX thumbnail with qlmanage: 476 ms.
Not yet tested: DOCX, PPTX, ZIP listing, image display inside tmux.

## Recency
23 of 54 top-level files in Downloads had "Date Added" more than a day after
their modification time. Sort by Date Added (`ATTR_CMN_ADDEDTIME`), not mtime.
Batched `mdls` over Downloads took 60 ms.

## Constraints
- Oh My Zsh defines `take` (lib/functions.zsh). A function beats a binary on PATH,
  so `.zshrc` needs `unfunction take` after sourcing Oh My Zsh.
- A child process cannot `cd` its parent shell. Entering an extracted folder needs
  a zsh wrapper function.
- Images in tmux need Kitty graphics with Unicode placeholders.
- fzf issue 4972: tmux-wrapped Kitty previews came up empty in tmux popups. Fixed on
  fzf master 2026-12-01. Whether 0.74.3 is affected is untested.
  https://github.com/junegunn/fzf/issues/4972
