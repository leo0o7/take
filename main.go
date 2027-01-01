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
                         (tab select, ctrl-r ask for names, ctrl-o open,
                          ctrl-y copy, ctrl-x unzip)
       take undo         reverse the most recent import, or all of a batch
       take undo --skip  discard the latest history entries without moving anything`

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
			done, err := undo()
			for _, r := range done {
				fmt.Println(success(undone(r)))
			}
			return err
		case len(args) == 2 && args[0] == "undo" && args[1] == "--skip":
			discarded, err := skipUndo()
			if err != nil {
				return err
			}
			fmt.Printf("discarded %d history entries; no files were touched\n", len(discarded))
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
	plans, action, err := pick(files, dest, inline)
	if err != nil {
		return err
	}
	return takeAll(plans, action)
}

// takeAll imports every planned file. One that fails does not stop the others,
// and each success is in the history, so one `take undo` reverses the lot.
func takeAll(plans []planned, action string) error {
	batch, err := newBatchID()
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range plans {
		if err := takeFile(batch, p.file, action, p.dst); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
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

func takeFile(batch string, file entry, action, dst string) error {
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
	if err := do(batch, file.Path, dst); errors.Is(err, errExists) {
		return fmt.Errorf("%s: %s already exists", not, short(dst))
	} else if err != nil {
		return err
	}
	fmt.Println(success(fmt.Sprintf("%s %s → %s", done, printable(filepath.Base(file.Path)), printable(short(dst)))))
	return nil
}
