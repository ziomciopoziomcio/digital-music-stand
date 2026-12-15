//go:build windows

package syswin

import (
	"log"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver"
)

const (
	gwlpWndProc = ^uintptr(3) // -4 (GWLP_WNDPROC)

	wmDestroy                        = 0x0002
	wmNcDestroy                      = 0x0082
	wmMouseMove                      = 0x0200
	wmLButtonDown                    = 0x0201
	wmLButtonUp                      = 0x0202
	wmPointerUpdate                  = 0x0245
	wmPointerDown                    = 0x0246
	wmPointerUp                      = 0x0247
	wmPointerCaptureChanged          = 0x024C
	wmTabletQuerySystemGestureStatus = 0x02CC

	mkLButton uintptr = 0x0001

	ptTouch uint32 = 2

	// MI_WP_SIGNATURE identifies legacy mouse messages synthesized from touch/pen input.
	miWpSignature     uintptr = 0xFF515700
	miWpSignatureMask uintptr = 0xFFFFFF00

	tabletDisablePressAndHold     uint32 = 0x00000001
	tabletDisableTouchSwitch      uint32 = 0x00008000
	tabletDisableFlicks           uint32 = 0x00010000
	tabletDisableSmoothScrolling  uint32 = 0x00080000
	tabletDisableAllTouchGestures        = tabletDisablePressAndHold | tabletDisableTouchSwitch | tabletDisableFlicks | tabletDisableSmoothScrolling

	touchSlopPx         int64 = 12
	parkCursorCoord     int32 = -1
	pointerDedupeWindow       = 500 * time.Millisecond
)

type winPoint struct {
	X int32
	Y int32
}

// SynthesizedMouseEvent represents an ordered Win32 mouse message emitted to
// keep GLFW/Fyne cursor position, button press/release, and hover state consistent.
type SynthesizedMouseEvent struct {
	Msg    uint32
	WParam uintptr
	X      int32
	Y      int32
}

// TouchHookState tracks an active touch contact and translates Win32 WM_POINTER
// messages into deterministic, ordered mouse sequences without stale hover/focus.
type TouchHookState struct {
	mu               sync.Mutex
	activePointerSet bool
	activePointerID  uint32
	downX            int32
	downY            int32
	lastMoveX        int32
	lastMoveY        int32
	dragging         bool
	lastPointerTime  time.Time
}

// NewTouchHookState creates a fresh per-window touch state machine.
func NewTouchHookState() *TouchHookState {
	return &TouchHookState{}
}

// HandlePointerDown starts tracking a primary touch contact and emits a cursor
// reposition (with no button flags) immediately followed by WM_LBUTTONDOWN.
func (s *TouchHookState) HandlePointerDown(pointerID uint32, x, y int32, now time.Time) []SynthesizedMouseEvent {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.lastPointerTime = now
	if s.activePointerSet && s.activePointerID != pointerID {
		return nil
	}

	s.activePointerSet = true
	s.activePointerID = pointerID
	s.downX = x
	s.downY = y
	s.lastMoveX = x
	s.lastMoveY = y
	s.dragging = false

	return []SynthesizedMouseEvent{
		{Msg: wmMouseMove, WParam: 0, X: x, Y: y},
		{Msg: wmLButtonDown, WParam: mkLButton, X: x, Y: y},
	}
}

// HandlePointerUpdate suppresses sub-threshold jitter during a tap and emits
// WM_MOUSEMOVE events once the finger moves beyond the drag slop threshold.
func (s *TouchHookState) HandlePointerUpdate(pointerID uint32, x, y int32, now time.Time) []SynthesizedMouseEvent {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.lastPointerTime = now
	if !s.activePointerSet || s.activePointerID != pointerID {
		return nil
	}

	if !s.dragging {
		dx := int64(x - s.downX)
		dy := int64(y - s.downY)
		if dx*dx+dy*dy < touchSlopPx*touchSlopPx {
			return nil
		}
		s.dragging = true
	}

	if x == s.lastMoveX && y == s.lastMoveY {
		return nil
	}
	s.lastMoveX = x
	s.lastMoveY = y

	return []SynthesizedMouseEvent{
		{Msg: wmMouseMove, WParam: mkLButton, X: x, Y: y},
	}
}

// HandlePointerUp finishes the primary touch contact, releasing taps cleanly at
// the initial down coordinates when no drag occurred, then parking cursor hover
// off-canvas so subsequent taps never inherit stale hover/focus targets.
func (s *TouchHookState) HandlePointerUp(pointerID uint32, x, y int32, now time.Time) []SynthesizedMouseEvent {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.lastPointerTime = now
	if !s.activePointerSet || s.activePointerID != pointerID {
		return nil
	}

	releaseX, releaseY := x, y
	if !s.dragging {
		releaseX, releaseY = s.downX, s.downY
	}
	prevX, prevY := s.lastMoveX, s.lastMoveY

	s.activePointerSet = false
	s.activePointerID = 0
	s.dragging = false

	events := make([]SynthesizedMouseEvent, 0, 3)
	if releaseX != prevX || releaseY != prevY {
		events = append(events, SynthesizedMouseEvent{
			Msg:    wmMouseMove,
			WParam: mkLButton,
			X:      releaseX,
			Y:      releaseY,
		})
	}
	events = append(events,
		SynthesizedMouseEvent{Msg: wmLButtonUp, WParam: 0, X: releaseX, Y: releaseY},
		SynthesizedMouseEvent{Msg: wmMouseMove, WParam: 0, X: parkCursorCoord, Y: parkCursorCoord},
	)
	return events
}

