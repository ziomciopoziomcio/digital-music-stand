package ui

import (
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/ziomciopoziomcio/digital-music-stand/client/profiles"
)

func collectUITexts(obj fyne.CanvasObject) []string {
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
	case *canvas.Text:
		out = append(out, v.Text)
	case *fyne.Container:
		for _, child := range v.Objects {
			out = append(out, collectUITexts(child)...)
		}
	case *container.Scroll:
		out = append(out, collectUITexts(v.Content)...)
	}
	return out
}

func containsText(texts []string, target string) bool {
	for _, s := range texts {
		if s == target {
			return true
		}
	}
	return false
}

func TestClearProfilePreferences_RemovesOnlyTargetProfileKeys(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()

	prefs := app.Preferences()
	suffixes := []string{
		"_jwt_token",
		"_refresh_token",
		"_server_addr",
		"_theme_color",
		"_mixer_plugin",
		"_mixer_ip",
		"_personal_bus",
	}

	for _, s := range suffixes {
		prefs.SetString("profile-a"+s, "val-a"+s)
		prefs.SetString("profile-b"+s, "val-b"+s)
	}

	ClearProfilePreferences(app, "profile-a")

	for _, s := range suffixes {
		if got := prefs.String("profile-a" + s); got != "" {
			t.Errorf("expected profile-a%s to be cleared, got %q", s, got)
		}
		if got := prefs.String("profile-b" + s); got != "val-b"+s {
			t.Errorf("expected profile-b%s to be preserved, got %q", s, got)
		}
	}
}

func TestBuildProfile_ShowsDeleteAccountWhenLoggedIn(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()

	w := test.NewWindow(widget.NewLabel("host"))
	defer w.Close()

	loggedInView := BuildProfile(
		w,
		app,
		func() {},
		func() {},
		func() ([]BandInfo, error) { return nil, nil },
		func(string) error { return nil },
		func(uint32, string) error { return nil },
		func(string, string) error { return nil },
		func(string) error { return nil },
		func(uint32) ([]MemberInfo, error) { return nil, nil },
		func(uint32, uint32, string) error { return nil },
		true,
		"127.0.0.1:50051",
	)

	texts := collectUITexts(loggedInView)
	for _, want := range []string{"Change Password", "Logout from Cloud", "Delete Account"} {
		if !containsText(texts, want) {
			t.Errorf("expected logged-in BuildProfile to contain %q, got %v", want, texts)
		}
	}

	offlineView := BuildProfile(
		w,
		app,
		func() {},
		func() {},
		func() ([]BandInfo, error) { return nil, nil },
		func(string) error { return nil },
		func(uint32, string) error { return nil },
		func(string, string) error { return nil },
		func(string) error { return nil },
		func(uint32) ([]MemberInfo, error) { return nil, nil },
		func(uint32, uint32, string) error { return nil },
		false,
		"",
	)
	offlineTexts := collectUITexts(offlineView)
	if containsText(offlineTexts, "Delete Account") {
		t.Errorf("expected offline BuildProfile not to show Delete Account, got %v", offlineTexts)
	}
}

func TestShowProfileSelector_RendersRenameAndDeleteActions(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()

	w := test.NewWindow(widget.NewLabel("init"))
	defer w.Close()
	w.Resize(fyne.NewSize(800, 480))

	pm, err := profiles.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if _, err := pm.CreateProfile("Lead Violin", "1234", "blue"); err != nil {
		t.Fatalf("CreateProfile 1: %v", err)
	}
	if _, err := pm.CreateProfile("Accompanist", "", "green"); err != nil {
		t.Fatalf("CreateProfile 2: %v", err)
	}

	ShowProfileSelector(w, app, pm, func(string) {})

	texts := collectUITexts(w.Content())
	for _, want := range []string{"Select Profile", "Lead Violin", "Accompanist", "Rename", "Delete", "New Profile"} {
		if !containsText(texts, want) {
			t.Errorf("expected profile selector to render %q, got %v", want, texts)
		}
	}
}
