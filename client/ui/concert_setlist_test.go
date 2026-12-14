package ui

import (
	"testing"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

func TestSetlistHighlightState_DynamicUpdates(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()

	buttons := []*TouchButton{
		NewTouchButton("1. Overture", nil),
		NewTouchButton("2. Intermission", nil),
		NewTouchButton("3. Finale", nil),
	}

	hl := &setlistHighlightState{}
	hl.attach(buttons, 0)

	if buttons[0].Importance != widget.HighImportance || buttons[0].Icon != theme.MediaPlayIcon() {
		t.Fatalf("expected item 0 highlighted initially, got importance=%v icon=%v", buttons[0].Importance, buttons[0].Icon)
	}
	for _, idx := range []int{1, 2} {
		if buttons[idx].Importance != widget.MediumImportance || buttons[idx].Icon != nil {
			t.Fatalf("expected item %d unhighlighted initially, got importance=%v icon=%v", idx, buttons[idx].Importance, buttons[idx].Icon)
		}
	}

	// Simulate item advancing while Setlist view remains open
	hl.updateActive(2)
	if buttons[0].Importance != widget.MediumImportance || buttons[0].Icon != nil {
		t.Errorf("expected item 0 unhighlighted after advancing to 2, got importance=%v icon=%v", buttons[0].Importance, buttons[0].Icon)
	}
	if buttons[2].Importance != widget.HighImportance || buttons[2].Icon != theme.MediaPlayIcon() {
		t.Errorf("expected item 2 highlighted after advancing to 2, got importance=%v icon=%v", buttons[2].Importance, buttons[2].Icon)
	}

	// Simulate jumping back to item 1
	hl.updateActive(1)
	if buttons[2].Importance != widget.MediumImportance || buttons[2].Icon != nil {
		t.Errorf("expected item 2 unhighlighted after jumping to 1")
	}
	if buttons[1].Importance != widget.HighImportance || buttons[1].Icon != theme.MediaPlayIcon() {
		t.Errorf("expected item 1 highlighted after jumping to 1")
	}

	// Detach stops updating closed dialog buttons
	hl.detach()
	hl.updateActive(0)
	if buttons[1].Importance != widget.HighImportance {
		t.Errorf("expected detached highlight state to leave buttons untouched")
	}
}