// HandlePointerCancel releases the active touch contact if pointer capture is
// lost and parks the synthetic cursor off-canvas.
func (s *TouchHookState) HandlePointerCancel(pointerID uint32, now time.Time) []SynthesizedMouseEvent {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.lastPointerTime = now
	if !s.activePointerSet || s.activePointerID != pointerID {
		return nil
	}

	cancelX, cancelY := s.downX, s.downY
	s.activePointerSet = false
	s.activePointerID = 0
	s.dragging = false

	return []SynthesizedMouseEvent{
		{Msg: wmLButtonUp, WParam: 0, X: cancelX, Y: cancelY},
		{Msg: wmMouseMove, WParam: 0, X: parkCursorCoord, Y: parkCursorCoord},
	}
}

// HandleLegacyMouseMessage filters Windows-synthesized mouse events that duplicate
// WM_POINTER sequences, passes genuine physical mouse messages through untouched,
// and normalizes standalone legacy emulated touch events when WM_POINTER is absent.
func (s *TouchHookState) HandleLegacyMouseMessage(
	msg uint32,
	wParam uintptr,
	x, y int32,
	extraInfo uintptr,
	now time.Time,
) (passthrough bool, events []SynthesizedMouseEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !isTouchOrPenExtraInfo(extraInfo) {
		return true, nil
	}

	if !s.lastPointerTime.IsZero() && now.Sub(s.lastPointerTime) <= pointerDedupeWindow {
		return false, nil
	}

	switch msg {
	case wmLButtonDown:
		return false, []SynthesizedMouseEvent{
			{Msg: wmMouseMove, WParam: 0, X: x, Y: y},
			{Msg: wmLButtonDown, WParam: wParam, X: x, Y: y},
		}
	case wmLButtonUp:
		return false, []SynthesizedMouseEvent{
			{Msg: wmLButtonUp, WParam: wParam, X: x, Y: y},
			{Msg: wmMouseMove, WParam: 0, X: parkCursorCoord, Y: parkCursorCoord},
		}
	default:
		return true, nil
	}
}

func isTouchOrPenExtraInfo(extraInfo uintptr) bool {
	return (extraInfo & miWpSignatureMask) == miWpSignature
}

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procCallWindowProcW  = user32.NewProc("CallWindowProcW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procSetPropW         = user32.NewProc("SetPropW")
	procScreenToClient   = user32.NewProc("ScreenToClient")
	procGetPointerType   = user32.NewProc("GetPointerType")
	procGetMessageExtra  = user32.NewProc("GetMessageExtraInfo")
	procSetWindowLongPtr = user32.NewProc("SetWindowLongPtrW")
	procSetWindowLong    = user32.NewProc("SetWindowLongW")

	hookMu     sync.RWMutex
	origProcs  = make(map[uintptr]uintptr)
	hookStates = make(map[uintptr]*TouchHookState)
	wndProcCb  = syscall.NewCallback(touchWndProc)
)

// HookWindowsTouch removes the touch press-and-hold/flick gesture delay on Windows
// and installs a per-window hook that translates WM_POINTER touch contacts directly
// into ordered cursor/button sequences without stale focus or hover artifacts.
func HookWindowsTouch(win fyne.Window) {
	if win == nil {
		return
	}

	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()

		for i := 0; i < 60; i++ {
			var hooked bool
			done := make(chan struct{})
			fyne.Do(func() {
				hooked = hookWindow(win)
				close(done)
			})
			<-done
			if hooked {
				return
			}
			<-ticker.C
		}
	}()
}

func hookWindow(win fyne.Window) bool {
	nw, ok := win.(driver.NativeWindow)
	if !ok {
		return false
	}

	var hooked bool
	nw.RunNative(func(context any) {
		winCtx, ok := context.(driver.WindowsWindowContext)
		if !ok || winCtx.HWND == 0 {
			return
		}
		HookWindowsTouchHWND(winCtx.HWND)
		hooked = true
	})
	return hooked
}

// HookWindowsTouchHWND disables Windows tablet press-and-hold/flick gestures on hwnd
// and installs the WndProc touch subclass if not already attached.
func HookWindowsTouchHWND(hwnd uintptr) {
	if hwnd == 0 {
		return
	}

	if propName, err := syscall.UTF16PtrFromString("MicrosoftTabletPenServiceProperty"); err == nil {
		procSetPropW.Call(hwnd, uintptr(unsafe.Pointer(propName)), uintptr(tabletDisableAllTouchGestures))
	}

	hookMu.Lock()
	defer hookMu.Unlock()

	if _, exists := origProcs[hwnd]; exists {
		return
	}

	prev := setWindowLongPtr(hwnd, gwlpWndProc, wndProcCb)
	if prev != 0 {
		origProcs[hwnd] = prev
		hookStates[hwnd] = NewTouchHookState()
		log.Printf("syswin: touch hook attached to HWND 0x%x", hwnd)
	}
}

