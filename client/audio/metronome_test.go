package audio

import (
	"encoding/csv"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func goertzelMagnitude(samples []float32, sampleRate float64, targetFreq float64) float64 {
	n := float64(len(samples))
	k := int(0.5 + (n*targetFreq)/sampleRate)
	omega := (2.0 * math.Pi * float64(k)) / n
	coeff := 2.0 * math.Cos(omega)
	var q0, q1, q2 float64
	for _, s := range samples {
		q0 = coeff*q1 - q2 + float64(s)
		q2 = q1
		q1 = q0
	}
	return math.Sqrt(q1*q1 + q2*q2 - q1*q2*coeff)
}

func TestMetronomeAudio_PulseEnvelopeAndFrequency(t *testing.T) {
	const sr = 44100
	expectedSamples := sr / 20 // 2205 samples = 50 ms

	for _, tc := range []struct {
		name     string
		isAccent bool
		wantFreq float64
		altFreq  float64
	}{
		{"Accent_2000Hz", true, 2000.0, 1000.0},
		{"Weak_1000Hz", false, 1000.0, 2000.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &MetronomeAudio{
				sampleRate:      sr,
				bpm:             120,
				beatsPerMeasure: 4,
			}
			m.PlayTick(tc.isAccent)

			buf := make([]float32, expectedSamples+512)
			m.renderFrames(buf, time.Unix(0, 0))

			// Sample 0 has sin(0)=0; sample 1 must be non-zero, and everything at index >= 2205 must be zero.
			nonZeroCount := 0
			var maxAbs float32
			for i := 0; i < expectedSamples; i++ {
				a := float32(math.Abs(float64(buf[i])))
				if a > 0 {
					nonZeroCount++
				}
				if a > maxAbs {
					maxAbs = a
				}
			}
			if nonZeroCount < expectedSamples-10 {
				t.Errorf("expected ~%d active pulse samples, got %d", expectedSamples, nonZeroCount)
			}
			if maxAbs > 0.801 || maxAbs < 0.70 {
				t.Errorf("expected peak amplitude near 0.8, got %.4f", maxAbs)
			}

			for i := expectedSamples; i < len(buf); i++ {
				if buf[i] != 0 {
					t.Fatalf("expected silence after 2205 samples, got buf[%d]=%f", i, buf[i])
				}
			}

			// Verify linear decay envelope: average amplitude of first quarter > last quarter
			var firstQ, lastQ float64
			for i := 0; i < 500; i++ {
				firstQ += math.Abs(float64(buf[i]))
				lastQ += math.Abs(float64(buf[expectedSamples-500+i]))
			}
			if firstQ <= lastQ*2 {
				t.Errorf("expected decaying envelope, firstQ=%.3f lastQ=%.3f", firstQ, lastQ)
			}

			// Verify spectral tone frequency
			magWant := goertzelMagnitude(buf[:expectedSamples], sr, tc.wantFreq)
			magAlt := goertzelMagnitude(buf[:expectedSamples], sr, tc.altFreq)
			if magWant <= magAlt*5.0 {
				t.Errorf("spectral mismatch for %s: mag(%.0fHz)=%.2f, mag(%.0fHz)=%.2f",
					tc.name, tc.wantFreq, magWant, tc.altFreq, magAlt)
			}
		})
	}
}

