package services_test

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/syncpb"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/auth"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/models"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/services"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const syncTestSecret = "sync-test-secret-key"

func startTestSyncServer(t *testing.T, numUsers int) (string, []string) {
	t.Helper()

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "sync_test.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })

	if err := db.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("migrate User: %v", err)
	}

	tokens := make([]string, 0, numUsers)
	for i := 0; i < numUsers; i++ {
		u := models.User{
			Email:        fmt.Sprintf("player%d@dms.local", i+1),
			PasswordHash: "x",
			Name:         "Player",
			Surname:      fmt.Sprintf("%d", i+1),
			Status:       "active",
			Role:         "user",
		}
		if err := db.Create(&u).Error; err != nil {
			t.Fatalf("create user %d: %v", i+1, err)
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub":  u.ID,
			"role": u.Role,
			"exp":  time.Now().Add(time.Hour).Unix(),
		})
		signed, err := tok.SignedString([]byte(syncTestSecret))
		if err != nil {
			t.Fatalf("sign token: %v", err)
		}
		tokens = append(tokens, signed)
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}

	grpcSrv := grpc.NewServer(
		grpc.StreamInterceptor(auth.NewStreamAuthInterceptor(syncTestSecret, db)),
	)
	syncpb.RegisterLiveSyncServiceServer(grpcSrv, services.NewLiveSyncService())

	go func() {
		_ = grpcSrv.Serve(lis)
	}()
	t.Cleanup(func() {
		grpcSrv.Stop()
		_ = lis.Close()
	})

	return lis.Addr().String(), tokens
}

type streamClient struct {
	conn   *grpc.ClientConn
	stream syncpb.LiveSyncService_SyncConcertStreamClient
	recvCh chan *syncpb.SyncResponse
	errCh  chan error
	cancel context.CancelFunc
}

func connectSyncClient(t *testing.T, addr, token, concertID string, isLeader bool) *streamClient {
	t.Helper()

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}

	ctx, cancel := context.WithCancel(metadata.NewOutgoingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+token)))
	client := syncpb.NewLiveSyncServiceClient(conn)
	stream, err := client.SyncConcertStream(ctx)
	if err != nil {
		cancel()
		_ = conn.Close()
		t.Fatalf("SyncConcertStream: %v", err)
	}

	sc := &streamClient{
		conn:   conn,
		stream: stream,
		recvCh: make(chan *syncpb.SyncResponse, 128),
		errCh:  make(chan error, 1),
		cancel: cancel,
	}

	go func() {
		for {
			resp, err := stream.Recv()
			if err != nil {
				sc.errCh <- err
				return
			}
			sc.recvCh <- resp
		}
	}()

	t.Cleanup(func() {
		cancel()
		_ = conn.Close()
	})

	// Initial frame registers the stream into the concert room (and broadcasts itself).
	if err := stream.Send(&syncpb.SyncRequest{
		ConcertId: concertID,
		Action:    syncpb.ActionType_REQUEST_STATE,
		IsLeader:  isLeader,
	}); err != nil {
		t.Fatalf("initial Send: %v", err)
	}

	// Drain our own initial join frame.
	sc.mustRecv(t, 2*time.Second)
	return sc
}

func (sc *streamClient) mustRecv(t *testing.T, timeout time.Duration) *syncpb.SyncResponse {
	t.Helper()
	select {
	case msg := <-sc.recvCh:
		return msg
	case err := <-sc.errCh:
		t.Fatalf("unexpected stream error: %v", err)
		return nil
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for SyncResponse after %v", timeout)
		return nil
	}
}

func (sc *streamClient) mustNotRecv(t *testing.T, duration time.Duration) {
	t.Helper()
	select {
	case msg := <-sc.recvCh:
		t.Fatalf("expected no message, but received: %+v", msg)
	case <-time.After(duration):
	}
}

