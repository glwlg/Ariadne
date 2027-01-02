package mygoui

import (
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pendingToast struct {
	toast ui.Toast
}

// ToastQueue safely dispatches native mygo 1.0 toasts from any goroutine or handler
// onto a mounted window's ui.Context via c.Post, with graceful buffering before mount.
type ToastQueue struct {
	mu      sync.Mutex
	ctx     *ui.Context
	pending []pendingToast
}

// Bind connects ToastQueue to the current mounted view's ui.Context, installs a
// bottom-right ToastViewport, flushes any buffered messages, and detaches on cleanup.
func (q *ToastQueue) Bind() {
	c := ui.Current()
	ui.ToastViewport(func(v ui.Element) {
		v.Style(s.AlignSelf(s.End), s.MarginTop(s.AutoMargin), s.MarginRight(16), s.MarginBottom(16))
	})

	q.mu.Lock()
	q.ctx = c
	queued := q.pending
	q.pending = nil
	q.mu.Unlock()

	if len(queued) > 0 {
		c.Post(func() {
			for _, item := range queued {
				c.AddToast(item.toast)
			}
		})
	}

	ui.OnCleanup(func() {
		q.mu.Lock()
		if q.ctx == c {
			q.ctx = nil
		}
		q.mu.Unlock()
	})
}

func (q *ToastQueue) push(_ *mygo.Window, t ui.Toast) {
	t.Title = SingleLineText(t.Title)
	if strings.TrimSpace(t.Title) == "" {
		return
	}
	if t.Timeout == 0 {
		t.Timeout = 2600 * time.Millisecond
	}

	q.mu.Lock()
	c := q.ctx
	if c == nil {
		q.pending = append(q.pending, pendingToast{toast: t})
		q.mu.Unlock()
		return
	}
	q.mu.Unlock()

	c.Post(func() {
		c.AddToast(t)
	})
}

func (q *ToastQueue) Info(win *mygo.Window, msg string) {
	q.push(win, ui.Toast{Title: msg, Type: "info", Timeout: 2400 * time.Millisecond})
}

func (q *ToastQueue) Success(win *mygo.Window, msg string) {
	q.push(win, ui.Toast{Title: msg, Type: "success", Timeout: 2400 * time.Millisecond})
}

func (q *ToastQueue) Warning(win *mygo.Window, msg string) {
	q.push(win, ui.Toast{Title: msg, Type: "warning", Timeout: 3200 * time.Millisecond})
}

func (q *ToastQueue) Error(win *mygo.Window, msg string) {
	q.push(win, ui.Toast{Title: msg, Type: "error", Timeout: 4000 * time.Millisecond})
}

func (q *ToastQueue) Action(win *mygo.Window, msg, label string, onAction func()) {
	q.push(win, ui.Toast{
		Title:    msg,
		Type:     "info",
		Action:   label,
		OnAction: onAction,
		Timeout:  5000 * time.Millisecond,
	})
}
