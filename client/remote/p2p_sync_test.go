package remote

import (
	"context"
	"encoding/csv"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/syncpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type p2pLatencyStats struct {
	Samples int
	MinMs   float64
	MeanMs  float64
	P50Ms   float64
	P95Ms   float64
	P99Ms   float64
	MaxMs   float64
}

func computeP2PLatencyStats(samplesMs []float64) p2pLatencyStats {
	if len(samplesMs) == 0 {
		return p2pLatencyStats{}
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
	return p2pLatencyStats{
		Samples: len(sorted),
		MinMs:   sorted[0],
		MeanMs:  sum / float64(len(sorted)),
		P50Ms:   pct(50),
		P95Ms:   pct(95),
		P99Ms:   pct(99),
		MaxMs:   sorted[len(sorted)-1],
	}
}

func exportP2PLatencyCSV(t *testing.T, transport, action string, followers int, st p2pLatencyStats) {
	t.Helper()
	dir := os.Getenv("DMS_EXPORT_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("MkdirAll export dir: %v", err)
	}
	path := filepath.Join(dir, "livesync_p2p_latency.csv")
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

func startEmbeddedP2PServer(t testing.TB) (*Server, string, func()) {
	t.Helper()
	srv := NewServer(0, nil, "LeaderStand")
	lis, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp4: %v", err)
	}
	gs := grpc.NewServer()
	syncpb.RegisterLiveSyncServiceServer(gs, srv)
	go func() {
		_ = gs.Serve(lis)
	}()
	stop := func() {
		gs.Stop()
		_ = lis.Close()
	}
	return srv, lis.Addr().String(), stop
}

type p2pFollower struct {
	conn   *grpc.ClientConn
	stream syncpb.LiveSyncService_SyncConcertStreamClient
	recvCh chan *syncpb.SyncResponse
	errCh  chan error
	cancel context.CancelFunc
}

func connectP2PFollower(t testing.TB, addr, concertID string) *p2pFollower {
	t.Helper()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	client := syncpb.NewLiveSyncServiceClient(conn)
	stream, err := client.SyncConcertStream(ctx)
	if err != nil {
		cancel()
		_ = conn.Close()
		t.Fatalf("SyncConcertStream: %v", err)
	}
	pf := &p2pFollower{
		conn:   conn,
		stream: stream,
		recvCh: make(chan *syncpb.SyncResponse, 128),
		errCh:  make(chan error, 1),
		cancel: cancel,
	}
	go func() {
		for {
			msg, err := stream.Recv()
			if err != nil {
				pf.errCh <- err
				return
			}
			pf.recvCh <- msg
		}
	}()

	if err := stream.Send(&syncpb.SyncRequest{
		ConcertId: concertID,
		Action:    syncpb.ActionType_REQUEST_STATE,
		IsLeader:  false,
	}); err != nil {
		t.Fatalf("follower initial send: %v", err)
	}
	return pf
}

func (pf *p2pFollower) close() {
	pf.cancel()
	_ = pf.conn.Close()
}

func waitRegisteredCount(t testing.TB, srv *Server, concertID string, expected int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.RLock()
		count := len(srv.localStreams[concertID])
		srv.mu.RUnlock()
		if count == expected {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d P2P streams registered on %s", expected, concertID)
}

func TestP2PLiveSyncLatencyScaling(t *testing.T) {
	if dir := os.Getenv("DMS_EXPORT_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0755)
		_ = os.Remove(filepath.Join(dir, "livesync_p2p_latency.csv"))
	}

	followerCounts := []int{1, 5, 10, 20}
	actions := []syncpb.ActionType{
		syncpb.ActionType_STATE_UPDATE,
		syncpb.ActionType_METRONOME_TICK,
	}
	const iterations = 50

	for _, n := range followerCounts {
		t.Run(fmt.Sprintf("Followers_%d", n), func(t *testing.T) {
			srv, addr, stop := startEmbeddedP2PServer(t)
			defer stop()

			concertID := fmt.Sprintf("p2p-concert-%d", n)
			followers := make([]*p2pFollower, 0, n)
			for i := 0; i < n; i++ {
				f := connectP2PFollower(t, addr, concertID)
				defer f.close()
				followers = append(followers, f)
			}
			waitRegisteredCount(t, srv, concertID, n)

			for _, act := range actions {
				latenciesMs := make([]float64, 0, iterations*n)

				for iter := 0; iter < iterations; iter++ {
					start := time.Now()
					srv.BroadcastLocal(&syncpb.SyncRequest{
						ConcertId:  concertID,
						Action:     act,
						PageNumber: uint32(iter + 1),
						ItemIndex:  uint32(iter % 3),
						IsAccent:   iter%4 == 0,
						IsLeader:   true,
					})

					var wg sync.WaitGroup
					var mu sync.Mutex
					wg.Add(len(followers))
					for _, f := range followers {
						go func(fc *p2pFollower) {
							defer wg.Done()
							select {
							case msg := <-fc.recvCh:
								ms := float64(time.Since(start).Nanoseconds()) / 1e6
								if msg.GetAction() != act {
									t.Errorf("got action %v, want %v", msg.GetAction(), act)
								}
								mu.Lock()
								latenciesMs = append(latenciesMs, ms)
								mu.Unlock()
							case err := <-fc.errCh:
								t.Errorf("follower recv error: %v", err)
							case <-time.After(5 * time.Second):
								t.Errorf("follower recv timeout")
							}
						}(f)
					}
					wg.Wait()
				}

				st := computeP2PLatencyStats(latenciesMs)
				t.Logf("P2P LiveSync [%s] N=%2d (%d samples): min=%.3fms mean=%.3fms p50=%.3fms p95=%.3fms p99=%.3fms max=%.3fms",
					act.String(), n, st.Samples, st.MinMs, st.MeanMs, st.P50Ms, st.P95Ms, st.P99Ms, st.MaxMs)
				exportP2PLatencyCSV(t, "p2p_grpc", act.String(), n, st)

				if st.P95Ms >= 100.0 {
					t.Errorf("latency budget exceeded: P2P %s N=%d p95=%.3fms >= 100ms", act.String(), n, st.P95Ms)
				}
			}
		})
	}
}

func BenchmarkP2PBroadcastLocal(b *testing.B) {
	for _, n := range []int{1, 5, 10, 20} {
		b.Run(fmt.Sprintf("Followers_%d", n), func(b *testing.B) {
			srv, addr, stop := startEmbeddedP2PServer(b)
			defer stop()

			concertID := fmt.Sprintf("p2p-bench-%d", n)
			followers := make([]*p2pFollower, 0, n)
			for i := 0; i < n; i++ {
				f := connectP2PFollower(b, addr, concertID)
				defer f.close()
				followers = append(followers, f)
			}
			waitRegisteredCount(b, srv, concertID, n)

			latencies := make([]float64, 0, b.N*n)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				start := time.Now()
				srv.BroadcastLocal(&syncpb.SyncRequest{
					ConcertId:  concertID,
					Action:     syncpb.ActionType_STATE_UPDATE,
					PageNumber: uint32(i + 1),
					IsLeader:   true,
				})

				var wg sync.WaitGroup
				var mu sync.Mutex
				wg.Add(len(followers))
				for _, f := range followers {
					go func(fc *p2pFollower) {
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
			}
			b.StopTimer()
			st := computeP2PLatencyStats(latencies)
			b.ReportMetric(st.P95Ms, "p95_ms")
			b.ReportMetric(st.MeanMs, "mean_ms")
		})
	}
}

// TestP2PConcurrentConnectBroadcast exercises concurrent SyncConcertStream joins/disconnects
// alongside BroadcastLocal calls to test thread-safety of Server.localStreams under -race.
func TestP2PConcurrentConnectBroadcast(t *testing.T) {
	srv, addr, stop := startEmbeddedP2PServer(t)
	defer stop()

	const concertID = "race-concert"
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			default:
				srv.BroadcastLocal(&syncpb.SyncRequest{
					ConcertId:  concertID,
					Action:     syncpb.ActionType_METRONOME_TICK,
					IsLeader:   true,
					PageNumber: 1,
				})
				time.Sleep(1 * time.Millisecond)
			}
		}
	}()

	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				default:
					f := connectP2PFollower(t, addr, concertID)
					time.Sleep(3 * time.Millisecond)
					f.close()
				}
			}
		}()
	}
	wg.Wait()
}