func TestLiveSyncService_RoomIsolationAndMultiClientBroadcast(t *testing.T) {
	addr, tokens := startTestSyncServer(t, 3)

	cA1 := connectSyncClient(t, addr, tokens[0], "concert-A", true)
	cA2 := connectSyncClient(t, addr, tokens[1], "concert-A", false)
	// Drain cA2's join broadcast on cA1
	_ = cA1.mustRecv(t, 2*time.Second)

	cB1 := connectSyncClient(t, addr, tokens[2], "concert-B", true)

	// Send update from cA1 in concert-A
	err := cA1.stream.Send(&syncpb.SyncRequest{
		ConcertId:    "concert-A",
		Action:       syncpb.ActionType_STATE_UPDATE,
		PageNumber:   7,
		ItemIndex:    2,
		TimerSeconds: 185,
		IsLeader:     true,
	})
	if err != nil {
		t.Fatalf("cA1 Send: %v", err)
	}

	gotA1 := cA1.mustRecv(t, 2*time.Second)
	gotA2 := cA2.mustRecv(t, 2*time.Second)

	for _, msg := range []*syncpb.SyncResponse{gotA1, gotA2} {
		if msg.GetConcertId() != "concert-A" || msg.GetAction() != syncpb.ActionType_STATE_UPDATE {
			t.Errorf("unexpected response metadata: %+v", msg)
		}
		if msg.GetPageNumber() != 7 || msg.GetItemIndex() != 2 || msg.GetTimerSeconds() != 185 || !msg.GetIsLeader() {
			t.Errorf("unexpected response state fields: %+v", msg)
		}
		if msg.GetSenderId() != 1 {
			t.Errorf("expected SenderId=1, got %d", msg.GetSenderId())
		}
		if msg.GetTimestampMs() <= 0 {
			t.Errorf("expected positive TimestampMs, got %d", msg.GetTimestampMs())
		}
	}

	// concert-B must remain completely isolated.
	cB1.mustNotRecv(t, 150*time.Millisecond)
}

func TestLiveSyncService_All14ActionTypes(t *testing.T) {
	addr, tokens := startTestSyncServer(t, 2)

	leader := connectSyncClient(t, addr, tokens[0], "concert-actions", true)
	follower := connectSyncClient(t, addr, tokens[1], "concert-actions", false)
	_ = leader.mustRecv(t, 2*time.Second) // drain follower's join

	allActions := []syncpb.ActionType{
		syncpb.ActionType_UNKNOWN_ACTION,
		syncpb.ActionType_STATE_UPDATE,
		syncpb.ActionType_METRONOME_TICK,
		syncpb.ActionType_STOP_LEADING,
		syncpb.ActionType_NEXT_PAGE,
		syncpb.ActionType_PREV_PAGE,
		syncpb.ActionType_NEXT_ITEM,
		syncpb.ActionType_PREV_ITEM,
		syncpb.ActionType_TOGGLE_TIMER,
		syncpb.ActionType_BROADCAST_INFO,
		syncpb.ActionType_LOCK_SCREEN,
		syncpb.ActionType_UNLOCK_SCREEN,
		syncpb.ActionType_JUMP_TO_ITEM,
		syncpb.ActionType_REQUEST_STATE,
	}

	for i, act := range allActions {
		t.Run(act.String(), func(t *testing.T) {
			req := &syncpb.SyncRequest{
				ConcertId:    "concert-actions",
				Action:       act,
				PageNumber:   uint32(i + 1),
				ItemIndex:    uint32(i % 5),
				TimerSeconds: uint32(100 + i),
				IsAccent:     i%2 == 0,
				IsLeader:     true,
			}
			if err := leader.stream.Send(req); err != nil {
				t.Fatalf("send %s: %v", act.String(), err)
			}

			_ = leader.mustRecv(t, 2*time.Second)
			got := follower.mustRecv(t, 2*time.Second)
			if got.GetAction() != act {
				t.Errorf("got action %v, want %v", got.GetAction(), act)
			}
			if got.GetPageNumber() != req.PageNumber || got.GetItemIndex() != req.ItemIndex ||
				got.GetTimerSeconds() != req.TimerSeconds || got.GetIsAccent() != req.IsAccent ||
				got.GetIsLeader() != req.IsLeader {
				t.Errorf("field mismatch for %s: got %+v, sent %+v", act.String(), got, req)
			}
		})
	}
}

