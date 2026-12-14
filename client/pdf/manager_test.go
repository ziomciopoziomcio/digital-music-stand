package pdf_test

import (
	"encoding/csv"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/ziomciopoziomcio/digital-music-stand/client/pdf"
)

type pdfLatencyStats struct {
	Samples int
	MinMs   float64
	MeanMs  float64
	P50Ms   float64
	P95Ms   float64
	P99Ms   float64
	MaxMs   float64
}

func computePDFLatencyStats(samples []float64) pdfLatencyStats {
	if len(samples) == 0 {
		return pdfLatencyStats{}
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	var sum float64
	for _, v := range sorted {
		sum += v
	}
	pct := func(p float64) float64 {
		idx := int(math.Ceil(p/100.0*float64(len(sorted)))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(sorted) {
			idx = len(sorted) - 1
		}
		return sorted[idx]
	}
	return pdfLatencyStats{
		Samples: len(sorted),
		MinMs:   sorted[0],
		MeanMs:  sum / float64(len(sorted)),
		P50Ms:   pct(50),
		P95Ms:   pct(95),
		P99Ms:   pct(99),
		MaxMs:   sorted[len(sorted)-1],
	}
}

func TestPDFManager_BasicOperationsAndGuards(t *testing.T) {
	dir := t.TempDir()
	vecPath := filepath.Join(dir, "vector_basic.pdf")
	generateVectorSheetMusicPDF(t, vecPath, 4)

	mgr, err := pdf.NewManager(vecPath)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer mgr.Close()

	if count := mgr.GetPageCount(); count != 4 {
		t.Fatalf("expected 4 pages, got %d", count)
	}

	img, err := mgr.GetPageImage(0)
	if err != nil {
		t.Fatalf("GetPageImage(0) failed: %v", err)
	}
	if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		t.Fatalf("expected positive image bounds, got %v", img.Bounds())
	}

	for _, badIdx := range []int{-1, 4, 99} {
		if _, err := mgr.GetPageImage(badIdx); err == nil {
			t.Errorf("expected out-of-range error for page index %d", badIdx)
		}
	}

	if _, err := pdf.NewManager(filepath.Join(dir, "nonexistent.pdf")); err == nil {
		t.Errorf("expected error opening nonexistent PDF")
	}

	var emptyMgr pdf.Manager
	if emptyMgr.GetPageCount() != 0 {
		t.Errorf("expected empty Manager page count 0")
	}
	if _, err := emptyMgr.GetPageImage(0); err == nil {
		t.Errorf("expected error from GetPageImage on empty Manager")
	}
}

func TestPDFRasterizationLatency(t *testing.T) {
	dir := t.TempDir()
	vectorPath := filepath.Join(dir, "vector_10p.pdf")
	rasterPath := filepath.Join(dir, "raster_10p.pdf")

	const numPages = 10
	generateVectorSheetMusicPDF(t, vectorPath, numPages)
	generateRasterSheetMusicPDF(t, rasterPath, numPages)

	type sampleRow struct {
		fixture string
		pattern string
		idx     int
		ms      float64
	}
	type summaryRow struct {
		fixture string
		pattern string
		stats   pdfLatencyStats
	}

	var allSamples []sampleRow
	var allSummaries []summaryRow

	fixtures := []struct {
		name string
		path string
	}{
		{"vector_10p", vectorPath},
		{"raster_10p", rasterPath},
	}

	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			// 1. Cold open (NewManager + page 0 + Close)
			coldSamples := make([]float64, 0, 10)
			for i := 0; i < 10; i++ {
				start := time.Now()
				mgr, err := pdf.NewManager(fx.path)
				if err != nil {
					t.Fatalf("cold NewManager: %v", err)
				}
				if _, err := mgr.GetPageImage(0); err != nil {
					mgr.Close()
					t.Fatalf("cold GetPageImage(0): %v", err)
				}
				mgr.Close()
				ms := float64(time.Since(start).Nanoseconds()) / 1e6
				coldSamples = append(coldSamples, ms)
				allSamples = append(allSamples, sampleRow{fx.name, "cold_open", i, ms})
			}

			mgr, err := pdf.NewManager(fx.path)
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer mgr.Close()

			// 2. Sequential page rasterization (3 passes x 10 pages = 30 samples)
			seqSamples := make([]float64, 0, 3*numPages)
			idx := 0
			for pass := 0; pass < 3; pass++ {
				for p := 0; p < numPages; p++ {
					start := time.Now()
					if _, err := mgr.GetPageImage(p); err != nil {
						t.Fatalf("seq GetPageImage(%d): %v", p, err)
					}
					ms := float64(time.Since(start).Nanoseconds()) / 1e6
					seqSamples = append(seqSamples, ms)
					allSamples = append(allSamples, sampleRow{fx.name, "sequential", idx, ms})
					idx++
				}
			}

			// 3. Random page jumps (20 deterministic jumps)
			rng := rand.New(rand.NewSource(2026))
			randSamples := make([]float64, 0, 20)
			for i := 0; i < 20; i++ {
				p := rng.Intn(numPages)
				start := time.Now()
				if _, err := mgr.GetPageImage(p); err != nil {
					t.Fatalf("random GetPageImage(%d): %v", p, err)
				}
				ms := float64(time.Since(start).Nanoseconds()) / 1e6
				randSamples = append(randSamples, ms)
				allSamples = append(allSamples, sampleRow{fx.name, "random_jump", i, ms})
			}

			// 4. Dual-page spread rendering (pages p and p+1 together)
			spreadSamples := make([]float64, 0, 10)
			for i := 0; i < 10; i++ {
				p1 := (i * 2) % (numPages - 1)
				p2 := p1 + 1
				start := time.Now()
				if _, err := mgr.GetPageImage(p1); err != nil {
					t.Fatalf("spread p1=%d: %v", p1, err)
				}
				if _, err := mgr.GetPageImage(p2); err != nil {
					t.Fatalf("spread p2=%d: %v", p2, err)
				}
				ms := float64(time.Since(start).Nanoseconds()) / 1e6
				spreadSamples = append(spreadSamples, ms)
				allSamples = append(allSamples, sampleRow{fx.name, "dual_page_spread", i, ms})
			}

			for _, item := range []struct {
				pattern string
				vals    []float64
			}{
				{"cold_open", coldSamples},
				{"sequential", seqSamples},
				{"random_jump", randSamples},
				{"dual_page_spread", spreadSamples},
			} {
				st := computePDFLatencyStats(item.vals)
				allSummaries = append(allSummaries, summaryRow{fx.name, item.pattern, st})
				status := "PASS (<100ms)"
				if st.P95Ms >= 100.0 {
					status = "EXCEEDED (>=100ms)"
				}
				t.Logf("PDF [%s | %-16s] n=%2d min=%.2fms mean=%.2fms p50=%.2fms p95=%.2fms p99=%.2fms max=%.2fms [%s]",
					fx.name, item.pattern, st.Samples, st.MinMs, st.MeanMs, st.P50Ms, st.P95Ms, st.P99Ms, st.MaxMs, status)
			}
		})
	}

	if exportDir := os.Getenv("DMS_EXPORT_DIR"); exportDir != "" {
		if err := os.MkdirAll(exportDir, 0755); err != nil {
			t.Fatalf("MkdirAll exportDir: %v", err)
		}

		sumPath := filepath.Join(exportDir, "pdf_latency_summary.csv")
		sf, err := os.Create(sumPath)
		if err != nil {
			t.Fatalf("create %s: %v", sumPath, err)
		}
		sw := csv.NewWriter(sf)
		_ = sw.Write([]string{"fixture", "pattern", "samples", "min_ms", "mean_ms", "p50_ms", "p95_ms", "p99_ms", "max_ms"})
		for _, row := range allSummaries {
			_ = sw.Write([]string{
				row.fixture,
				row.pattern,
				fmt.Sprintf("%d", row.stats.Samples),
				fmt.Sprintf("%.4f", row.stats.MinMs),
				fmt.Sprintf("%.4f", row.stats.MeanMs),
				fmt.Sprintf("%.4f", row.stats.P50Ms),
				fmt.Sprintf("%.4f", row.stats.P95Ms),
				fmt.Sprintf("%.4f", row.stats.P99Ms),
				fmt.Sprintf("%.4f", row.stats.MaxMs),
			})
		}
		sw.Flush()
		_ = sf.Close()

		sampPath := filepath.Join(exportDir, "pdf_latency_samples.csv")
		df, err := os.Create(sampPath)
		if err != nil {
			t.Fatalf("create %s: %v", sampPath, err)
		}
		dw := csv.NewWriter(df)
		_ = dw.Write([]string{"fixture", "pattern", "sample_idx", "latency_ms"})
		for _, row := range allSamples {
			_ = dw.Write([]string{
				row.fixture,
				row.pattern,
				fmt.Sprintf("%d", row.idx),
				fmt.Sprintf("%.4f", row.ms),
			})
		}
		dw.Flush()
		_ = df.Close()
	}
}

