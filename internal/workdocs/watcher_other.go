//go:build !windows

package workdocs

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

type workspaceWatcher struct {
	wsID   string
	cancel context.CancelFunc
	doneCh chan struct{}
	once   sync.Once
}

func startWorkspaceWatcher(s *Service, ws Workspace) *workspaceWatcher {
	if s == nil || strings.TrimSpace(ws.RootPath) == "" {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &workspaceWatcher{
		wsID:   ws.ID,
		cancel: cancel,
		doneCh: make(chan struct{}),
	}
	go w.run(ctx, s, ws.RootPath)
	return w
}

func (w *workspaceWatcher) Stop() {
	if w == nil {
		return
	}
	w.once.Do(func() {
		if w.cancel != nil {
			w.cancel()
		}
		select {
		case <-w.doneCh:
		case <-time.After(2 * time.Second):
		}
	})
}

func (w *workspaceWatcher) run(ctx context.Context, s *Service, rootPath string) {
	defer close(w.doneCh)

	ignoreFn := func(rel string, isDir bool) bool {
		norm := normalizeRelPath(rel)
		if norm == "" || norm == "." {
			return false
		}
		if isDir {
			if shouldSkipIndexDir(filepath.Base(norm)) {
				return true
			}
			return s.isPathExcluded(w.wsID, norm)
		}
		return isIgnoredWatchRel(norm)
	}

	// Use HintsOnly on macOS/Linux so the watcher only enrolls directories and
	// never stats individual cloud-backed files (e.g. iCloud Drive stubs).
	opts := mygo.FileWatchOptions{
		Recursive: true,
		Ignore:    ignoreFn,
		Debounce:  200 * time.Millisecond,
		MaxDelay:  600 * time.Millisecond,
		HintsOnly: true,
	}

	fw, err := mygo.WatchFiles(ctx, rootPath, opts)
	if err != nil {
		return
	}
	defer func() { _ = fw.Close() }()

	for {
		events, err := fw.Next(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
				return
			}
			s.queueWatchOverflow(w.wsID)
			return
		}
		for _, ev := range events {
			rel := normalizeRelPath(ev.Path)
			if rel == "" || rel == "." || ev.Op == mygo.FileHint {
				if rel != "" && rel != "." && !ev.IsDir && !isIgnoredWatchRel(rel) {
					s.queueWatchPath(w.wsID, rel)
				} else {
					s.queueWatchOverflow(w.wsID)
				}
				continue
			}
			if ev.OldPath != "" {
				oldRel := normalizeRelPath(ev.OldPath)
				if oldRel != "" && oldRel != "." && !isIgnoredWatchRel(oldRel) {
					s.queueWatchPath(w.wsID, oldRel)
				}
			}
			if !isIgnoredWatchRel(rel) {
				s.queueWatchPath(w.wsID, rel)
			}
		}
	}
}
