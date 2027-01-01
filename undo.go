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

// Kinds of import. Entries without a kind are moves.
const (
	recordMove    = ""
	recordCopy    = "copy"
	recordExtract = "extract"
)

// record is one import. Size and ModTime describe the imported file as it was
// right after the move, to notice later changes. Inode numbers are not used:
// they are not stable across remounts on every file system.
type record struct {
	// Imports made by one run of take share a batch, and are undone together.
	Batch   string    `json:"batch,omitempty"`
	Kind    string    `json:"kind,omitempty"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mtime"`

	// For an extraction, Size and ModTime describe the ZIP at From, and:
	Trashed string `json:"trashed,omitempty"` // where the ZIP is in the Trash
	Tree    string `json:"tree,omitempty"`    // fingerprint of the folder To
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
		if err == nil && r.Kind != recordMove && r.Kind != recordCopy && r.Kind != recordExtract {
			err = errors.New("an entry is of an unknown kind")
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

// logImport runs do, which changes files, and adds the entry it returns to the
// history. The entry is recorded even if do also returns an error, unless it has
// no destination.
func logImport(batch string, do func() (record, error)) error {
	h, err := openHistory()
	if err != nil {
		return err
	}
	defer h.close()
	// Read first, so that nothing is changed if the log is unusable.
	records, err := h.read()
	if err != nil {
		return err
	}
	r, err := do()
	if r.To == "" {
		return err
	}
	r.Batch = batch
	if werr := h.write(append(records, r)); werr != nil {
		return errors.Join(err, fmt.Errorf("%s was created, but undo could not be recorded: %w", printable(r.To), werr))
	}
	return err
}

// importFile moves src to dst and records it as part of batch.
func importFile(batch, src, dst string) error {
	return importWith(batch, recordMove, move, src, dst)
}

// copyFile copies src to dst and records it as part of batch.
func copyFile(batch, src, dst string) error {
	return importWith(batch, recordCopy, copyKeep, src, dst)
}

func importWith(batch, kind string, transfer func(src, dst string) error, src, dst string) error {
	return logImport(batch, func() (record, error) {
		if err := transfer(src, dst); err != nil {
			return record{}, err
		}
		info, err := os.Lstat(dst)
		if err != nil {
			return record{}, fmt.Errorf("%s was created, but undo could not be recorded: %w", printable(dst), err)
		}
		return record{Kind: kind, From: src, To: dst, Size: info.Size(), ModTime: info.ModTime()}, nil
	})
}

// FAT volumes store times in steps of two seconds, so a remount can shift a
// recorded time by less than that.
const timeSlack = 2 * time.Second

// openLog opens the history and reads it. There must be something in it.
func openLog() (*history, []record, error) {
	h, err := openHistory()
	if err != nil {
		return nil, nil, err
	}
	records, err := h.read()
	if err == nil && len(records) == 0 {
		err = errors.New("nothing to undo")
	}
	if err != nil {
		h.close()
		return nil, nil, err
	}
	return h, records, nil
}

// lastGroup returns the most recent batch, latest first, and the records before
// it. A batch is the run of records that share an ID; an import without one is a
// batch of its own.
func lastGroup(records []record) (group, rest []record) {
	n := len(records)
	k := 1
	if n > 0 && records[n-1].Batch != "" {
		for k < n && records[n-1-k].Batch == records[n-1].Batch {
			k++
		}
	}
	for i := n - 1; i >= n-k; i-- {
		group = append(group, records[i])
	}
	return group, records[:n-k]
}

// unchanged reports whether a file still is as recorded.
func (r record) unchanged(info fs.FileInfo) bool {
	return info.Mode().IsRegular() && info.Size() == r.Size && info.ModTime().Sub(r.ModTime).Abs() < timeSlack
}

// undo reverses the most recent batch, latest import first, and returns what it
// undid. It never discards an entry it could not undo: the file may be on a
// volume that is not mounted. Whatever is undone before a failure stays undone,
// and is removed from the history as it goes.
func undo() ([]record, error) {
	h, records, err := openLog()
	if err != nil {
		return nil, err
	}
	defer h.close()

	group, _ := lastGroup(records)
	var done []record
	for _, r := range group {
		reverse := r.undoFile
		if r.Kind == recordExtract {
			reverse = r.undoExtract
		}
		if err := reverse(); err != nil {
			if len(done) == 0 {
				return nil, fmt.Errorf("not undone: %w\nThe entry is kept; `take undo --skip` discards it.", err)
			}
			return done, fmt.Errorf("undid %d of %d; not undone: %w\n%d entries are kept; `take undo --skip` discards them.",
				len(done), len(group), err, len(group)-len(done))
		}
		done = append(done, r)
		if err := h.write(records[:len(records)-len(done)]); err != nil {
			return done, fmt.Errorf("%s, but the history could not be updated: %w\n"+
				"It still lists these imports; once that is fixed, `take undo --skip` removes them.", undone(r), err)
		}
	}
	return done, nil
}

// undoFile reverses a move or a copy.
func (r record) undoFile() error {
	info, err := os.Lstat(r.To)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s is not there (moved, deleted, or on a volume that is not mounted)", short(r.To))
	case err != nil:
		return err
	case !r.unchanged(info):
		return fmt.Errorf("%s appears to have changed since it was imported", short(r.To))
	}
	if r.Kind == recordCopy {
		if _, err := trash(r.To); err != nil {
			return fmt.Errorf("could not move %s to the Trash: %w", short(r.To), err)
		}
		return nil
	}
	if _, err := os.Stat(filepath.Dir(r.From)); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the original folder %s no longer exists", short(filepath.Dir(r.From)))
	}
	err = move(r.To, r.From)
	if errors.Is(err, errExists) {
		return fmt.Errorf("%s is occupied", short(r.From))
	} else if err != nil {
		return err
	}
	return nil
}

// skipUndo discards the most recent batch without touching any file.
func skipUndo() ([]record, error) {
	h, records, err := openLog()
	if err != nil {
		return nil, err
	}
	defer h.close()
	group, rest := lastGroup(records)
	return group, h.write(rest)
}