func TestStateUpdateIdempotencyAndDrops(t *testing.T) {
	srv, addr, stop := startEmbeddedP2PServer(t)
	defer stop()

	const concertID = "idempotent-concert"
	follower := connectP2PFollower(t, addr, concertID)
	defer follower.close()
	waitRegisteredCount(t, srv, concertID, 1)

	type followerState struct {
		itemIdx int
		pageNum int
	}
	applyUpdate := func(st *followerState, msg *syncpb.SyncResponse) {
		if msg.GetAction() == syncpb.ActionType_STATE_UPDATE && msg.GetIsLeader() {
			st.itemIdx = int(msg.GetItemIndex())
			st.pageNum = int(msg.GetPageNumber())
		}
	}

	// Sequence includes: initial update, duplicate update, dropped intermediate page 2,
	// final state (item=3, page=9) repeated twice.
	delivered := []*syncpb.SyncRequest{
		{ConcertId: concertID, Action: syncpb.ActionType_STATE_UPDATE, ItemIndex: 1, PageNumber: 1, IsLeader: true},
		{ConcertId: concertID, Action: syncpb.ActionType_STATE_UPDATE, ItemIndex: 1, PageNumber: 1, IsLeader: true}, // duplicate
		// (ItemIndex=1, PageNumber=2) intentionally dropped
		{ConcertId: concertID, Action: syncpb.ActionType_STATE_UPDATE, ItemIndex: 3, PageNumber: 9, IsLeader: true},
		{ConcertId: concertID, Action: syncpb.ActionType_STATE_UPDATE, ItemIndex: 3, PageNumber: 9, IsLeader: true}, // duplicate
	}

	for _, req := range delivered {
		srv.BroadcastLocal(req)
	}

	var state followerState
	for range delivered {
		select {
		case msg := <-follower.recvCh:
			applyUpdate(&state, msg)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for STATE_UPDATE")
		}
	}

	if state.itemIdx != 3 || state.pageNum != 9 {
		t.Fatalf("expected convergence to (item=3, page=9), got %+v", state)
	}
}

