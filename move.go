package main

/*
#include <copyfile.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/stat.h>
#include <unistd.h>
*/
import "C"

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

var errExists = errors.New("the destination already exists")

const (
	ufImmutable = 0x2 // UF_IMMUTABLE in <sys/stat.h>, "Locked" in Finder
	ufAppend    = 0x4 // UF_APPEND
)

// Replaced by tests.
var (
	renameExcl = renameExclusive
	afterCopy  = func(partial string) error { return nil }
)

// renameExclusive renames src to dst, failing if dst exists.
func renameExclusive(src, dst string) error {
	csrc, cdst := C.CString(src), C.CString(dst)
	defer C.free(unsafe.Pointer(csrc))
	defer C.free(unsafe.Pointer(cdst))
	if rc, err := C.renamex_np(csrc, cdst, C.RENAME_EXCL); rc != 0 {
		return err
	}
	return nil
}

// move moves the regular file src to dst without ever overwriting anything.
func move(src, dst string) error {
	err := renameExcl(src, dst)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrExist):
		return errExists
	case errors.Is(err, syscall.EXDEV), errors.Is(err, syscall.ENOTSUP):
		// Another volume, or one that cannot rename exclusively.
		return copyThenRemove(src, dst)
	}
	return err
}

// partial is the file a copy is being written to, until it is complete.
type partial struct {
	mu   sync.Mutex
	file *os.File
	path string // empty once there is nothing to clean up
}

func (p *partial) hold(f *os.File) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.file, p.path = f, f.Name()
}

// discard removes the unfinished file, but only if the path still refers to the
// file we created.
func (p *partial) discard() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.remove()
}

func (p *partial) remove() {
	if p.path == "" {
		return
	}
	// Ask the open file for its identity now: some file systems, exFAT among
	// them, change a file's number as data is written to it.
	ours, err1 := p.file.Stat()
	there, err2 := os.Lstat(p.path)
	if err1 == nil && err2 == nil && os.SameFile(ours, there) {
		os.Remove(p.path)
	}
	p.path = ""
}

// cleanOnSignal removes the unfinished file if the process is interrupted. Once
// the copy is complete, signals are ignored until stop is called, so that the
// move is finished rather than left half done.
func (p *partial) cleanOnSignal() (stop func()) {
	signals := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		for {
			select {
			case s := <-signals:
				p.mu.Lock()
				if p.path != "" {
					p.remove()
					os.Exit(128 + int(s.(syscall.Signal)))
				}
				p.mu.Unlock()
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(signals)
		close(done)
	}
}

// start creates the file to copy into. That is a hidden temporary file next to
// dst, unless the volume cannot rename without overwriting; then dst itself is
// created, exclusively.
func (p *partial) start(dst string) (*os.File, error) {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".take-*.partial")
	if err != nil {
		return nil, err
	}
	p.hold(tmp)
	// Find out now, while the file is empty, whether the volume can do it.
	probe := tmp.Name() + "2"
	p.mu.Lock() // a signal must not fall between the rename and noting it
	err = renameExcl(tmp.Name(), probe)
	if err == nil {
		p.path = probe
	}
	p.mu.Unlock()
	if err == nil {
		return tmp, nil
	}
	p.discard()
	tmp.Close()
	if !errors.Is(err, syscall.ENOTSUP) {
		return nil, err
	}
	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil, errExists
	} else if err != nil {
		return nil, err
	}
	p.hold(out)
	return out, nil
}

// finish gives the complete copy its final name.
func (p *partial) finish(dst string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.path != dst {
		if err := renameExcl(p.path, dst); errors.Is(err, fs.ErrExist) {
			return errExists
		} else if err != nil {
			return err
		}
	}
	p.path = ""
	return nil
}

// copyThenRemove copies src to a new file dst, with its metadata, and removes
// src only once the copy has been verified.
func copyThenRemove(src, dst string) error { return transfer(src, dst, false) }

// copyKeep copies src to a new file dst, with its metadata, and leaves src.
func copyKeep(src, dst string) error { return transfer(src, dst, true) }

func transfer(src, dst string, keep bool) error {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	before, err := in.Stat()
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", printable(src))
	}
	// The original of a locked file could not be removed afterwards.
	flags := before.Sys().(*syscall.Stat_t).Flags
	if !keep && flags&ufImmutable != 0 {
		return fmt.Errorf("%s is locked; unlock it in Finder (Get Info) first", short(src))
	}
	// Do not spend time on a copy that cannot be given its name.
	if _, err := os.Lstat(dst); err == nil {
		return errExists
	}

	var p partial
	defer p.cleanOnSignal()()
	out, err := p.start(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	defer p.discard() // runs before Close; does nothing after finish

	// Data, permissions, times and extended attributes (quarantine included).
	if rc, cerr := C.fcopyfile(C.int(in.Fd()), C.int(out.Fd()), nil, C.COPYFILE_ALL); rc != 0 {
		return fmt.Errorf("copying: %w", cerr)
	}
	// A locked copy could not be given its name, or be trashed by undo.
	if locked := uint32(ufImmutable | ufAppend); flags&locked != 0 {
		if rc, cerr := C.fchflags(C.int(out.Fd()), C.__uint32_t(flags&^locked)); rc != 0 {
			return fmt.Errorf("unlocking the copy: %w", cerr)
		}
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := afterCopy(p.path); err != nil {
		return err
	}
	if err := sameContent(in, out); err != nil {
		return err
	}
	now, err := os.Lstat(src)
	sourceGone := errors.Is(err, fs.ErrNotExist)
	switch {
	case sourceGone: // the verified copy is now the only one
	case err != nil:
		return err
	case !os.SameFile(before, now) || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()):
		return errors.New("the file changed while it was being copied")
	}
	if err := p.finish(dst); err != nil {
		return err
	}
	if sourceGone || keep {
		return nil
	}
	if err := os.Remove(src); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("copied to %s, but could not remove the original: %w", short(dst), err)
	}
	return nil
}

func sameContent(a, b *os.File) error {
	var sums [2][]byte
	for i, f := range []*os.File{a, b} {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		sums[i] = h.Sum(nil)
	}
	if !bytes.Equal(sums[0], sums[1]) {
		return errors.New("the copy does not match the original")
	}
	return nil
}
