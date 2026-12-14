package eyetrack

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

// TestHelperProcess acts as a deterministic mock Python eye-tracker subprocess
// when invoked with GO_WANT_EYETRACK_HELPER=1.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_EYETRACK_HELPER") != "1" {
		return
	}
	mode := os.Getenv("EYETRACK_HELPER_MODE")
	switch mode {
	case "normal":
		fmt.Println(`{"x":0.12,"y":0.50}`)
		fmt.Println(`not-valid-json`)
		fmt.Println(`{"x":0.88,"y":0.45}`)
		os.Exit(0)
	case "flood":
		for i := 0; i < 50; i++ {
			fmt.Printf(`{"x":%.2f,"y":0.50}`+"\n", float64(i%10)/10.0)
		}
		os.Exit(0)
	case "crash":
		fmt.Println(`{"x":0.25,"y":0.50}`)
		fmt.Println(`{"x":0.30,"y":0.50}`)
		os.Exit(2)
	default:
		os.Exit(0)
	}
}

func spawnHelperTracker(t *testing.T, tr *Tracker, mode string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(),
		"GO_WANT_EYETRACK_HELPER=1",
		"EYETRACK_HELPER_MODE="+mode,
	)
	tr.mu.Lock()
	err := tr.startCmd(cmd)
	tr.mu.Unlock()
	if err != nil {
		t.Fatalf("startCmd(%s): %v", mode, err)
	}
}

func waitTrackerStopped(t *testing.T, tr *Tracker, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		tr.mu.Lock()
		running := tr.isRunning
		tr.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for tracker isRunning=false")
}

func TestTracker_StreamParsingAndFaultIsolation(t *testing.T) {
	t.Run("ValidJSONAndMalformedSkip", func(t *testing.T) {
		tr := &Tracker{GazeChan: make(chan GazePoint, 5)}
		spawnHelperTracker(t, tr, "normal")

		var got []GazePoint
		timeout := time.After(2 * time.Second)
		for len(got) < 2 {
			select {
			case p := <-tr.GazeChan:
				got = append(got, p)
			case <-timeout:
				t.Fatalf("timed out reading GazeChan, got %d points", len(got))
			}
		}

		if got[0].X != 0.12 || got[1].X != 0.88 {
			t.Fatalf("unexpected gaze points: %+v", got)
		}
		waitTrackerStopped(t, tr, 2*time.Second)
	})

	t.Run("NonBlockingWhenGazeChanFull", func(t *testing.T) {
		tr := &Tracker{GazeChan: make(chan GazePoint, 5)}
		spawnHelperTracker(t, tr, "flood")
		// Do not drain GazeChan until subprocess finishes; must not block or deadlock
		waitTrackerStopped(t, tr, 3*time.Second)

		if len(tr.GazeChan) != 5 {
			t.Fatalf("expected GazeChan buffered at capacity 5, got %d", len(tr.GazeChan))
		}
	})

	t.Run("AbruptSubprocessCrashAndRestartRecovery", func(t *testing.T) {
		tr := &Tracker{GazeChan: make(chan GazePoint, 5)}
		spawnHelperTracker(t, tr, "crash")

		waitTrackerStopped(t, tr, 3*time.Second)

		// Drain buffered pre-crash points
		preCrash := 0
		for len(tr.GazeChan) > 0 {
			<-tr.GazeChan
			preCrash++
		}
		if preCrash != 2 {
			t.Fatalf("expected 2 points before crash, got %d", preCrash)
		}

		// Recovery: restart after crash must work cleanly
		spawnHelperTracker(t, tr, "normal")
		select {
		case p := <-tr.GazeChan:
			if p.X != 0.12 {
				t.Fatalf("unexpected point after restart: %+v", p)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for gaze point after restart")
		}
		waitTrackerStopped(t, tr, 2*time.Second)
	})
}
