package profiles_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
	"github.com/ziomciopoziomcio/digital-music-stand/client/profiles"
)

func TestProfileManager_UUIDDirectorySeparationAndPIN(t *testing.T) {
	baseDir := t.TempDir()
	mgr, err := profiles.NewManager(baseDir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	p1, err := mgr.CreateProfile("Violinist", "1234", "#38bdf8")
	if err != nil {
		t.Fatalf("CreateProfile p1: %v", err)
	}
	p2, err := mgr.CreateProfile("Pianist", "", "#22c55e")
	if err != nil {
		t.Fatalf("CreateProfile p2: %v", err)
	}

	if _, err := uuid.Parse(p1.ID); err != nil {
		t.Errorf("p1.ID %q is not a valid UUID: %v", p1.ID, err)
	}
	if _, err := uuid.Parse(p2.ID); err != nil {
		t.Errorf("p2.ID %q is not a valid UUID: %v", p2.ID, err)
	}
	if p1.ID == p2.ID {
		t.Fatalf("profiles must have distinct UUIDs")
	}

	dir1 := mgr.GetProfilePath(p1.ID)
	dir2 := mgr.GetProfilePath(p2.ID)
	if dir1 == dir2 {
		t.Fatalf("profile paths must be distinct")
	}
	if _, err := os.Stat(filepath.Join(dir1, "scores")); err != nil {
		t.Errorf("expected scores subdir for p1: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir2, "scores")); err != nil {
		t.Errorf("expected scores subdir for p2: %v", err)
	}

	// Verify SHA-256 PIN hashing (not plaintext)
	sum := sha256.Sum256([]byte("1234"))
	expectedHash := hex.EncodeToString(sum[:])
	if p1.PinHash != expectedHash {
		t.Errorf("PinHash mismatch: got %q, want %q", p1.PinHash, expectedHash)
	}
	if p1.PinHash == "1234" {
		t.Errorf("PIN must not be stored in plaintext")
	}

	if !mgr.CheckIfHasPin(p1.ID) {
		t.Errorf("expected p1 CheckIfHasPin == true")
	}
	if mgr.CheckIfHasPin(p2.ID) {
		t.Errorf("expected p2 CheckIfHasPin == false")
	}
	if !mgr.VerifyPin(p1.ID, "1234") {
		t.Errorf("expected VerifyPin(p1, 1234) == true")
	}
	if mgr.VerifyPin(p1.ID, "9999") {
		t.Errorf("expected VerifyPin(p1, 9999) == false")
	}
	if !mgr.VerifyPin(p2.ID, "anything") {
		t.Errorf("expected empty-PIN profile to allow verification")
	}
	if mgr.VerifyPin("non-existent-id", "1234") {
		t.Errorf("expected non-existent profile PIN verification to return false")
	}

	// Update and clear PIN
	if err := mgr.UpdatePin(p1.ID, "4321"); err != nil {
		t.Fatalf("UpdatePin: %v", err)
	}
	if mgr.VerifyPin(p1.ID, "1234") || !mgr.VerifyPin(p1.ID, "4321") {
		t.Errorf("UpdatePin did not enforce new PIN")
	}
	if err := mgr.UpdatePin(p1.ID, ""); err != nil {
		t.Fatalf("UpdatePin clear: %v", err)
	}
	if mgr.CheckIfHasPin(p1.ID) {
		t.Errorf("expected CheckIfHasPin == false after clearing PIN")
	}

	// Delete profile removes folder & registry entry
	if err := mgr.DeleteProfile(p2.ID); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	if _, err := os.Stat(dir2); !os.IsNotExist(err) {
		t.Errorf("expected p2 directory to be removed, stat err=%v", err)
	}
	remaining, err := mgr.GetProfiles()
	if err != nil || len(remaining) != 1 || remaining[0].ID != p1.ID {
		t.Fatalf("expected only p1 remaining after deletion, got %+v (err=%v)", remaining, err)
	}
}

func TestProfileManager_ZeroCrossProfileLeakage(t *testing.T) {
	baseDir := t.TempDir()
	mgr, err := profiles.NewManager(baseDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	pA, err := mgr.CreateProfile("Profile A", "1111", "#ff0000")
	if err != nil {
		t.Fatalf("CreateProfile A: %v", err)
	}
	pB, err := mgr.CreateProfile("Profile B", "2222", "#0000ff")
	if err != nil {
		t.Fatalf("CreateProfile B: %v", err)
	}

	dirA := mgr.GetProfilePath(pA.ID)
	dirB := mgr.GetProfilePath(pB.ID)

	dbA, err := localdb.NewDBManager(filepath.Join(dirA, "local.db"))
	if err != nil {
		t.Fatalf("NewDBManager A: %v", err)
	}
	t.Cleanup(func() { _ = dbA.Close() })

	dbB, err := localdb.NewDBManager(filepath.Join(dirB, "local.db"))
	if err != nil {
		t.Fatalf("NewDBManager B: %v", err)
	}
	t.Cleanup(func() { _ = dbB.Close() })

	// Create a source PDF in temp dir and isolate cwd for AddScore("./scores")
	srcPDF := filepath.Join(baseDir, "sample.pdf")
	if err := os.WriteFile(srcPDF, []byte("%PDF-1.4\n%%EOF\n"), 0644); err != nil {
		t.Fatalf("write sample pdf: %v", err)
	}

	t.Chdir(dirA)
	scoreAID, err := dbA.AddScore("Profile A Concerto", srcPDF)
	if err != nil {
		t.Fatalf("dbA.AddScore: %v", err)
	}
	if err := dbA.AddRecording(scoreAID, "Take 1", "Hall A", filepath.Join(dirA, "take1.pcm")); err != nil {
		t.Fatalf("dbA.AddRecording: %v", err)
	}

	// Verify Profile B has zero scores and zero recordings
	scoresB, err := dbB.GetScores()
	if err != nil {
		t.Fatalf("dbB.GetScores: %v", err)
	}
	if len(scoresB) != 0 {
		t.Fatalf("cross-profile leakage: Profile B saw %d scores from Profile A", len(scoresB))
	}
	recsB, err := dbB.GetRecordingsForScore(scoreAID)
	if err != nil {
		t.Fatalf("dbB.GetRecordingsForScore: %v", err)
	}
	if len(recsB) != 0 {
		t.Fatalf("cross-profile leakage: Profile B saw %d recordings from Profile A", len(recsB))
	}

	// Verify Profile A has its own score and recording intact
	scoresA, err := dbA.GetScores()
	if err != nil || len(scoresA) != 1 || scoresA[0].ID != scoreAID {
		t.Fatalf("expected 1 score in Profile A, got %+v (err=%v)", scoresA, err)
	}
	recsA, err := dbA.GetRecordingsForScore(scoreAID)
	if err != nil || len(recsA) != 1 || recsA[0].Name != "Take 1" {
		t.Fatalf("expected 1 recording in Profile A, got %+v (err=%v)", recsA, err)
	}
}

func TestProfileManager_RenameAndGetProfile(t *testing.T) {
	baseDir := t.TempDir()
	mgr, err := profiles.NewManager(baseDir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	if _, err := mgr.CreateProfile("   ", "", "blue"); err == nil {
		t.Fatalf("expected CreateProfile to reject whitespace-only name")
	}

	created, err := mgr.CreateProfile("Soloist", "5678", "purple")
	if err != nil {
		t.Fatalf("CreateProfile failed: %v", err)
	}

	markerFile := filepath.Join(mgr.GetProfilePath(created.ID), "marker.txt")
	if err := os.WriteFile(markerFile, []byte("keep-me"), 0644); err != nil {
		t.Fatalf("write marker file: %v", err)
	}

	got, err := mgr.GetProfile(created.ID)
	if err != nil {
		t.Fatalf("GetProfile failed: %v", err)
	}
	if got.Name != "Soloist" || got.Color != "purple" || got.PinHash != created.PinHash {
		t.Fatalf("unexpected GetProfile result: %+v", got)
	}

	if _, err := mgr.GetProfile("missing-id"); err == nil {
		t.Errorf("expected GetProfile for missing ID to fail")
	}

	if err := mgr.RenameProfile(created.ID, "  Concertmaster  "); err != nil {
		t.Fatalf("RenameProfile failed: %v", err)
	}

	renamed, err := mgr.GetProfile(created.ID)
	if err != nil {
		t.Fatalf("GetProfile after rename failed: %v", err)
	}
	if renamed.Name != "Concertmaster" {
		t.Errorf("expected trimmed name 'Concertmaster', got %q", renamed.Name)
	}
	if renamed.ID != created.ID || renamed.Color != created.Color || renamed.PinHash != created.PinHash {
		t.Errorf("RenameProfile altered immutable/unrelated fields: got %+v, want metadata from %+v", renamed, created)
	}
	if !mgr.VerifyPin(created.ID, "5678") {
		t.Errorf("expected PIN to remain valid after rename")
	}
	if data, err := os.ReadFile(markerFile); err != nil || string(data) != "keep-me" {
		t.Errorf("expected profile files to be preserved after rename, err=%v data=%q", err, string(data))
	}

	for _, bad := range []string{"", "   \t\n  "} {
		if err := mgr.RenameProfile(created.ID, bad); err == nil {
			t.Errorf("expected RenameProfile(%q) to fail", bad)
		}
	}
	if err := mgr.RenameProfile("unknown-id", "Valid Name"); err == nil {
		t.Errorf("expected RenameProfile for unknown ID to fail")
	}
}

func TestProfileManager_DeleteLastProfileValidJSONAndClosedDB(t *testing.T) {
	baseDir := t.TempDir()
	mgr, err := profiles.NewManager(baseDir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	p, err := mgr.CreateProfile("Temporary", "1234", "green")
	if err != nil {
		t.Fatalf("CreateProfile failed: %v", err)
	}

	profileDir := mgr.GetProfilePath(p.ID)
	dbMgr, err := localdb.NewDBManager(filepath.Join(profileDir, "musicstand.db"))
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}

	srcPDF := filepath.Join(profileDir, "scores", "test.pdf")
	if err := os.WriteFile(srcPDF, []byte("%PDF-1.4\n%%EOF\n"), 0644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	if _, err := dbMgr.AddConcert("Recital", "Hall", "2026-06-01", nil); err != nil {
		_ = dbMgr.Close()
		t.Fatalf("AddConcert failed: %v", err)
	}
	if err := dbMgr.Close(); err != nil {
		t.Fatalf("Close DB before DeleteProfile failed: %v", err)
	}

	if err := mgr.DeleteProfile(p.ID); err != nil {
		t.Fatalf("DeleteProfile failed: %v", err)
	}
	if _, err := os.Stat(profileDir); !os.IsNotExist(err) {
		t.Errorf("expected profile dir to be deleted, stat err=%v", err)
	}

	remaining, err := mgr.GetProfiles()
	if err != nil {
		t.Fatalf("GetProfiles after deleting last profile failed: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected 0 remaining profiles, got %d", len(remaining))
	}

	rawRegistry, err := os.ReadFile(filepath.Join(baseDir, "profiles.json"))
	if err != nil {
		t.Fatalf("read profiles.json: %v", err)
	}
	if trimmed := strings.TrimSpace(string(rawRegistry)); trimmed != "[]" {
		t.Errorf("expected profiles.json to contain '[]', got %q", trimmed)
	}

	if err := mgr.DeleteProfile("non-existent"); err == nil {
		t.Errorf("expected deleting unknown profile to return an error")
	}
}
