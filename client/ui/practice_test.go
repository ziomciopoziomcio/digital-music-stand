package ui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
)

func TestScanPDFsInDir_FiltersAndSortsPDFs(t *testing.T) {
	dir := t.TempDir()

	for _, name := range []string{"zeta.pdf", "Alpha.PDF", "notes.txt", "README.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data"), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "nested.pdf"), 0755); err != nil {
		t.Fatalf("mkdir nested.pdf: %v", err)
	}

	got, err := scanPDFsInDir(dir)
	if err != nil {
		t.Fatalf("scanPDFsInDir failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 PDF files, got %d: %v", len(got), got)
	}
	if filepath.Base(got[0]) != "Alpha.PDF" || filepath.Base(got[1]) != "zeta.pdf" {
		t.Errorf("unexpected sorted PDF list: %v", got)
	}
}

func TestImportPDFBatch_ImportsMultipleAndReportsFailures(t *testing.T) {
	baseDir := t.TempDir()
	dbMgr, err := localdb.NewDBManager(filepath.Join(baseDir, "musicstand.db"))
	if err != nil {
		t.Fatalf("NewDBManager: %v", err)
	}
	t.Cleanup(func() { _ = dbMgr.Close() })

	scoresDir := filepath.Join(baseDir, "scores")
	dbMgr.SetScoresDir(scoresDir)

	srcDir := t.TempDir()
	pdf1 := filepath.Join(srcDir, "Chopin Ballade.pdf")
	pdf2 := filepath.Join(srcDir, "Bach Partita.pdf")
	missing := filepath.Join(srcDir, "Missing Score.pdf")
	for _, p := range []string{pdf1, pdf2} {
		if err := os.WriteFile(p, []byte("%PDF-1.4\n%%EOF\n"), 0644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	imported, failed := importPDFBatch(dbMgr, []string{pdf1, pdf2, pdf1, missing})
	if imported != 2 {
		t.Errorf("expected imported=2, got %d", imported)
	}
	if len(failed) != 1 || failed[0] != "Missing Score.pdf" {
		t.Errorf("expected failed=[Missing Score.pdf], got %v", failed)
	}

	scores, err := dbMgr.GetScores()
	if err != nil {
		t.Fatalf("GetScores: %v", err)
	}
	if len(scores) != 2 {
		t.Fatalf("expected 2 scores in DB, got %d", len(scores))
	}
	for _, sc := range scores {
		if filepath.Dir(sc.FilePath) != scoresDir {
			t.Errorf("expected score file inside %q, got %q", scoresDir, sc.FilePath)
		}
	}
}
