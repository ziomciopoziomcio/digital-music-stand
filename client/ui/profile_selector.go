package ui

import (
	"fmt"
	"image/color"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ziomciopoziomcio/digital-music-stand/client/profiles"
)

// ClearProfilePreferences removes all per-profile preferences stored in Fyne.
func ClearProfilePreferences(a fyne.App, profileID string) {
	if a == nil || profileID == "" {
		return
	}
	prefs := a.Preferences()
	keys := []string{
		"_jwt_token",
		"_refresh_token",
		"_server_addr",
		"_theme_color",
		"_mixer_plugin",
		"_mixer_ip",
		"_personal_bus",
	}
	for _, suffix := range keys {
		prefs.RemoveValue(profileID + suffix)
	}
}

func ShowProfileSelector(w fyne.Window, a fyne.App, pm *profiles.Manager, onProfileSelected func(profileID string)) {
	var showProfiles func()
	var showPinScreen func(p profiles.Profile, promptTitle string, onVerified func())

	showProfiles = func() {
		profs, err := pm.GetProfiles()
		if err != nil {
			dialog.ShowError(err, w)
			return
		}

		title := widget.NewLabelWithStyle("Select Profile", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
		grid := container.NewGridWrap(fyne.NewSize(210, 175))

		for _, p := range profs {
			profile := p

			bg := canvas.NewRectangle(ParseColor(profile.Color))
			bg.CornerRadius = 12

			nameLabel := canvas.NewText(profile.Name, color.White)
			nameLabel.Alignment = fyne.TextAlignCenter
			nameLabel.TextStyle = fyne.TextStyle{Bold: true}
			nameLabel.TextSize = 20

			openBtn := NewTouchButton("", func() {
				if profile.PinHash != "" {
					showPinScreen(profile, "Login: "+profile.Name, func() {
						onProfileSelected(profile.ID)
					})
				} else {
					onProfileSelected(profile.ID)
				}
			})
			openBtn.Importance = widget.LowImportance
			openArea := container.NewMax(container.NewCenter(nameLabel), openBtn)

			renameBtn := NewTouchButtonWithIcon("Rename", theme.DocumentCreateIcon(), func() {
				openRename := func() {
					showRenameProfileDialog(w, pm, profile, func(string) {
						showProfiles()
					})
				}
				if profile.PinHash != "" {
					showPinScreen(profile, "Verify PIN to Rename: "+profile.Name, func() {
						showProfiles()
						openRename()
					})
				} else {
					openRename()
				}
			})

			deleteBtn := NewTouchButtonWithIcon("Delete", theme.DeleteIcon(), func() {
				confirmDelete := func() {
					showDeleteProfileConfirm(w, profile.Name, func() {
						if err := pm.DeleteProfile(profile.ID); err != nil {
							dialog.ShowError(err, w)
							return
						}
						ClearProfilePreferences(a, profile.ID)
						showProfiles()
					})
				}
				if profile.PinHash != "" {
					showPinScreen(profile, "Verify PIN to Delete: "+profile.Name, func() {
						showProfiles()
						confirmDelete()
					})
				} else {
					confirmDelete()
				}
			})
			deleteBtn.Importance = widget.DangerImportance

			actionBar := container.NewGridWithColumns(2, renameBtn, deleteBtn)
			tile := container.NewMax(bg, container.NewBorder(nil, container.NewPadded(actionBar), nil, nil, openArea))
			grid.Add(tile)
		}

		addBtn := NewTouchButtonWithIcon("New Profile", theme.ContentAddIcon(), func() {
			showCreateProfileDialog(w, a, pm, showProfiles)
		})
		addBtn.Importance = widget.HighImportance
		grid.Add(addBtn)

		content := container.NewBorder(
			container.NewPadded(title),
			nil, nil, nil,
			container.NewCenter(grid),
		)
		w.SetContent(content)
	}

	showPinScreen = func(p profiles.Profile, promptTitle string, onVerified func()) {
		enteredPin := ""
		pinDisplay := widget.NewLabelWithStyle("Enter PIN", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})

		updateDisplay := func() {
			if enteredPin == "" {
				pinDisplay.SetText("Enter PIN")
			} else {
				pinDisplay.SetText(strings.Repeat("*", len(enteredPin)))
			}
		}

		backBtn := NewTouchButtonWithIcon("Back", theme.NavigateBackIcon(), func() {
			showProfiles()
		})

		keys := container.NewGridWithColumns(3)
		for i := 1; i <= 9; i++ {
			digit := i
			keys.Add(NewTouchButton(string(rune('0'+digit)), func() {
				enteredPin += string(rune('0' + digit))
				updateDisplay()
			}))
		}
		keys.Add(NewTouchButton("C", func() {
			enteredPin = ""
			updateDisplay()
		}))
		keys.Add(NewTouchButton("0", func() {
			enteredPin += "0"
			updateDisplay()
		}))
		keys.Add(NewTouchButton("OK", func() {
			if pm.VerifyPin(p.ID, enteredPin) {
				if onVerified != nil {
					onVerified()
				}
			} else {
				enteredPin = ""
				pinDisplay.SetText("Invalid PIN!")
			}
		}))

		content := container.NewBorder(
			container.NewHBox(backBtn),
			nil, nil, nil,
			container.NewCenter(container.NewVBox(
				widget.NewLabelWithStyle(promptTitle, fyne.TextAlignCenter, fyne.TextStyle{}),
				pinDisplay,
				keys,
			)),
		)
		w.SetContent(content)
	}

	showProfiles()
}

