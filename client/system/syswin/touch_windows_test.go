//go:build windows

package syswin

import (
	"reflect"
	"testing"
	"time"
)

func TestProcessHookMessage_TabletQuery(t *testing.T) {
	handled, preMove, result := ProcessHookMessage(wmTabletQuerySystemGestureStatus)
	if !handled {
		t.Errorf("expected wmTabletQuerySystemGestureStatus to be handled")
	}
	if preMove {
		t.Errorf("wmTabletQuerySystemGestureStatus should not synthesize mouse move")
	}
	expected := uintptr(tabletDisablePressAndHold | tabletDisableFlicks)
	if result != expected {
		t.Errorf("expected result 0x%X, got 0x%X", expected, result)
	}
}

func TestProcessHookMessage_LButtonDown(t *testing.T) {
	handled, preMove, _ := ProcessHookMessage(wmLButtonDown)
	if !handled {
		t.Errorf("expected wmLButtonDown to be handled")
	}
	if !preMove {
		t.Errorf("expected wmLButtonDown to trigger pre-dispatch of WM_MOUSEMOVE")
	}
}

func TestProcessHookMessage_LButtonUp(t *testing.T) {
	handled, preMove, _ := ProcessHookMessage(wmLButtonUp)
	if !handled {
		t.Errorf("expected wmLButtonUp to be handled")
	}
	if !preMove {
		t.Errorf("expected wmLButtonUp to trigger pre-dispatch of WM_MOUSEMOVE")
	}
}

func TestProcessHookMessage_OtherMessages(t *testing.T) {
	handled, preMove, _ := ProcessHookMessage(0x000F) // WM_PAINT
	if handled || preMove {
		t.Errorf("unrelated message should not be handled specially by hook")
	}
}

func TestTouchHookState_SequentialTapsNeverTriggerPreviousTarget(t *testing.T) {
	state := NewTouchHookState()
	t0 := time.Unix(1000, 0)

	downA := state.HandlePointerDown(1, 40, 30, t0)
	wantDownA := []SynthesizedMouseEvent{
		{Msg: wmMouseMove, WParam: 0, X: 40, Y: 30},
		{Msg: wmLButtonDown, WParam: mkLButton, X: 40, Y: 30},
	}
	if !reflect.DeepEqual(downA, wantDownA) {
		t.Fatalf("tap A down mismatch: got %+v, want %+v", downA, wantDownA)
	}

	upA := state.HandlePointerUp(1, 40, 30, t0.Add(20*time.Millisecond))
	wantUpA := []SynthesizedMouseEvent{
		{Msg: wmLButtonUp, WParam: 0, X: 40, Y: 30},
		{Msg: wmMouseMove, WParam: 0, X: parkCursorCoord, Y: parkCursorCoord},
	}
	if !reflect.DeepEqual(upA, wantUpA) {
		t.Fatalf("tap A up mismatch: got %+v, want %+v", upA, wantUpA)
	}

	downB := state.HandlePointerDown(2, 420, 260, t0.Add(60*time.Millisecond))
	wantDownB := []SynthesizedMouseEvent{
		{Msg: wmMouseMove, WParam: 0, X: 420, Y: 260},
		{Msg: wmLButtonDown, WParam: mkLButton, X: 420, Y: 260},
	}
	if !reflect.DeepEqual(downB, wantDownB) {
		t.Fatalf("tap B down mismatch: got %+v, want %+v", downB, wantDownB)
	}
}

func TestTouchHookState_TouchSlopFiltersTapJitterButAllowsDrag(t *testing.T) {
	state := NewTouchHookState()
	t0 := time.Unix(2000, 0)

	_ = state.HandlePointerDown(1, 200, 200, t0)

	// Sub-threshold wobble (< 12 px) must not start drag.
	jitter := state.HandlePointerUpdate(1, 205, 204, t0.Add(10*time.Millisecond))
	if len(jitter) != 0 {
		t.Fatalf("expected jitter within touch slop to be suppressed, got %+v", jitter)
	}

	// Lift with slight offset must release cleanly at initial down coordinates.
	tapUp := state.HandlePointerUp(1, 205, 204, t0.Add(25*time.Millisecond))
	wantTapUp := []SynthesizedMouseEvent{
		{Msg: wmLButtonUp, WParam: 0, X: 200, Y: 200},
		{Msg: wmMouseMove, WParam: 0, X: parkCursorCoord, Y: parkCursorCoord},
	}
	if !reflect.DeepEqual(tapUp, wantTapUp) {
		t.Fatalf("tap up mismatch after jitter: got %+v, want %+v", tapUp, wantTapUp)
	}

	// Larger movement (>= 12 px) must forward drag motion.
	_ = state.HandlePointerDown(2, 200, 200, t0.Add(50*time.Millisecond))
	dragMove := state.HandlePointerUpdate(2, 220, 200, t0.Add(65*time.Millisecond))
	wantDragMove := []SynthesizedMouseEvent{
		{Msg: wmMouseMove, WParam: mkLButton, X: 220, Y: 200},
	}
	if !reflect.DeepEqual(dragMove, wantDragMove) {
		t.Fatalf("drag move mismatch: got %+v, want %+v", dragMove, wantDragMove)
	}

	dragUp := state.HandlePointerUp(2, 230, 210, t0.Add(80*time.Millisecond))
	wantDragUp := []SynthesizedMouseEvent{
		{Msg: wmMouseMove, WParam: mkLButton, X: 230, Y: 210},
		{Msg: wmLButtonUp, WParam: 0, X: 230, Y: 210},
		{Msg: wmMouseMove, WParam: 0, X: parkCursorCoord, Y: parkCursorCoord},
	}
	if !reflect.DeepEqual(dragUp, wantDragUp) {
		t.Fatalf("drag up mismatch: got %+v, want %+v", dragUp, wantDragUp)
	}
}

