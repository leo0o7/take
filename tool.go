package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"
)

// capped collects output up to a limit, then stops the command producing it.
type capped struct {
	buf   bytes.Buffer
	limit int
	full  func()
	over  bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.limit - c.buf.Len(); len(p) > room {
		c.buf.Write(p[:room])
		c.over = true
		c.full()
	} else {
		c.buf.Write(p)
	}
	return len(p), nil
}

// runTool runs an external tool with a time limit and returns at most limit
// bytes of its output. truncated reports that there was more. After a failure or
// a timeout, the output so far is returned along with the error; a timeout is
// reported as context.DeadlineExceeded.
//
// The tool stays in our process group, so that when fzf kills a preview its
// tools die with it.
func runTool(ctx context.Context, timeout time.Duration, limit int, stdin io.Reader, name string, args ...string) (out []byte, truncated bool, err error) {
	return runToolStderr(ctx, timeout, limit, stdin, nil, name, args...)
}

// runToolStderr is runTool for callers that also need the error messages.
func runToolStderr(ctx context.Context, timeout time.Duration, limit int, stdin io.Reader, stderr io.Writer, name string, args ...string) (out []byte, truncated bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stdout := &capped{limit: limit, full: cancel}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	cmd.WaitDelay = 200 * time.Millisecond
	// In the C locale, bsdtar escapes non-ASCII names.
	if os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		cmd.Env = append(os.Environ(), "LC_CTYPE=en_US.UTF-8")
	}
	err = cmd.Run()
	if stdout.over {
		err = nil
	} else if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = context.DeadlineExceeded
	}
	return stdout.buf.Bytes(), stdout.over, err
}
