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
