package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	Chosen []int    // the files to act on, once chosen; none while browsing
	Names  []string // the name each chosen file will have, as far as known
	Action string   // what will be done with them: one of the actions below
	Rename bool     // whether Enter asks for names first; toggled with ctrl-r
	Notice string   // why the last key did nothing

	// How the list looked before naming, to return to it.
	Query  string
	Prompt string
	Pos    string
}

const (
	sessionEnv  = "TAKE_SESSION"
	graphicsEnv = "TAKE_GRAPHICS" // "1" if the preview may draw images
)

// What can be done with a file.
const (
	actionMove    = ""
	actionCopy    = "copy"
	actionExtract = "extract" // unpack a ZIP into a new folder
)

var actionKeys = []struct{ key, action string }{
	{"ctrl-y", actionCopy}, {"ctrl-x", actionExtract},
}

var (
	// How the header and the prompt name an action.
	actionVerbs   = map[string]string{actionMove: "move", actionCopy: "copy", actionExtract: "extract"}
	actionPrompts = map[string]string{actionMove: "rename ❯ ", actionCopy: "copy as ❯ ", actionExtract: "extract to ❯ "}
)

// The footer lists the keys that work at the moment.
var (
	listFooter = hints("tab", "select", "enter", "move", "^o", "open", "^y", "copy", "^x", "unzip", "^r", "rename", "^t", "text")
	nameFooter = hints("enter", "confirm", "esc", "back")
)

func hints(pairs ...string) string {
	var out []string
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, paint(colorIris, pairs[i])+" "+paint(colorMuted, pairs[i+1]))
	}
	return strings.Join(out, "  ")
}

// Keys that move the cursor, select, or act on files are disabled while naming.
const listKeys = "up,down,ctrl-j,ctrl-k,ctrl-n,ctrl-p,page-up,page-down," +
	"left-click,right-click,double-click,scroll-up,scroll-down,tab,btab," +
	"ctrl-y,ctrl-o,ctrl-x,ctrl-r"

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

// into names the destination folder, shortened to fit beside the list.
func (s *session) into() string {
	width, err := strconv.Atoi(os.Getenv("FZF_COLUMNS"))
	if err != nil {
		width = 80
	}
	// The list has about 40% of the width; a narrow window gives it all.
	if width >= 100 {
		width = width * 2 / 5
	}
	dir := strings.TrimSuffix(printable(short(s.Dest)), "/") + "/"
	return paint(colorMuted, "into ") + paint(colorFoam, shorten(dir, width-10))
}

func (s *session) listHeader() string {
	h := s.into()
	if s.Rename {
		h += "\n" + paint(colorGold, "rename on")
	}
	return h + "\n"
}

