package services_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/concertpb"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/auth"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/models"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/services"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const concertTestSecret = "concert-service-test-secret"

func openConcertTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	var dialector gorm.Dialector
	if dsn := os.Getenv("TEST_POSTGRES_DSN"); dsn != "" {
		dialector = postgres.Open(dsn)
	} else {
		dialector = sqlite.Open(filepath.Join(t.TempDir(), "concert_service_test.db"))
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })

	if err := db.AutoMigrate(
		&models.User{},
		&models.Band{},
		&models.BandMember{},
		&models.Score{},
		&models.Concert{},
		&models.ConcertItem{},
		&models.SharedUserConcert{},
		&models.SharedBandConcert{},
		&models.ShareConcertInvitation{},
	); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	return db
}

type testUserHandle struct {
	id  uint
	ctx context.Context
}

func startConcertServiceSuite(t *testing.T, db *gorm.DB) (concertpb.ConcertServiceClient, []testUserHandle) {
	t.Helper()

	emails := []string{"owner@dms.local", "viewer@dms.local", "editor@dms.local", "bandmember@dms.local"}
	users := make([]testUserHandle, 0, len(emails))

	for i, email := range emails {
		u := models.User{
			Email:        email,
			PasswordHash: "hash",
			Name:         "User",
			Surname:      fmt.Sprintf("%d", i+1),
			Status:       "active",
			Role:         "user",
		}
		if err := db.Create(&u).Error; err != nil {
			t.Fatalf("create user %s: %v", email, err)
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub":  u.ID,
			"role": u.Role,
			"exp":  time.Now().Add(time.Hour).Unix(),
		})
		signed, err := tok.SignedString([]byte(concertTestSecret))
		if err != nil {
			t.Fatalf("sign token: %v", err)
		}
		ctx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+signed))
		users = append(users, testUserHandle{id: u.ID, ctx: ctx})
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	gs := grpc.NewServer(
		grpc.UnaryInterceptor(auth.NewAuthInterceptor(concertTestSecret, db)),
	)
	concertpb.RegisterConcertServiceServer(gs, services.NewConcertService(db))
	go func() {
		_ = gs.Serve(lis)
	}()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		gs.Stop()
		_ = lis.Close()
		t.Fatalf("grpc.NewClient: %v", err)
	}

	t.Cleanup(func() {
		_ = conn.Close()
		gs.Stop()
		_ = lis.Close()
	})

	return concertpb.NewConcertServiceClient(conn), users
}

func seedScoreRecord(t *testing.T, db *gorm.DB, id string, ownerID uint, name string) {
	t.Helper()
	sc := models.Score{
		ID:       id,
		OwnerID:  ownerID,
		Name:     name,
		FilePath: id + ".pdf",
		Checksum: "chk-" + id,
	}
	if err := db.Create(&sc).Error; err != nil {
		t.Fatalf("seed score %s: %v", id, err)
	}
}

