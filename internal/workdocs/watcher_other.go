//go:build !windows

package workdocs

import (
	"sync"
	"time"
)

type workspaceWatcher struct {
	wsID   string
	stopCh chan struct{}
	doneCh chan struct{}
	once   sync.Once
}

func startWorkspaceWatcher(s *Service, ws Workspace) *workspaceWatcher {
	if s == nil || ws.RootPath == "" {
		return nil
	}
	w := &workspaceWatcher{
		wsID:   ws.ID,
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	go func() {
		defer close(w.doneCh)
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-w.stopCh:
				return
			case <-ticker.C:
				_ = s.IndexWorkspace(ws.ID)
			}
		}
	}()
	return w
}

func (w *workspaceWatcher) Stop() {
	if w == nil {
		return
	}
	w.once.Do(func() {
		close(w.stopCh)
		<-w.doneCh
	})
}
