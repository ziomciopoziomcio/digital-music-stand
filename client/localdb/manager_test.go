package localdb

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func openLocalTestDB(t *testing.T) *DBManager {
	t.Helper()
	workDir := t.TempDir()
	t.Chdir(workDir)

	dbPath := filepath.Join(workDir, "test_stand.db")
	mgr, err := NewDBManager(dbPath)
	if err != nil {
		t.Fatalf("NewDBManager failed: %v", err)
	}
	t.Cleanup(func() {
		_ = mgr.Close()
	})
	return mgr
}

func TestDBManager_ScoreLifecycleAndAlias(t *testing.T) {
	mgr := openLocalTestDB(t)

	srcFile := filepath.Join(t.TempDir(), "etude.pdf")
	if err := os.WriteFile(srcFile, []byte("%PDF-1.4\n%%EOF\n"), 0644); err != nil {
		t.Fatalf("write source file: %v", err)
	}

	id, err := mgr.AddScore("Chopin Etude", srcFile)
	if err != nil {
		t.Fatalf("AddScore: %v", err)
	}

	scores, err := mgr.GetScores()
	if err != nil || len(scores) != 1 {
		t.Fatalf("GetScores: got %+v, err=%v", scores, err)
	}
	if scores[0].DisplayTitle() != "Chopin Etude" {
		t.Errorf("DisplayTitle mismatch: got %q", scores[0].DisplayTitle())
	}

	// Set checksum then update title -> checksum must clear for sync push
	if err := mgr.SyncScoreFromServer(id, "Chopin Etude", scores[0].FilePath, "chk-1", true); err != nil {
		t.Fatalf("SyncScoreFromServer: %v", err)
	}
	if err := mgr.SetScoreAlias(id, "My Warmup Etude"); err != nil {
		t.Fatalf("SetScoreAlias: %v", err)
	}
	if err := mgr.UpdateScore(id, "Chopin Etude Op. 10"); err != nil {
		t.Fatalf("UpdateScore: %v", err)
	}

	scores, err = mgr.GetScores()
	if err != nil || len(scores) != 1 {
		t.Fatalf("GetScores after update: %+v, err=%v", scores, err)
	}
	if scores[0].Checksum != "" {
		t.Errorf("expected checksum cleared on UpdateScore, got %q", scores[0].Checksum)
	}
	if scores[0].DisplayTitle() != "My Warmup Etude" {
		t.Errorf("expected DisplayTitle to prefer LocalAlias, got %q", scores[0].DisplayTitle())
	}

	// Server overwrite preserves LocalAlias
	if err := mgr.SyncScoreFromServer(id, "Server Renamed Title", scores[0].FilePath, "chk-2", true); err != nil {
		t.Fatalf("SyncScoreFromServer overwrite: %v", err)
	}
	scores, _ = mgr.GetScores()
	if scores[0].Title != "Server Renamed Title" || scores[0].LocalAlias != "My Warmup Etude" {
		t.Errorf("local_alias did not survive server overwrite: %+v", scores[0])
	}

	// Soft deletion
	if err := mgr.MarkScoreDeleted(id); err != nil {
		t.Fatalf("MarkScoreDeleted: %v", err)
	}
	activeScores, _ := mgr.GetScores()
	if len(activeScores) != 0 {
		t.Errorf("expected soft-deleted score hidden from GetScores, got %d", len(activeScores))
	}
	deletedIDs, err := mgr.GetDeletedScoreIDs()
	if err != nil || len(deletedIDs) != 1 || deletedIDs[0] != id {
		t.Errorf("GetDeletedScoreIDs: got %+v, err=%v", deletedIDs, err)
	}

	// Hard deletion removes row and local PDF file
	copiedPath := scores[0].FilePath
	if err := mgr.HardDeleteScore(id); err != nil {
		t.Fatalf("HardDeleteScore: %v", err)
	}
	if _, err := os.Stat(copiedPath); !os.IsNotExist(err) {
		t.Errorf("expected local score file %s to be deleted, err=%v", copiedPath, err)
	}
	deletedIDs, _ = mgr.GetDeletedScoreIDs()
	if len(deletedIDs) != 0 {
		t.Errorf("expected 0 deleted IDs after HardDeleteScore, got %d", len(deletedIDs))
	}
}

