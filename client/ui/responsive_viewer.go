package ui

import (
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

const defaultDoubleTapDebounce = 300 * time.Millisecond

// PageSwitchLock tracks whether page switching is locked in a score viewer.
type PageSwitchLock struct {
	mu        sync.Mutex
	locked    bool
	onChanged func(locked bool)
}

func NewPageSwitchLock(onChanged func(locked bool)) *PageSwitchLock {
	return &PageSwitchLock{onChanged: onChanged}
}

func (l *PageSwitchLock) Locked() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.locked
}

func (l *PageSwitchLock) Toggle() bool {
	l.mu.Lock()
	l.locked = !l.locked
	state := l.locked
	cb := l.onChanged
	l.mu.Unlock()
	if cb != nil {
		cb(state)
	}
	return state
}

func (l *PageSwitchLock) SetLocked(locked bool) {
	l.mu.Lock()
	if l.locked == locked {
		l.mu.Unlock()
		return
	}
	l.locked = locked
	cb := l.onChanged
	l.mu.Unlock()
	if cb != nil {
		cb(locked)
	}
}

type ResponsiveViewer struct {
	widget.BaseWidget
	Content           *fyne.Container
	onResize          func(size fyne.Size)
	lastSize          fyne.Size
	tapMu             sync.Mutex
	onDoubleTap       func()
	lastDoubleTap     time.Time
	doubleTapDebounce time.Duration
}

var _ fyne.DoubleTappable = (*ResponsiveViewer)(nil)

func NewResponsiveViewer(onResize func(size fyne.Size)) *ResponsiveViewer {
	v := &ResponsiveViewer{
		onResize:          onResize,
		Content:           container.NewMax(),
		doubleTapDebounce: defaultDoubleTapDebounce,
	}
	v.ExtendBaseWidget(v)
	return v
}

func (v *ResponsiveViewer) SetOnDoubleTap(fn func()) {
	v.tapMu.Lock()
	v.onDoubleTap = fn
	v.tapMu.Unlock()
}

func (v *ResponsiveViewer) DoubleTapped(_ *fyne.PointEvent) {
	v.tapMu.Lock()
	now := time.Now()
	if !v.lastDoubleTap.IsZero() && now.Sub(v.lastDoubleTap) < v.doubleTapDebounce {
		v.tapMu.Unlock()
		return
	}
	v.lastDoubleTap = now
	cb := v.onDoubleTap
	v.tapMu.Unlock()

	if cb != nil {
		cb()
	}
}

func (v *ResponsiveViewer) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(v.Content)
}

func (v *ResponsiveViewer) Resize(size fyne.Size) {
	v.BaseWidget.Resize(size)
	v.Content.Resize(size)

	if v.onResize != nil && (size.Width != v.lastSize.Width || size.Height != v.lastSize.Height) {
		v.lastSize = size
		v.onResize(size)
	}
}
