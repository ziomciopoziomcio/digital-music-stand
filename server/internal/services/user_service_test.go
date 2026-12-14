package services_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/userpb"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/auth"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/models"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/services"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const userTestSecret = "user-service-test-secret"

func openUserTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	var dialector gorm.Dialector
	if dsn := os.Getenv("TEST_POSTGRES_DSN"); dsn != "" {
		dialector = postgres.Open(dsn)
	} else {
		dialector = sqlite.Open(filepath.Join(t.TempDir(), "user_service_test.db"))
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
		&models.Score{},
		&models.Band{},
		&models.BandMember{},
		&models.BandInvitation{},
		&models.SharedUserScore{},
		&models.SharedBandScore{},
		&models.ShareScoreInvitation{},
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

func startUserServiceSuite(t *testing.T, db *gorm.DB, remover services.ObjectRemover) userpb.UserServiceClient {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}

	gs := grpc.NewServer(
		grpc.UnaryInterceptor(auth.NewAuthInterceptor(userTestSecret, db)),
	)
	svc := services.NewUserService(db, userTestSecret, 24)
	if remover != nil {
		svc = svc.WithObjectRemover(remover)
	}
	userpb.RegisterUserServiceServer(gs, svc)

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

	return userpb.NewUserServiceClient(conn)
}

func registerAndActivateUser(t *testing.T, db *gorm.DB, client userpb.UserServiceClient, email, password, name, surname string) (uint, string, string) {
	t.Helper()
	regResp, err := client.RegisterUser(context.Background(), &userpb.RegisterUserRequest{
		Email:    email,
		Password: password,
		Name:     name,
		Surname:  surname,
	})
	if err != nil {
		t.Fatalf("RegisterUser(%s): %v", email, err)
	}

	if err := db.Model(&models.User{}).Where("id = ?", regResp.GetId()).Update("status", "active").Error; err != nil {
		t.Fatalf("activate user %s: %v", email, err)
	}

	loginResp, err := client.LoginUser(context.Background(), &userpb.LoginUserRequest{
		Email:    email,
		Password: password,
	})
	if err != nil {
		t.Fatalf("LoginUser(%s): %v", email, err)
	}

	return uint(regResp.GetId()), loginResp.GetToken(), loginResp.GetRefreshToken()
}

func authCtx(token string) context.Context {
	return metadata.NewOutgoingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+token))
}

func TestUserService_DeleteAccount_ValidationAndAuth(t *testing.T) {
	db := openUserTestDB(t)
	client := startUserServiceSuite(t, db, nil)

	aliceID, aliceToken, _ := registerAndActivateUser(t, db, client, "alice@dms.local", "Secret123!", "Alice", "Player")

	// 1. Unauthenticated request must fail with Unauthenticated
	_, err := client.DeleteAccount(context.Background(), &userpb.DeleteAccountRequest{Password: "Secret123!"})
	if st, ok := status.FromError(err); !ok || st.Code() != codes.Unauthenticated {
		t.Fatalf("unauthenticated DeleteAccount: got err=%v, want codes.Unauthenticated", err)
	}

	// 2. Empty password must fail with InvalidArgument
	_, err = client.DeleteAccount(authCtx(aliceToken), &userpb.DeleteAccountRequest{Password: ""})
	if st, ok := status.FromError(err); !ok || st.Code() != codes.InvalidArgument {
		t.Fatalf("empty password DeleteAccount: got err=%v, want codes.InvalidArgument", err)
	}

	// 3. Wrong password must fail with InvalidArgument and preserve user
	_, err = client.DeleteAccount(authCtx(aliceToken), &userpb.DeleteAccountRequest{Password: "WrongPassword"})
	if st, ok := status.FromError(err); !ok || st.Code() != codes.InvalidArgument {
		t.Fatalf("wrong password DeleteAccount: got err=%v, want codes.InvalidArgument", err)
	}

	var count int64
	db.Model(&models.User{}).Where("id = ?", aliceID).Count(&count)
	if count != 1 {
		t.Fatalf("expected user row to remain after rejected DeleteAccount, got count=%d", count)
	}
}

