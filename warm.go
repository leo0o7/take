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
		next := make(chan string)
		for range warmWorkers {
			wg.Go(func() {
				for path := range next {
					if ctx.Err() == nil {
						// A failure shows up again in the preview.
						thumbnail(ctx, dir, path)
					}
				}
			})
		}
		defer close(next)
		for _, f := range files[:min(len(files), warmFiles)] {
			if k := kindOf(f.Name); k != kindPDF && k != kindImage && k != kindOffice {
				continue
			}
			select {
			case next <- f.Path:
			case <-ctx.Done():
				return
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
	}
}
