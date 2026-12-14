package ui

import (
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
)

func collectPracticeTexts(obj fyne.CanvasObject) []string {
	var out []string
	if obj == nil {
		return out
	}
	switch v := obj.(type) {
	case *widget.Label:
		out = append(out, v.Text)
	case *widget.Button:
		out = append(out, v.Text)
	case *TouchButton:
		out = append(out, v.Text)
	case *widget.Card:
		out = append(out, collectPracticeTexts(v.Content)...)
	case *fyne.Container:
		for _, child := range v.Objects {
			out = append(out, collectPracticeTexts(child)...)
		}
	case *container.Scroll:
		out = append(out, collectPracticeTexts(v.Content)...)
	}
	return out
}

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

	imported, failed := importPDFBatch(dbMgr, []string{pdf1, pdf2, pdf1, missing}, "Classical/Romantic")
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
		if sc.Folder != "Classical/Romantic" {
			t.Errorf("expected folder Classical/Romantic, got %q", sc.Folder)
		}
	}
}

func TestBuildPracticeMode_RendersFoldersAndNavigates(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()

	baseDir := t.TempDir()
	dbMgr, err := localdb.NewDBManager(filepath.Join(baseDir, "musicstand.db"))
	if err != nil {
		t.Fatalf("NewDBManager: %v", err)
	}
	t.Cleanup(func() { _ = dbMgr.Close() })
	dbMgr.SetScoresDir(filepath.Join(baseDir, "scores"))

	pdfRoot := filepath.Join(baseDir, "root_etude.pdf")
	pdfJazz := filepath.Join(baseDir, "autumn_leaves.pdf")
	for _, p := range []string{pdfRoot, pdfJazz} {
		if err := os.WriteFile(p, []byte("%PDF-1.4\n%%EOF\n"), 0644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	if _, err := dbMgr.AddScoreInFolder("Etude", pdfRoot, ""); err != nil {
		t.Fatalf("AddScore root: %v", err)
	}
	if _, err := dbMgr.AddScoreInFolder("Autumn Leaves", pdfJazz, "Jazz"); err != nil {
		t.Fatalf("AddScore Jazz: %v", err)
	}

	w := test.NewWindow(widget.NewLabel("init"))
	defer w.Close()
	w.Resize(fyne.NewSize(800, 480))

	view := BuildPracticeMode(w, app, dbMgr, baseDir, "p_tok", "p_srv", func() {}, func() {})
	w.SetContent(view)

	texts := collectPracticeTexts(view)
	for _, want := range []string{"Location: Root", "Jazz", "1 score", "Etude", "Batch Import", "New Folder"} {
		if !containsText(texts, want) {
			t.Errorf("expected root practice view to contain %q, got %v", want, texts)
		}
	}
	if containsText(texts, "Autumn Leaves") {
		t.Errorf("expected folder child 'Autumn Leaves' to be hidden at Root level, got %v", texts)
	}
}