func TestUserService_DeleteAccount_FullCleanupAndTokenRevocation(t *testing.T) {
	db := openUserTestDB(t)

	var removedObjects []string
	client := startUserServiceSuite(t, db, func(ctx context.Context, objectName string) error {
		removedObjects = append(removedObjects, objectName)
		return nil
	})

	aliceID, aliceToken, aliceRefresh := registerAndActivateUser(t, db, client, "alice@dms.local", "Secret123!", "Alice", "Player")
	bobID, bobToken, _ := registerAndActivateUser(t, db, client, "bob@dms.local", "BobSecret1!", "Bob", "Conductor")

	// Seed Alice's owned score
	aliceScore := models.Score{
		ID:       "score-alice-1",
		OwnerID:  aliceID,
		Name:     "Alice Sonata",
		FilePath: "alice-score.pdf",
		Checksum: "abc123",
	}
	if err := db.Create(&aliceScore).Error; err != nil {
		t.Fatalf("seed alice score: %v", err)
	}

	// Seed Alice's managed band and memberships
	aliceBand := models.Band{Name: "Alice Quartet", ManagerID: aliceID}
	if err := db.Create(&aliceBand).Error; err != nil {
		t.Fatalf("seed alice band: %v", err)
	}
	bobBand := models.Band{Name: "Bob Orchestra", ManagerID: bobID}
	if err := db.Create(&bobBand).Error; err != nil {
		t.Fatalf("seed bob band: %v", err)
	}

	for _, m := range []models.BandMember{
		{UserID: aliceID, BandID: aliceBand.ID},
		{UserID: bobID, BandID: aliceBand.ID},
		{UserID: bobID, BandID: bobBand.ID},
		{UserID: aliceID, BandID: bobBand.ID},
	} {
		if err := db.Create(&m).Error; err != nil {
			t.Fatalf("seed band member: %v", err)
		}
	}

	// Seed shares and invitations involving Alice
	if err := db.Create(&models.SharedUserScore{ScoreID: aliceScore.ID, UserID: bobID}).Error; err != nil {
		t.Fatalf("seed SharedUserScore: %v", err)
	}
	if err := db.Create(&models.SharedBandScore{ScoreID: aliceScore.ID, BandID: aliceBand.ID}).Error; err != nil {
		t.Fatalf("seed SharedBandScore: %v", err)
	}
	if err := db.Create(&models.ShareScoreInvitation{ScoreID: aliceScore.ID, InviteeEmail: "carol@dms.local", Status: "pending"}).Error; err != nil {
		t.Fatalf("seed ShareScoreInvitation: %v", err)
	}
	if err := db.Create(&models.BandInvitation{BandID: bobBand.ID, InviteeEmail: "alice@dms.local", Status: "pending"}).Error; err != nil {
		t.Fatalf("seed BandInvitation: %v", err)
	}

	// Seed Alice's concert and Bob's concert (with an item pointing to Alice's score + an independent break item)
	aliceConcert := models.Concert{
		ID:     "concert-alice-1",
		UserID: &aliceID,
		BandID: &aliceBand.ID,
		Name:   "Alice Recital",
	}
	bobConcert := models.Concert{
		ID:     "concert-bob-1",
		UserID: &bobID,
		Name:   "Bob Festival",
	}
	if err := db.Create(&aliceConcert).Error; err != nil {
		t.Fatalf("seed alice concert: %v", err)
	}
	if err := db.Create(&bobConcert).Error; err != nil {
		t.Fatalf("seed bob concert: %v", err)
	}

	breakMin := 15
	for _, ci := range []models.ConcertItem{
		{ID: "ci-alice-1", ConcertID: aliceConcert.ID, SortOrder: 1, ScoreID: &aliceScore.ID},
		{ID: "ci-bob-score", ConcertID: bobConcert.ID, SortOrder: 1, ScoreID: &aliceScore.ID},
		{ID: "ci-bob-break", ConcertID: bobConcert.ID, SortOrder: 2, BreakMin: &breakMin, CustomTitle: "Intermission"},
	} {
		if err := db.Create(&ci).Error; err != nil {
			t.Fatalf("seed concert item: %v", err)
		}
	}

	if err := db.Create(&models.SharedUserConcert{ConcertID: aliceConcert.ID, UserID: bobID, CanEdit: false}).Error; err != nil {
		t.Fatalf("seed SharedUserConcert: %v", err)
	}
	if err := db.Create(&models.SharedBandConcert{ConcertID: aliceConcert.ID, BandID: aliceBand.ID, CanEdit: true}).Error; err != nil {
		t.Fatalf("seed SharedBandConcert: %v", err)
	}
	if err := db.Create(&models.ShareConcertInvitation{ConcertID: bobConcert.ID, InviteeEmail: "alice@dms.local", Status: "pending"}).Error; err != nil {
		t.Fatalf("seed ShareConcertInvitation: %v", err)
	}

	// Execute DeleteAccount as Alice
	delResp, err := client.DeleteAccount(authCtx(aliceToken), &userpb.DeleteAccountRequest{Password: "Secret123!"})
	if err != nil {
		t.Fatalf("DeleteAccount failed: %v", err)
	}
	if delResp.GetMessage() == "" {
		t.Errorf("expected non-empty DeleteAccount message")
	}

	// Verify storage cleanup callback was called for Alice's score object
	if len(removedObjects) != 1 || removedObjects[0] != "alice-score.pdf" {
		t.Errorf("expected removedObjects [alice-score.pdf], got %v", removedObjects)
	}

	// Verify Alice's user row, owned resources, shares, and email invites are completely deleted
	assertZeroCount := func(model interface{}, query string, args ...interface{}) {
		t.Helper()
		var cnt int64
		if err := db.Unscoped().Model(model).Where(query, args...).Count(&cnt).Error; err != nil {
			t.Fatalf("count query %q: %v", query, err)
		}
		if cnt != 0 {
			t.Errorf("expected 0 rows for %T (%s), got %d", model, query, cnt)
		}
	}
	assertZeroCount(&models.User{}, "id = ?", aliceID)
	assertZeroCount(&models.Score{}, "owner_id = ?", aliceID)
	assertZeroCount(&models.Concert{}, "id = ?", aliceConcert.ID)
	assertZeroCount(&models.Band{}, "manager_id = ?", aliceID)
	assertZeroCount(&models.BandMember{}, "user_id = ? OR band_id = ?", aliceID, aliceBand.ID)
	assertZeroCount(&models.SharedUserScore{}, "score_id = ? OR user_id = ?", aliceScore.ID, aliceID)
	assertZeroCount(&models.SharedBandScore{}, "score_id = ? OR band_id = ?", aliceScore.ID, aliceBand.ID)
	assertZeroCount(&models.ShareScoreInvitation{}, "score_id = ?", aliceScore.ID)
	assertZeroCount(&models.SharedUserConcert{}, "concert_id = ? OR user_id = ?", aliceConcert.ID, aliceID)
	assertZeroCount(&models.SharedBandConcert{}, "concert_id = ? OR band_id = ?", aliceConcert.ID, aliceBand.ID)
	assertZeroCount(&models.ShareConcertInvitation{}, "concert_id = ? OR invitee_email = ?", aliceConcert.ID, "alice@dms.local")
	assertZeroCount(&models.BandInvitation{}, "invitee_email = ?", "alice@dms.local")
	assertZeroCount(&models.ConcertItem{}, "score_id = ?", aliceScore.ID)

	// Verify Bob's account, band, concert, and unaffected break item remain intact
	profBob, err := client.GetProfile(authCtx(bobToken), &userpb.GetProfileRequest{})
	if err != nil {
		t.Fatalf("expected Bob's session to stay valid, got %v", err)
	}
	if profBob.GetEmail() != "bob@dms.local" {
		t.Errorf("unexpected Bob profile email: %q", profBob.GetEmail())
	}

	var bobBandCount, bobConcertCount, bobItemCount int64
	db.Model(&models.Band{}).Where("id = ?", bobBand.ID).Count(&bobBandCount)
	db.Model(&models.Concert{}).Where("id = ?", bobConcert.ID).Count(&bobConcertCount)
	db.Model(&models.ConcertItem{}).Where("concert_id = ?", bobConcert.ID).Count(&bobItemCount)
	if bobBandCount != 1 || bobConcertCount != 1 || bobItemCount != 1 {
		t.Errorf("expected Bob's intact counts (1,1,1), got band=%d concert=%d item=%d", bobBandCount, bobConcertCount, bobItemCount)
	}

	// Verify Alice's existing JWT is rejected immediately by AuthInterceptor
	_, err = client.GetProfile(authCtx(aliceToken), &userpb.GetProfileRequest{})
	if st, ok := status.FromError(err); !ok || st.Code() != codes.Unauthenticated {
		t.Errorf("expected GetProfile with deleted user's JWT to fail Unauthenticated, got %v", err)
	}

	// Verify Alice's existing RefreshToken is rejected immediately
	_, err = client.RefreshToken(context.Background(), &userpb.RefreshTokenRequest{RefreshToken: aliceRefresh})
	if st, ok := status.FromError(err); !ok || st.Code() != codes.Unauthenticated {
		t.Errorf("expected RefreshToken for deleted user to fail Unauthenticated, got %v", err)
	}

	// Verify email address is freed for re-registration
	reregResp, err := client.RegisterUser(context.Background(), &userpb.RegisterUserRequest{
		Email:    "alice@dms.local",
		Password: "NewPassword1!",
		Name:     "Alice",
		Surname:  "Returned",
	})
	if err != nil {
		t.Fatalf("expected re-registration with freed email to succeed, got %v", err)
	}
	if reregResp.GetId() == 0 {
		t.Errorf("expected non-zero ID on re-registration")
	}
}
