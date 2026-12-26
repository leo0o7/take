# take

Move a recent download into the current directory, naming it on the way.
macOS only. Needs fzf (developed with 0.74.3). Previews use `pdftotext` and
`pdfinfo` (from poppler) and `bat` when they are installed.

## Install

Building needs Go and the Xcode command line tools.

```sh
go build -o ~/.local/bin/take .   # any directory on your PATH will do
```

Oh My Zsh defines a shell function called `take`, which wins over the binary.
Remove it in `~/.zshrc`, after the line that sources Oh My Zsh:

```sh
unfunction take
```

## Use

```sh
take            # pick a file from ~/Downloads and move it here
take --inline   # inside tmux, run in the pane instead of a popup
take undo       # reverse the most recent import; repeat to go further back
take undo --skip   # forget the latest import instead
```

The newest files come first. Enter picks a file and suggests a name; Enter again
accepts it, Esc goes back to the list. A typed name is used as it is, apart from
surrounding spaces, with the original extension added if it has none; the header
shows the resulting name as you type. Nothing is ever overwritten.

Instead of Enter, another key picks the file for another action, and the name
prompt says which:

| Key    | Action |
|--------|--------|
| Enter  | move |
| Ctrl-Y | copy; the file also stays in Downloads |
| Ctrl-O | open it where it is, and stay in the list |
| Ctrl-X | extract a ZIP into a new folder, then move the ZIP to the Trash |

Ctrl-O opens text, Markdown, code and scripts in `$EDITOR` (default `nvim`), in
the picker's own window; quitting the editor returns to the list. Of the rest it hands only known documents to
`open`: PDF, RTF and EPUB, pictures, audio and video, Office, OpenDocument and
iWork files, and archives and disk images. Anything else (programs, installer
packages, Finder aliases, macro-enabled Office files, unknown types) is not
opened. HTML is edited as text and never opened in a browser.
`TAKE_OPENER` replaces `open`.

Ctrl-X reads ZIP files only, and not encrypted ones. A single folder at the top
of the archive is not nested in the new one, `__MACOSX` and `.DS_Store` are
left out, and quarantine is kept. Files that only the owner could read stay that
way. An archive that would write outside the folder, is damaged, would expand
beyond 20 GiB or 100,000 entries and folders, or nests folders more than 100
deep or has paths over 1000 bytes, is refused, and then nothing is left behind.

`take undo` reverses a move by moving the file back, a copy by moving the copy to
the Trash, and an extraction by taking the ZIP out of the Trash again and moving
the folder there. macOS may only allow the last if the terminal has Full Disk
Access; otherwise drag the ZIP from the Trash back to where it was, and run
`take undo` again. `TAKE_TRASH_DIR` replaces the Trash with a plain folder.

It refuses, with the reason, if the imported file is not there or appears
changed, if anything in an extracted folder was changed or added, or if the
original folder is gone or the path is occupied. The
entry stays in the history (the file may be on a volume that is not mounted).
`take undo --skip` discards the latest entry without touching any file, which
lets you reach the earlier ones.

## Previews

The highlighted file is previewed beside the list, or below it when there is
little room: the first page of a PDF or an Office, OpenDocument, iWork or RTF
document, pictures, a frame of an mp4, m4v or mov video with its length, the
start of a text file, the listing of a ZIP, pkpass or tar archive, and otherwise
type, size and dates (plus the length of a recording). Ctrl-T switches documents between
the page and its text (so use Ctrl-K to move up).

Document pages come from Quick Look. Text is available for PDF, doc, docx, odt,
rtf (through `textutil`), xlsx and pptx (read directly; spreadsheets show stored
values, so dates appear as numbers, and only the first 50 columns; "…" marks
what was left out). Other documents stay on the page. A misnamed document is
previewed as what it is; a file that is no document is shown as text or as
details.

Where there is text, a page that takes over 3 seconds gives way to it. Elsewhere
Quick Look gets up to 8 seconds, and a failure is remembered. Documents whose
XML expands to more than 40 MB are not handed to it at all (pictures and film
do not count), and background preparation draws one Office document at a time.

Pictures need Ghostty or kitty, and inside tmux `set -g allow-passthrough on`.
Elsewhere documents show as text where possible, and pictures as file details.
`TAKE_IMAGES=1` or `0` overrides the detection. Inline, the picker takes 80% of
the terminal's height.

Thumbnails are kept in `~/Library/Caches/take` (`TAKE_CACHE_DIR` overrides),
at most 300 files or 200 MB.

`TAKE_DIR` replaces `~/Downloads`. The history is kept in
`$XDG_STATE_HOME/take/` (default `~/.local/state/take/`).
