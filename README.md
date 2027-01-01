<p align="center">
  <img src="assets/logo.svg" alt="take" width="220">
</p>

<p align="center">
  just downloaded that lecture pdf?<br>
  <code>cd</code> to where it belongs, run <code>take</code>, hit <kbd>Enter</kbd>.
</p>

<p align="center">
  <img src="assets/demo.svg" width="720" alt="take lists recent downloads beside a preview of the first page, then renames Lecture_07 (1).pdf to lecture-07.pdf and moves it into the current folder">
</p>

the newest downloads come first, and you see what's inside each one before you
touch it. <kbd>Enter</kbd> moves the file here under a tidy suggested name. press
<kbd>Ctrl</kbd> + <kbd>R</kbd> first if you want to type the name yourself, or
select several files with <kbd>Tab</kbd>. changed your mind? `take undo`.

works inside tmux (as a floating pane) and out of it. macOS only.

### install

```sh
git clone https://github.com/leo0o7/take
cd take
go build -o ~/.local/bin/take .   # any directory on your PATH will do
```

if you use Oh My Zsh, it already has a function called `take` that wins over the
binary. add this to your `~/.zshrc`, after the line that sources Oh My Zsh:

```sh
unfunction take
```

you'll need [fzf](https://github.com/junegunn/fzf) (developed with 0.74.3), and
Go 1.27 plus the Xcode command line tools to build. a
[Nerd Font](https://www.nerdfonts.com) draws the icons.

nice to have:

- Ghostty or kitty, for pictures and page previews. inside tmux also
  `set -g allow-passthrough on`.
- `pdftotext` and `pdfinfo` (from poppler), for PDF text and page counts.
- [bat](https://github.com/sharkdp/bat), for highlighted text files.

### keys

| key | what it does |
|---|---|
| <kbd>Tab</kbd> / <kbd>Shift</kbd> + <kbd>Tab</kbd> | select a file and move on, up or down |
| <kbd>Enter</kbd> | move it here, under its suggested name |
| <kbd>Ctrl</kbd> + <kbd>R</kbd> | ask for names first, until you press it again |
| <kbd>Ctrl</kbd> + <kbd>Y</kbd> | copy it here, keeping the original in Downloads |
| <kbd>Ctrl</kbd> + <kbd>X</kbd> | unzip into a new folder here, and trash the ZIP |
| <kbd>Ctrl</kbd> + <kbd>O</kbd> | open it where it is, and stay in the list |
| <kbd>Ctrl</kbd> + <kbd>T</kbd> | flip a document between its page and its text |
| <kbd>Esc</kbd> | back to the list, or quit |

Enter, Ctrl-Y and Ctrl-X act on the selection, or on the current file if nothing
is selected. Without rename on they go straight through, with suggested names.
With it, one file gets a name prompt (Esc goes back to the list), and several
files open together in `$EDITOR`, one line each: change the name before the tab,
delete a line to leave that file alone, and quit without changing anything to
cancel. A name that is taken, or two files getting the same one, sends you back
into the editor with the reason at the top. Rename mode stays on, across runs,
until you press Ctrl-R again.

### a few tricks

- **not sure it's the right file?** <kbd>Ctrl</kbd> + <kbd>O</kbd> opens it, then
  you come back and decide. text and code open in `$EDITOR` (default `nvim`),
  documents and media in their macOS app.
- type your own name without an extension and the original one is added. what
  you'll get is shown as you type.
- a ZIP that holds a single folder doesn't get nested inside another one.
- nothing is ever overwritten.

### undo

```sh
take undo          # reverse the latest import; repeat to go further back
take undo --skip   # forget the latest import without touching any file
```

a move goes back to Downloads, a copy goes to the Trash, and an unzip takes the
ZIP out of the Trash and puts the folder there. Everything picked in one run is
undone by one `take undo`, and `take undo` keeps going back one run at a time.

### config

the defaults work out of the box.

| | |
|---|---|
| `take --inline` | inside tmux, run in the pane instead of floating |
| `TAKE_DIR` | where to look, instead of `~/Downloads` |
| `EDITOR` | what opens text files |

<details>
<summary>more knobs</summary>

| variable | default | what it sets |
|---|---|---|
| `TAKE_IMAGES` | detected | `1` or `0` turns pictures on or off |
| `TAKE_OPENER` | `open` | what opens documents and media |
| `TAKE_TRASH_DIR` | the Trash | a plain folder to use instead |
| `TAKE_CACHE_DIR` | `~/Library/Caches/take` | thumbnails, at most 300 files or 200 MB |
| `XDG_STATE_HOME` | `~/.local/state` | history lives in `take/` under it |

</details>

<details>
<summary>what gets a preview</summary>

- **PDF, Office, OpenDocument, iWork, RTF:** the first page, from Quick Look.
  text is there too for PDF, doc, docx, odt, rtf, xlsx and pptx. spreadsheets
  show stored values (so dates are numbers) and the first 50 columns.
- **pictures:** the picture. **mp4, m4v, mov:** a frame and the length.
- **text files:** the start of them. **ZIP, pkpass, tar:** what's inside.
- **everything else:** type, size and dates, plus the length of a recording.

a page that takes over 3 seconds gives way to the text, when there is any.
Quick Look gets 8 seconds otherwise, and isn't handed documents whose XML
expands past 40 MB. without pictures, you get text or file details.

</details>

<details>
<summary>what it refuses to do</summary>

**opening.** only text and known documents, media and archives are opened.
programs, installer packages, Finder aliases, macro-enabled Office files and
unknown types are not. scripts are edited, never run, and HTML never goes to a
browser.

**unzipping.** ZIP files only, not encrypted ones. `__MACOSX` and `.DS_Store`
are left out and quarantine is kept. an archive is refused, leaving nothing
behind, if it's damaged, would write outside its folder, expands past 20 GiB or
100,000 entries, nests over 100 folders deep or has paths over 1000 bytes.

**undoing.** if the file has changed or gone, something was added to an
extracted folder, or the original place is taken, `take undo` says why and
keeps the entry. macOS may only let it take a ZIP back out of the Trash if your
terminal has Full Disk Access. otherwise drag the ZIP back yourself and run
`take undo` again.

</details>

---

[MIT](LICENSE)
