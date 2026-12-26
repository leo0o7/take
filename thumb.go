package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	thumbPixels  = "1200"
	thumbTimeout = 8 * time.Second

	cacheEntries = 300
	cacheBytes   = 200 << 20

	tmpPrefix = "take-tmp-"
)

// Only files with these names are ever pruned: TAKE_CACHE_DIR may be a
// directory that holds other things too.
var thumbName = regexp.MustCompile(`^take-[0-9a-f]{32}\.png$`)

func cacheDir() (string, error) {
	if dir := os.Getenv("TAKE_CACHE_DIR"); dir != "" {
		return filepath.Abs(dir)
	}
	dir, err := os.UserCacheDir()
	return filepath.Join(dir, "take"), err
}

// thumbPath is where the thumbnail of a file in this state is kept.
func thumbPath(dir, path string, info fs.FileInfo) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%d", path, info.Size(), info.ModTime().UnixNano()))
	return filepath.Join(dir, fmt.Sprintf("take-%x.png", sum[:16]))
}

// thumbnail returns the path of a PNG of an image, or of a PDF's first page,
// making it first if it is not in the cache.
func thumbnail(ctx context.Context, dir, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	out := thumbPath(dir, path, info)
	if _, err := os.Stat(out); err == nil {
		now := time.Now()
		os.Chtimes(out, now, now) // pruning drops the least recently used
		return out, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// Write elsewhere, then rename: a killed preview leaves no partial entry.
	tmp, err := os.MkdirTemp(dir, tmpPrefix)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)

	made := filepath.Join(tmp, "image.png")
	if kindOf(path) == kindPDF {
		if _, _, err = runTool(ctx, thumbTimeout, 4096, nil, "qlmanage", "-t", "-s", thumbPixels, "-o", tmp, path); err != nil {
			return "", err
		}
		// qlmanage names its output after the source.
		if pngs, _ := os.ReadDir(tmp); len(pngs) == 1 {
			made = filepath.Join(tmp, pngs[0].Name())
		}
	} else {
		_, _, err = runTool(ctx, thumbTimeout, 4096, nil, "sips", "-s", "format", "png", "-Z", thumbPixels, path, "--out", made)
		if err != nil {
			return "", err
		}
		if err := upright(ctx, made); err != nil {
			return "", err
		}
	}
	if _, err := os.Stat(made); err != nil {
		return "", errors.New("no thumbnail was produced")
	}
	return out, os.Rename(made, out)
}

// upright applies the EXIF orientation that sips carries over into a PNG. The
// terminal ignores it, so phone photos would otherwise lie on their side.
func upright(ctx context.Context, png string) error {
	f, err := os.Open(png)
	if err != nil {
		return err
	}
	o := pngOrientation(f)
	f.Close()
	turns := map[int][][]string{
		2: {{"-f", "horizontal"}},
		3: {{"-r", "180"}},
		4: {{"-f", "vertical"}},
		5: {{"-r", "90"}, {"-f", "horizontal"}},
		6: {{"-r", "90"}},
		7: {{"-r", "270"}, {"-f", "horizontal"}},
		8: {{"-r", "270"}},
	}
	for _, turn := range turns[o] {
		if _, _, err := runTool(ctx, thumbTimeout, 4096, nil, "sips", append(turn, png)...); err != nil {
			return err
		}
	}
	return nil
}

// pngOrientation returns the orientation in a PNG's eXIf chunk, or 0.
func pngOrientation(r io.ReadSeeker) int {
	if _, err := r.Seek(8, io.SeekStart); err != nil {
		return 0
	}
	var head [8]byte
	for {
		if _, err := io.ReadFull(r, head[:]); err != nil {
			return 0
		}
		n, kind := binary.BigEndian.Uint32(head[:4]), string(head[4:])
		switch {
		case kind == "IDAT":
			return 0
		case kind == "eXIf" && n <= 1<<20:
			data := make([]byte, n)
			if _, err := io.ReadFull(r, data); err != nil {
				return 0
			}
			return exifOrientation(data)
		}
		if _, err := r.Seek(int64(n)+4, io.SeekCurrent); err != nil {
			return 0
		}
	}
}

func exifOrientation(tiff []byte) int {
	var order binary.ByteOrder = binary.BigEndian
	switch {
	case len(tiff) < 8:
		return 0
	case strings.HasPrefix(string(tiff), "II"):
		order = binary.LittleEndian
	case !strings.HasPrefix(string(tiff), "MM"):
		return 0
	}
	at := int(order.Uint32(tiff[4:]))
	if at < 8 || at > len(tiff)-2 {
		return 0
	}
	for i, n := 0, int(order.Uint16(tiff[at:])); i < n; i++ {
		e := at + 2 + 12*i
		if e+12 > len(tiff) {
			return 0
		}
		if order.Uint16(tiff[e:]) == 0x0112 {
			return int(order.Uint16(tiff[e+8:]))
		}
	}
	return 0
}

// prune keeps the most recently used thumbnails and removes what killed
// previews left behind.
func prune(dir string, maxEntries int, maxBytes int64) {
	dirents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var thumbs []fs.FileInfo
	for _, d := range dirents {
		info, err := d.Info()
		switch {
		case err != nil:
		case d.IsDir() && strings.HasPrefix(d.Name(), tmpPrefix):
			if time.Since(info.ModTime()) > time.Hour {
				os.RemoveAll(filepath.Join(dir, d.Name()))
			}
		case d.Type().IsRegular() && thumbName.MatchString(d.Name()):
			thumbs = append(thumbs, info)
		}
	}
	slices.SortFunc(thumbs, func(a, b fs.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	total := int64(0)
	for i, t := range thumbs {
		total += t.Size()
		if i >= maxEntries || total > maxBytes {
			os.Remove(filepath.Join(dir, t.Name()))
		}
	}
}
