package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
)

func collectOverlayTexts(obj fyne.CanvasObject) []string {
	var out []string
	if obj == nil {
		return out
	}
	switch v := obj.(type) {
	case *widget.Button:
		out = append(out, v.Text)
	case *widget.Label:
		out = append(out, v.Text)
	case *widget.PopUp:
		out = append(out, collectOverlayTexts(v.Content)...)
	case *fyne.Container:
		for _, child := range v.Objects {
			out = append(out, collectOverlayTexts(child)...)
		}
	default:
		if w, ok := obj.(fyne.Widget); ok {
			for _, child := range test.WidgetRenderer(w).Objects() {
				out = append(out, collectOverlayTexts(child)...)
			}
		}
	}
	return out
}

func TestForceEnglishLocale_EnforcesEnglishLabels(t *testing.T) {
	if err := ForceEnglishLocale(); err != nil {
		t.Fatalf("ForceEnglishLocale failed: %v", err)
	}

	for _, key := range []string{"Yes", "No", "Cancel", "Open", "Error", "New Folder", "Confirm", "Save", "Quit"} {
		if got := lang.L(key); got != key {
			t.Errorf("lang.L(%q): got %q, want %q", key, got, key)
		}
	}
}

func TestShowConfirm_UsesEnglishYesNoButtons(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()

	if err := ForceEnglishLocale(); err != nil {
		t.Fatalf("ForceEnglishLocale failed: %v", err)
	}

	w := test.NewWindow(widget.NewLabel("host"))
	defer w.Close()

	d := NewConfirmDialog("Confirm Action", "Proceed?", func(bool) {}, w)
	d.Show()

	var overlayTexts []string
	for _, ov := range w.Canvas().Overlays().List() {
		overlayTexts = append(overlayTexts, collectOverlayTexts(ov)...)
	}

	if !containsText(overlayTexts, "Yes") || !containsText(overlayTexts, "No") {
		t.Fatalf("expected English Yes/No buttons in confirm overlay, got %v", overlayTexts)
	}
	if containsText(overlayTexts, "Tak") || containsText(overlayTexts, "Nie") {
		t.Fatalf("unexpected non-English buttons in confirm overlay: %v", overlayTexts)
	}
}
