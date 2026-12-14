package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/lang"
)

const englishBaseTranslations = `{
  "Advanced": "Advanced",
  "Cancel": "Cancel",
  "Confirm": "Confirm",
  "Copy": "Copy",
  "Create Folder": "Create Folder",
  "Cut": "Cut",
  "Enter filename": "Enter filename",
  "Error": "Error",
  "Favourites": "Favourites",
  "File": "File",
  "Folder": "Folder",
  "New Folder": "New Folder",
  "No": "No",
  "OK": "OK",
  "Open": "Open",
  "Paste": "Paste",
  "Quit": "Quit",
  "Redo": "Redo",
  "Save": "Save",
  "Select all": "Select all",
  "Show Hidden Files": "Show Hidden Files",
  "Undo": "Undo",
  "Yes": "Yes",
  "file.name": {
    "other": "Name"
  },
  "file.parent": {
    "other": "Parent"
  },
  "friday": "Friday",
  "friday.short": "Fri",
  "monday": "Monday",
  "monday.short": "Mon",
  "saturday": "Saturday",
  "saturday.short": "Sat",
  "sunday": "Sunday",
  "sunday.short": "Sun",
  "thursday": "Thursday",
  "thursday.short": "Thu",
  "tuesday": "Tuesday",
  "tuesday.short": "Tue",
  "wednesday": "Wednesday",
  "wednesday.short": "Wed"
}`

// ForceEnglishLocale overrides Fyne's built-in locale translations with English
// so standard dialogs and menus remain in English regardless of OS locale.
func ForceEnglishLocale() error {
	sysLoc := lang.SystemLocale()
	candidates := []fyne.Locale{
		sysLoc,
		fyne.Locale(sysLoc.LanguageString()),
		"pl",
		"de",
		"fr",
		"es",
		"cs",
		"uk",
		"ru",
		"pt",
		"pt-BR",
		"ja",
		"sv",
		"el",
		"ta",
		"zh-Hans",
		"zh-Hant",
	}

	seen := make(map[string]bool, len(candidates))
	var firstErr error
	for _, loc := range candidates {
		key := loc.String()
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		if err := lang.AddTranslationsForLocale([]byte(englishBaseTranslations), loc); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// NewConfirmDialog creates a confirmation dialog with explicit English Yes/No labels.
func NewConfirmDialog(title, message string, callback func(bool), parent fyne.Window) *dialog.ConfirmDialog {
	d := dialog.NewConfirm(title, message, callback, parent)
	d.SetConfirmText("Yes")
	d.SetDismissText("No")
	return d
}

// ShowConfirm displays a confirmation dialog with explicit English Yes/No labels.
func ShowConfirm(title, message string, callback func(bool), parent fyne.Window) {
	NewConfirmDialog(title, message, callback, parent).Show()
}
