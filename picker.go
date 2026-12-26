package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// session is the state shared between take and the hidden subcommands that
// fzf runs. It lives in a private temporary directory, so that neither file
// names nor the typed name ever pass through a shell command.
type session struct {
	Files []entry
	Dest  string

	Chosen int    // index into Files while naming, otherwise -1
	Name   string // accepted name; empty until then

	// How the list looked before naming, to return to it.
	Query  string
	Prompt string
	Pos    string
}

const (
	sessionEnv  = "TAKE_SESSION"
	graphicsEnv = "TAKE_GRAPHICS" // "1" if the preview may draw images
)

// Keys that move the cursor or accept an item are disabled while naming.
const listKeys = "up,down,ctrl-j,ctrl-k,ctrl-n,page-up,page-down," +
	"left-click,right-click,double-click,scroll-up,scroll-down"

func loadSession() (*session, string, error) {
	path := os.Getenv(sessionEnv)
	if path == "" {
		return nil, "", errors.New("this command is only used by take itself")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	s := new(session)
	return s, path, json.Unmarshal(data, s)
}

func (s *session) save(path string) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	// Renamed into place: a preview may be reading it.
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *session) listHeader() string {
	return "into " + strings.TrimSuffix(short(s.Dest), "/") + "/"
}

// header describes the list, or, while naming, the move that the typed name
// would make.
func (s *session) header(typed string) string {
	if s.Chosen < 0 {
		return s.listHeader()
	}
	h := "move " + printable(s.Files[s.Chosen].Name) + "\n" + s.listHeader() + "\n"
	name, err := s.check(typed)
	if err != nil {
		return h + "! " + err.Error()
	}
	return h + "as " + printable(name)
}

// hidden implements the subcommands used by the fzf bindings. The transform
// ones print fzf actions; anything that is arbitrary text is fetched by a
// further transform-* action, whose output fzf takes literally.
func hidden(cmd string, args []string, out io.Writer) error {
	s, path, err := loadSession()
	if err != nil {
		return err
	}
	const call = `("$TAKE_BIN" `
	switch cmd {
	case "__preview":
		return s.preview(path, args, out)
	case "__toggle":
		return s.toggleText(path, args)
	case "__header":
		fmt.Fprint(out, s.header(os.Getenv("FZF_QUERY")))
		return nil
	case "__query":
		if s.Chosen < 0 {
			fmt.Fprint(out, s.Query)
		} else {
			fmt.Fprint(out, suggestName(s.Files[s.Chosen].Name))
		}
		return nil
	case "__prompt":
		fmt.Fprint(out, s.Prompt)
		return nil

	case "__enter":
		if s.Chosen < 0 {
			// {n} is empty when nothing matches.
			if len(args) != 1 {
				return nil
			}
			n, err := strconv.Atoi(args[0])
			if err != nil || n < 0 || n >= len(s.Files) {
				return nil
			}
			s.Chosen = n
			s.Query, s.Prompt, s.Pos = os.Getenv("FZF_QUERY"), os.Getenv("FZF_PROMPT"), os.Getenv("FZF_POS")
			// Search is disabled first, so the new query does not filter.
			fmt.Fprint(out, "disable-search+unbind("+listKeys+")+rebind(change)+change-prompt(name> )"+
				"+transform-query"+call+"__query)+transform-header"+call+"__header)")
			return s.save(path)
		}
		name, err := s.check(os.Getenv("FZF_QUERY"))
		if err != nil {
			// The header says what is wrong.
			fmt.Fprint(out, "bell+transform-header"+call+"__header)")
		} else {
			s.Name = name
			fmt.Fprint(out, "accept")
		}
		return s.save(path)

	case "__esc":
		if s.Chosen < 0 {
			fmt.Fprint(out, "abort")
			return nil
		}
		s.Chosen = -1
		actions := "enable-search+unbind(change)+rebind(" + listKeys + ")+transform-prompt" + call + "__prompt)" +
			"+transform-query" + call + "__query)+transform-header" + call + "__header)"
		if pos, err := strconv.Atoi(s.Pos); err == nil {
			actions += fmt.Sprintf("+pos(%d)", pos)
		}
		fmt.Fprint(out, actions)
		return s.save(path)
	}
	return fmt.Errorf("unknown command %s", cmd)
}

