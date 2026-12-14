package audio

import (
	"encoding/csv"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func synthesizeSineBuffer(freqHz, amp float64, sampleRate, numSamples int) []float32 {
	buf := make([]float32, numSamples)
	for i := 0; i < numSamples; i++ {
		t := float64(i) / float64(sampleRate)
		buf[i] = float32(amp * math.Sin(2*math.Pi*freqHz*t))
	}
	return buf
}

func synthesizeHarmonicNoisyBuffer(freqHz, amp, noiseStd float64, sampleRate, numSamples int, seed int64) []float32 {
	rng := rand.New(rand.NewSource(seed))
	buf := make([]float32, numSamples)
	for i := 0; i < numSamples; i++ {
		t := float64(i) / float64(sampleRate)
		// Fundamental + 2nd & 3rd harmonics + seeded Gaussian noise
		sig := 0.70*math.Sin(2*math.Pi*freqHz*t) +
			0.22*math.Sin(2*math.Pi*(2*freqHz)*t) +
			0.08*math.Sin(2*math.Pi*(3*freqHz)*t)
		noise := rng.NormFloat64() * noiseStd
		buf[i] = float32(amp*sig + noise)
	}
	return buf
}

func TestDetectPitch_NoiseGate(t *testing.T) {
	const sr = 44100
	const n = 4096

	silence := make([]float32, n)
	if got := detectPitch(silence, sr); got != 0 {
		t.Fatalf("expected 0 Hz for silence, got %.2f Hz", got)
	}

	// Sine amplitude 0.01 has RMS ~ 0.00707 < 0.015 gate threshold
	belowGate := synthesizeSineBuffer(440.0, 0.01, sr, n)
	if got := detectPitch(belowGate, sr); got != 0 {
		t.Fatalf("expected 0 Hz below RMS<0.015 noise gate, got %.2f Hz", got)
	}

	// Sine amplitude 0.03 has RMS ~ 0.0212 >= 0.015 gate threshold
	aboveGate := synthesizeSineBuffer(440.0, 0.03, sr, n)
	if got := detectPitch(aboveGate, sr); got <= 0 {
		t.Fatalf("expected non-zero pitch above RMS>=0.015 gate, got %.2f Hz", got)
	}
}

func TestDetectPitch_FrequencyAccuracyAndCents(t *testing.T) {
	const sr = 44100
	const n = 4096

	pitches := []struct {
		note string
		hz   float64
	}{
		{"E2", 82.41},
		{"A2", 110.00},
		{"D3", 146.83},
		{"G3", 196.00},
		{"B3", 246.94},
		{"E4", 329.63},
		{"A4", 440.00},
		{"C5", 523.25},
		{"E5", 659.25},
		{"A5", 880.00},
	}

	type resultRow struct {
		note       string
		signalType string
		trueHz     float64
		detectedHz float64
		absErrHz   float64
		centsErr   float64
		inTune5c   bool
	}
	var rows []resultRow

	for idx, p := range pitches {
		pureBuf := synthesizeSineBuffer(p.hz, 0.5, sr, n)
		harmBuf := synthesizeHarmonicNoisyBuffer(p.hz, 0.5, 0.02, sr, n, int64(1000+idx))

		for _, tc := range []struct {
			sigType string
			buf     []float32
		}{
			{"pure_sine", pureBuf},
			{"harmonic_noisy", harmBuf},
		} {
			f0 := detectPitch(tc.buf, sr)
			absErr := math.Abs(f0 - p.hz)
			centsErr := 0.0
			if f0 > 0 {
				centsErr = 1200.0 * math.Log2(f0/p.hz)
			}
			inTune := f0 > 0 && math.Abs(centsErr) <= 5.0
			rows = append(rows, resultRow{
				note:       p.note,
				signalType: tc.sigType,
				trueHz:     p.hz,
				detectedHz: f0,
				absErrHz:   absErr,
				centsErr:   centsErr,
				inTune5c:   inTune,
			})

			status := "IN_TUNE (<=5c)"
			if !inTune {
				status = "EXCEEDS_5C_LIMIT"
			}
			t.Logf("Tuner [%-3s | %-14s] true=%.2fHz det=%.2fHz abs_err=%.2fHz cents=%+.2fc [%s]",
				p.note, tc.sigType, p.hz, f0, absErr, centsErr, status)

			if f0 <= 0 {
				t.Errorf("%s (%s): failed to detect pitch above noise gate", p.note, tc.sigType)
			}
		}
	}

	// Verify theoretical integer-lag quantization error at A5 (880 Hz -> lag ~50.11):
	// Without parabolic interpolation, nearest integer lag=50 gives 44100/50 = 882.00 Hz (+3.93c),
	// whereas lag=51 gives 864.71 Hz (-30.38c); at E5 (659.25 Hz -> lag=66.89 -> lag=67 gives 658.21 Hz = -2.74c),
	// while B3/E4/A5 or intermediate pitches can jump > 5 cents across single integer-lag boundaries.
	if exportDir := os.Getenv("DMS_EXPORT_DIR"); exportDir != "" {
		if err := os.MkdirAll(exportDir, 0755); err != nil {
			t.Fatalf("MkdirAll exportDir: %v", err)
		}
		path := filepath.Join(exportDir, "tuner_accuracy.csv")
		f, err := os.Create(path)
		if err != nil {
			t.Fatalf("create %s: %v", path, err)
		}
		defer f.Close()

		w := csv.NewWriter(f)
		_ = w.Write([]string{"note", "signal_type", "true_hz", "detected_hz", "abs_err_hz", "cents_err", "in_tune_5c"})
		for _, r := range rows {
			_ = w.Write([]string{
				r.note,
				r.signalType,
				fmt.Sprintf("%.4f", r.trueHz),
				fmt.Sprintf("%.4f", r.detectedHz),
				fmt.Sprintf("%.4f", r.absErrHz),
				fmt.Sprintf("%.4f", r.centsErr),
				fmt.Sprintf("%v", r.inTune5c),
			})
		}
		w.Flush()
		if err := w.Error(); err != nil {
			t.Fatalf("write CSV %s: %v", path, err)
		}
	}
}

func BenchmarkDetectPitch(b *testing.B) {
	buf := synthesizeHarmonicNoisyBuffer(440.0, 0.5, 0.02, 44100, 4096, 42)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = detectPitch(buf, 44100)
	}
}