func TestMetronomeAudio_TimeSignatureAndJitter(t *testing.T) {
	t.Run("AccentSequence_4_4_and_1_4", func(t *testing.T) {
		var mu sync.Mutex
		var got4 []bool
		done := make(chan struct{})

		m := &MetronomeAudio{
			sampleRate:      44100,
			bpm:             120,
			beatsPerMeasure: 4,
			OnBeat: func(accent bool) {
				mu.Lock()
				got4 = append(got4, accent)
				n := len(got4)
				mu.Unlock()
				if n == 5 {
					close(done)
				}
			},
		}
		t0 := time.Unix(1000, 0)
		m.playing = true
		m.startTime = t0
		m.nextBeat = 0

		buf := make([]float32, 512)
		for beat := 0; beat < 5; beat++ {
			now := t0.Add(time.Duration(beat)*500*time.Millisecond + 1*time.Millisecond)
			m.renderFrames(buf, now)
		}

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for 5 OnBeat callbacks")
		}

		mu.Lock()
		defer mu.Unlock()
		if len(got4) != 5 {
			t.Fatalf("expected 5 beat callbacks, got %d", len(got4))
		}
		//Note: callbacks run in goroutines, verify exactly 2 accents (beat 0 and beat 4)
		accents := 0
		for _, a := range got4 {
			if a {
				accents++
			}
		}
		if accents != 2 {
			t.Errorf("expected 2 accented beats in 5 beats of 4/4, got %d (%v)", accents, got4)
		}
	})

	type timingRow struct {
		bpm           float64
		beats         int
		targetIntMs   float64
		meanIntMs     float64
		maxAbsDriftMs float64
		jitterStdMs   float64
	}
	var timingRows []timingRow

	// Simulate realistic 512-frame (~11.61 ms) audio callback cadence at 60, 120, 180 BPM
	const sr = 44100
	const blockFrames = 512
	blockDur := time.Duration(blockFrames) * time.Second / sr

	for _, bpm := range []float64{60, 120, 180} {
		m := &MetronomeAudio{
			sampleRate:      sr,
			bpm:             bpm,
			beatsPerMeasure: 4,
		}
		t0 := time.Unix(2000, 0)
		m.playing = true
		m.startTime = t0
		m.nextBeat = 0

		var beatTimesMs []float64
		buf := make([]float32, blockFrames)
		prevNextBeat := 0
		const targetBeats = 20

		for step := 0; len(beatTimesMs) < targetBeats && step < 10000; step++ {
			now := t0.Add(time.Duration(step) * blockDur)
			m.renderFrames(buf, now)
			if m.nextBeat > prevNextBeat {
				prevNextBeat = m.nextBeat
				beatTimesMs = append(beatTimesMs, float64(now.Sub(t0).Nanoseconds())/1e6)
			}
		}

		if len(beatTimesMs) < 10 {
			t.Fatalf("BPM %.0f produced too few beats: %d", bpm, len(beatTimesMs))
		}

		targetIntMs := 60000.0 / bpm
		intervals := make([]float64, 0, len(beatTimesMs)-1)
		var sumInt, maxDrift float64
		for i := 1; i < len(beatTimesMs); i++ {
			iv := beatTimesMs[i] - beatTimesMs[i-1]
			intervals = append(intervals, iv)
			sumInt += iv
			if d := math.Abs(iv - targetIntMs); d > maxDrift {
				maxDrift = d
			}
		}
		meanInt := sumInt / float64(len(intervals))
		var sq float64
		for _, iv := range intervals {
			d := iv - meanInt
			sq += d * d
		}
		stdJitter := math.Sqrt(sq / float64(len(intervals)))

		timingRows = append(timingRows, timingRow{
			bpm:           bpm,
			beats:         len(beatTimesMs),
			targetIntMs:   targetIntMs,
			meanIntMs:     meanInt,
			maxAbsDriftMs: maxDrift,
			jitterStdMs:   stdJitter,
		})
		t.Logf("Metronome BPM=%.0f target=%.2fms mean=%.2fms max_drift=%.2fms jitter_std=%.2fms",
			bpm, targetIntMs, meanInt, maxDrift, stdJitter)

		// At 512-frame quantization (11.61ms), max drift must stay bounded by 1 audio buffer
		if maxDrift > 15.0 {
			t.Errorf("BPM %.0f max drift %.2fms exceeds 15ms buffer bound", bpm, maxDrift)
		}
	}

	if exportDir := os.Getenv("DMS_EXPORT_DIR"); exportDir != "" {
		if err := os.MkdirAll(exportDir, 0755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		path := filepath.Join(exportDir, "metronome_timing.csv")
		f, err := os.Create(path)
		if err != nil {
			t.Fatalf("create %s: %v", path, err)
		}
		defer f.Close()
		w := csv.NewWriter(f)
		_ = w.Write([]string{"bpm", "beats", "target_interval_ms", "mean_interval_ms", "max_abs_drift_ms", "jitter_std_ms"})
		for _, r := range timingRows {
			_ = w.Write([]string{
				fmt.Sprintf("%.0f", r.bpm),
				fmt.Sprintf("%d", r.beats),
				fmt.Sprintf("%.4f", r.targetIntMs),
				fmt.Sprintf("%.4f", r.meanIntMs),
				fmt.Sprintf("%.4f", r.maxAbsDriftMs),
				fmt.Sprintf("%.4f", r.jitterStdMs),
			})
		}
		w.Flush()
	}
}

func BenchmarkMetronomeRenderFrames(b *testing.B) {
	m := &MetronomeAudio{
		sampleRate:      44100,
		bpm:             120,
		beatsPerMeasure: 4,
		playing:         true,
		startTime:       time.Unix(0, 0),
	}
	buf := make([]float32, 512)
	t0 := time.Unix(0, 0)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.renderFrames(buf, t0.Add(time.Duration(i)*10*time.Millisecond))
	}
}
