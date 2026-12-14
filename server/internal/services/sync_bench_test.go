package services_test

import (
	"context"
	"encoding/csv"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/syncpb"
)

type latencyStats struct {
	Samples int
	MinMs   float64
	MeanMs  float64
	P50Ms   float64
	P95Ms   float64
	P99Ms   float64
	MaxMs   float64
}

func computeLatencyStats(samplesMs []float64) latencyStats {
	if len(samplesMs) == 0 {
		return latencyStats{}
	}
	sorted := append([]float64(nil), samplesMs...)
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

	return latencyStats{
		Samples: len(sorted),
		MinMs:   sorted[0],
		MeanMs:  sum / float64(len(sorted)),
		P50Ms:   pct(50),
		P95Ms:   pct(95),
		P99Ms:   pct(99),
		MaxMs:   sorted[len(sorted)-1],
	}
}

func exportLatencyCSV(t *testing.T, transport, action string, followers int, st latencyStats) {
	t.Helper()
	dir := os.Getenv("DMS_EXPORT_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("MkdirAll export dir: %v", err)
	}
	path := filepath.Join(dir, "livesync_cloud_latency.csv")
	_, statErr := os.Stat(path)
	needHeader := os.IsNotExist(statErr)

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		t.Fatalf("open CSV %s: %v", path, err)
	}
	defer f.Close()

	w := csv.NewWriter(f)
	if needHeader {
		_ = w.Write([]string{"transport", "action", "followers", "samples", "min_ms", "mean_ms", "p50_ms", "p95_ms", "p99_ms", "max_ms"})
	}
	_ = w.Write([]string{
		transport,
		action,
		fmt.Sprintf("%d", followers),
		fmt.Sprintf("%d", st.Samples),
		fmt.Sprintf("%.4f", st.MinMs),
		fmt.Sprintf("%.4f", st.MeanMs),
		fmt.Sprintf("%.4f", st.P50Ms),
		fmt.Sprintf("%.4f", st.P95Ms),
		fmt.Sprintf("%.4f", st.P99Ms),
		fmt.Sprintf("%.4f", st.MaxMs),
	})
	w.Flush()
	if err := w.Error(); err != nil {
		t.Fatalf("write CSV %s: %v", path, err)
	}
}

func TestLiveSyncLatencyScaling(t *testing.T) {
	// Reset cloud CSV at start of cloud suite if exporting
	if dir := os.Getenv("DMS_EXPORT_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0755)
		_ = os.Remove(filepath.Join(dir, "livesync_cloud_latency.csv"))
	}

	followerCounts := []int{1, 5, 10, 20}
	actions := []syncpb.ActionType{
		syncpb.ActionType_STATE_UPDATE,
		syncpb.ActionType_METRONOME_TICK,
	}
	const iterations = 50

	for _, n := range followerCounts {
		t.Run(fmt.Sprintf("Followers_%d", n), func(t *testing.T) {
			addr, tokens := startTestSyncServer(t, n+1)
			concertID := fmt.Sprintf("bench-concert-%d", n)

			leader := connectSyncClient(t, addr, tokens[0], concertID, true)
			followers := make([]*streamClient, 0, n)
			for i := 0; i < n; i++ {
				f := connectSyncClient(t, addr, tokens[i+1], concertID, false)
				followers = append(followers, f)
			}

			// Drain join broadcasts from leader and followers
			drain := func(sc *streamClient) {
				for {
					select {
					case <-sc.recvCh:
					case <-time.After(15 * time.Millisecond):
						return
					}
				}
			}
			drain(leader)
			for _, f := range followers {
				drain(f)
			}

			for _, act := range actions {
				latenciesMs := make([]float64, 0, iterations*n)

				for iter := 0; iter < iterations; iter++ {
					start := time.Now()
					err := leader.stream.Send(&syncpb.SyncRequest{
						ConcertId:  concertID,
						Action:     act,
						PageNumber: uint32(iter + 1),
						ItemIndex:  uint32(iter % 4),
						IsAccent:   iter%4 == 0,
						IsLeader:   true,
					})
					if err != nil {
						t.Fatalf("leader send: %v", err)
					}

					var wg sync.WaitGroup
					var mu sync.Mutex
					wg.Add(len(followers))
					for _, f := range followers {
						go func(fc *streamClient) {
							defer wg.Done()
							msg := fc.mustRecv(t, 5*time.Second)
							elapsedMs := float64(time.Since(start).Nanoseconds()) / 1e6
							if msg.GetAction() != act {
								t.Errorf("unexpected action %v, want %v", msg.GetAction(), act)
							}
							mu.Lock()
							latenciesMs = append(latenciesMs, elapsedMs)
							mu.Unlock()
						}(f)
					}
					wg.Wait()
					_ = leader.mustRecv(t, 5*time.Second)
				}

				st := computeLatencyStats(latenciesMs)
				t.Logf("Cloud LiveSync [%s] N=%2d (%d samples): min=%.3fms mean=%.3fms p50=%.3fms p95=%.3fms p99=%.3fms max=%.3fms",
					act.String(), n, st.Samples, st.MinMs, st.MeanMs, st.P50Ms, st.P95Ms, st.P99Ms, st.MaxMs)
				exportLatencyCSV(t, "cloud_grpc", act.String(), n, st)

				if st.P95Ms >= 100.0 {
					t.Errorf("latency budget exceeded: Cloud %s N=%d p95=%.3fms >= 100ms", act.String(), n, st.P95Ms)
				}
			}
		})
	}
}

