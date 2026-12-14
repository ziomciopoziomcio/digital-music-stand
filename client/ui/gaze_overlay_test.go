package ui

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ziomciopoziomcio/digital-music-stand/client/eyetrack"
)

func TestGazeStateMachine_ZonesDwellMidasTouchCooldownAndLock(t *testing.T) {
	t0 := time.Unix(1000, 0)

	t.Run("LeftAndRightDwellTriggersAndMidasTouchReset", func(t *testing.T) {
		sm := newGazeStateMachine()

		// Neutral center zone (0.5 mapped from [0.3, 0.7] -> normX=0.5) does not activate
		zone, prog, trig := sm.step(eyetrack.GazePoint{X: 0.5}, t0, true, false, 0.3, 0.7)
		if zone != "" || prog != 0 || trig != "" {
			t.Fatalf("neutral center should be idle, got zone=%q prog=%v trig=%q", zone, prog, trig)
		}

		// Enter left 20% zone (X=0.32 -> normX=0.05 < 0.20)
		zone, _, trig = sm.step(eyetrack.GazePoint{X: 0.32}, t0.Add(100*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "PREV" || trig != "" {
			t.Fatalf("expected PREV zone entry without trigger, got zone=%q trig=%q", zone, trig)
		}

		// At 2000ms (<3000ms), progress ~0.633, no trigger yet
		zone, prog, trig = sm.step(eyetrack.GazePoint{X: 0.32}, t0.Add(2000*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "PREV" || prog <= 0.5 || trig != "" {
			t.Fatalf("expected partial dwell without trigger, got zone=%q prog=%v trig=%q", zone, prog, trig)
		}

		// Midas Touch prevention: gaze moves back to center -> timer resets
		zone, prog, trig = sm.step(eyetrack.GazePoint{X: 0.50}, t0.Add(2500*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "" || prog != 0 || trig != "" {
			t.Fatalf("expected reset on early exit, got zone=%q prog=%v trig=%q", zone, prog, trig)
		}

		// Re-enter right 20% zone (X=0.68 -> normX=0.95 > 0.80) at t=3000ms
		tEnter := t0.Add(3000 * time.Millisecond)
		zone, _, trig = sm.step(eyetrack.GazePoint{X: 0.68}, tEnter, true, false, 0.3, 0.7)
		if zone != "NEXT" || trig != "" {
			t.Fatalf("expected NEXT entry, got zone=%q trig=%q", zone, trig)
		}

		// At +2999ms: still no trigger
		_, _, trig = sm.step(eyetrack.GazePoint{X: 0.68}, tEnter.Add(2999*time.Millisecond), true, false, 0.3, 0.7)
		if trig != "" {
			t.Fatalf("must not trigger before 3000ms dwell, got %q", trig)
		}

		// At +3000ms: triggers NEXT
		zone, prog, trig = sm.step(eyetrack.GazePoint{X: 0.68}, tEnter.Add(3000*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "NEXT" || prog != 1 || trig != "NEXT" {
			t.Fatalf("expected NEXT trigger at 3000ms, got zone=%q prog=%v trig=%q", zone, prog, trig)
		}

		// During 1000ms cooldown (+500ms after trigger): stays suppressed
		tTrig := tEnter.Add(3000 * time.Millisecond)
		zone, _, trig = sm.step(eyetrack.GazePoint{X: 0.68}, tTrig.Add(500*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "" || trig != "" {
			t.Fatalf("expected suppression during 1s cooldown, got zone=%q trig=%q", zone, trig)
		}

		// After cooldown (+1100ms): cleanly re-arms
		zone, _, trig = sm.step(eyetrack.GazePoint{X: 0.68}, tTrig.Add(1100*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "NEXT" || trig != "" {
			t.Fatalf("expected NEXT re-armed after cooldown, got zone=%q trig=%q", zone, trig)
		}
	})

	t.Run("ScreenLockResetsDwellAndBlocksTriggers", func(t *testing.T) {
		sm := newGazeStateMachine()
		sm.step(eyetrack.GazePoint{X: 0.32}, t0, true, false, 0.3, 0.7)
		sm.step(eyetrack.GazePoint{X: 0.32}, t0.Add(2500*time.Millisecond), true, false, 0.3, 0.7)

		// Lock screen engages -> resets dwell timer
		zone, prog, trig := sm.step(eyetrack.GazePoint{X: 0.32}, t0.Add(3100*time.Millisecond), true, true, 0.3, 0.7)
		if zone != "" || prog != 0 || trig != "" {
			t.Fatalf("locked screen must reset state and block triggers, got zone=%q prog=%v trig=%q", zone, prog, trig)
		}

		// Unlock at t=3500ms -> dwell timer restarts from 0, so at t=4000ms must not trigger
		sm.step(eyetrack.GazePoint{X: 0.32}, t0.Add(3500*time.Millisecond), true, false, 0.3, 0.7)
		_, _, trig = sm.step(eyetrack.GazePoint{X: 0.32}, t0.Add(4000*time.Millisecond), true, false, 0.3, 0.7)
		if trig != "" {
			t.Fatalf("expected restarted dwell after unlock, got trigger %q", trig)
		}
	})

	// Export deterministic dwell timeline CSV when DMS_EXPORT_DIR is set
	if exportDir := os.Getenv("DMS_EXPORT_DIR"); exportDir != "" {
		if err := os.MkdirAll(exportDir, 0755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		path := filepath.Join(exportDir, "gaze_dwell_timeline.csv")
		f, err := os.Create(path)
		if err != nil {
			t.Fatalf("create %s: %v", path, err)
		}
		defer f.Close()
		w := csv.NewWriter(f)
		_ = w.Write([]string{"time_ms", "norm_x", "zone", "progress", "triggered", "locked"})

		sm := newGazeStateMachine()
		for ms := 0; ms <= 9500; ms += 100 {
			now := t0.Add(time.Duration(ms) * time.Millisecond)
			rawX := 0.50 // center
			locked := false
			switch {
			case ms >= 500 && ms < 2200:
				rawX = 0.32 // brief left glance (Midas Touch aborted at 1700ms)
			case ms >= 2800 && ms < 7500:
				rawX = 0.68 // sustained right gaze -> triggers NEXT at 5800ms, cooldown 5800..6800ms
			case ms >= 7500 && ms < 8500:
				rawX = 0.32
				locked = true // locked screen suppresses left gaze
			}
			zone, prog, trig := sm.step(eyetrack.GazePoint{X: rawX}, now, true, locked, 0.3, 0.7)
			_ = w.Write([]string{
				fmt.Sprintf("%d", ms),
				fmt.Sprintf("%.4f", sm.lastNormX),
				zone,
				fmt.Sprintf("%.4f", prog),
				trig,
				fmt.Sprintf("%v", locked),
			})
		}
		w.Flush()
	}
}

func boolPtr(v bool) *bool {
	return &v
}

func TestGazeStateMachine_OffScreenHorizontalGazeVsHeadTurn(t *testing.T) {
	t0 := time.Unix(2000, 0)

	t.Run("OffScreenHorizontalGazeWhileFrontalTriggers", func(t *testing.T) {
		sm := newGazeStateMachine()

		// Looking far left outside calibrated screen [0.3, 0.7] while facing screen (yaw=0.05)
		leftPoint := eyetrack.GazePoint{X: 0.05, HeadYaw: 0.05, FaceFrontal: boolPtr(true), FaceDetected: boolPtr(true)}
		zone, _, trig := sm.step(leftPoint, t0, true, false, 0.3, 0.7)
		if zone != "PREV" || trig != "" || sm.lastNormX != 0 {
			t.Fatalf("expected PREV zone and clamped normX=0, got zone=%q trig=%q normX=%v", zone, trig, sm.lastNormX)
		}

		zone, prog, trig := sm.step(leftPoint, t0.Add(3000*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "PREV" || prog != 1 || trig != "PREV" {
			t.Fatalf("expected PREV trigger for off-screen frontal gaze, got zone=%q prog=%v trig=%q", zone, prog, trig)
		}

		// After cooldown, looking far right beyond screen [0.3, 0.7] while facing screen (yaw=-0.08)
		rightEnter := t0.Add(4100 * time.Millisecond)
		rightPoint := eyetrack.GazePoint{X: 0.98, HeadYaw: -0.08, FaceFrontal: boolPtr(true), FaceDetected: boolPtr(true)}
		zone, _, trig = sm.step(rightPoint, rightEnter, true, false, 0.3, 0.7)
		if zone != "NEXT" || trig != "" || sm.lastNormX != 1 {
			t.Fatalf("expected NEXT zone and clamped normX=1, got zone=%q trig=%q normX=%v", zone, trig, sm.lastNormX)
		}
		_, _, trig = sm.step(rightPoint, rightEnter.Add(3000*time.Millisecond), true, false, 0.3, 0.7)
		if trig != "NEXT" {
			t.Fatalf("expected NEXT trigger for off-screen right frontal gaze, got %q", trig)
		}
	})

	t.Run("SidewaysHeadTurnSuppressesAndResetsDwell", func(t *testing.T) {
		sm := newGazeStateMachine()

		// Start frontal dwell in NEXT
		sm.step(eyetrack.GazePoint{X: 0.85, HeadYaw: 0.05, FaceFrontal: boolPtr(true), FaceDetected: boolPtr(true)}, t0, true, false, 0.3, 0.7)
		zone, prog, _ := sm.step(eyetrack.GazePoint{X: 0.85, HeadYaw: 0.08, FaceFrontal: boolPtr(true), FaceDetected: boolPtr(true)}, t0.Add(2000*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "NEXT" || prog <= 0.5 {
			t.Fatalf("expected ongoing NEXT dwell before head turn, got zone=%q prog=%v", zone, prog)
		}

		// Turn head sideways -> must immediately reset dwell and refuse to trigger even if held > 3s
		turned := eyetrack.GazePoint{X: 0.95, HeadYaw: 0.55, FaceFrontal: boolPtr(false), FaceDetected: boolPtr(true)}
		for ms := 2100; ms <= 6200; ms += 500 {
			zone, prog, trig := sm.step(turned, t0.Add(time.Duration(ms)*time.Millisecond), true, false, 0.3, 0.7)
			if zone != "" || prog != 0 || trig != "" {
				t.Fatalf("at %dms: expected sideways head turn to block triggers, got zone=%q prog=%v trig=%q", ms, zone, prog, trig)
			}
		}

		// Excessive yaw even without explicit FaceFrontal flag must also block
		yawOnly := eyetrack.GazePoint{X: 0.05, HeadYaw: -0.50}
		if zone, _, trig := sm.step(yawOnly, t0.Add(7000*time.Millisecond), true, false, 0.3, 0.7); zone != "" || trig != "" {
			t.Fatalf("expected HeadYaw=-0.50 to be rejected, got zone=%q trig=%q", zone, trig)
		}
	})

	t.Run("BriefBlinkDropoutPreservesDwellWhileLongDropoutResets", func(t *testing.T) {
		sm := newGazeStateMachine()
		leftFrontal := eyetrack.GazePoint{X: 0.10, HeadYaw: 0.04, FaceFrontal: boolPtr(true), FaceDetected: boolPtr(true)}
		dropped := eyetrack.GazePoint{X: 0.50, FaceFrontal: boolPtr(false), FaceDetected: boolPtr(false)}

		sm.step(leftFrontal, t0, true, false, 0.3, 0.7)
		sm.step(leftFrontal, t0.Add(1500*time.Millisecond), true, false, 0.3, 0.7)

		// 200ms blink/dropout (<= 350ms grace) preserves PREV zone without triggering
		zone, prog, trig := sm.step(dropped, t0.Add(1700*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "PREV" || prog <= 0 || trig != "" {
			t.Fatalf("expected brief dropout to hold PREV dwell, got zone=%q prog=%v trig=%q", zone, prog, trig)
		}

		// Face returns frontal and completes 3000ms dwell
		_, _, _ = sm.step(leftFrontal, t0.Add(1800*time.Millisecond), true, false, 0.3, 0.7)
		zone, prog, trig = sm.step(leftFrontal, t0.Add(3000*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "PREV" || prog != 1 || trig != "PREV" {
			t.Fatalf("expected PREV trigger after brief blink recovery, got zone=%q prog=%v trig=%q", zone, prog, trig)
		}

		// Long dropout (> 350ms grace) resets dwell cleanly
		tRestart := t0.Add(4200 * time.Millisecond)
		sm.step(leftFrontal, tRestart, true, false, 0.3, 0.7)
		sm.step(leftFrontal, tRestart.Add(1500*time.Millisecond), true, false, 0.3, 0.7)
		zone, prog, trig = sm.step(dropped, tRestart.Add(2000*time.Millisecond), true, false, 0.3, 0.7)
		if zone != "" || prog != 0 || trig != "" {
			t.Fatalf("expected dropout >350ms to reset dwell, got zone=%q prog=%v trig=%q", zone, prog, trig)
		}
	})
}