func TestDBManager_ConcertLifecycleAndAliasCustomTitleSurvival(t *testing.T) {
	mgr := openLocalTestDB(t)

	srcFile := filepath.Join(t.TempDir(), "piece.pdf")
	_ = os.WriteFile(srcFile, []byte("%PDF-1.4\n%%EOF\n"), 0644)
	scoreID, err := mgr.AddScore("Symphony No. 5", srcFile)
	if err != nil {
		t.Fatalf("AddScore: %v", err)
	}

	breakMin := 15
	concertID, err := mgr.AddConcert("Spring Gala", "Philharmonic", "2026-05-01 19:00", []SetlistItem{
		{ScoreID: &scoreID},
		{BreakMin: &breakMin, CustomTitle: "Intermission"},
	})
	if err != nil {
		t.Fatalf("AddConcert: %v", err)
	}

	if err := mgr.SetConcertAlias(concertID, "Main Stage Gala"); err != nil {
		t.Fatalf("SetConcertAlias: %v", err)
	}

	concerts, err := mgr.GetConcerts()
	if err != nil || len(concerts) != 1 {
		t.Fatalf("GetConcerts: %+v err=%v", concerts, err)
	}
	if concerts[0].DisplayName() != "Main Stage Gala" {
		t.Errorf("expected DisplayName 'Main Stage Gala', got %q", concerts[0].DisplayName())
	}
	if len(concerts[0].Items) != 2 || concerts[0].Items[1].CustomTitle != "Intermission" {
		t.Fatalf("unexpected concert items: %+v", concerts[0].Items)
	}

	// Simulate server sync overwriting concert name and sending items without custom_title
	remoteItems := []ConcertItem{
		{ID: "ri-1", SortOrder: 1, ScoreID: &scoreID},
		{ID: "ri-2", SortOrder: 2, BreakMin: &breakMin, CustomTitle: ""},
	}
	if err := mgr.SyncConcertFromServer(concertID, "Server Gala Name", "Hall B", "2026-05-01 20:00", "chk-c2", remoteItems, false, false); err != nil {
		t.Fatalf("SyncConcertFromServer: %v", err)
	}

	concerts, err = mgr.GetConcerts()
	if err != nil || len(concerts) != 1 {
		t.Fatalf("GetConcerts after sync: %+v err=%v", concerts, err)
	}
	if concerts[0].Name != "Server Gala Name" {
		t.Errorf("expected server Name updated, got %q", concerts[0].Name)
	}
	if concerts[0].LocalAlias != "Main Stage Gala" {
		t.Errorf("expected LocalAlias preserved across server sync, got %q", concerts[0].LocalAlias)
	}
	if len(concerts[0].Items) != 2 || concerts[0].Items[1].CustomTitle != "Intermission" {
		t.Errorf("expected CustomTitle 'Intermission' preserved across server sync, got %+v", concerts[0].Items)
	}

	// Soft delete
	if err := mgr.MarkConcertDeleted(concertID); err != nil {
		t.Fatalf("MarkConcertDeleted: %v", err)
	}
	active, _ := mgr.GetConcerts()
	if len(active) != 0 {
		t.Errorf("expected 0 active concerts after soft delete, got %d", len(active))
	}
	delIDs, _ := mgr.GetDeletedConcertIDs()
	if len(delIDs) != 1 || delIDs[0] != concertID {
		t.Errorf("expected soft-deleted concert ID in GetDeletedConcertIDs, got %+v", delIDs)
	}
}

