package ui

import (
	"testing"
	"time"

	"fyne.io/fyne/v2/test"
	"github.com/ziomciopoziomcio/digital-music-stand/client/eyetrack"
)

func TestResponsiveViewer_DoubleTapTogglesPageSwitchLockAndDebounces(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()

	prevBtn := NewTouchButton("PREV", nil)
	nextBtn := NewTouchButton("NEXT", nil)

	lock := NewPageSwitchLock(func(locked bool) {
		if locked {
			prevBtn.Disable()
			nextBtn.Disable()
		} else {
			prevBtn.Enable()
			nextBtn.Enable()
		}
	})

	viewer := NewResponsiveViewer(nil)
	viewer.doubleTapDebounce = 40 * time.Millisecond
	viewer.SetOnDoubleTap(func() {
		lock.Toggle()
	})

	if lock.Locked() || prevBtn.Disabled() || nextBtn.Disabled() {
		t.Fatalf("expected unlocked initial state with enabled page buttons")
	}

	// First double-tap locks page switching
	test.DoubleTap(viewer)
	if !lock.Locked() || !prevBtn.Disabled() || !nextBtn.Disabled() {
		t.Fatalf("expected double-tap to lock page switching and disable page buttons")
	}

	// Immediate duplicate double-tap within debounce window must be ignored
	test.DoubleTap(viewer)
	if !lock.Locked() {
		t.Fatalf("expected rapid double-tap within debounce window to keep lock engaged")
	}

	// After debounce window, double-tap unlocks page switching cleanly
	time.Sleep(55 * time.Millisecond)
	test.DoubleTap(viewer)
	if lock.Locked() || prevBtn.Disabled() || nextBtn.Disabled() {
		t.Fatalf("expected second double-tap after debounce to unlock and re-enable buttons")
	}
}

func TestPageSwitchLock_IntegratesWithGazeStateMachine(t *testing.T) {
	t0 := time.Unix(3000, 0)
	lock := NewPageSwitchLock(nil)
	sm := newGazeStateMachine()

	rightGaze := eyetrack.GazePoint{X: 0.85}

	// Start dwelling in NEXT while unlocked
	zone, _, _ := sm.step(rightGaze, t0, true, lock.Locked(), 0.3, 0.7)
	if zone != "NEXT" {
		t.Fatalf("expected NEXT zone while unlocked, got %q", zone)
	}

	// Lock via gesture -> resets active dwell and blocks triggers even past 3000ms
	lock.Toggle()
	zone, prog, trig := sm.step(rightGaze, t0.Add(3500*time.Millisecond), true, lock.Locked(), 0.3, 0.7)
	if zone != "" || prog != 0 || trig != "" {
		t.Fatalf("expected locked page switch to block gaze trigger, got zone=%q prog=%v trig=%q", zone, prog, trig)
	}

	// Unlock -> dwell restarts from 0 and triggers cleanly after 3000ms
	lock.Toggle()
	tUnlock := t0.Add(4000 * time.Millisecond)
	sm.step(rightGaze, tUnlock, true, lock.Locked(), 0.3, 0.7)
	_, _, trig = sm.step(rightGaze, tUnlock.Add(2999*time.Millisecond), true, lock.Locked(), 0.3, 0.7)
	if trig != "" {
		t.Fatalf("must not trigger before 3000ms after unlock, got %q", trig)
	}
	_, _, trig = sm.step(rightGaze, tUnlock.Add(3000*time.Millisecond), true, lock.Locked(), 0.3, 0.7)
	if trig != "NEXT" {
		t.Fatalf("expected NEXT trigger 3000ms after unlock, got %q", trig)
	}
}
