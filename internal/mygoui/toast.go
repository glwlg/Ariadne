package mygoui

import (
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
)

type pendingToast struct {
	title   string
	kind    feedback.ToastType
	timeout time.Duration
}

// ToastQueue lets background goroutines or handlers enqueue non-layout-shifting
// Lobe floating toasts that are flushed onto the active ui.Context on the next frame.
type ToastQueue struct {
	mu      sync.Mutex
	pending []pendingToast
}

func (q *ToastQueue) push(win *mygo.Window, kind feedback.ToastType, msg string, timeout time.Duration) {
	msg = SingleLineText(msg)
	if msg == "" {
		return
	}
	if timeout == 0 {
		timeout = 2600 * time.Millisecond
	}
	q.mu.Lock()
	q.pending = append(q.pending, pendingToast{title: msg, kind: kind, timeout: timeout})
	q.mu.Unlock()
	Invalidate(win)
}

func (q *ToastQueue) Info(win *mygo.Window, msg string) {
	q.push(win, feedback.ToastInfo, msg, 2400*time.Millisecond)
}

func (q *ToastQueue) Success(win *mygo.Window, msg string) {
	q.push(win, feedback.ToastSuccess, msg, 2400*time.Millisecond)
}

func (q *ToastQueue) Warning(win *mygo.Window, msg string) {
	q.push(win, feedback.ToastWarning, msg, 3200*time.Millisecond)
}

func (q *ToastQueue) Error(win *mygo.Window, msg string) {
	q.push(win, feedback.ToastError, msg, 4000*time.Millisecond)
}

// FlushAndRender drains queued toasts into the Lobe ToastHost at the bottom-right corner.
// Call it once at the end of the root view function.
func (q *ToastQueue) FlushAndRender(c *ui.Context) {
	q.mu.Lock()
	items := q.pending
	q.pending = nil
	q.mu.Unlock()
	for _, it := range items {
		if strings.TrimSpace(it.title) == "" {
			continue
		}
		feedback.ShowToast(c, feedback.ToastProps{
			Title:   it.title,
			Type:    it.kind,
			Timeout: it.timeout,
		})
	}
	feedback.ToastHost(c, feedback.ToastHostProps{Placement: feedback.ToastBottomRight})
}