func showRenameProfileDialog(w fyne.Window, pm *profiles.Manager, profile profiles.Profile, onRenamed func(newName string)) {
	nameEntry := NewAutoKeyboardEntry()
	nameEntry.SetPlaceHolder("Profile Name")
	nameEntry.SetText(profile.Name)

	form := widget.NewForm(
		widget.NewFormItem("Name", nameEntry),
	)

	var d dialog.Dialog

	saveBtn := NewTouchButtonWithIcon("Save", theme.ConfirmIcon(), func() {
		trimmed := strings.TrimSpace(nameEntry.Text)
		if trimmed == "" {
			dialog.ShowInformation("Error", "Name cannot be empty", w)
			return
		}
		if err := pm.RenameProfile(profile.ID, trimmed); err != nil {
			dialog.ShowError(err, w)
			return
		}
		d.Hide()
		if onRenamed != nil {
			onRenamed(trimmed)
		}
	})
	saveBtn.Importance = widget.HighImportance

	cancelBtn := NewTouchButtonWithIcon("Cancel", theme.CancelIcon(), func() {
		d.Hide()
	})

	buttons := container.NewHBox(layout.NewSpacer(), cancelBtn, saveBtn, layout.NewSpacer())
	content := container.NewVBox(form, widget.NewSeparator(), buttons)

	scrollContent := container.NewVScroll(container.NewPadded(content))
	d = dialog.NewCustomWithoutButtons("Rename Profile", scrollContent, w)

	winSize := w.Canvas().Size()
	targetWidth := float32(400)
	targetHeight := float32(240)
	if winSize.Width > 0 && winSize.Width < targetWidth {
		targetWidth = winSize.Width * 0.95
	}
	if winSize.Height > 0 && winSize.Height < targetHeight {
		targetHeight = winSize.Height * 0.95
	}

	d.Resize(fyne.NewSize(targetWidth, targetHeight))
	d.Show()
}

func showDeleteProfileConfirm(w fyne.Window, profileName string, onConfirm func()) {
	dialog.ShowConfirm(
		"Delete Profile",
		fmt.Sprintf("Are you sure you want to delete profile %q? All local scores, concerts, recordings, and settings for this profile will be permanently removed.", profileName),
		func(confirm bool) {
			if confirm && onConfirm != nil {
				onConfirm()
			}
		},
		w,
	)
}

func showCreateProfileDialog(w fyne.Window, a fyne.App, pm *profiles.Manager, refresh func()) {
	nameEntry := NewAutoKeyboardEntry()
	nameEntry.SetPlaceHolder("Name")

	pinEntry := NewAutoKeyboardPasswordEntry()
	pinEntry.SetPlaceHolder("Optional PIN")

	colorSelect := widget.NewSelect([]string{"blue", "red", "green", "purple", "orange", "yellow"}, nil)
	colorSelect.SetSelected("blue")

	form := widget.NewForm(
		widget.NewFormItem("Name", nameEntry),
		widget.NewFormItem("PIN", pinEntry),
		widget.NewFormItem("Tile Color", colorSelect),
	)

	var d dialog.Dialog

	saveBtn := NewTouchButtonWithIcon("Create", theme.ConfirmIcon(), func() {
		trimmed := strings.TrimSpace(nameEntry.Text)
		if trimmed != "" {
			newProfile, err := pm.CreateProfile(trimmed, pinEntry.Text, colorSelect.Selected)
			if err != nil {
				dialog.ShowError(err, w)
				return
			}
			a.Preferences().SetString(newProfile.ID+"_theme_color", colorSelect.Selected)
			refresh()
			d.Hide()
		} else {
			dialog.ShowInformation("Error", "Name cannot be empty", w)
		}
	})
	saveBtn.Importance = widget.HighImportance

	cancelBtn := NewTouchButtonWithIcon("Cancel", theme.CancelIcon(), func() {
		d.Hide()
	})

	buttons := container.NewHBox(layout.NewSpacer(), cancelBtn, saveBtn, layout.NewSpacer())
	content := container.NewVBox(form, widget.NewSeparator(), buttons)

	scrollContent := container.NewVScroll(container.NewPadded(content))
	d = dialog.NewCustomWithoutButtons("Create Profile", scrollContent, w)

	winSize := w.Canvas().Size()
	targetWidth := float32(400)
	targetHeight := float32(350)

	if winSize.Width < targetWidth {
		targetWidth = winSize.Width * 0.95
	}
	if winSize.Height < targetHeight {
		targetHeight = winSize.Height * 0.95
	}

	d.Resize(fyne.NewSize(targetWidth, targetHeight))
	d.Show()
}