func TestConcertService_CreateAndEditSetlistItems(t *testing.T) {
	db := openConcertTestDB(t)
	client, users := startConcertServiceSuite(t, db)
	owner := users[0]

	s1, s2, s3 := "score-1", "score-2", "score-3"
	seedScoreRecord(t, db, s1, owner.id, "Overture")
	seedScoreRecord(t, db, s2, owner.id, "Nocturne")
	seedScoreRecord(t, db, s3, owner.id, "Finale")

	break10 := uint32(10)
	breakTitle := "Stage Break"
	createResp, err := client.CreateConcert(owner.ctx, &concertpb.CreateConcertRequest{
		Name: "Autumn Gala",
		Items: []*concertpb.ConcertItem{
			{Id: "ci-1", Order: 1, ScoreId: &s1},
			{Id: "ci-2", Order: 2, BreakMin: &break10, CustomTitle: &breakTitle},
			{Id: "ci-3", Order: 3, ScoreId: &s2},
		},
	})
	if err != nil {
		t.Fatalf("CreateConcert: %v", err)
	}
	if createResp.GetChecksum() == "" {
		t.Fatalf("expected non-empty checksum on CreateConcert")
	}

	// Edit setlist: reorder items, remove score-1, add score-3, rename break.
	// Reuse existing IDs on purpose to verify Unscoped delete avoids PK collisions.
	break15 := uint32(15)
	newBreakTitle := "Long Intermission"
	updResp, err := client.UpdateConcert(owner.ctx, &concertpb.UpdateConcertRequest{
		Id:   createResp.GetId(),
		Name: "Autumn Gala (Revised)",
		Items: []*concertpb.ConcertItem{
			{Id: "ci-3", Order: 1, ScoreId: &s2},
			{Id: "ci-2", Order: 2, BreakMin: &break15, CustomTitle: &newBreakTitle},
			{Id: "ci-4", Order: 3, ScoreId: &s3},
		},
	})
	if err != nil {
		t.Fatalf("UpdateConcert (first edit): %v", err)
	}
	if updResp.GetChecksum() == createResp.GetChecksum() {
		t.Errorf("expected checksum to change after setlist edit")
	}

	// Second edit to ensure repeated setlist edits remain clean
	updResp2, err := client.UpdateConcert(owner.ctx, &concertpb.UpdateConcertRequest{
		Id:   createResp.GetId(),
		Name: "Autumn Gala (Final)",
		Items: []*concertpb.ConcertItem{
			{Order: 1, ScoreId: &s3},
			{Order: 2, ScoreId: &s1},
		},
	})
	if err != nil {
		t.Fatalf("UpdateConcert (second edit): %v", err)
	}

	listResp, err := client.ListMyConcerts(owner.ctx, &concertpb.ListMyConcertsRequest{})
	if err != nil || len(listResp.GetConcerts()) != 1 {
		t.Fatalf("ListMyConcerts: got %+v err=%v", listResp, err)
	}
	c := listResp.GetConcerts()[0]
	if c.GetChecksum() != updResp2.GetChecksum() {
		t.Errorf("checksum mismatch: list=%q update=%q", c.GetChecksum(), updResp2.GetChecksum())
	}
	if len(c.GetItems()) != 2 {
		t.Fatalf("expected exactly 2 items (no duplicates), got %d: %+v", len(c.GetItems()), c.GetItems())
	}
	if c.GetItems()[0].GetScoreId() != s3 || c.GetItems()[1].GetScoreId() != s1 {
		t.Errorf("unexpected reordered items: %+v", c.GetItems())
	}
}

