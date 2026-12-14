package admin_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/admin"
	"github.com/ziomciopoziomcio/digital-music-stand/server/internal/models"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openAdminTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	var dialector gorm.Dialector
	if dsn := os.Getenv("TEST_POSTGRES_DSN"); dsn != "" {
		dialector = postgres.Open(dsn)
	} else {
		dialector = sqlite.Open(filepath.Join(t.TempDir(), "admin_test.db"))
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("failed to open test DB: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to get sql.DB: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	if err := db.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("failed to migrate User model: %v", err)
	}
	return db
}

func seedUserWithPassword(t *testing.T, db *gorm.DB, email, password, role, statusVal string) models.User {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt hash failed: %v", err)
	}
	u := models.User{
		Email:        email,
		PasswordHash: string(hash),
		Name:         "Test",
		Surname:      "Account",
		Role:         role,
		Status:       statusVal,
	}
	if err := db.Create(&u).Error; err != nil {
		t.Fatalf("failed to create user %s: %v", email, err)
	}
	return u
}

func doRequest(t *testing.T, method, url, email, password string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatalf("failed to build request: %v", err)
	}
	if email != "" || password != "" {
		req.SetBasicAuth(email, password)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HTTP request %s %s failed: %v", method, url, err)
	}
	return resp
}

func TestAdminServer_AuthAndUserTransitions(t *testing.T) {
	db := openAdminTestDB(t)
	seedUserWithPassword(t, db, "admin@dms.local", "AdminPass123!", "admin", "active")
	seedUserWithPassword(t, db, "pending-admin@dms.local", "AdminPass123!", "admin", "pending")
	seedUserWithPassword(t, db, "banned-admin@dms.local", "AdminPass123!", "admin", "banned")
	seedUserWithPassword(t, db, "user@dms.local", "UserPass123!", "user", "active")
	target := seedUserWithPassword(t, db, "musician@dms.local", "MusicianPass!", "user", "pending")

	srv := httptest.NewServer(admin.NewAdminServer(db, 0).Handler())
	defer srv.Close()

	t.Run("MissingBasicAuth_Returns401WithChallenge", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, srv.URL+"/admin/api/users", "", "")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", resp.StatusCode)
		}
		if !strings.Contains(resp.Header.Get("WWW-Authenticate"), "Basic") {
			t.Errorf("expected WWW-Authenticate Basic header, got %q", resp.Header.Get("WWW-Authenticate"))
		}
	})

	t.Run("WrongPasswordOrUnknownEmail_Returns401", func(t *testing.T) {
		resp1 := doRequest(t, http.MethodGet, srv.URL+"/admin/api/users", "admin@dms.local", "WrongPassword")
		resp1.Body.Close()
		if resp1.StatusCode != http.StatusUnauthorized {
			t.Errorf("wrong password: expected 401, got %d", resp1.StatusCode)
		}

		resp2 := doRequest(t, http.MethodGet, srv.URL+"/admin/api/users", "unknown@dms.local", "AdminPass123!")
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusUnauthorized {
			t.Errorf("unknown email: expected 401, got %d", resp2.StatusCode)
		}
	})

	t.Run("NonAdminAndInactiveAdmins_Return403", func(t *testing.T) {
		cases := []struct {
			email string
			pass  string
		}{
			{"user@dms.local", "UserPass123!"},
			{"pending-admin@dms.local", "AdminPass123!"},
			{"banned-admin@dms.local", "AdminPass123!"},
		}
		for _, tc := range cases {
			resp := doRequest(t, http.MethodGet, srv.URL+"/admin/api/users", tc.email, tc.pass)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("account %s: expected 403 Forbidden, got %d", tc.email, resp.StatusCode)
			}
		}
	})

	t.Run("ActiveAdmin_DashboardHTML", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, srv.URL+"/admin", "admin@dms.local", "AdminPass123!")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK for /admin, got %d", resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Errorf("expected text/html Content-Type, got %q", ct)
		}
	})

	t.Run("ActiveAdmin_ListUsersAndFilter", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, srv.URL+"/admin/api/users?status=pending", "admin@dms.local", "AdminPass123!")
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		var users []models.User
		if err := json.NewDecoder(resp.Body).Decode(&users); err != nil {
			t.Fatalf("decode users JSON: %v", err)
		}
		if len(users) != 2 {
			t.Fatalf("expected 2 pending users (pending-admin + musician), got %d", len(users))
		}
		for _, u := range users {
			if u.Status != "pending" {
				t.Errorf("expected status 'pending', got %q for %s", u.Status, u.Email)
			}
		}
	})

	t.Run("MethodGuard_ApproveReject", func(t *testing.T) {
		respA := doRequest(t, http.MethodGet, fmt.Sprintf("%s/admin/api/users/approve?id=%d", srv.URL, target.ID), "admin@dms.local", "AdminPass123!")
		respA.Body.Close()
		if respA.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("GET /approve: expected 405, got %d", respA.StatusCode)
		}

		respR := doRequest(t, http.MethodGet, fmt.Sprintf("%s/admin/api/users/reject?id=%d", srv.URL, target.ID), "admin@dms.local", "AdminPass123!")
		respR.Body.Close()
		if respR.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("GET /reject: expected 405, got %d", respR.StatusCode)
		}
	})

	t.Run("StatusTransitions_ApproveAndReject", func(t *testing.T) {
		approveURL := fmt.Sprintf("%s/admin/api/users/approve?id=%d", srv.URL, target.ID)
		resp := doRequest(t, http.MethodPost, approveURL, "admin@dms.local", "AdminPass123!")
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /approve: expected 200, got %d", resp.StatusCode)
		}

		var refreshed models.User
		if err := db.First(&refreshed, target.ID).Error; err != nil {
			t.Fatalf("query user after approve: %v", err)
		}
		if refreshed.Status != "active" {
			t.Fatalf("expected status 'active' after approve, got %q", refreshed.Status)
		}

		rejectURL := fmt.Sprintf("%s/admin/api/users/reject?id=%d", srv.URL, target.ID)
		resp2 := doRequest(t, http.MethodPost, rejectURL, "admin@dms.local", "AdminPass123!")
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("POST /reject: expected 200, got %d", resp2.StatusCode)
		}

		if err := db.First(&refreshed, target.ID).Error; err != nil {
			t.Fatalf("query user after reject: %v", err)
		}
		if refreshed.Status != "banned" {
			t.Fatalf("expected status 'banned' after reject, got %q", refreshed.Status)
		}
	})
}