// header describes the list, or, while naming, what accepting the typed name
// would do.
func (s *session) header(typed string) string {
	if !s.naming() {
		return s.listHeader()
	}
	h := paint(colorMuted, actionVerbs[s.Action]+" ") + printable(s.namingFile().Name)
	h += "\n" + s.into() + "\n"
	name, err := s.check(typed)
	if err != nil {
		return h + paint(colorLove, "✗ "+err.Error())
	}
	if s.Action == actionExtract {
		name += "/"
	}
	return h + paint(colorMuted, "as ") + paint(colorGold, printable(name))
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
	case "__notice":
		fmt.Fprint(out, s.into()+"\n"+paint(colorLove, "✗ "+s.Notice))
		return nil
	case "__label":
		if file, ok := s.current(args); ok {
			width, _ := strconv.Atoi(os.Getenv("FZF_PREVIEW_COLUMNS"))
			fmt.Fprint(out, label(file.Name, width))
		}
		return nil
	case "__footer":
		if s.naming() {
			fmt.Fprint(out, nameFooter)
		} else {
			fmt.Fprint(out, listFooter)
		}
		return nil
	case "__query":
		switch {
		case !s.naming():
			fmt.Fprint(out, s.Query)
		case s.Action == actionExtract:
			fmt.Fprint(out, suggestFolder(s.namingFile().Name))
		default:
			fmt.Fprint(out, suggestName(s.namingFile().Name))
		}
		return nil
	case "__prompt":
		fmt.Fprint(out, s.Prompt)
		return nil

	// Turns asking for names on or off.
	case "__rename":
		if s.naming() {
			return nil
		}
		s.Rename = !s.Rename
		saveRename(s.Rename)
		fmt.Fprint(out, "transform-header"+call+"__header)+transform-footer"+call+"__footer)")
		return s.save(path)

	// Several files are named together, in the editor; see editNames.
	case "__editnames":
		return s.editNames(path)
	case "__afteredit":
		if len(s.Chosen) > 0 && len(s.Names) == len(s.Chosen) {
			fmt.Fprint(out, "accept")
			return nil
		}
		fmt.Fprint(out, s.backToList(call))
		if s.Notice != "" {
			fmt.Fprint(out, `+transform-header("$TAKE_BIN" __notice)`)
		}
		return nil

	// Open the file where it is, and stay in the list.
	case "__open":
		file, ok := s.current(args)
		if !ok || s.naming() {
			return nil
		}
		how, err := howToOpen(file.Path)
		switch {
		case err != nil:
		case how == openEditor:
			// The editor needs the terminal, so fzf has to run it.
			fmt.Fprintf(out, `execute("$TAKE_BIN" __edit %s)+refresh-preview`, args[0])
			return nil
		case how == openSystem:
			err = openWithSystem(file.Path)
		default:
			err = errNotOpenable
		}
		if err != nil {
			return s.notify(path, out, printable(err.Error()))
		}
		return nil
	case "__edit":
		if file, ok := s.current(args); ok {
			return editCommand(file.Path).Run()
		}
		return nil

	case "__enter", "__copy", "__extract":
		action := strings.TrimPrefix(cmd, "__")
		if action == "enter" {
			action = actionMove
		}
		if s.naming() {
			return s.nameNext(path, out, call)
		}
		idx := chosenIndexes(args, len(s.Files))
		if len(idx) == 0 {
			return nil
		}
		for _, i := range idx {
			if action == actionExtract && !strings.EqualFold(filepath.Ext(s.Files[i].Name), ".zip") {
				return s.notify(path, out, "only ZIP files can be extracted")
			}
		}
		// Viewing a file first may have saved it anew, under a new inode.
		for _, i := range idx {
			if info, err := os.Lstat(s.Files[i].Path); err == nil && info.Mode().IsRegular() {
				s.Files[i].Inode = info.Sys().(*syscall.Stat_t).Ino
			}
		}
		s.Query, s.Prompt, s.Pos = os.Getenv("FZF_QUERY"), os.Getenv("FZF_PROMPT"), os.Getenv("FZF_POS")

		if !s.Rename {
			// Nothing to ask: take the suggested names, if they all fit.
			names, err := s.suggestAll(idx, action)
			if err != nil {
				return s.notify(path, out, printable(err.Error()))
			}
			s.Chosen, s.Action, s.Names = idx, action, names
			fmt.Fprint(out, "accept")
			return s.save(path)
		}
		if len(idx) > 1 {
			// Several files: their names are edited together, in $EDITOR.
			s.Chosen, s.Action, s.Names = idx, action, nil
			fmt.Fprint(out, `execute("$TAKE_BIN" __editnames)+transform("$TAKE_BIN" __afteredit)`)
			return s.save(path)
		}
		// One file: its name is typed here.
		s.Chosen, s.Action, s.Names = idx, action, nil
		// Search is disabled first, so the new query does not filter.
		fmt.Fprint(out, "disable-search+unbind("+listKeys+",focus)+rebind(change)+change-prompt("+actionPrompts[s.Action]+")"+
			"+transform-query"+call+"__query)+transform-header"+call+"__header)"+
			"+transform-footer"+call+"__footer)"+s.previewNamed())
		return s.save(path)

	case "__esc":
		if !s.naming() {
			fmt.Fprint(out, "abort")
			return nil
		}
		s.Chosen, s.Names = nil, nil
		fmt.Fprint(out, s.backToList(call))
		return s.save(path)
	}
	return fmt.Errorf("unknown command %s", cmd)
}