func benchmarkPDFColdOpen(b *testing.B, path string) {
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mgr, err := pdf.NewManager(path)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := mgr.GetPageImage(0); err != nil {
			mgr.Close()
			b.Fatal(err)
		}
		mgr.Close()
	}
}

func benchmarkPDFSequential(b *testing.B, path string, numPages int) {
	mgr, err := pdf.NewManager(path)
	if err != nil {
		b.Fatal(err)
	}
	defer mgr.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := mgr.GetPageImage(i % numPages); err != nil {
			b.Fatal(err)
		}
	}
}

func benchmarkPDFRandomJump(b *testing.B, path string, numPages int) {
	mgr, err := pdf.NewManager(path)
	if err != nil {
		b.Fatal(err)
	}
	defer mgr.Close()
	rng := rand.New(rand.NewSource(99))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := mgr.GetPageImage(rng.Intn(numPages)); err != nil {
			b.Fatal(err)
		}
	}
}

func benchmarkPDFDualSpread(b *testing.B, path string, numPages int) {
	mgr, err := pdf.NewManager(path)
	if err != nil {
		b.Fatal(err)
	}
	defer mgr.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := (i * 2) % (numPages - 1)
		if _, err := mgr.GetPageImage(p); err != nil {
			b.Fatal(err)
		}
		if _, err := mgr.GetPageImage(p + 1); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPDF_ColdOpen_Vector(b *testing.B) {
	p := filepath.Join(b.TempDir(), "vec.pdf")
	generateVectorSheetMusicPDF(b, p, 10)
	benchmarkPDFColdOpen(b, p)
}

func BenchmarkPDF_ColdOpen_Raster(b *testing.B) {
	p := filepath.Join(b.TempDir(), "ras.pdf")
	generateRasterSheetMusicPDF(b, p, 10)
	benchmarkPDFColdOpen(b, p)
}

func BenchmarkPDF_Sequential_Vector(b *testing.B) {
	p := filepath.Join(b.TempDir(), "vec.pdf")
	generateVectorSheetMusicPDF(b, p, 10)
	benchmarkPDFSequential(b, p, 10)
}

func BenchmarkPDF_Sequential_Raster(b *testing.B) {
	p := filepath.Join(b.TempDir(), "ras.pdf")
	generateRasterSheetMusicPDF(b, p, 10)
	benchmarkPDFSequential(b, p, 10)
}

func BenchmarkPDF_RandomJump_Vector(b *testing.B) {
	p := filepath.Join(b.TempDir(), "vec.pdf")
	generateVectorSheetMusicPDF(b, p, 10)
	benchmarkPDFRandomJump(b, p, 10)
}

func BenchmarkPDF_RandomJump_Raster(b *testing.B) {
	p := filepath.Join(b.TempDir(), "ras.pdf")
	generateRasterSheetMusicPDF(b, p, 10)
	benchmarkPDFRandomJump(b, p, 10)
}

func BenchmarkPDF_DualPageSpread_Vector(b *testing.B) {
	p := filepath.Join(b.TempDir(), "vec.pdf")
	generateVectorSheetMusicPDF(b, p, 10)
	benchmarkPDFDualSpread(b, p, 10)
}

func BenchmarkPDF_DualPageSpread_Raster(b *testing.B) {
	p := filepath.Join(b.TempDir(), "ras.pdf")
	generateRasterSheetMusicPDF(b, p, 10)
	benchmarkPDFDualSpread(b, p, 10)
}
