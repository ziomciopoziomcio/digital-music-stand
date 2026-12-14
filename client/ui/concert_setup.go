package ui

import (
	"fmt"
	"strconv"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
)

type setlistSetupItem struct {
	ScoreID     *string
	BreakMin    *int
	Title       string
	CustomTitle string
}

func buildInitialSetupItems(editingConcert *localdb.Concert, availableScores []localdb.Score) []setlistSetupItem {
	if editingConcert == nil {
		return nil
	}
	scoresMap := make(map[string]localdb.Score, len(availableScores))
	for _, s := range availableScores {
		scoresMap[s.ID] = s
	}

	var setlist []setlistSetupItem
	for _, item := range editingConcert.Items {
		if item.ScoreID != nil && *item.ScoreID != "" {
			sID := *item.ScoreID
			title := "Unavailable Score"
			if score, ok := scoresMap[sID]; ok {
				title = score.DisplayTitle()
			} else if item.ScoreName != nil && *item.ScoreName != "" {
				title = *item.ScoreName
			}
			setlist = append(setlist, setlistSetupItem{
				ScoreID: &sID,
				Title:   title,
			})
		} else if item.BreakMin != nil {
			bm := *item.BreakMin
			t := "Break"
			if item.CustomTitle != "" {
				t = item.CustomTitle
			}
			setlist = append(setlist, setlistSetupItem{
				BreakMin:    &bm,
				Title:       fmt.Sprintf("%s (%d min)", t, bm),
				CustomTitle: item.CustomTitle,
			})
		}
	}
	return setlist
}

