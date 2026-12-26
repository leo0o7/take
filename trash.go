package main

/*
#cgo LDFLAGS: -framework Foundation
#include <stdlib.h>
#include "trash_darwin.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// trash moves a file or folder to the Trash and returns where it now is.
// TAKE_TRASH_DIR replaces the Trash with a plain folder (tests rely on this).
func trash(path string) (string, error) {
	dir := os.Getenv("TAKE_TRASH_DIR")
	if dir == "" {
		return systemTrash(path)
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	stem, ext := splitExt(filepath.Base(path))
	to := filepath.Join(dir, stem+ext)
	for n := 2; ; n++ {
		err := renameExcl(path, to)
		if errors.Is(err, syscall.ENOTSUP) {
			// This stand-in can do without the guarantee against a race.
			if _, err = os.Lstat(to); err == nil {
				err = fs.ErrExist
			} else if errors.Is(err, fs.ErrNotExist) {
				err = os.Rename(path, to)
			}
		}
		if !errors.Is(err, fs.ErrExist) {
			return to, err
		}
		to = filepath.Join(dir, fmt.Sprintf("%s %d%s", stem, n, ext))
	}
}

func systemTrash(path string) (string, error) {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var result, message *C.char
	rc := C.trashItem(cpath, &result, &message)
	defer C.free(unsafe.Pointer(result))
	defer C.free(unsafe.Pointer(message))
	if rc != 0 {
		return "", errors.New(printable(C.GoString(message)))
	}
	return C.GoString(result), nil
}
