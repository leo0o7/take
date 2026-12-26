# take

Move a recent download into the current directory, naming it on the way.
macOS only. Needs fzf (developed with 0.74.3).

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
```

The newest files come first. Enter picks a file and suggests a name; Enter again
accepts it, Esc goes back to the list. A typed name is used as it is, with the
original extension added if it has none. Nothing is ever overwritten.

`take undo` refuses if the original path is occupied. If the imported file is
gone or has changed, it says so and drops that import from the history, so that
earlier ones can still be undone.

`TAKE_DIR` replaces `~/Downloads`. The history is kept in
`$XDG_STATE_HOME/take/` (default `~/.local/state/take/`).