// nameNext accepts the typed name for the file being named.
func (s *session) nameNext(path string, out io.Writer, call string) error {
	name, err := s.check(os.Getenv("FZF_QUERY"))
	if err != nil {
		// The header says what is wrong.
		fmt.Fprint(out, "bell+transform-header"+call+"__header)")
		return s.save(path)
	}
	s.Names = []string{name}
	fmt.Fprint(out, "accept")
	return s.save(path)
}

// backToList resets fzf to the list, where it was before naming.
func (s *session) backToList(call string) string {
	actions := "enable-search+unbind(change)+rebind(" + listKeys + ",focus)+transform-prompt" + call + "__prompt)" +
		"+transform-footer" + call + "__footer)" +
		"+transform-query" + call + "__query)+transform-header" + call + "__header)"
	if pos, err := strconv.Atoi(s.Pos); err == nil {
		actions += fmt.Sprintf("+pos(%d)", pos)
	}
	return actions
}

// previewNamed shows the file being named in the preview, which the cursor may
// not be on.
func (s *session) previewNamed() string {
	return fmt.Sprintf(`+transform-preview-label("$TAKE_BIN" __label %d)+refresh-preview`, s.Chosen[0])
}

// label is the title of the preview: the file's name, cut to fit its border.
func label(name string, width int) string {
	r := []rune(printable(name))
	if width = max(width-6, 10); len(r) > width {
		// Keep the end, which holds the extension.
		r = append(append(r[:width-9:width-9], '…'), r[len(r)-8:]...)
	}
	return " " + string(r) + " "
}

// softenBorder recolours the border of the floating pane take runs in. It does
// nothing to any pane that is not floating.
//
// TMUX_PANE is no help: inside fzf's pane it still names the pane take was run
// from. The right one is the floating pane whose process is an ancestor of ours.
func softenBorder() {
	out, err := exec.Command("tmux", "list-panes", "-a", "-F", "#{pane_id} #{pane_floating_flag} #{pane_pid}").Output()
	if err != nil {
		return
	}
	floating := map[int]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[1] == "1" {
			if pid, err := strconv.Atoi(f[2]); err == nil {
				floating[pid] = f[0]
			}
		}
	}
	for pid := os.Getpid(); pid > 1 && len(floating) > 0; {
		if pane, ok := floating[pid]; ok {
			style := "fg=" + colorMuted
			exec.Command("tmux", "set-option", "-p", "-t", pane, "pane-border-style", style, ";",
				"set-option", "-p", "-t", pane, "pane-active-border-style", style).Run()
			return
		}
		parent, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			return
		}
		if pid, err = strconv.Atoi(strings.TrimSpace(string(parent))); err != nil {
			return
		}
	}
}

// notify says in the header why a key did nothing. The next cursor movement
// restores it.
func (s *session) notify(path string, out io.Writer, why string) error {
	s.Notice = why
	fmt.Fprint(out, `bell+transform-header("$TAKE_BIN" __notice)`)
	return s.save(path)
}

// check validates the name typed for the file being named.
func (s *session) check(typed string) (string, error) {
	file := s.namingFile()
	var name string
	var err error
	if s.Action == actionExtract {
		name, err = validName(typed)
	} else {
		name, err = finalName(file.Name, typed)
	}
	if err != nil {
		return "", err
	}
	for _, earlier := range s.Names {
		if strings.EqualFold(earlier, name) {
			return "", fmt.Errorf("%s is already used by another file in this batch", printable(name))
		}
	}
	if err := s.vacant(file, filepath.Join(s.Dest, name), s.Action); err != nil {
		return "", err
	}
	return name, nil
}

var errCancelled = errors.New("cancelled")

