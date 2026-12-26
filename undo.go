package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// record is one import. Inode, Size and ModTime describe the imported file as
// it was right after the move, to notice later changes.
type record struct {
	From    string    `json:"from"`
	To      string    `json:"to"`
	Inode   uint64    `json:"inode"`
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
	for dec.More() {
		var r record
		if err := dec.Decode(&r); err != nil {
			return nil, fmt.Errorf("reading %s: %w", h.path, err)
		}
		records = append(records, r)
	}
	return records, nil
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
	tmp := h.path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, h.path)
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
			Inode:   info.Sys().(*syscall.Stat_t).Ino,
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

// undo reverses the most recent import and returns it. If the imported file is
// gone or changed, that import can never be undone, so it is dropped from the
// history to keep the earlier ones reachable.
func undo() (record, error) {
	h, err := openHistory()
	if err != nil {
		return record{}, err
	}
	defer h.close()
	records, err := h.read()
	if err != nil {
		return record{}, err
	}
	if len(records) == 0 {
		return record{}, errors.New("nothing to undo")
	}
	r, rest := records[len(records)-1], records[:len(records)-1]

	forget := func(why string) (record, error) {
		if err := h.write(rest); err != nil {
			return r, err
		}
		return r, fmt.Errorf("%s %s; forgetting this import (run undo again for the one before)", short(r.To), why)
	}
	info, err := os.Lstat(r.To)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return forget("is gone")
	case err != nil:
		return r, err
	case !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Ino != r.Inode ||
		info.Size() != r.Size || !info.ModTime().Equal(r.ModTime):
		return forget("has changed since it was imported")
	}

	err = move(r.To, r.From)
	if errors.Is(err, errExists) {
		return r, fmt.Errorf("not undone: %s is occupied", short(r.From))
	} else if err != nil {
		return r, fmt.Errorf("not undone: %w", err)
	}
	return r, h.write(rest)
}
