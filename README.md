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
take undo --skip   # forget the latest import instead
```

The newest files come first. Enter picks a file and suggests a name; Enter again
accepts it, Esc goes back to the list. A typed name is used as it is, apart from
surrounding spaces, with the original extension added if it has none; the header
shows the resulting name as you type. Nothing is ever overwritten.

`take undo` refuses, with the reason, if the imported file is not there or
appears changed, or if the original folder is gone or the path is occupied. The
entry stays in the history (the file may be on a volume that is not mounted).
`take undo --skip` discards the latest entry without touching any file, which
lets you reach the earlier ones.

`TAKE_DIR` replaces `~/Downloads`. The history is kept in
`$XDG_STATE_HOME/take/` (default `~/.local/state/take/`).