func BuildConcertSetup(w fyne.Window, db *localdb.DBManager, editingConcert *localdb.Concert, onSave func(id, name, location, startTime string, setlist []localdb.SetlistItem) error, goBack func()) *fyne.Container {
	contentWrapper := container.NewMax()
	var setlist []setlistSetupItem

	availableScores, err := db.GetScores()
	if err != nil {
		availableScores = []localdb.Score{}
	}

	nameEntry := NewAutoKeyboardEntry()
	nameEntry.SetPlaceHolder("e.g. Winter Concert")

	locEntry := NewAutoKeyboardEntry()
	locEntry.SetPlaceHolder("e.g. Philharmonic Hall")

	dateEntry := NewAutoKeyboardEntry()
	dateEntry.SetPlaceHolder("YYYY-MM-DD HH:MM")
	dateEntry.SetText(time.Now().Format("2006-01-02 15:00"))

	concertID := ""
	if editingConcert != nil {
		concertID = editingConcert.ID
		nameEntry.SetText(editingConcert.Name)
		locEntry.SetText(editingConcert.Location)
		dateEntry.SetText(editingConcert.StartTime)
		setlist = buildInitialSetupItems(editingConcert, availableScores)
	}

	form := widget.NewForm(
		widget.NewFormItem("Event Name", nameEntry),
		widget.NewFormItem("Location", locEntry),
		widget.NewFormItem("Date & Time", dateEntry),
	)

	var leftList *widget.List
	var rightList *widget.List

	leftList = widget.NewList(
		func() int { return len(availableScores) },
		func() fyne.CanvasObject {
			title := widget.NewLabel("")
			addBtn := NewTouchButtonWithIcon("", theme.ContentAddIcon(), nil)
			return container.NewBorder(nil, nil, nil, addBtn, title)
		},
		func(i widget.ListItemID, o fyne.CanvasObject) {
			score := availableScores[i]
			c := o.(*fyne.Container)
			var title *widget.Label
			var addBtn *TouchButton
			for _, obj := range c.Objects {
				if l, ok := obj.(*widget.Label); ok {
					title = l
				}
				if b, ok := obj.(*TouchButton); ok {
					addBtn = b
				}
			}
			if title != nil {
				title.SetText(score.DisplayTitle())
			}
			if addBtn != nil {
				addBtn.OnTapped = func() {
					sID := score.ID
					setlist = append(setlist, setlistSetupItem{
						ScoreID: &sID,
						Title:   score.DisplayTitle(),
					})
					rightList.Refresh()
				}
			}
		},
	)

	rightList = widget.NewList(
		func() int { return len(setlist) },
		func() fyne.CanvasObject {
			title := widget.NewLabel("")
			upBtn := NewTouchButtonWithIcon("", theme.MoveUpIcon(), nil)
			downBtn := NewTouchButtonWithIcon("", theme.MoveDownIcon(), nil)
			delBtn := NewTouchButtonWithIcon("", theme.DeleteIcon(), nil)
			buttons := container.NewHBox(upBtn, downBtn, delBtn)
			return container.NewBorder(nil, nil, nil, buttons, title)
		},
		func(i widget.ListItemID, o fyne.CanvasObject) {
			item := setlist[i]
			c := o.(*fyne.Container)
			var title *widget.Label
			var buttons *fyne.Container

			for _, obj := range c.Objects {
				if l, ok := obj.(*widget.Label); ok {
					title = l
				}
				if b, ok := obj.(*fyne.Container); ok {
					buttons = b
				}
			}

			if title != nil {
				title.SetText(fmt.Sprintf("%d. %s", i+1, item.Title))
			}
			if buttons != nil {
				upBtn := buttons.Objects[0].(*TouchButton)
				downBtn := buttons.Objects[1].(*TouchButton)
				delBtn := buttons.Objects[2].(*TouchButton)

				upBtn.OnTapped = func() {
					if int(i) > 0 && int(i) < len(setlist) {
						setlist[i], setlist[i-1] = setlist[i-1], setlist[i]
						rightList.Refresh()
					}
				}
				downBtn.OnTapped = func() {
					if int(i) >= 0 && int(i) < len(setlist)-1 {
						setlist[i], setlist[i+1] = setlist[i+1], setlist[i]
						rightList.Refresh()
					}
				}
				delBtn.OnTapped = func() {
					if int(i) >= 0 && int(i) < len(setlist) {
						setlist = append(setlist[:i], setlist[i+1:]...)
						rightList.Refresh()
					}
				}
			}
		},
	)

	addBreakBtn := NewTouchButtonWithIcon("Add Break", theme.ContentAddIcon(), func() {
		durEntry := NewAutoKeyboardEntry()
		durEntry.SetText("10")
		titleEntry := NewAutoKeyboardEntry()
		titleEntry.SetPlaceHolder("Optional custom name")
		var d dialog.Dialog

		submitAction := func() {
			if mins, err := strconv.Atoi(durEntry.Text); err == nil && mins > 0 {
				bm := mins
				t := "Break"
				if titleEntry.Text != "" {
					t = titleEntry.Text
				}
				setlist = append(setlist, setlistSetupItem{
					BreakMin:    &bm,
					Title:       fmt.Sprintf("%s (%d min)", t, bm),
					CustomTitle: titleEntry.Text,
				})
				rightList.Refresh()
				d.Hide()
			}
		}

		saveBtn := NewTouchButton("Add", submitAction)
		cancelBtn := NewTouchButton("Cancel", func() { d.Hide() })
		controls := container.NewHBox(layout.NewSpacer(), saveBtn, cancelBtn)

		form := widget.NewForm(
			widget.NewFormItem("Name (Optional)", titleEntry),
			widget.NewFormItem("Duration (min)", durEntry),
		)
		content := container.NewVBox(form, controls)

		d = dialog.NewCustomWithoutButtons("Add Break", content, w)
		d.Show()
		w.Canvas().Focus(durEntry)
	})

	rightHeader := container.NewBorder(
		nil, nil,
		widget.NewLabelWithStyle("Setlist Order", fyne.TextAlignCenter, fyne.TextStyle{Bold: true}),
		addBreakBtn,
	)

	listsContainer := container.NewGridWithColumns(2,
		container.NewBorder(
			widget.NewLabelWithStyle("Score Library", fyne.TextAlignCenter, fyne.TextStyle{Bold: true}),
			nil, nil, nil, leftList,
		),
		container.NewBorder(
			rightHeader,
			nil, nil, nil, rightList,
		),
	)

	saveBtn := NewTouchButtonWithIcon("Save Concert", theme.DocumentSaveIcon(), func() {
		if nameEntry.Text == "" || len(setlist) == 0 {
			dialog.ShowError(fmt.Errorf("please provide event name and add at least one item"), w)
			return
		}

		var finalSetlist []localdb.SetlistItem
		for _, item := range setlist {
			finalSetlist = append(finalSetlist, localdb.SetlistItem{
				ScoreID:     item.ScoreID,
				BreakMin:    item.BreakMin,
				CustomTitle: item.CustomTitle,
			})
		}

		if err := onSave(concertID, nameEntry.Text, locEntry.Text, dateEntry.Text, finalSetlist); err != nil {
			dialog.ShowError(fmt.Errorf("failed to save concert: %w", err), w)
			return
		}
		dialog.ShowInformation("Success", "Concert saved successfully", w)
		goBack()
	})
	saveBtn.Importance = widget.HighImportance

	backToDashBtn := NewTouchButtonWithIcon("Dashboard", theme.HomeIcon(), goBack)
	backToDashBtn.Importance = widget.WarningImportance

	headerTitle := "New Concert"
	if editingConcert != nil {
		headerTitle = "Edit Concert"
	}
	header := container.NewBorder(nil, nil, backToDashBtn, nil, widget.NewLabelWithStyle(headerTitle, fyne.TextAlignCenter, fyne.TextStyle{Bold: true}))

	mainLayout := container.NewBorder(
		container.NewPadded(form),
		container.NewPadded(saveBtn),
		nil, nil,
		container.NewPadded(listsContainer),
	)

	view := container.NewBorder(header, nil, nil, nil, mainLayout)
	contentWrapper.Objects = []fyne.CanvasObject{view}
	contentWrapper.Refresh()

	return contentWrapper
}