func TestTouchHookState_SuppressesDuplicateEmulatedMouseEvents(t *testing.T) {
	state := NewTouchHookState()
	t0 := time.Unix(3000, 0)

	_ = state.HandlePointerDown(1, 100, 100, t0)

	touchExtra := miWpSignature | 0x80
	passthrough, evs := state.HandleLegacyMouseMessage(wmLButtonDown, mkLButton, 100, 100, touchExtra, t0.Add(15*time.Millisecond))
	if passthrough || len(evs) != 0 {
		t.Fatalf("expected promoted touch mouse down to be suppressed, got passthrough=%v evs=%+v", passthrough, evs)
	}

	passthrough, evs = state.HandleLegacyMouseMessage(wmLButtonUp, 0, 100, 100, touchExtra, t0.Add(25*time.Millisecond))
	if passthrough || len(evs) != 0 {
		t.Fatalf("expected promoted touch mouse up to be suppressed, got passthrough=%v evs=%+v", passthrough, evs)
	}

	// Genuine physical mouse events must pass through unaffected.
	passthrough, evs = state.HandleLegacyMouseMessage(wmLButtonDown, mkLButton, 300, 300, 0, t0.Add(30*time.Millisecond))
	if !passthrough || len(evs) != 0 {
		t.Fatalf("expected physical mouse event to passthrough, got passthrough=%v evs=%+v", passthrough, evs)
	}
}

func TestTouchHookState_MultiTouchIsolationAndCaptureCancel(t *testing.T) {
	state := NewTouchHookState()
	t0 := time.Unix(4000, 0)

	if evs := state.HandlePointerDown(10, 100, 100, t0); len(evs) != 2 {
		t.Fatalf("expected primary pointer down to emit 2 events, got %d", len(evs))
	}

	// Secondary finger must not hijack or cancel the primary touch.
	if evs := state.HandlePointerDown(11, 500, 500, t0.Add(5*time.Millisecond)); len(evs) != 0 {
		t.Fatalf("expected secondary pointer down to be ignored, got %+v", evs)
	}
	if evs := state.HandlePointerUpdate(11, 520, 520, t0.Add(10*time.Millisecond)); len(evs) != 0 {
		t.Fatalf("expected secondary pointer update to be ignored, got %+v", evs)
	}
	if evs := state.HandlePointerUp(11, 520, 520, t0.Add(15*time.Millisecond)); len(evs) != 0 {
		t.Fatalf("expected secondary pointer up to be ignored, got %+v", evs)
	}

	cancel := state.HandlePointerCancel(10, t0.Add(20*time.Millisecond))
	wantCancel := []SynthesizedMouseEvent{
		{Msg: wmLButtonUp, WParam: 0, X: 100, Y: 100},
		{Msg: wmMouseMove, WParam: 0, X: parkCursorCoord, Y: parkCursorCoord},
	}
	if !reflect.DeepEqual(cancel, wantCancel) {
		t.Fatalf("pointer cancel mismatch: got %+v, want %+v", cancel, wantCancel)
	}
}

func TestTouchHookState_LegacyEmulatedTouchFallback(t *testing.T) {
	state := NewTouchHookState()
	t0 := time.Unix(5000, 0)
	touchExtra := miWpSignature | 0x80

	passthrough, down := state.HandleLegacyMouseMessage(wmLButtonDown, mkLButton, 150, 220, touchExtra, t0)
	wantDown := []SynthesizedMouseEvent{
		{Msg: wmMouseMove, WParam: 0, X: 150, Y: 220},
		{Msg: wmLButtonDown, WParam: mkLButton, X: 150, Y: 220},
	}
	if passthrough || !reflect.DeepEqual(down, wantDown) {
		t.Fatalf("legacy touch down fallback mismatch: passthrough=%v got %+v, want %+v", passthrough, down, wantDown)
	}

	passthrough, up := state.HandleLegacyMouseMessage(wmLButtonUp, 0, 150, 220, touchExtra, t0.Add(20*time.Millisecond))
	wantUp := []SynthesizedMouseEvent{
		{Msg: wmLButtonUp, WParam: 0, X: 150, Y: 220},
		{Msg: wmMouseMove, WParam: 0, X: parkCursorCoord, Y: parkCursorCoord},
	}
	if passthrough || !reflect.DeepEqual(up, wantUp) {
		t.Fatalf("legacy touch up fallback mismatch: passthrough=%v got %+v, want %+v", passthrough, up, wantUp)
	}
}