// TestLiveSyncService_PayloadForwarding explicitly tests whether SyncResponse preserves
// SyncRequest.Payload (used by STATE_UPDATE timer running/paused and BROADCAST_INFO).
func TestLiveSyncService_PayloadForwarding(t *testing.T) {
	addr, tokens := startTestSyncServer(t, 2)

	leader := connectSyncClient(t, addr, tokens[0], "concert-payload", true)
	follower := connectSyncClient(t, addr, tokens[1], "concert-payload", false)
	_ = leader.mustRecv(t, 2*time.Second)

	for _, tc := range []struct {
		action  syncpb.ActionType
		payload string
	}{
		{syncpb.ActionType_STATE_UPDATE, "running"},
		{syncpb.ActionType_BROADCAST_INFO, "192.168.1.10|1234"},
	} {
		err := leader.stream.Send(&syncpb.SyncRequest{
			ConcertId: "concert-payload",
			Action:    tc.action,
			IsLeader:  true,
			Payload:   tc.payload,
		})
		if err != nil {
			t.Fatalf("send %s: %v", tc.action, err)
		}
		_ = leader.mustRecv(t, 2*time.Second)
		got := follower.mustRecv(t, 2*time.Second)
		if got.GetPayload() != tc.payload {
			t.Errorf("%s payload lost by LiveSyncService.broadcast: got %q, want %q", tc.action, got.GetPayload(), tc.payload)
		}
	}
}

func TestLiveSyncService_DisconnectCleanup(t *testing.T) {
	addr, tokens := startTestSyncServer(t, 3)

	leader := connectSyncClient(t, addr, tokens[0], "concert-cleanup", true)
	f1 := connectSyncClient(t, addr, tokens[1], "concert-cleanup", false)
	_ = leader.mustRecv(t, 2*time.Second)

	f2 := connectSyncClient(t, addr, tokens[2], "concert-cleanup", false)
	_ = leader.mustRecv(t, 2*time.Second)
	_ = f1.mustRecv(t, 2*time.Second)

	// Disconnect follower 1 cleanly.
	_ = f1.stream.CloseSend()
	f1.cancel()

	// Wait briefly until server processes CloseSend, then verify leader -> f2 still works.
	err := leader.stream.Send(&syncpb.SyncRequest{
		ConcertId:  "concert-cleanup",
		Action:     syncpb.ActionType_NEXT_PAGE,
		PageNumber: 42,
		IsLeader:   true,
	})
	if err != nil {
		t.Fatalf("leader Send after f1 disconnect: %v", err)
	}

	got := f2.mustRecv(t, 2*time.Second)
	if got.GetAction() != syncpb.ActionType_NEXT_PAGE || got.GetPageNumber() != 42 {
		t.Fatalf("f2 did not receive message after f1 disconnect: %+v", got)
	}
}

func TestLiveSyncService_ConcurrentJoinDisconnectAndBroadcast(t *testing.T) {
	addr, tokens := startTestSyncServer(t, 4)

	const concertID = "concert-race"
	leader := connectSyncClient(t, addr, tokens[0], concertID, true)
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
				_ = leader.stream.Send(&syncpb.SyncRequest{
					ConcertId:  concertID,
					Action:     syncpb.ActionType_STATE_UPDATE,
					PageNumber: 1,
					IsLeader:   true,
					Payload:    "running",
				})
				time.Sleep(2 * time.Millisecond)
			}
		}
	}()

	for i := 1; i < len(tokens); i++ {
		wg.Add(1)
		go func(tok string) {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				default:
					conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
					if err != nil {
						continue
					}
					sctx, scancel := context.WithCancel(metadata.NewOutgoingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+tok)))
					stream, err := syncpb.NewLiveSyncServiceClient(conn).SyncConcertStream(sctx)
					if err == nil {
						_ = stream.Send(&syncpb.SyncRequest{
							ConcertId: concertID,
							Action:    syncpb.ActionType_REQUEST_STATE,
						})
						time.Sleep(3 * time.Millisecond)
						_ = stream.CloseSend()
					}
					scancel()
					_ = conn.Close()
				}
			}
		}(tokens[i])
	}

	wg.Wait()
}
