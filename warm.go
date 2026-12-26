package main

import (
	"context"
	"sync"
)

const (
	warmFiles   = 30
	warmWorkers = 3
)

// startWarming makes the thumbnails of the newest files in the background. The
// returned function kills whatever is still running and waits for it to be gone.
func startWarming(ctx context.Context, dir string, files []entry) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		prune(dir, cacheEntries, cacheBytes)
		var office, rest []string
		for _, f := range files[:min(len(files), warmFiles)] {
			switch kindOf(f.Name) {
			case kindPDF, kindImage, kindVideo:
				rest = append(rest, f.Path)
			case kindOffice:
				office = append(office, f.Path)
			}
		}
		// Quick Look can need a great deal of memory for an office document:
		// those are made one at a time.
		for _, queue := range []struct {
			paths   []string
			workers int
		}{{rest, warmWorkers}, {office, 1}} {
			next := make(chan string, len(queue.paths))
			for _, path := range queue.paths {
				next <- path
			}
			close(next)
			for range queue.workers {
				wg.Go(func() {
					for path := range next {
						if ctx.Err() == nil {
							// A failure shows up again in the preview.
							thumbnail(ctx, dir, path)
						}
					}
				})
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
	}
}
