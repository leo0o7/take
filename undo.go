package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// record is one import. Size and ModTime describe the imported file as it was
// right after the move, to notice later changes. Inode numbers are not used:
// they are not stable across remounts on every file system.
type record struct {
	From    string    `json:"from"`
	To      string    `json:"to"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mtime"`
}

// history is the log of imports, one JSON record per line, locked while open.
type history struct {
	path string
	lock *os.File
}

func stateDir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "take"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "take"), nil
}

func openHistory() (*history, error) {
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, err
	}
	return &history{path: filepath.Join(dir, "log.jsonl"), lock: lock}, nil
}

func (h *history) close() { h.lock.Close() }

func (h *history) read() ([]record, error) {
	data, err := os.ReadFile(h.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var records []record
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var r record
		err := dec.Decode(&r)
		if errors.Is(err, io.EOF) {
			return records, nil
		}
		if err == nil && (!filepath.IsAbs(r.From) || !filepath.IsAbs(r.To)) {
			err = errors.New("an entry has no paths")
		}
		if err != nil {
			return nil, fmt.Errorf("the history file %s is damaged (%w); move it aside to start a new one", short(h.path), err)
		}
		records = append(records, r)
	}
}

// write replaces the log atomically.
func (h *history) write(records []record) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, r := range records {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(h.path), "log-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // fails harmlessly after the rename
	_, err = tmp.Write(buf.Bytes())
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), h.path)
}

// importFile moves src to dst and records it.
func importFile(src, dst string) error {
	h, err := openHistory()
	if err != nil {
		return err
	}
	defer h.close()
	// Read first, so that nothing is moved if the log is unusable.
	records, err := h.read()
	if err != nil {
		return err
	}
	if err := move(src, dst); err != nil {
		return err
	}
	info, err := os.Lstat(dst)
	if err == nil {
		records = append(records, record{
			From:    src,
			To:      dst,
			Size:    info.Size(),
			ModTime: info.ModTime(),
		})
		err = h.write(records)
	}
	if err != nil {
		return fmt.Errorf("the file was moved to %s, but undo could not be recorded: %w", printable(dst), err)
	}
	return nil
}

// FAT volumes store times in steps of two seconds, so a remount can shift a
// recorded time by less than that.
const timeSlack = 2 * time.Second

// lastImport opens the history and splits off its most recent entry.
func lastImport() (h *history, last record, rest []record, err error) {
	h, err = openHistory()
	if err != nil {
		return nil, record{}, nil, err
	}
	records, err := h.read()
	if err == nil && len(records) == 0 {
		err = errors.New("nothing to undo")
	}
	if err != nil {
		h.close()
		return nil, record{}, nil, err
	}
	n := len(records) - 1
	return h, records[n], records[:n], nil
}

// undo reverses the most recent import and returns it. It never discards an
// entry it could not undo: the file may be on a volume that is not mounted.
func undo() (record, error) {
	h, r, rest, err := lastImport()
	if err != nil {
		return record{}, err
	}
	defer h.close()

	refuse := func(format string, args ...any) (record, error) {
		return r, fmt.Errorf("not undone: "+format+"\nThe entry is kept; `take undo --skip` discards it.", args...)
	}
	info, err := os.Lstat(r.To)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return refuse("%s is not there (moved, deleted, or on a volume that is not mounted)", short(r.To))
	case err != nil:
		return refuse("%w", err)
	case !info.Mode().IsRegular() || info.Size() != r.Size || info.ModTime().Sub(r.ModTime).Abs() >= timeSlack:
		return refuse("%s appears to have changed since it was imported", short(r.To))
	}
	if _, err := os.Stat(filepath.Dir(r.From)); errors.Is(err, fs.ErrNotExist) {
		return refuse("the original folder %s no longer exists", short(filepath.Dir(r.From)))
	}

	err = move(r.To, r.From)
	if errors.Is(err, errExists) {
		return refuse("%s is occupied", short(r.From))
	} else if err != nil {
		return refuse("%w", err)
	}
	if err := h.write(rest); err != nil {
		return r, fmt.Errorf("restored %s to %s, but the history could not be updated: %w\n"+
			"It still lists this import; once that is fixed, `take undo --skip` removes it.", short(r.To), short(r.From), err)
	}
	return r, nil
}

// skipUndo discards the most recent entry without touching any file.
func skipUndo() (record, error) {
	h, r, rest, err := lastImport()
	if err != nil {
		return record{}, err
	}
	defer h.close()
	return r, h.write(rest)
}