// pick runs fzf and returns the files to act on, with where each one goes, and
// what to do with them.
func pick(files []entry, dest string, inline bool) (plans []planned, action string, err error) {
	self, err := os.Executable()
	if err != nil {
		return nil, "", err
	}
	dir, err := os.MkdirTemp("", "take-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "session.json")
	s := &session{Files: files, Dest: dest, Rename: loadRename()}
	if err := s.save(path); err != nil {
		return nil, "", err
	}

	// One line per file, in the order of s.Files, so that {n} identifies it.
	var list strings.Builder
	now := time.Now()
	for _, f := range files {
		fmt.Fprintf(&list, "%s\t%s  %s\n", paint(colorMuted, fmt.Sprintf("%3s", age(now.Sub(f.Added)))), icon(f.Name), printable(f.Name))
	}

	// Inline, the height is raised so that there is room for a preview.
	layout := []string{"--no-tmux", "--height=80%", "--border=rounded"}
	if os.Getenv("TMUX") != "" && !inline {
		// The pane has tmux's border already; soften it once fzf is inside.
		layout = []string{"--tmux=center,90%,85%,border-native", "--border=none",
			`--bind=start:+execute-silent("$TAKE_BIN" __border)`}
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
	// {+n} is the selection, or the current file if nothing is selected.
	const enter = `transform("$TAKE_BIN" __enter {+n})`
	args := append(layout,
		"--multi", "--no-select-1", "--no-exit-0", "--delimiter=\t", "--nth=2..", "--tabstop=6", "--tiebreak=index",
		"--ansi", "--layout=reverse", "--padding=0,1", "--info=inline-right", "--no-scrollbar",
		"--pointer=▌", "--gutter= ", "--highlight-line", "--prompt=❯ ", "--ghost=search downloads", fzfColors,
		"--header="+s.listHeader(), "--footer="+listFooter, "--footer-border=line",
		"--bind=enter:"+enter,
		"--bind=double-click:"+enter,
		`--bind=ctrl-o:transform("$TAKE_BIN" __open {n})`,
		`--bind=ctrl-r:transform("$TAKE_BIN" __rename)`,
		`--bind=esc:transform("$TAKE_BIN" __esc)`,
		// Only bound while naming, to preview the resulting name.
		`--bind=change:transform-header("$TAKE_BIN" __header)`,
		"--bind=start:+unbind(change)",
		`--preview="$TAKE_BIN" __preview {n}`,
		// A narrow preview moves below the list.
		// No scroll counter: it would cover the corner of a full-height image.
		"--preview-window=right,60%,border-rounded,noinfo,<60(down,60%,border-rounded,noinfo)",
		`--bind=ctrl-t:execute-silent("$TAKE_BIN" __toggle {n})+refresh-preview`,
		// Names the previewed file, and takes away any notice.
		`--bind=focus:bg-transform-preview-label("$TAKE_BIN" __label {n})+bg-transform-header("$TAKE_BIN" __header)`,
		`--bind=resize:transform-header("$TAKE_BIN" __header)`,
		`--bind=start:+transform-header("$TAKE_BIN" __header)`,
	)
	for _, k := range actionKeys {
		args = append(args, "--bind="+k.key+`:transform("$TAKE_BIN" __`+k.action+" {+n})")
	}
	cmd := exec.CommandContext(ctx, "fzf", args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = time.Second
	cmd.Env = append(os.Environ(), "SHELL=/bin/sh", "TAKE_BIN="+self, sessionEnv+"="+path, graphicsEnv+"="+graphics)
	cmd.Stdin = strings.NewReader(list.String())
	cmd.Stderr = os.Stderr
	err = cmd.Run()

	if ctx.Err() != nil {
		return nil, "", errCancelled
	}

	var exit *exec.ExitError
	if errors.As(err, &exit) && (exit.ExitCode() == 1 || exit.ExitCode() == 130) {
		return nil, "", errCancelled
	} else if err != nil {
		return nil, "", fmt.Errorf("fzf: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, "", err
	}
	// A binding of the user's own may accept without going through take.
	if len(s.Chosen) == 0 || len(s.Names) != len(s.Chosen) {
		return nil, "", errCancelled
	}
	for i, idx := range s.Chosen {
		plans = append(plans, planned{file: s.Files[idx], dst: filepath.Join(dest, s.Names[i])})
	}
	return plans, s.Action, nil
}