func BenchmarkLiveSyncBroadcast(b *testing.B) {
	followerCounts := []int{1, 5, 10, 20}

	for _, n := range followerCounts {
		b.Run(fmt.Sprintf("Followers_%d", n), func(b *testing.B) {
			tProxy := &testing.T{}
			addr, tokens := startTestSyncServer(tProxy, n+1)
			concertID := fmt.Sprintf("gb-concert-%d", n)

			leader := connectSyncClient(tProxy, addr, tokens[0], concertID, true)
			followers := make([]*streamClient, 0, n)
			for i := 0; i < n; i++ {
				followers = append(followers, connectSyncClient(tProxy, addr, tokens[i+1], concertID, false))
			}

			defer func() {
				leader.cancel()
				_ = leader.conn.Close()
				for _, f := range followers {
					f.cancel()
					_ = f.conn.Close()
				}
			}()

			// Drain initial join frames
			for _, sc := range append([]*streamClient{leader}, followers...) {
				for len(sc.recvCh) > 0 {
					<-sc.recvCh
				}
			}
			time.Sleep(20 * time.Millisecond)
			for _, sc := range append([]*streamClient{leader}, followers...) {
				for len(sc.recvCh) > 0 {
					<-sc.recvCh
				}
			}

			latencies := make([]float64, 0, b.N*n)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				start := time.Now()
				if err := leader.stream.Send(&syncpb.SyncRequest{
					ConcertId:  concertID,
					Action:     syncpb.ActionType_STATE_UPDATE,
					PageNumber: uint32(i + 1),
					IsLeader:   true,
				}); err != nil {
					b.Fatalf("leader Send: %v", err)
				}

				var wg sync.WaitGroup
				var mu sync.Mutex
				wg.Add(len(followers))
				for _, f := range followers {
					go func(fc *streamClient) {
						defer wg.Done()
						select {
						case <-fc.recvCh:
							ms := float64(time.Since(start).Nanoseconds()) / 1e6
							mu.Lock()
							latencies = append(latencies, ms)
							mu.Unlock()
						case <-time.After(5 * time.Second):
							b.Errorf("follower recv timeout")
						}
					}(f)
				}
				wg.Wait()
				select {
				case <-leader.recvCh:
				case <-time.After(5 * time.Second):
					b.Fatalf("leader echo timeout")
				}
			}
			b.StopTimer()

			st := computeLatencyStats(latencies)
			b.ReportMetric(st.P95Ms, "p95_ms")
			b.ReportMetric(st.MeanMs, "mean_ms")
			_ = context.Background()
		})
	}
}