// check validates a typed name for the chosen file.
func (s *session) check(typed string) (string, error) {
	file := s.Files[s.Chosen]
	name, err := finalName(file.Name, typed)
	if err != nil {
		return "", err
	}
	dst := filepath.Join(s.Dest, name)
	info, err := os.Lstat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return name, nil
	case errors.Is(err, syscall.ENAMETOOLONG):
		return "", errors.New("the name is too long")
	case err != nil:
		return "", errors.New(printable(err.Error()))
	}
	// On a case-insensitive volume, changing only the case of a file's name
	// finds the file itself.
	if src, err := os.Lstat(file.Path); err == nil && os.SameFile(src, info) &&
		file.Path != dst && strings.EqualFold(file.Path, dst) {
		return name, nil
	}
	return "", fmt.Errorf("%s already exists", printable(name))
}

var errCancelled = errors.New("cancelled")

// pick runs fzf and returns the chosen file and its new name.
func pick(files []entry, dest string, inline bool) (entry, string, error) {
	self, err := os.Executable()
	if err != nil {
		return entry{}, "", err
	}
	dir, err := os.MkdirTemp("", "take-")
	if err != nil {
		return entry{}, "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "session.json")
	s := &session{Files: files, Dest: dest, Chosen: -1}
	if err := s.save(path); err != nil {
		return entry{}, "", err
	}

	// One line per file, in the order of s.Files, so that {n} identifies it.
	var list strings.Builder
	now := time.Now()
	for _, f := range files {
		fmt.Fprintf(&list, "%4s\t%s\n", age(now.Sub(f.Added)), printable(f.Name))
	}

	// Inline, the height is raised so that there is room for a preview.
	layout := []string{"--no-tmux", "--height=80%"}
	if os.Getenv("TMUX") != "" && !inline {
		layout = []string{"--tmux=center,90%,85%,border-native"}
	}

	graphics := "0"
	cache, err := cacheDir()
	if err == nil && graphicsSupported() {
		graphics = "1"
	}

	// Ending take from outside must also end fzf and the background work.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if graphics == "1" {
		defer startWarming(ctx, cache, files)()
	}
	const enter = `transform("$TAKE_BIN" __enter {n})`
	cmd := exec.CommandContext(ctx, "fzf", append(layout,
		"--no-multi", "--no-select-1", "--no-exit-0", "--delimiter=\t", "--nth=2..", "--tabstop=6", "--tiebreak=index",
		"--header="+s.listHeader(),
		"--bind=enter:"+enter,
		"--bind=double-click:"+enter,
		`--bind=esc:transform("$TAKE_BIN" __esc)`,
		// Only bound while naming, to preview the resulting name.
		`--bind=change:transform-header("$TAKE_BIN" __header)`,
		"--bind=start:unbind(change)",
		`--preview="$TAKE_BIN" __preview {n}`,
		// A narrow preview moves below the list.
		// No scroll counter: it would cover the corner of a full-height image.
		"--preview-window=right,60%,noinfo,<50(down,60%,noinfo)",
		`--bind=ctrl-p:execute-silent("$TAKE_BIN" __toggle {n})+refresh-preview`,
	)...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = time.Second
	cmd.Env = append(os.Environ(), "SHELL=/bin/sh", "TAKE_BIN="+self, sessionEnv+"="+path, graphicsEnv+"="+graphics)
	cmd.Stdin = strings.NewReader(list.String())
	cmd.Stderr = os.Stderr
	err = cmd.Run()

	if ctx.Err() != nil {
		return entry{}, "", errCancelled
	}

	var exit *exec.ExitError
	if errors.As(err, &exit) && (exit.ExitCode() == 1 || exit.ExitCode() == 130) {
		return entry{}, "", errCancelled
	} else if err != nil {
		return entry{}, "", fmt.Errorf("fzf: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return entry{}, "", err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return entry{}, "", err
	}
	// A binding of the user's own may accept without going through take.
	if s.Chosen < 0 || s.Name == "" {
		return entry{}, "", errCancelled
	}
	return s.Files[s.Chosen], s.Name, nil
}
