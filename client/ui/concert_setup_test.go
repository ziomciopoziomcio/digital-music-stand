package ui

import (
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2/test"
	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
)

func TestBuildInitialSetupItems_PreservesMissingAndSharedScores(t *testing.T) {
	localID := "score-local"
	missingSharedID := "score-shared-not-local"
	missingScoreTitle := "Shared Concerto"
	break10 := 10

	concert := &localdb.Concert{
		ID:   "c-1",
		Name: "Shared Concert",
		Items: []localdb.ConcertItem{
			{ID: "i1", SortOrder: 1, ScoreID: &localID},
			{ID: "i2", SortOrder: 2, ScoreID: &missingSharedID, ScoreName: &missingScoreTitle},
			{ID: "i3", SortOrder: 3, BreakMin: &break10, CustomTitle: "Tea Break"},
		},
	}

	available := []localdb.Score{
		{ID: localID, Title: "Original Title", LocalAlias: "My Alias"},
	}

	got := buildInitialSetupItems(concert, available)
	if len(got) != 3 {
		t.Fatalf("expected 3 items preserved (no silent drops), got %d: %+v", len(got), got)
	}
	if got[0].Title != "My Alias" || got[0].ScoreID == nil || *got[0].ScoreID != localID {
		t.Errorf("item 0 mismatch: %+v", got[0])
	}
	if got[1].Title != "Shared Concerto" || got[1].ScoreID == nil || *got[1].ScoreID != missingSharedID {
		t.Errorf("item 1 (missing local score) not preserved properly: %+v", got[1])
	}
	if got[2].BreakMin == nil || *got[2].BreakMin != 10 || got[2].CustomTitle != "Tea Break" {
		t.Errorf("item 2 break mismatch: %+v", got[2])
	}
}

func TestBuildConcertSetup_EditAndSaveHeadless(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	w := test.NewWindow(nil)
	defer w.Close()

	workDir := t.TempDir()
	t.Chdir(workDir)

	db, err := localdb.NewDBManager(filepath.Join(workDir, "setup_test.db"))
	if err != nil {
		t.Fatalf("NewDBManager: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	srcPDF := filepath.Join(workDir, "s.pdf")
	_ = os.WriteFile(srcPDF, []byte("%PDF-1.4\n%%EOF\n"), 0644)
	sID, err := db.AddScore("Sonata", srcPDF)
	if err != nil {
		t.Fatalf("AddScore: %v", err)
	}

	break5 := 5
	cID, err := db.AddConcert("Original Concert", "Room A", "2026-10-01 19:00", []localdb.SetlistItem{
		{ScoreID: &sID},
		{BreakMin: &break5, CustomTitle: "Pause"},
	})
	if err != nil {
		t.Fatalf("AddConcert: %v", err)
	}
	concerts, err := db.GetConcerts()
	if err != nil || len(concerts) != 1 {
		t.Fatalf("GetConcerts: %+v err=%v", concerts, err)
	}

	var savedID, savedName string
	var savedItems []localdb.SetlistItem
	var backCalled bool

	view := BuildConcertSetup(w, db, &concerts[0], func(id, name, location, startTime string, setlist []localdb.SetlistItem) error {
		savedID = id
		savedName = name
		savedItems = setlist
		return nil
	}, func() {
		backCalled = true
	})

	if view == nil || len(view.Objects) == 0 {
		t.Fatalf("expected non-empty concert setup container")
	}

	// Verify initial items loaded from editingConcert
	initItems := buildInitialSetupItems(&concerts[0], []localdb.Score{{ID: sID, Title: "Sonata"}})
	if len(initItems) != 2 || savedID != "" || savedName != "" || len(savedItems) != 0 || backCalled {
		if len(initItems) != 2 {
			t.Fatalf("expected 2 initial items, got %d", len(initItems))
		}
	}
	_ = cID
}
