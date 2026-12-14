package auth_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/auth"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/models"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const testJWTSecret = "test-hmac-secret-key-2026"

func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	var dialector gorm.Dialector
	if dsn := os.Getenv("TEST_POSTGRES_DSN"); dsn != "" {
		dialector = postgres.Open(dsn)
	} else {
		dbPath := filepath.Join(t.TempDir(), "auth_test.db")
		dialector = sqlite.Open(dbPath)
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("failed to open test database: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to get sql.DB: %v", err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})

	if err := db.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("failed to migrate User model: %v", err)
	}
	return db
}

func seedTestUser(t *testing.T, db *gorm.DB, email, statusVal, role string) models.User {
	t.Helper()
	u := models.User{
		Email:        email,
		PasswordHash: "hashed-password",
		Name:         "Test",
		Surname:      "User",
		Status:       statusVal,
		Role:         role,
	}
	if err := db.Create(&u).Error; err != nil {
		t.Fatalf("failed to seed user %s: %v", email, err)
	}
	return u
}

func signToken(t *testing.T, secret string, method jwt.SigningMethod, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(method, claims)
	var key interface{} = []byte(secret)
	if method == jwt.SigningMethodNone {
		key = jwt.UnsafeAllowNoneSignatureType
	}
	signed, err := tok.SignedString(key)
	if err != nil {
		t.Fatalf("failed to sign test JWT: %v", err)
	}
	return signed
}

type mockServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (m *mockServerStream) Context() context.Context {
	return m.ctx
}

func TestAuthInterceptors_TokenValidationAndRevocation(t *testing.T) {
	db := openTestDB(t)
	activeUser := seedTestUser(t, db, "active@example.com", "active", "user")

	unary := auth.NewAuthInterceptor(testJWTSecret, db)
	stream := auth.NewStreamAuthInterceptor(testJWTSecret, db)

	protectedUnaryInfo := &grpc.UnaryServerInfo{FullMethod: "/digital_music_stand.user.UserService/GetProfile"}
	protectedStreamInfo := &grpc.StreamServerInfo{FullMethod: "/digital_music_stand.sync.LiveSyncService/SyncConcertStream"}

	validToken := signToken(t, testJWTSecret, jwt.SigningMethodHS256, jwt.MapClaims{
		"sub":  activeUser.ID,
		"role": activeUser.Role,
		"exp":  time.Now().Add(time.Hour).Unix(),
		"type": "access",
	})
	expiredToken := signToken(t, testJWTSecret, jwt.SigningMethodHS256, jwt.MapClaims{
		"sub":  activeUser.ID,
		"role": activeUser.Role,
		"exp":  time.Now().Add(-time.Minute).Unix(),
		"type": "access",
	})
	tamperedSecretToken := signToken(t, "wrong-secret-key", jwt.SigningMethodHS256, jwt.MapClaims{
		"sub":  activeUser.ID,
		"role": activeUser.Role,
		"exp":  time.Now().Add(time.Hour).Unix(),
	})
	noneAlgToken := signToken(t, testJWTSecret, jwt.SigningMethodNone, jwt.MapClaims{
		"sub": activeUser.ID,
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	nonExistentUserToken := signToken(t, testJWTSecret, jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": 999999,
		"exp": time.Now().Add(time.Hour).Unix(),
	})

	invokeUnary := func(ctx context.Context) (uint, error) {
		var capturedID uint
		_, err := unary(ctx, nil, protectedUnaryInfo, func(handlerCtx context.Context, req interface{}) (interface{}, error) {
			id, err := auth.GetUserIDFromContext(handlerCtx)
			if err != nil {
				return nil, err
			}
			capturedID = id
			return "ok", nil
		})
		return capturedID, err
	}

	invokeStream := func(ctx context.Context) (uint, error) {
		var capturedID uint
		err := stream(nil, &mockServerStream{ctx: ctx}, protectedStreamInfo, func(srv interface{}, ss grpc.ServerStream) error {
			id, err := auth.GetUserIDFromContext(ss.Context())
			if err != nil {
				return err
			}
			capturedID = id
			return nil
		})
		return capturedID, err
	}

	t.Run("ValidActiveUserToken", func(t *testing.T) {
		ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+validToken))
		uid, err := invokeUnary(ctx)
		if err != nil || uid != activeUser.ID {
			t.Fatalf("unary valid token failed: uid=%d err=%v", uid, err)
		}
		suid, err := invokeStream(ctx)
		if err != nil || suid != activeUser.ID {
			t.Fatalf("stream valid token failed: uid=%d err=%v", suid, err)
		}
	})

	cases := []struct {
		name     string
		ctx      context.Context
		wantCode codes.Code
	}{
		{
			name:     "MissingMetadata",
			ctx:      context.Background(),
			wantCode: codes.Unauthenticated,
		},
		{
			name:     "MissingAuthorizationHeader",
			ctx:      metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-other", "123")),
			wantCode: codes.Unauthenticated,
		},
		{
			name:     "ExpiredToken",
			ctx:      metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+expiredToken)),
			wantCode: codes.Unauthenticated,
		},
		{
			name:     "TamperedHMACSignature",
			ctx:      metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+tamperedSecretToken)),
			wantCode: codes.Unauthenticated,
		},
		{
			name:     "TamperedPayloadCharacter",
			ctx:      metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+validToken+"tamper")),
			wantCode: codes.Unauthenticated,
		},
		{
			name:     "UnexpectedNoneSigningMethod",
			ctx:      metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+noneAlgToken)),
			wantCode: codes.Unauthenticated,
		},
		{
			name:     "NonExistentUser",
			ctx:      metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+nonExistentUserToken)),
			wantCode: codes.Unauthenticated,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := invokeUnary(tc.ctx); status.Code(err) != tc.wantCode {
				t.Errorf("unary %s: got code %v (err=%v), want %v", tc.name, status.Code(err), err, tc.wantCode)
			}
			if _, err := invokeStream(tc.ctx); status.Code(err) != tc.wantCode {
				t.Errorf("stream %s: got code %v (err=%v), want %v", tc.name, status.Code(err), err, tc.wantCode)
			}
		})
	}

	t.Run("LiveDBRevocation_ActiveToBannedAndPending", func(t *testing.T) {
		ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+validToken))

		if _, err := invokeUnary(ctx); err != nil {
			t.Fatalf("expected active user to succeed initially, got %v", err)
		}

		if err := db.Model(&models.User{}).Where("id = ?", activeUser.ID).Update("status", "banned").Error; err != nil {
			t.Fatalf("failed to update user status to banned: %v", err)
		}
		if _, err := invokeUnary(ctx); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("unary banned user: got code %v, want PermissionDenied", status.Code(err))
		}
		if _, err := invokeStream(ctx); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("stream banned user: got code %v, want PermissionDenied", status.Code(err))
		}

		if err := db.Model(&models.User{}).Where("id = ?", activeUser.ID).Update("status", "pending").Error; err != nil {
			t.Fatalf("failed to update user status to pending: %v", err)
		}
		if _, err := invokeUnary(ctx); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("unary pending user: got code %v, want PermissionDenied", status.Code(err))
		}
		if _, err := invokeStream(ctx); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("stream pending user: got code %v, want PermissionDenied", status.Code(err))
		}
	})
}