// TestDBManager_OnDeleteCascade verifies whether SQLite ON DELETE CASCADE is actually
// enforced on concert_items when HardDeleteConcert removes the parent concert row.
func TestDBManager_OnDeleteCascade(t *testing.T) {
	mgr := openLocalTestDB(t)

	breakMin := 10
	concertID, err := mgr.AddConcert("Cascade Test", "Room 1", "18:00", []SetlistItem{
		{BreakMin: &breakMin, CustomTitle: "Pause 1"},
		{BreakMin: &breakMin, CustomTitle: "Pause 2"},
	})
	if err != nil {
		t.Fatalf("AddConcert: %v", err)
	}

	var beforeCount int
	if err := mgr.db.QueryRow("SELECT COUNT(*) FROM concert_items WHERE concert_id = ?", concertID).Scan(&beforeCount); err != nil {
		t.Fatalf("count before delete: %v", err)
	}
	if beforeCount != 2 {
		t.Fatalf("expected 2 concert_items before delete, got %d", beforeCount)
	}

	if err := mgr.HardDeleteConcert(concertID); err != nil {
		t.Fatalf("HardDeleteConcert: %v", err)
	}

	var afterCount int
	if err := mgr.db.QueryRow("SELECT COUNT(*) FROM concert_items WHERE concert_id = ?", concertID).Scan(&afterCount); err != nil {
		t.Fatalf("count after delete: %v", err)
	}
	if afterCount != 0 {
		t.Fatalf("ON DELETE CASCADE not enforced: %d orphaned rows remain in concert_items after HardDeleteConcert (likely missing PRAGMA foreign_keys = ON)", afterCount)
	}
}

func TestDBManager_ForeignKeysEnabledAcrossPoolAndSharedScoreRef(t *testing.T) {
	mgr := openLocalTestDB(t)

	// Verify PRAGMA foreign_keys is enabled on multiple concurrently held pooled connections.
	ctx := context.Background()
	c1, err := mgr.db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn 1: %v", err)
	}
	defer c1.Close()

	c2, err := mgr.db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn 2: %v", err)
	}
	defer c2.Close()

	for i, c := range []*struct {
		name string
		exec func() (int, error)
	}{
		{"conn1", func() (int, error) {
			var fk int
			return fk, c1.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk)
		}},
		{"conn2", func() (int, error) {
			var fk int
			return fk, c2.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk)
		}},
	} {
		fk, err := c.exec()
		if err != nil || fk != 1 {
			t.Fatalf("%s (#%d) expected PRAGMA foreign_keys = 1, got %d (err=%v)", c.name, i, fk, err)
		}
	}

	// SyncConcertFromServer must accept a remote score_id not yet present in local scores.
	remoteScoreID := "shared-score-not-local"
	err = mgr.SyncConcertFromServer("c-shared", "Shared Concert", "Hall", "2026-06-01 20:00", "chk-1", []ConcertItem{
		{ID: "ci-shared-1", SortOrder: 1, ScoreID: &remoteScoreID},
	}, false, false)
	if err != nil {
		t.Fatalf("SyncConcertFromServer with non-local score_id failed: %v", err)
	}

	if err := mgr.HardDeleteConcert("c-shared"); err != nil {
		t.Fatalf("HardDeleteConcert: %v", err)
	}
	var remaining int
	if err := mgr.db.QueryRow("SELECT COUNT(*) FROM concert_items WHERE concert_id = 'c-shared'").Scan(&remaining); err != nil {
		t.Fatalf("count remaining items: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("expected 0 concert_items after HardDeleteConcert cascade, got %d", remaining)
	}
}

