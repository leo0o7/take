package main

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"os/exec"
	"strings"
)

// The character that stands for one cell of an image.
const placeholder = '\U0010EEEE'

// Row markers, from kitty's rowcolumn-diacritics.txt (first 64 entries).
var diacritics = []rune{
	0x0305, 0x030D, 0x030E, 0x0310, 0x0312, 0x033D, 0x033E, 0x033F,
	0x0346, 0x034A, 0x034B, 0x034C, 0x0350, 0x0351, 0x0352, 0x0357,
	0x035B, 0x0363, 0x0364, 0x0365, 0x0366, 0x0367, 0x0368, 0x0369,
	0x036A, 0x036B, 0x036C, 0x036D, 0x036E, 0x036F, 0x0483, 0x0484,
	0x0485, 0x0486, 0x0487, 0x0592, 0x0593, 0x0594, 0x0595, 0x0597,
	0x0598, 0x0599, 0x059C, 0x059D, 0x059E, 0x059F, 0x05A0, 0x05A1,
	0x05A8, 0x05A9, 0x05AB, 0x05AC, 0x05AF, 0x05C4, 0x0610, 0x0611,
	0x0612, 0x0613, 0x0614, 0x0615, 0x0616, 0x0617, 0x0657, 0x0658,
}

// graphicsSupported reports whether the terminal can show images with Kitty
// Unicode placeholders, as Ghostty and kitty can. TAKE_IMAGES=1 or 0 overrides.
func graphicsSupported() bool {
	switch os.Getenv("TAKE_IMAGES") {
	case "1":
		return true
	case "0":
		return false
	}
	if os.Getenv("TMUX") != "" {
		// The environment may date from another terminal; ask tmux what is
		// attached now. It must also let image data through.
		out, err := exec.Command("tmux", "display-message", "-p", "#{client_termname} #{allow-passthrough}").Output()
		if err != nil {
			return false
		}
		term, passthrough, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
		return graphicsTerm(term) && passthrough != "off" && passthrough != "0"
	}
	return graphicsTerm(os.Getenv("TERM")) || os.Getenv("TERM_PROGRAM") == "ghostty"
}

func graphicsTerm(term string) bool {
	return strings.Contains(term, "ghostty") || strings.Contains(term, "kitty")
}

// fit returns the cells an image of w by h pixels covers within cols by rows,
// taking cells to be twice as tall as wide.
func fit(w, h, cols, rows int) (c, r int) {
	c, r = cols, (cols*h+w)/(w*2)
	if r > rows {
		c, r = rows*2*w/h, rows
	}
	return max(c, 1), max(r, 1)
}

// drawImage shows a PNG in at most cols by rows cells. The terminal reads the
// file itself (t=f); the escapes are not wrapped for tmux, fzf does that.
func drawImage(out io.Writer, path string, cols, rows int) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		return err
	}
	rows = min(rows, len(diacritics))
	if cols < 1 || rows < 1 || cfg.Width < 1 || cfg.Height < 1 {
		return errors.New("nothing to draw")
	}
	c, r := fit(cfg.Width, cfg.Height, cols, rows)

	sum := sha256.Sum256(fmt.Appendf(nil, "%s %d %d", path, c, r))
	id := int(sum[0])<<16 | int(sum[1])<<8 | int(sum[2]) | 1

	var b strings.Builder
	fmt.Fprintf(&b, "\x1b_Ga=T,U=1,f=100,t=f,i=%d,c=%d,r=%d,q=2;%s\x1b\\",
		id, c, r, base64.StdEncoding.EncodeToString([]byte(path)))
	for y := range r {
		if y > 0 {
			b.WriteByte('\n')
		}
		// Centred in the preview.
		b.WriteString(strings.Repeat(" ", max(cols-c, 0)/2))
		// The foreground colour carries the image id.
		fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%dm%c%c%c", id>>16, id>>8&0xFF, id&0xFF, placeholder, diacritics[y], diacritics[0])
		b.WriteString(strings.Repeat(string(placeholder), c-1))
		b.WriteString("\x1b[39m")
	}
	_, err = io.WriteString(out, b.String())
	return err
}