func setWindowLongPtr(hwnd, index, newVal uintptr) uintptr {
	if err := procSetWindowLongPtr.Find(); err == nil {
		r, _, _ := procSetWindowLongPtr.Call(hwnd, index, newVal)
		return r
	}
	r, _, _ := procSetWindowLong.Call(hwnd, index, newVal)
	return r
}

func callNextWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	hookMu.RLock()
	orig := origProcs[hwnd]
	hookMu.RUnlock()

	if orig != 0 {
		r, _, _ := procCallWindowProcW.Call(orig, hwnd, uintptr(msg), wParam, lParam)
		return r
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func dispatchMouseEvents(hwnd uintptr, events []SynthesizedMouseEvent) {
	for _, ev := range events {
		callNextWndProc(hwnd, ev.Msg, ev.WParam, packLParam(ev.X, ev.Y))
	}
}

func touchWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTabletQuerySystemGestureStatus:
		return uintptr(tabletDisableAllTouchGestures)

	case wmPointerDown, wmPointerUpdate, wmPointerUp, wmPointerCaptureChanged:
		pointerID := uint32(wParam & 0xFFFF)
		if pointerType, ok := queryPointerType(pointerID); ok && pointerType == ptTouch {
			hookMu.RLock()
			state := hookStates[hwnd]
			hookMu.RUnlock()
			if state != nil {
				now := time.Now()
				var events []SynthesizedMouseEvent
				if msg == wmPointerCaptureChanged {
					events = state.HandlePointerCancel(pointerID, now)
				} else {
					x, y := pointerScreenToClient(hwnd, lParam)
					switch msg {
					case wmPointerDown:
						events = state.HandlePointerDown(pointerID, x, y, now)
					case wmPointerUpdate:
						events = state.HandlePointerUpdate(pointerID, x, y, now)
					case wmPointerUp:
						events = state.HandlePointerUp(pointerID, x, y, now)
					}
				}
				dispatchMouseEvents(hwnd, events)
				return 0
			}
		}

	case wmLButtonDown, wmLButtonUp, wmMouseMove:
		hookMu.RLock()
		state := hookStates[hwnd]
		hookMu.RUnlock()
		if state != nil {
			extraInfo, _, _ := procGetMessageExtra.Call()
			x, y := unpackSignedLParam(lParam)
			passthrough, events := state.HandleLegacyMouseMessage(msg, wParam, x, y, extraInfo, time.Now())
			if !passthrough {
				dispatchMouseEvents(hwnd, events)
				return 0
			}
		}

	case wmDestroy, wmNcDestroy:
		ret := callNextWndProc(hwnd, msg, wParam, lParam)
		if msg == wmNcDestroy {
			hookMu.Lock()
			delete(origProcs, hwnd)
			delete(hookStates, hwnd)
			hookMu.Unlock()
		}
		return ret
	}

	return callNextWndProc(hwnd, msg, wParam, lParam)
}

func queryPointerType(pointerID uint32) (uint32, bool) {
	if err := procGetPointerType.Find(); err != nil {
		return 0, false
	}
	var pointerType uint32
	r, _, _ := procGetPointerType.Call(uintptr(pointerID), uintptr(unsafe.Pointer(&pointerType)))
	if r == 0 {
		return 0, false
	}
	return pointerType, true
}

func pointerScreenToClient(hwnd uintptr, lParam uintptr) (int32, int32) {
	x, y := unpackSignedLParam(lParam)
	pt := winPoint{X: x, Y: y}
	procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	return pt.X, pt.Y
}

func unpackSignedLParam(lParam uintptr) (int32, int32) {
	x := int32(int16(uint16(lParam & 0xFFFF)))
	y := int32(int16(uint16((lParam >> 16) & 0xFFFF)))
	return x, y
}

func packLParam(x, y int32) uintptr {
	lo := uint32(uint16(int16(x)))
	hi := uint32(uint16(int16(y)))
	return uintptr(lo | (hi << 16))
}

// ProcessHookMessage determines how the Win32 touch hook handles a message type.
// Exported for unit testing.
func ProcessHookMessage(msg uint32) (handled bool, preMouseMoveSent bool, result uintptr) {
	switch msg {
	case wmTabletQuerySystemGestureStatus:
		return true, false, uintptr(tabletDisablePressAndHold | tabletDisableFlicks)
	case wmPointerDown, wmPointerUpdate, wmPointerUp, wmPointerCaptureChanged, wmLButtonDown, wmLButtonUp:
		return true, true, 0
	default:
		return false, false, 0
	}
}