func TestDBManager_ScoreFoldersCRUDAndSyncPreservation(t *testing.T) {
	mgr := openLocalTestDB(t)
	scoresDir := filepath.Join(t.TempDir(), "scores")
	mgr.SetScoresDir(scoresDir)

	if got := NormalizeFolderPath(" \\Classical / Bach\\./ "); got != "Classical/Bach" {
		t.Fatalf("NormalizeFolderPath unexpected: %q", got)
	}
	if got := ParentFolder("Classical/Bach/Partitas"); got != "Classical/Bach" {
		t.Fatalf("ParentFolder unexpected: %q", got)
	}
	if got := ParentFolder("Classical"); got != "" {
		t.Fatalf("ParentFolder root-level unexpected: %q", got)
	}

	if err := mgr.CreateFolder("Classical/Bach"); err != nil {
		t.Fatalf("CreateFolder nested: %v", err)
	}
	if err := mgr.CreateFolder("Jazz"); err != nil {
		t.Fatalf("CreateFolder Jazz: %v", err)
	}

	folders, err := mgr.GetFolders()
	if err != nil {
		t.Fatalf("GetFolders: %v", err)
	}
	if len(folders) != 3 {
		t.Fatalf("expected 3 folders (Classical, Classical/Bach, Jazz), got %v", folders)
	}
	rootChildren := ChildFolders(folders, "")
	if len(rootChildren) != 2 || rootChildren[0] != "Classical" || rootChildren[1] != "Jazz" {
		t.Fatalf("unexpected root ChildFolders: %v", rootChildren)
	}
	classicalChildren := ChildFolders(folders, "Classical")
	if len(classicalChildren) != 1 || classicalChildren[0] != "Classical/Bach" {
		t.Fatalf("unexpected Classical ChildFolders: %v", classicalChildren)
	}

	srcPDF := filepath.Join(t.TempDir(), "partita.pdf")
	if err := os.WriteFile(srcPDF, []byte("%PDF-1.4\n%%EOF\n"), 0644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	scoreID, err := mgr.AddScoreInFolder("Partita No. 2", srcPDF, "Classical/Bach")
	if err != nil {
		t.Fatalf("AddScoreInFolder: %v", err)
	}

	// Simulate synced checksum and verify folder rename updates subtree without clearing checksum
	if _, err := mgr.db.Exec("UPDATE scores SET checksum = 'chk-123' WHERE id = ?", scoreID); err != nil {
		t.Fatalf("set checksum: %v", err)
	}
	if err := mgr.RenameFolder("Classical", "Baroque"); err != nil {
		t.Fatalf("RenameFolder: %v", err)
	}

	scores, err := mgr.GetScores()
	if err != nil || len(scores) != 1 {
		t.Fatalf("GetScores after RenameFolder: %+v err=%v", scores, err)
	}
	if scores[0].Folder != "Baroque/Bach" || scores[0].Checksum != "chk-123" {
		t.Fatalf("expected Folder='Baroque/Bach' and preserved checksum, got %+v", scores[0])
	}

	// Verify SyncScoreFromServer preserves local Folder assignment
	if err := mgr.SyncScoreFromServer(scoreID, "Partita No. 2 (Urtext)", scores[0].FilePath, "chk-456", true); err != nil {
		t.Fatalf("SyncScoreFromServer: %v", err)
	}
	scores, err = mgr.GetScores()
	if err != nil || len(scores) != 1 {
		t.Fatalf("GetScores after sync: %+v err=%v", scores, err)
	}
	if scores[0].Folder != "Baroque/Bach" || scores[0].Title != "Partita No. 2 (Urtext)" {
		t.Fatalf("expected SyncScoreFromServer to preserve folder while updating title, got %+v", scores[0])
	}

	// Move to Jazz and verify checksum stays intact
	if err := mgr.MoveScoreToFolder(scoreID, "Jazz"); err != nil {
		t.Fatalf("MoveScoreToFolder: %v", err)
	}
	scores, _ = mgr.GetScores()
	if scores[0].Folder != "Jazz" || scores[0].Checksum != "chk-456" {
		t.Fatalf("expected Folder='Jazz' and preserved checksum 'chk-456', got %+v", scores[0])
	}

	// Move back into Baroque/Bach, then delete Baroque/Bach -> score moves up to Baroque
	if err := mgr.MoveScoreToFolder(scoreID, "Baroque/Bach"); err != nil {
		t.Fatalf("MoveScoreToFolder Baroque/Bach: %v", err)
	}
	if err := mgr.DeleteFolder("Baroque/Bach"); err != nil {
		t.Fatalf("DeleteFolder Baroque/Bach: %v", err)
	}
	scores, _ = mgr.GetScores()
	if scores[0].Folder != "Baroque" {
		t.Fatalf("expected score moved to parent 'Baroque', got %q", scores[0].Folder)
	}

	// Delete Baroque -> score moves up to root ""
	if err := mgr.DeleteFolder("Baroque"); err != nil {
		t.Fatalf("DeleteFolder Baroque: %v", err)
	}
	scores, _ = mgr.GetScores()
	if scores[0].Folder != "" {
		t.Fatalf("expected score moved to root '', got %q", scores[0].Folder)
	}
}