func TestConcertService_SharedAccountSeesAllItemsAndCanEditPermissions(t *testing.T) {
	db := openConcertTestDB(t)
	client, users := startConcertServiceSuite(t, db)
	owner, viewer, editor, bandMember := users[0], users[1], users[2], users[3]

	// Create band owned by owner with bandMember as member
	band := models.Band{ManagerID: owner.id, Name: "Chamber Ensemble"}
	if err := db.Create(&band).Error; err != nil {
		t.Fatalf("create band: %v", err)
	}
	for _, uid := range []uint{owner.id, bandMember.id} {
		if err := db.Create(&models.BandMember{UserID: uid, BandID: band.ID}).Error; err != nil {
			t.Fatalf("add band member %d: %v", uid, err)
		}
	}

	s1, s2 := "shared-s1", "shared-s2"
	seedScoreRecord(t, db, s1, owner.id, "Symphony I")
	seedScoreRecord(t, db, s2, owner.id, "Symphony II")

	break12 := uint32(12)
	breakTitle := "Intermission"
	createResp, err := client.CreateConcert(owner.ctx, &concertpb.CreateConcertRequest{
		Name: "Shared Concert",
		Items: []*concertpb.ConcertItem{
			{Order: 1, ScoreId: &s1},
			{Order: 2, BreakMin: &break12, CustomTitle: &breakTitle},
		},
	})
	if err != nil {
		t.Fatalf("CreateConcert: %v", err)
	}
	cid := createResp.GetId()

	// Share with viewer (canEdit=false), editor (canEdit=true), and band (canEdit=true)
	viewerEmail := "viewer@dms.local"
	editorEmail := "editor@dms.local"
	bandIDU32 := uint32(band.ID)

	if _, err := client.ShareConcert(owner.ctx, &concertpb.ShareConcertRequest{
		ConcertId: cid, TargetEmail: &viewerEmail, CanEdit: false,
	}); err != nil {
		t.Fatalf("ShareConcert viewer: %v", err)
	}
	if _, err := client.ShareConcert(owner.ctx, &concertpb.ShareConcertRequest{
		ConcertId: cid, TargetEmail: &editorEmail, CanEdit: true,
	}); err != nil {
		t.Fatalf("ShareConcert editor: %v", err)
	}
	if _, err := client.ShareConcert(owner.ctx, &concertpb.ShareConcertRequest{
		ConcertId: cid, TargetBandId: &bandIDU32, CanEdit: true,
	}); err != nil {
		t.Fatalf("ShareConcert band: %v", err)
	}

	// Viewer and Editor accept their invitations
	for _, u := range []testUserHandle{viewer, editor} {
		invResp, err := client.ListConcertInvitations(u.ctx, &concertpb.ListConcertInvitationsRequest{})
		if err != nil || len(invResp.GetInvitations()) != 1 {
			t.Fatalf("ListConcertInvitations: %+v err=%v", invResp, err)
		}
		if _, err := client.RespondToConcertInvitation(u.ctx, &concertpb.RespondToConcertInvitationRequest{
			InvitationId: invResp.GetInvitations()[0].GetId(),
			Accept:       true,
		}); err != nil {
			t.Fatalf("RespondToConcertInvitation: %v", err)
		}
	}

	// Shared accounts (viewer, editor, bandMember) must all see 2 items (never 0)
	for _, tc := range []struct {
		name        string
		user        testUserHandle
		wantCanEdit bool
	}{
		{"viewer", viewer, false},
		{"editor", editor, true},
		{"bandMember", bandMember, true},
	} {
		resp, err := client.ListMyConcerts(tc.user.ctx, &concertpb.ListMyConcertsRequest{})
		if err != nil || len(resp.GetConcerts()) != 1 {
			t.Fatalf("%s ListMyConcerts: got %+v err=%v", tc.name, resp, err)
		}
		got := resp.GetConcerts()[0]
		if len(got.GetItems()) != 2 {
			t.Fatalf("%s saw %d items, want 2", tc.name, len(got.GetItems()))
		}
		if got.GetCanEdit() != tc.wantCanEdit {
			t.Errorf("%s CanEdit=%v, want %v", tc.name, got.GetCanEdit(), tc.wantCanEdit)
		}
		if got.GetItems()[0].GetScoreName() != "Symphony I" || got.GetItems()[1].GetCustomTitle() != "Intermission" {
			t.Errorf("%s unexpected items: %+v", tc.name, got.GetItems())
		}
	}

	// Viewer with CanEdit=false cannot edit setlist or call AddConcertItem
	if _, err := client.UpdateConcert(viewer.ctx, &concertpb.UpdateConcertRequest{
		Id:   cid,
		Name: "Unauthorized Edit",
	}); err == nil {
		t.Errorf("expected UpdateConcert by read-only viewer to fail")
	}
	if _, err := client.AddConcertItem(viewer.ctx, &concertpb.AddConcertItemRequest{
		ConcertId: cid, Order: 3, ScoreId: &s2,
	}); err == nil {
		t.Errorf("expected AddConcertItem by read-only viewer to fail")
	}

	// Editor with CanEdit=true edits the setlist -> everyone sees updated 2 items
	if _, err := client.UpdateConcert(editor.ctx, &concertpb.UpdateConcertRequest{
		Id:   cid,
		Name: "Shared Concert (Edited)",
		Items: []*concertpb.ConcertItem{
			{Order: 1, ScoreId: &s2},
			{Order: 2, ScoreId: &s1},
		},
	}); err != nil {
		t.Fatalf("UpdateConcert by authorized editor failed: %v", err)
	}

	for _, u := range []testUserHandle{owner, viewer, bandMember} {
		resp, err := client.ListMyConcerts(u.ctx, &concertpb.ListMyConcertsRequest{})
		if err != nil || len(resp.GetConcerts()) != 1 {
			t.Fatalf("ListMyConcerts after editor update: %v", err)
		}
		items := resp.GetConcerts()[0].GetItems()
		if len(items) != 2 || items[0].GetScoreId() != s2 || items[1].GetScoreId() != s1 {
			t.Errorf("expected updated [s2, s1] items for all participants, got %+v", items)
		}
	}
}