func TestP2PDiscoveryPacketParsing(t *testing.T) {
	srv := NewServer(0, nil, "TestStand")

	// Valid packet from remote IP
	if ok := srv.handleP2PPacket("DMS_P2P|concert-42|192.168.1.50|50052", "192.168.1.10"); !ok {
		t.Fatalf("expected valid DMS_P2P packet to be accepted")
	}
	peer, found := srv.GetPeerForConcert("concert-42")
	if !found || peer.IP != "192.168.1.50" || peer.Port != 50052 || peer.ConcertID != "concert-42" {
		t.Fatalf("unexpected peer info: found=%v peer=%+v", found, peer)
	}
	if list := srv.GetDiscoveredPeers(); len(list) != 1 {
		t.Fatalf("expected 1 discovered peer, got %d", len(list))
	}

	// Self-originated packet must be ignored
	if ok := srv.handleP2PPacket("DMS_P2P|concert-self|192.168.1.10|50052", "192.168.1.10"); ok {
		t.Errorf("expected self packet to be ignored")
	}
	if _, found := srv.GetPeerForConcert("concert-self"); found {
		t.Errorf("self packet must not populate peers map")
	}

	// Malformed packets must be ignored
	for _, raw := range []string{"DMS_DISCOVER", "DMS_P2P|only|two", "BAD_PREFIX|c1|1.2.3.4|50052"} {
		if srv.handleP2PPacket(raw, "192.168.1.10") {
			t.Errorf("expected malformed packet %q to be ignored", raw)
		}
	}

	// Stale peer (>10s) must expire from GetPeerForConcert and GetDiscoveredPeers
	srv.mu.Lock()
	p := srv.peers["concert-42"]
	p.LastSeen = time.Now().Add(-15 * time.Second)
	srv.peers["concert-42"] = p
	srv.mu.Unlock()

	if _, found := srv.GetPeerForConcert("concert-42"); found {
		t.Errorf("expected stale peer to be excluded by GetPeerForConcert")
	}
	if list := srv.GetDiscoveredPeers(); len(list) != 0 {
		t.Errorf("expected stale peer to be excluded from GetDiscoveredPeers, got %d", len(list))
	}
}