func TestAuthInterceptors_AllowlistEnforcement(t *testing.T) {
	db := openTestDB(t)
	unary := auth.NewAuthInterceptor(testJWTSecret, db)
	stream := auth.NewStreamAuthInterceptor(testJWTSecret, db)

	unprotected := []string{
		"/digital_music_stand.user.UserService/RegisterUser",
		"/digital_music_stand.user.UserService/LoginUser",
		"/digital_music_stand.user.UserService/ResetPassword",
		"/digital_music_stand.user.UserService/RefreshToken",
	}

	for _, method := range unprotected {
		t.Run("Allow_"+method, func(t *testing.T) {
			called := false
			_, err := unary(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: method}, func(ctx context.Context, req interface{}) (interface{}, error) {
				called = true
				return "allowed", nil
			})
			if err != nil || !called {
				t.Fatalf("unary unprotected method %s failed: called=%v err=%v", method, called, err)
			}

			streamCalled := false
			err = stream(nil, &mockServerStream{ctx: context.Background()}, &grpc.StreamServerInfo{FullMethod: method}, func(srv interface{}, ss grpc.ServerStream) error {
				streamCalled = true
				return nil
			})
			if err != nil || !streamCalled {
				t.Fatalf("stream unprotected method %s failed: called=%v err=%v", method, streamCalled, err)
			}
		})
	}

	protected := []string{
		"/digital_music_stand.user.UserService/GetProfile",
		"/digital_music_stand.user.UserService/ListUsers",
		"/digital_music_stand.score.ScoreService/ListMyScores",
		"/digital_music_stand.concert.ConcertService/ListMyConcerts",
		"/digital_music_stand.sync.LiveSyncService/SyncConcertStream",
	}

	for _, method := range protected {
		t.Run("Protect_"+method, func(t *testing.T) {
			_, err := unary(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: method}, func(ctx context.Context, req interface{}) (interface{}, error) {
				t.Fatalf("protected unary method %s must not invoke handler without token", method)
				return nil, nil
			})
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("protected unary method %s: got code %v, want Unauthenticated", method, status.Code(err))
			}

			err = stream(nil, &mockServerStream{ctx: context.Background()}, &grpc.StreamServerInfo{FullMethod: method}, func(srv interface{}, ss grpc.ServerStream) error {
				t.Fatalf("protected stream method %s must not invoke handler without token", method)
				return nil
			})
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("protected stream method %s: got code %v, want Unauthenticated", method, status.Code(err))
			}
		})
	}
}
