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
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	thumbPixels = 1200
	// sips needs gigabytes for images much larger than this.
	maxPixels    = 150_000_000
	thumbTimeout = 8 * time.Second

	cacheEntries = 300
	cacheBytes   = 200 << 20

	tmpPrefix = "take-tmp-"
	// An empty file with this extension records that no thumbnail can be made.
	failedExt = ".failed"
)

// Only files and directories with these names are ever pruned: TAKE_CACHE_DIR
// may hold other things too.
var (
	cacheName = regexp.MustCompile(`^take-[0-9a-f]{32}\.(png|failed)$`)
	tmpName   = regexp.MustCompile(`^` + tmpPrefix + `[0-9]+$`) // as MkdirTemp names them
)

var errNoThumbnail = errors.New("no thumbnail can be made of this file")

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

// thumbnail returns the path of a PNG of an image, or of a document's first
// page, making it first if it is not in the cache.
func thumbnail(ctx context.Context, dir, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	out := thumbPath(dir, path, info)
	if used(out) {
		return out, nil
	}
	failed := strings.TrimSuffix(out, ".png") + failedExt
	if used(failed) {
		return "", errNoThumbnail
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := makeThumbnail(ctx, dir, path, out); err != nil {
		// Remember what will fail again. A missing tool may be installed
		// later, and a tool killed from outside says nothing about the file.
		if ctx.Err() == nil && lasting(err) {
			os.WriteFile(failed, nil, 0o600)
		}
		return "", err
	}
	return out, nil
}

// used reports whether a cache entry exists, and marks it as recently used:
// pruning drops the least recently used.
func used(path string) bool {
	now := time.Now()
	return os.Chtimes(path, now, now) == nil
}

// lasting reports whether an error will recur for the same file.
func lasting(err error) bool {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.Exited()
	}
	return errors.Is(err, errNoThumbnail) || errors.Is(err, context.DeadlineExceeded)
}

func makeThumbnail(ctx context.Context, dir, path, out string) error {
	k := kindOf(path)
	var width, height int
	var doc *office
	var err error
	switch k {
	case kindPDF:
		err = readablePDF(ctx, path)
	case kindVideo:
		// Quick Look reads it as it is.
	case kindOffice:
		if doc, err = openOffice(path); err == nil {
			defer doc.Close()
			err = doc.verify(ctx)
		}
	default:
		width, height, err = imageSize(ctx, path)
		if err == nil && int64(width)*int64(height) > maxPixels {
			err = errNoThumbnail
		}
	}
	if err != nil {
		return err
	}
	// Write elsewhere, then rename: a killed preview leaves no partial entry.
	tmp, err := os.MkdirTemp(dir, tmpPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	made := filepath.Join(tmp, "image.png")
	if k == kindPDF || k == kindOffice || k == kindVideo {
		args, source := []string{"-t", "-s", strconv.Itoa(thumbPixels), "-o", tmp}, path
		if doc != nil {
			if uti := contentTypes[doc.format]; uti != "" {
				args = append(args, "-c", uti)
			}
			if doc.skip > 0 {
				source = filepath.Join(tmp, rtfCopy)
				if err := doc.copyRTF(source); err != nil {
					return err
				}
			}
		}
		if _, _, err := runTool(ctx, thumbTimeout, 4096, nil, "qlmanage", append(args, source)...); err != nil {
			return err
		}
		// qlmanage names its output after the source.
		if source != path {
			os.Remove(source)
		}
		if pngs, _ := os.ReadDir(tmp); len(pngs) == 1 {
			made = filepath.Join(tmp, pngs[0].Name())
		}
	} else {
		args := []string{"-s", "format", "png"}
		// -Z would also enlarge a smaller image.
		if max(width, height) > thumbPixels {
			args = append(args, "-Z", strconv.Itoa(thumbPixels))
		}
		if _, _, err := runTool(ctx, thumbTimeout, 4096, nil, "sips", append(args, path, "--out", made)...); err != nil {
			return err
		}
		if _, err := os.Stat(made); err == nil {
			if err := upright(ctx, made); err != nil {
				return err
			}
		}
	}
	if _, err := os.Stat(made); err != nil {
		return errNoThumbnail
	}
	return os.Rename(made, out)
}

// The name under which an RTF file is copied for Quick Look, which cannot read
// one that starts with blank space.
const rtfCopy = "source.rtf"

func (o *office) copyRTF(dst string) error {
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.Copy(f, io.NewSectionReader(o.f, o.skip, o.size-o.skip)); err != nil {
		return err
	}
	return f.Close()
}

// readablePDF fails for a PDF that pdfinfo cannot read: qlmanage tends to hang
// on those. It passes PDFs with a password, which qlmanage handles, and
// everything if pdfinfo is not installed.
func readablePDF(ctx context.Context, path string) error {
	stderr := &capped{limit: 4096, full: func() {}}
	_, _, err := runToolStderr(ctx, toolTimeout, textBytes, nil, stderr, "pdfinfo", path)
	if err == nil || errors.Is(err, exec.ErrNotFound) || strings.Contains(stderr.buf.String(), "Incorrect password") {
		return nil
	}
	return err
}

var pixelSize = regexp.MustCompile(`(?m)^\s*pixel(Width|Height): (\d+)$`)

// imageSize reads an image's dimensions from its header, without decoding it.
func imageSize(ctx context.Context, path string) (width, height int, err error) {
	out, _, err := runTool(ctx, toolTimeout, 4096, nil, "sips", "-g", "pixelWidth", "-g", "pixelHeight", path)
	if err != nil {
		return 0, 0, err
	}
	// The path is printed first and could hold newlines: the last match wins.
	for _, m := range pixelSize.FindAllSubmatch(out, -1) {
		n, _ := strconv.Atoi(string(m[2]))
		if string(m[1]) == "Width" {
			width = n
		} else {
			height = n
		}
	}
	if width < 1 || height < 1 || width > 1<<30 || height > 1<<30 {
		return 0, 0, errNoThumbnail
	}
	return width, height, nil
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
		case d.IsDir() && tmpName.MatchString(d.Name()):
			if time.Since(info.ModTime()) > time.Hour {
				removeTmp(filepath.Join(dir, d.Name()))
			}
		case d.Type().IsRegular() && cacheName.MatchString(d.Name()):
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

// removeTmp removes a directory a killed preview left behind. It deletes only
// what sips and qlmanage were asked to write there, so that a directory holding
// anything else stays.
func removeTmp(dir string) {
	dirents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, d := range dirents {
		source, png := strings.CutSuffix(d.Name(), ".png")
		k := kindOf(source)
		made := png && (source == "image" || k == kindPDF || k == kindOffice || k == kindVideo) || d.Name() == rtfCopy
		if d.Type().IsRegular() && made {
			os.Remove(filepath.Join(dir, d.Name()))
		}
	}
	os.Remove(dir) // fails unless empty
}
