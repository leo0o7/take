// Command take moves a recently downloaded file into the current directory.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const usage = `usage: take [--inline]   pick a download and move it here
                         (ctrl-y copy, ctrl-o move and open, ctrl-x unzip)
       take undo         reverse the most recent import
       take undo --skip  discard the latest history entry without moving anything`

func main() {
	err := run(os.Args[1:])
	switch {
	case errors.Is(err, errCancelled):
		os.Exit(130)
	case err != nil:
		fmt.Fprintln(os.Stderr, "take:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	inline := false
	if len(args) > 0 {
		switch {
		// Needs no session.
		case args[0] == "__border":
			softenBorder()
			return nil
		case strings.HasPrefix(args[0], "__"):
			return hidden(args[0], args[1:], os.Stdout)
		case len(args) == 1 && args[0] == "undo":
			r, err := undo()
			if err != nil {
				return err
			}
			fmt.Println(success(undone(r)))
			return nil
		case len(args) == 2 && args[0] == "undo" && args[1] == "--skip":
			r, err := skipUndo()
			if err != nil {
				return err
			}
			fmt.Printf("discarded the history entry %s -> %s; no files were touched\n", short(r.From), short(r.To))
			return nil
		case len(args) == 1 && args[0] == "--inline":
			inline = true
		case len(args) == 1 && (args[0] == "-h" || args[0] == "--help"):
			fmt.Println(usage)
			return nil
		default:
			return errors.New("unknown arguments\n" + usage)
		}
	}

	source, err := sourceDir()
	if err != nil {
		return err
	}
	dest, err := os.Getwd()
	if err != nil {
		return err
	}
	files, err := listFiles(source)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no files in %s", short(source))
	}
	file, action, name, err := pick(files, dest, inline)
	if err != nil {
		return err
	}
	return takeFile(file, action, filepath.Join(dest, name))
}

// undone says what undoing r did.
func undone(r record) string {
	switch r.Kind {
	case recordCopy:
		return fmt.Sprintf("moved the copy %s to the Trash", short(r.To))
	case recordExtract:
		return fmt.Sprintf("restored %s and moved %s to the Trash", short(r.From), short(r.To))
	}
	return fmt.Sprintf("restored %s to %s", short(r.To), short(r.From))
}

func sourceDir() (string, error) {
	if dir := os.Getenv("TAKE_DIR"); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Downloads"), err
}

func takeFile(file entry, action, dst string) error {
	info, err := os.Lstat(file.Path)
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Ino != file.Inode {
		return fmt.Errorf("%s was removed or replaced while you were choosing", short(file.Path))
	}
	do, done, not := importFile, "moved", "not moved"
	switch action {
	case actionCopy:
		do, done, not = copyFile, "copied", "not copied"
	case actionExtract:
		do, done, not = extractImport, "extracted", "not extracted"
	}
	if err := do(file.Path, dst); errors.Is(err, errExists) {
		return fmt.Errorf("%s: %s already exists", not, short(dst))
	} else if err != nil {
		return err
	}
	fmt.Println(success(fmt.Sprintf("%s %s → %s", done, printable(filepath.Base(file.Path)), printable(short(dst)))))
	if action != actionOpen {
		return nil
	}
	return openFile(dst)
}
