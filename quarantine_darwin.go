package main

/*
#include <stdlib.h>
#include <sys/xattr.h>
*/
import "C"

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// The attribute that makes macOS check a downloaded file before running it.
const quarantineAttr = "com.apple.quarantine"

// quarantine returns a file's quarantine attribute, or nil if it has none.
func quarantine(f *os.File) ([]byte, error) {
	name := C.CString(quarantineAttr)
	defer C.free(unsafe.Pointer(name))
	buf := make([]byte, 4096)
	n, err := C.fgetxattr(C.int(f.Fd()), name, unsafe.Pointer(&buf[0]), C.size_t(len(buf)), 0, 0)
	if n < 0 {
		if errors.Is(err, syscall.ENOATTR) || errors.Is(err, syscall.ENOTSUP) {
			return nil, nil
		}
		return nil, err
	}
	return buf[:n], nil
}

func setQuarantine(f *os.File, value []byte) error {
	if len(value) == 0 {
		return nil
	}
	name := C.CString(quarantineAttr)
	defer C.free(unsafe.Pointer(name))
	if rc, err := C.fsetxattr(C.int(f.Fd()), name, unsafe.Pointer(&value[0]), C.size_t(len(value)), 0, 0); rc != 0 {
		return err
	}
	return nil
}
