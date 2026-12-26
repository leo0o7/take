package main

/*
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/attr.h>
#include <unistd.h>

// dateAdded stores a file's "Date Added" in *sec and *nsec. It returns 0 on
// success and -1 if the file system does not provide one.
static int dateAdded(const char *path, int64_t *sec, int64_t *nsec) {
	struct attrlist want;
	struct {
		uint32_t length;
		attribute_set_t returned;
		struct timespec added;
	} __attribute__((aligned(4), packed)) got;

	memset(&want, 0, sizeof want);
	want.bitmapcount = ATTR_BIT_MAP_COUNT;
	want.commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_ADDEDTIME;
	if (getattrlist(path, &want, &got, sizeof got, FSOPT_NOFOLLOW) != 0 ||
	    !(got.returned.commonattr & ATTR_CMN_ADDEDTIME))
		return -1;
	*sec = got.added.tv_sec;
	*nsec = got.added.tv_nsec;
	return 0;
}
*/
import "C"

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const ufHidden = 0x8000 // UF_HIDDEN in <sys/stat.h>

type entry struct {
	Path  string
	Name  string
	Inode uint64
	Added time.Time
}

func addedTime(path string) (time.Time, bool) {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	var sec, nsec C.int64_t
	if C.dateAdded(cpath, &sec, &nsec) != 0 || sec <= 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(sec), int64(nsec)), true
}

func skipped(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	lower := strings.ToLower(name)
	for _, suffix := range []string{".crdownload", ".part", ".download"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// listFiles returns the importable files in dir, newest first.
func listFiles(dir string) ([]entry, error) {
	dirents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []entry
	for _, d := range dirents {
		if skipped(d.Name()) || !d.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, d.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue // gone since the directory was read
		}
		st := info.Sys().(*syscall.Stat_t)
		if st.Flags&ufHidden != 0 {
			continue
		}
		added, ok := addedTime(path)
		if !ok {
			added = info.ModTime()
		}
		files = append(files, entry{Path: path, Name: d.Name(), Inode: st.Ino, Added: added})
	}
	slices.SortStableFunc(files, func(a, b entry) int { return b.Added.Compare(a.Added) })
	return files, nil
}

// age formats a duration as a short relative age.
func age(d time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d < day:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d < 14*day:
		return fmt.Sprintf("%dd", d/day)
	case d < 60*day:
		return fmt.Sprintf("%dw", d/(7*day))
	case d < 365*day:
		return fmt.Sprintf("%dmo", d/(30*day))
	}
	return fmt.Sprintf("%dy", d/(365*day))
}