func TestCloudToP2PFailover(t *testing.T) {
	// Start primary ("Cloud") and secondary ("P2P") LiveSyncService servers.
	cloudSrv, cloudAddr, stopCloud := startEmbeddedP2PServer(t)
	p2pSrv, p2pAddr, stopP2P := startEmbeddedP2PServer(t)
	defer stopP2P()

	const concertID = "failover-concert"
	cloudFollower := connectP2PFollower(t, cloudAddr, concertID)
	defer cloudFollower.close()
	waitRegisteredCount(t, cloudSrv, concertID, 1)

	p2pFollower := connectP2PFollower(t, p2pAddr, concertID)
	defer p2pFollower.close()
	waitRegisteredCount(t, p2pSrv, concertID, 1)

	// Follower state machine mirroring client/ui/concert.go:
	// while isConnectedCloud is true, P2P messages are ignored; on cloud drop, P2P takes over.
	type syncState struct {
		isConnectedCloud bool
		itemIdx          int
		pageNum          int
	}
	st := syncState{isConnectedCloud: true}
	cloudDropped := make(chan struct{})
	stateUpdated := make(chan syncState, 8)
	done := make(chan struct{})
	defer close(done)

	go func() {
		for {
			select {
			case <-done:
				return
			case msg := <-cloudFollower.recvCh:
				if msg.GetAction() == syncpb.ActionType_STATE_UPDATE && msg.GetIsLeader() {
					st.itemIdx = int(msg.GetItemIndex())
					st.pageNum = int(msg.GetPageNumber())
					stateUpdated <- st
				}
			case <-cloudFollower.errCh:
				if st.isConnectedCloud {
					st.isConnectedCloud = false
					close(cloudDropped)
				}
			case msg := <-p2pFollower.recvCh:
				if !st.isConnectedCloud && msg.GetAction() == syncpb.ActionType_STATE_UPDATE && msg.GetIsLeader() {
					st.itemIdx = int(msg.GetItemIndex())
					st.pageNum = int(msg.GetPageNumber())
					stateUpdated <- st
				}
			}
		}
	}()

	// Step 1: Leader pushes via Cloud while healthy.
	cloudSrv.BroadcastLocal(&syncpb.SyncRequest{
		ConcertId:  concertID,
		Action:     syncpb.ActionType_STATE_UPDATE,
		ItemIndex:  0,
		PageNumber: 2,
		IsLeader:   true,
	})
	select {
	case got := <-stateUpdated:
		if got.itemIdx != 0 || got.pageNum != 2 {
			t.Fatalf("unexpected initial cloud state: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for initial cloud update")
	}

	// Step 2: Abruptly kill Primary Cloud server -> measure failover detection.
	dropStart := time.Now()
	stopCloud()

	select {
	case <-cloudDropped:
	case <-time.After(2 * time.Second):
		t.Fatalf("follower did not detect primary cloud stream drop within 2s")
	}
	detectMs := float64(time.Since(dropStart).Nanoseconds()) / 1e6

	// Step 3: Leader pushes next page via P2P fallback; verify follower converges < 100 ms.
	p2pStart := time.Now()
	p2pSrv.BroadcastLocal(&syncpb.SyncRequest{
		ConcertId:  concertID,
		Action:     syncpb.ActionType_STATE_UPDATE,
		ItemIndex:  1,
		PageNumber: 5,
		IsLeader:   true,
	})
	select {
	case got := <-stateUpdated:
		p2pDeliverMs := float64(time.Since(p2pStart).Nanoseconds()) / 1e6
		t.Logf("Failover metrics: cloud_drop_detect=%.3fms p2p_delivery=%.3fms converged_state=(item=%d, page=%d)",
			detectMs, p2pDeliverMs, got.itemIdx, got.pageNum)
		if got.itemIdx != 1 || got.pageNum != 5 {
			t.Fatalf("expected failover state (item=1, page=5), got %+v", got)
		}
		if p2pDeliverMs >= 100.0 {
			t.Errorf("latency budget exceeded: P2P failover delivery %.3fms >= 100ms", p2pDeliverMs)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for P2P failover update")
	}
}

func TestP2PInitialRequestStateReceivesCachedLeaderState(t *testing.T) {
	srv, addr, stop := startEmbeddedP2PServer(t)
	defer stop()

	const concertID = "cached-state-concert"
	srv.BroadcastLocal(&syncpb.SyncRequest{
		ConcertId:    concertID,
		Action:       syncpb.ActionType_STATE_UPDATE,
		ItemIndex:    2,
		PageNumber:   7,
		TimerSeconds: 180,
		IsLeader:     true,
		Payload:      "running",
	})

	follower := connectP2PFollower(t, addr, concertID)
	defer follower.close()

	select {
	case msg := <-follower.recvCh:
		if msg.GetAction() != syncpb.ActionType_STATE_UPDATE ||
			msg.GetItemIndex() != 2 ||
			msg.GetPageNumber() != 7 ||
			msg.GetTimerSeconds() != 180 ||
			msg.GetPayload() != "running" {
			t.Fatalf("unexpected cached state on join: %+v", msg)
		}
	case err := <-follower.errCh:
		t.Fatalf("follower stream error: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for cached leader state on P2P join")
	}
}

func TestP2PDiscovery_SenderIPFallbackAndMultiLocalIP(t *testing.T) {
	srv := NewServer(0, nil, "MultiNIC")

	// Loopback IP in packet falls back to UDP remoteAddr IP
	if ok := srv.handleP2PPacketFrom("DMS_P2P|c-lan|127.0.0.1|50052", "192.168.10.22", []string{"192.168.10.10", "172.20.10.5"}); !ok {
		t.Fatalf("expected loopback packet IP to fall back to senderIP")
	}
	peer, found := srv.GetPeerForConcert("c-lan")
	if !found || peer.IP != "192.168.10.22" || peer.Port != 50052 {
		t.Fatalf("unexpected peer after fallback: found=%v peer=%+v", found, peer)
	}

	// Self packet matching any local interface IP must be ignored
	if ok := srv.handleP2PPacketFrom("DMS_P2P|c-self|172.20.10.5|50052", "172.20.10.5", []string{"192.168.10.10", "172.20.10.5"}); ok {
		t.Errorf("expected packet from secondary local NIC IP to be ignored")
	}
	if _, found := srv.GetPeerForConcert("c-self"); found {
		t.Errorf("secondary local NIC IP must not register as peer")
	}
}

func TestP2PServer_StopAndPortFallback(t *testing.T) {
	srv1 := NewServer(0, nil, "Stand1")
	srv1.grpcPort = 0
	srv1.Start()
	defer srv1.Stop()

	p1 := srv1.GetGRPCPort()
	if p1 <= 0 {
		t.Fatalf("expected bound gRPC port > 0, got %d", p1)
	}

	// Force srv2 to request the already-bound port p1 -> must fall back to a distinct port
	srv2 := NewServer(0, nil, "Stand2")
	srv2.grpcPort = p1
	srv2.Start()
	defer srv2.Stop()

	p2 := srv2.GetGRPCPort()
	if p2 <= 0 || p2 == p1 {
		t.Fatalf("expected srv2 to fall back to a distinct ephemeral gRPC port, got p2=%d (p1=%d)", p2, p1)
	}
}
