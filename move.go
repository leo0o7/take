package main

/*
#include <copyfile.h>
#include <stdio.h>
#include <stdlib.h>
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
	"syscall"
	"unsafe"
)

var errExists = errors.New("the destination already exists")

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
	err := renameExclusive(src, dst)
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

// copyThenRemove copies src to a new file dst, with its metadata, and removes
// src only once the copy has been verified.
func copyThenRemove(src, dst string) (err error) {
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

	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return errExists
	} else if err != nil {
		return err
	}
	defer func() {
		out.Close()
		if err != nil {
			os.Remove(dst) // we created it
		}
	}()

	// Data, permissions, times and extended attributes (quarantine included).
	if rc, cerr := C.fcopyfile(C.int(in.Fd()), C.int(out.Fd()), nil, C.COPYFILE_ALL); rc != 0 {
		return fmt.Errorf("copying: %w", cerr)
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = sameContent(in, out); err != nil {
		return err
	}
	now, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !os.SameFile(before, now) || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
		return errors.New("the file changed while it was being copied")
	}
	if err = os.Remove(src); err != nil {
		return fmt.Errorf("could not remove the original: %w", err)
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
