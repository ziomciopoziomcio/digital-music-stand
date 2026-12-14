package ui

import (
	"context"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/ziomciopoziomcio/digital-music-stand/client/audio"
	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
	"github.com/ziomciopoziomcio/digital-music-stand/client/network"
	"github.com/ziomciopoziomcio/digital-music-stand/client/pdf"
	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/scorepb"
)

func BuildPracticeMode(w fyne.Window, app fyne.App, db *localdb.DBManager, profilePath string, prefToken string, prefServer string, onScoresChanged func(), goBack func()) *fyne.Container {
	contentWrapper := container.NewMax()
	editMode := false
	currentFolder := ""
	var showLibrary func()
	var updateGrid func()

	gridWrapper := container.NewMax()

	searchEntry := NewAutoKeyboardEntry()
	searchEntry.SetPlaceHolder("Search scores (min. 3 chars)...")

	showScore := func(score localdb.Score) {
		var stopGaze func()

		metroAudio, _ := audio.NewMetronomeAudio()
		metroIndicator := canvas.NewRectangle(theme.DisabledColor())
		metroIndicator.SetMinSize(fyne.NewSize(20, 20))
		metroIndicatorContainer := container.NewCenter(metroIndicator)

		recorderAudio, _ := audio.NewRecorderAudio()
		recIndicator := canvas.NewRectangle(color.Transparent)
		recIndicator.SetMinSize(fyne.NewSize(20, 20))
		recIndicator.CornerRadius = 10
		recIndicatorContainer := container.NewCenter(recIndicator)
		var recTicker *time.Ticker

		if recorderAudio != nil {
			recorderAudio.OnRecordPulse = func(active bool) {
				if active {
					recIndicator.FillColor = theme.ErrorColor()
				} else {
					recIndicator.FillColor = color.Transparent
				}
				recIndicator.Refresh()
			}
			recTicker = time.NewTicker(500 * time.Millisecond)
			go func() {
				pulse := true
				for range recTicker.C {
					if recorderAudio.IsRecording() {
						if pulse {
							recIndicator.FillColor = theme.ErrorColor()
						} else {
							recIndicator.FillColor = color.Transparent
						}
						recIndicator.Refresh()
						pulse = !pulse
					} else {
						if recIndicator.FillColor != color.Transparent {
							recIndicator.FillColor = color.Transparent
							recIndicator.Refresh()
						}
					}
				}
			}()
		}

		var dialogBeatCb func(bool)
		if metroAudio != nil {
			metroAudio.OnBeat = func(isAccent bool) {
				if isAccent {
					metroIndicator.FillColor = theme.SuccessColor()
				} else {
					metroIndicator.FillColor = theme.PrimaryColor()
				}
				metroIndicator.Refresh()

				time.AfterFunc(100*time.Millisecond, func() {
					metroIndicator.FillColor = theme.DisabledColor()
					metroIndicator.Refresh()
				})

				if dialogBeatCb != nil {
					dialogBeatCb(isAccent)
				}
			}
		}

		pdfMgr, err := pdf.NewManager(score.FilePath)
		currentPage := 0
		totalPages := 0

		if err == nil {
			totalPages = pdfMgr.GetPageCount()
		}

		pageLabel := widget.NewLabelWithStyle("", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
		currentPagesToShow := 1

		getPagesToShow := func(size fyne.Size) int {
			if size.Height == 0 {
				return 1
			}
			aspectRatio := size.Width / size.Height
			if aspectRatio > 1.2 && totalPages >= 2 {
				return 2
			}
			return 1
		}

		pdfContainer := container.NewMax()

		renderPages := func(pagesToShow int) {
			if pdfMgr == nil || totalPages == 0 {
				pdfContainer.Objects = []fyne.CanvasObject{widget.NewLabel("Failed to load PDF")}
				pdfContainer.Refresh()
				return
			}

			if pagesToShow == 2 && currentPage+1 < totalPages {
				img1, err1 := pdfMgr.GetPageImage(currentPage)
				img2, err2 := pdfMgr.GetPageImage(currentPage + 1)
				if err1 == nil && err2 == nil {
					canvasImg1 := canvas.NewImageFromImage(img1)
					canvasImg1.FillMode = canvas.ImageFillContain
					canvasImg2 := canvas.NewImageFromImage(img2)
					canvasImg2.FillMode = canvas.ImageFillContain

					grid := container.NewGridWithColumns(2, canvasImg1, canvasImg2)
					pdfContainer.Objects = []fyne.CanvasObject{grid}
					pdfContainer.Refresh()
					pageLabel.SetText(fmt.Sprintf("Pages %d-%d / %d", currentPage+1, currentPage+2, totalPages))
					return
				}
			}

			img, err := pdfMgr.GetPageImage(currentPage)
			if err != nil {
				pdfContainer.Objects = []fyne.CanvasObject{widget.NewLabel("Error rendering page")}
				pdfContainer.Refresh()
				return
			}

			canvasImg := canvas.NewImageFromImage(img)
			canvasImg.FillMode = canvas.ImageFillContain
			pdfContainer.Objects = []fyne.CanvasObject{canvasImg}
			pdfContainer.Refresh()
			pageLabel.SetText(fmt.Sprintf("Page %d / %d", currentPage+1, totalPages))
		}

		var prevBtn, nextBtn *TouchButton
		var pageLock *PageSwitchLock

		pageLockBadge := NewTouchButtonWithIcon("Pages Locked", theme.VisibilityOffIcon(), func() {
			if pageLock != nil {
				pageLock.SetLocked(false)
			}
		})
		pageLockBadge.Importance = widget.WarningImportance
		pageLockBadge.Hide()

		pageLock = NewPageSwitchLock(func(locked bool) {
			if locked {
				if prevBtn != nil {
					prevBtn.Disable()
				}
				if nextBtn != nil {
					nextBtn.Disable()
				}
				pageLockBadge.Show()
			} else {
				if prevBtn != nil {
					prevBtn.Enable()
				}
				if nextBtn != nil {
					nextBtn.Enable()
				}
				pageLockBadge.Hide()
			}
		})

		prevBtn = NewTouchButtonWithIcon("PREV\nPAGE", theme.NavigateBackIcon(), func() {
			if pageLock.Locked() {
				return
			}
			if currentPage > 0 {
				currentPage -= currentPagesToShow
				if currentPage < 0 {
					currentPage = 0
				}
				renderPages(currentPagesToShow)
			}
		})
		prevBtn.Importance = widget.HighImportance

		nextBtn = NewTouchButtonWithIcon("NEXT\nPAGE", theme.NavigateNextIcon(), func() {
			if pageLock.Locked() {
				return
			}
			if currentPage+currentPagesToShow < totalPages {
				currentPage += currentPagesToShow
				renderPages(currentPagesToShow)
			}
		})
		nextBtn.Importance = widget.HighImportance

		exitBtn := NewTouchButtonWithIcon("Exit", theme.CancelIcon(), func() {
			if stopGaze != nil {
				stopGaze()
			}
			if metroAudio != nil {
				metroAudio.Stop()
				metroAudio.Close()
			}
			if pdfMgr != nil {
				pdfMgr.Close()
			}
			if recTicker != nil {
				recTicker.Stop()
			}
			if recorderAudio != nil {
				recorderAudio.Close()
			}
			showLibrary()
		})
		exitBtn.Importance = widget.DangerImportance

		titleLabel := widget.NewLabelWithStyle(score.DisplayTitle(), fyne.TextAlignCenter, fyne.TextStyle{Bold: true})

		topBarControls := container.NewHBox(exitBtn, widget.NewLabel("  "), recIndicatorContainer, widget.NewLabel(" "), metroIndicatorContainer)
		topBarRight := container.NewHBox(pageLockBadge, NewClockWidget())
		topBar := container.NewBorder(nil, nil, topBarControls, topBarRight, titleLabel)

		toolsBtn := NewTouchButtonWithIcon("Tools", theme.SettingsIcon(), func() {
			ShowToolsMenu(w, app, metroAudio, recorderAudio, nil, db, score.ID, score.Title, profilePath, func(cb func(bool)) {
				dialogBeatCb = cb
			})
		})

		rightSidebar := container.NewBorder(
			container.NewVBox(pageLabel, widget.NewSeparator(), toolsBtn, widget.NewSeparator()),
			nil, nil, nil,
			container.NewGridWithRows(2, prevBtn, nextBtn),
		)

		viewer := NewResponsiveViewer(func(size fyne.Size) {
			newPagesToShow := getPagesToShow(size)
			if newPagesToShow != currentPagesToShow {
				currentPagesToShow = newPagesToShow
				renderPages(currentPagesToShow)
			}
		})
		viewer.Content.Objects = []fyne.CanvasObject{pdfContainer}
		viewer.SetOnDoubleTap(func() {
			pageLock.Toggle()
		})

		overlay, stopper := NewGazeOverlay(w, app, func() {
			if prevBtn != nil && !prevBtn.Disabled() {
				prevBtn.OnTapped()
			}
		}, func() {
			if nextBtn != nil && !nextBtn.Disabled() {
				nextBtn.OnTapped()
			}
		}, func() bool {
			return pageLock.Locked()
		})
		stopGaze = stopper

		mainView := container.NewMax(
			container.NewBorder(
				container.NewPadded(topBar),
				nil, nil,
				container.NewPadded(rightSidebar),
				viewer,
			),
			overlay,
		)

		contentWrapper.Objects = []fyne.CanvasObject{mainView}
		contentWrapper.Refresh()

		renderPages(currentPagesToShow)
	}

	updateGrid = func() {
		isLoggedIn := app.Preferences().String(prefToken) != ""
		scores, err := db.GetScores()
		if err != nil {
			dialog.ShowError(err, w)
			scores = []localdb.Score{}
		}
		allFolders, _ := db.GetFolders()

		grid := container.NewGridWrap(fyne.NewSize(160, 220))
		query := strings.ToLower(strings.TrimSpace(searchEntry.Text))
		isSearching := len(query) >= 3

		if !isSearching {
			for _, childPath := range localdb.ChildFolders(allFolders, currentFolder) {
				folderPath := childPath
				folderName := folderBasename(folderPath)
				itemCount := countScoresInFolderTree(scores, folderPath)
				countText := fmt.Sprintf("%d scores", itemCount)
				if itemCount == 1 {
					countText = "1 score"
				}

				folderTitle := widget.NewLabelWithStyle(folderName, fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
				folderTitle.Wrapping = fyne.TextWrapWord
				folderSubtitle := widget.NewLabelWithStyle(countText, fyne.TextAlignCenter, fyne.TextStyle{Italic: true})
				folderCardContent := container.NewVBox(
					container.NewCenter(widget.NewIcon(theme.FolderIcon())),
					folderTitle,
					folderSubtitle,
				)
				folderCard := widget.NewCard("", "", container.NewPadded(folderCardContent))

				if editMode {
					renameFolderBtn := NewTouchButtonWithIcon("", theme.DocumentCreateIcon(), func() {
						showRenameFolderDialog(w, db, folderPath, func() {
							showLibrary()
						})
					})
					deleteFolderBtn := NewTouchButtonWithIcon("", theme.DeleteIcon(), func() {
						ShowConfirm("Delete Folder", fmt.Sprintf("Delete folder '%s'? Scores inside will be moved to the parent folder.", folderName), func(confirmed bool) {
							if confirmed {
								if err := db.DeleteFolder(folderPath); err != nil {
									dialog.ShowError(err, w)
									return
								}
								showLibrary()
							}
						}, w)
					})
					deleteFolderBtn.Importance = widget.DangerImportance
					folderControls := container.NewGridWithColumns(2, renameFolderBtn, deleteFolderBtn)
					grid.Add(container.NewBorder(nil, folderControls, nil, nil, folderCard))
				} else {
					openFolderBtn := NewTouchButton("", func() {
						currentFolder = folderPath
						showLibrary()
					})
					openFolderBtn.Importance = widget.LowImportance
					grid.Add(container.NewMax(folderCard, openFolderBtn))
				}
			}
		}

		for _, s := range scores {
			score := s
			if isSearching {
				if !strings.Contains(strings.ToLower(score.DisplayTitle()), query) {
					continue
				}
			} else if score.Folder != currentFolder {
				continue
			}

			titleLabel := widget.NewLabelWithStyle(score.DisplayTitle(), fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
			titleLabel.Wrapping = fyne.TextWrapWord
			var cardInner fyne.CanvasObject = titleLabel
			if isSearching && score.Folder != "" {
				folderBadge := widget.NewLabelWithStyle("Folder: "+score.Folder, fyne.TextAlignCenter, fyne.TextStyle{Italic: true})
				folderBadge.Wrapping = fyne.TextWrapWord
				cardInner = container.NewVBox(titleLabel, folderBadge)
			}
			card := widget.NewCard("", "", container.NewPadded(cardInner))

			if editMode {
				var editControls *fyne.Container
				moveBtn := NewTouchButtonWithIcon("Move", theme.FolderIcon(), func() {
					showMoveScoreDialog(w, db, score, func() {
						updateGrid()
					})
				})

				if score.IsOwner {
					shareBtn := NewTouchButtonWithIcon("", theme.MailSendIcon(), func() {
						ShowAccessDialog(w, app, "Share Score", score.Title, "Share", false, prefToken, prefServer, func(email *string, bandID *uint32, canEdit bool) error {
							token := app.Preferences().String(prefToken)
							server := app.Preferences().String(prefServer)
							conn, err := network.NewGRPCClient(server, token)
							if err != nil {
								return err
							}
							defer conn.Close()
							client := scorepb.NewScoreServiceClient(conn)
							_, err = client.ShareScore(context.Background(), &scorepb.ShareScoreRequest{
								ScoreId:      score.ID,
								TargetEmail:  email,
								TargetBandId: bandID,
							})
							return err
						})
					})

					revokeBtn := NewTouchButtonWithIcon("", theme.ContentRemoveIcon(), func() {
						ShowAccessDialog(w, app, "Revoke Score Access", score.Title, "Revoke", false, prefToken, prefServer, func(email *string, bandID *uint32, canEdit bool) error {
							token := app.Preferences().String(prefToken)
							server := app.Preferences().String(prefServer)
							conn, err := network.NewGRPCClient(server, token)
							if err != nil {
								return err
							}
							defer conn.Close()
							client := scorepb.NewScoreServiceClient(conn)
							_, err = client.RevokeScoreAccess(context.Background(), &scorepb.RevokeScoreAccessRequest{
								ScoreId:      score.ID,
								TargetEmail:  email,
								TargetBandId: bandID,
							})
							return err
						})
					})
					revokeBtn.Importance = widget.DangerImportance

					if !isLoggedIn {
						shareBtn.Disable()
						revokeBtn.Disable()
					}

					editTitleBtn := NewTouchButtonWithIcon("", theme.DocumentCreateIcon(), func() {
						entry := NewAutoKeyboardEntry()
						entry.SetText(score.Title)
						var d dialog.Dialog
						formContent := container.NewVBox(
							widget.NewLabel("Edit Score Title:"),
							entry,
							container.NewHBox(
								layout.NewSpacer(),
								NewTouchButton("Save", func() {
									if entry.Text != "" {
										_ = db.UpdateScore(score.ID, entry.Text)
										onScoresChanged()
										updateGrid()
										d.Hide()
									}
								}),
								NewTouchButton("Cancel", func() { d.Hide() }),
							),
						)
						d = dialog.NewCustomWithoutButtons("Edit Score", formContent, w)
						winSize := w.Canvas().Size()
						targetWidth := float32(350)
						if winSize.Width < targetWidth {
							targetWidth = winSize.Width * 0.95
						}
						d.Resize(fyne.NewSize(targetWidth, 200))
						d.Show()
						w.Canvas().Focus(entry)
					})

					deleteBtn := NewTouchButtonWithIcon("", theme.DeleteIcon(), func() {
						ShowConfirm("Delete Score", fmt.Sprintf("Are you sure you want to delete '%s'?", score.Title), func(confirmed bool) {
							if confirmed {
								_ = db.MarkScoreDeleted(score.ID)
								onScoresChanged()
								updateGrid()
							}
						}, w)
					})
					deleteBtn.Importance = widget.DangerImportance

					editControls = container.NewVBox(
						container.NewGridWithColumns(2, shareBtn, revokeBtn, editTitleBtn, deleteBtn),
						moveBtn,
					)
				} else {
					readOnlyLabel := widget.NewLabelWithStyle("Shared with you", fyne.TextAlignCenter, fyne.TextStyle{Italic: true})
					setAliasBtn := NewTouchButtonWithIcon("Alias", theme.DocumentCreateIcon(), func() {
						entry := NewAutoKeyboardEntry()
						entry.SetText(score.DisplayTitle())
						var d dialog.Dialog
						formContent := container.NewVBox(
							widget.NewLabel("Set local alias (only visible to you):"),
							entry,
							container.NewHBox(
								layout.NewSpacer(),
								NewTouchButton("Save", func() {
									_ = db.SetScoreAlias(score.ID, entry.Text)
									onScoresChanged()
									updateGrid()
									d.Hide()
								}),
								NewTouchButton("Clear", func() {
									_ = db.SetScoreAlias(score.ID, "")
									onScoresChanged()
									updateGrid()
									d.Hide()
								}),
								NewTouchButton("Cancel", func() { d.Hide() }),
							),
						)
						d = dialog.NewCustomWithoutButtons("Set Alias", formContent, w)
						winSize := w.Canvas().Size()
						targetWidth := float32(350)
						if winSize.Width < targetWidth {
							targetWidth = winSize.Width * 0.95
						}
						d.Resize(fyne.NewSize(targetWidth, 250))
						d.Show()
						w.Canvas().Focus(entry)
					})
					editControls = container.NewVBox(readOnlyLabel, container.NewGridWithColumns(2, setAliasBtn, moveBtn))
				}

				item := container.NewBorder(nil, editControls, nil, nil, card)
				grid.Add(item)
			} else {
				openBtn := NewTouchButton("", func() { showScore(score) })
				openBtn.Importance = widget.LowImportance

				item := container.NewMax(card, openBtn)
				grid.Add(item)
			}
		}

		gridWrapper.Objects = []fyne.CanvasObject{container.NewPadded(container.NewVScroll(grid))}
		gridWrapper.Refresh()
	}

	searchEntry.OnChanged = func(s string) {
		if len(s) >= 3 || len(s) == 0 {
			updateGrid()
		}
	}

	showLibrary = func() {
		updateGrid()

		addBtn := NewTouchButtonWithIcon("Add Score", theme.ContentAddIcon(), func() {
			fileDialog := dialog.NewFileOpen(func(reader fyne.URIReadCloser, err error) {
				if err != nil || reader == nil {
					return
				}
				defer reader.Close()
				filePath := reader.URI().Path()
				title := reader.URI().Name()

				ext := filepath.Ext(title)
				title = strings.TrimSuffix(title, ext)

				_, err = db.AddScoreInFolder(title, filePath, currentFolder)
				if err != nil {
					dialog.ShowError(err, w)
					return
				}
				onScoresChanged()
				updateGrid()
			}, w)
			fileDialog.SetFilter(storage.NewExtensionFileFilter([]string{".pdf"}))
			fileDialog.Show()
		})
		addBtn.Importance = widget.HighImportance

		batchAddBtn := NewTouchButtonWithIcon("Batch Import", theme.FolderOpenIcon(), func() {
			showBatchImportDialog(w, db, currentFolder, func() {
				onScoresChanged()
				updateGrid()
			})
		})

		editToggleBtn := NewTouchButtonWithIcon("Manage", theme.SettingsIcon(), func() {
			editMode = !editMode
			showLibrary()
		})
		if editMode {
			editToggleBtn.SetText("Done")
			editToggleBtn.SetIcon(theme.ConfirmIcon())
			editToggleBtn.Importance = widget.HighImportance
		}

		topControls := container.NewHBox(addBtn, batchAddBtn, editToggleBtn)
		backToDashBtn := NewTouchButtonWithIcon("Dashboard", theme.HomeIcon(), goBack)
		backToDashBtn.Importance = widget.WarningImportance

		searchContainer := container.NewPadded(searchEntry)
		header := container.NewBorder(nil, nil, backToDashBtn, topControls, searchContainer)

		locText := "Location: Root"
		if currentFolder != "" {
			locText = "Location: Root / " + strings.ReplaceAll(currentFolder, "/", " / ")
		}
		locationLabel := widget.NewLabelWithStyle(locText, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})

		newFolderBtn := NewTouchButtonWithIcon("New Folder", theme.FolderNewIcon(), func() {
			showCreateFolderDialog(w, db, currentFolder, func() {
				showLibrary()
			})
		})

		var folderLeft fyne.CanvasObject = locationLabel
		if currentFolder != "" {
			upBtn := NewTouchButtonWithIcon("Up", theme.NavigateBackIcon(), func() {
				currentFolder = localdb.ParentFolder(currentFolder)
				showLibrary()
			})
			folderLeft = container.NewHBox(upBtn, locationLabel)
		}
		folderBar := container.NewPadded(container.NewBorder(nil, nil, folderLeft, newFolderBtn))

		topSection := container.NewVBox(header, folderBar, widget.NewSeparator())
		view := container.NewBorder(topSection, nil, nil, nil, gridWrapper)
		contentWrapper.Objects = []fyne.CanvasObject{view}
		contentWrapper.Refresh()
	}

	showLibrary()
	return contentWrapper
}

func scanPDFsInDir(dirPath string) ([]string, error) {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return nil, err
	}
	var pdfs []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.EqualFold(filepath.Ext(entry.Name()), ".pdf") {
			pdfs = append(pdfs, filepath.Join(dirPath, entry.Name()))
		}
	}
	sort.Strings(pdfs)
	return pdfs, nil
}

func importPDFBatch(db *localdb.DBManager, paths []string, folder string) (int, []string) {
	seen := make(map[string]bool, len(paths))
	imported := 0
	var failed []string
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		base := filepath.Base(p)
		title := strings.TrimSuffix(base, filepath.Ext(base))
		if _, err := db.AddScoreInFolder(title, p, folder); err != nil {
			failed = append(failed, base)
			continue
		}
		imported++
	}
	return imported, failed
}

func folderBasename(path string) string {
	norm := localdb.NormalizeFolderPath(path)
	if idx := strings.LastIndex(norm, "/"); idx >= 0 {
		return norm[idx+1:]
	}
	return norm
}

func countScoresInFolderTree(scores []localdb.Score, folderPath string) int {
	norm := localdb.NormalizeFolderPath(folderPath)
	if norm == "" {
		return len(scores)
	}
	count := 0
	prefix := norm + "/"
	for _, s := range scores {
		if s.Folder == norm || strings.HasPrefix(s.Folder, prefix) {
			count++
		}
	}
	return count
}

func showCreateFolderDialog(w fyne.Window, db *localdb.DBManager, parentFolder string, onCreated func()) {
	entry := NewAutoKeyboardEntry()
	entry.SetPlaceHolder("Folder Name")

	var d dialog.Dialog
	content := container.NewVBox(
		widget.NewLabel("New Folder Name:"),
		entry,
		container.NewHBox(
			layout.NewSpacer(),
			NewTouchButton("Cancel", func() { d.Hide() }),
			NewTouchButton("Create", func() {
				name := strings.TrimSpace(entry.Text)
				if name == "" || strings.ContainsAny(name, "/\\") {
					dialog.ShowInformation("Error", "Please enter a valid folder name.", w)
					return
				}
				fullPath := name
				if parentFolder != "" {
					fullPath = parentFolder + "/" + name
				}
				if err := db.CreateFolder(fullPath); err != nil {
					dialog.ShowError(err, w)
					return
				}
				d.Hide()
				if onCreated != nil {
					onCreated()
				}
			}),
		),
	)
	d = dialog.NewCustomWithoutButtons("New Folder", container.NewPadded(content), w)
	d.Resize(fyne.NewSize(360, 190))
	d.Show()
	w.Canvas().Focus(entry)
}

func showRenameFolderDialog(w fyne.Window, db *localdb.DBManager, folderPath string, onRenamed func()) {
	entry := NewAutoKeyboardEntry()
	entry.SetText(folderBasename(folderPath))

	var d dialog.Dialog
	content := container.NewVBox(
		widget.NewLabel("Folder Name:"),
		entry,
		container.NewHBox(
			layout.NewSpacer(),
			NewTouchButton("Cancel", func() { d.Hide() }),
			NewTouchButton("Save", func() {
				if err := db.RenameFolder(folderPath, entry.Text); err != nil {
					dialog.ShowError(err, w)
					return
				}
				d.Hide()
				if onRenamed != nil {
					onRenamed()
				}
			}),
		),
	)
	d = dialog.NewCustomWithoutButtons("Rename Folder", container.NewPadded(content), w)
	d.Resize(fyne.NewSize(360, 190))
	d.Show()
	w.Canvas().Focus(entry)
}

func showMoveScoreDialog(w fyne.Window, db *localdb.DBManager, score localdb.Score, onMoved func()) {
	folders, err := db.GetFolders()
	if err != nil {
		dialog.ShowError(err, w)
		return
	}

	const rootLabel = "Root (No Folder)"
	options := make([]string, 0, len(folders)+1)
	options = append(options, rootLabel)
	options = append(options, folders...)

	folderSelect := widget.NewSelect(options, nil)
	if score.Folder == "" {
		folderSelect.SetSelected(rootLabel)
	} else {
		folderSelect.SetSelected(score.Folder)
	}

	newFolderEntry := NewAutoKeyboardEntry()
	newFolderEntry.SetPlaceHolder("Or enter new folder path (optional)")

	form := container.NewVBox(
		widget.NewLabel(fmt.Sprintf("Move '%s' to folder:", score.DisplayTitle())),
		folderSelect,
		widget.NewLabel("Or create/move to new folder:"),
		newFolderEntry,
	)

	dialog.ShowCustomConfirm("Move Score", "Move", "Cancel", form, func(confirm bool) {
		if !confirm {
			return
		}
		target := ""
		if custom := localdb.NormalizeFolderPath(newFolderEntry.Text); custom != "" {
			target = custom
		} else if folderSelect.Selected != rootLabel {
			target = folderSelect.Selected
		}
		if err := db.MoveScoreToFolder(score.ID, target); err != nil {
			dialog.ShowError(err, w)
			return
		}
		if onMoved != nil {
			onMoved()
		}
	}, w)
}

type queuedPDFItem struct {
	path     string
	selected bool
}

func showBatchImportDialog(w fyne.Window, db *localdb.DBManager, targetFolder string, onImported func()) {
	var queue []*queuedPDFItem
	seen := make(map[string]bool)

	destText := "Root"
	if targetFolder != "" {
		destText = targetFolder
	}

	listContainer := container.NewVBox()
	countLabel := widget.NewLabel(fmt.Sprintf("Target folder: %s | No PDF files queued yet.", destText))

	var d dialog.Dialog
	var importBtn *TouchButton

	refreshList := func() {
		listContainer.Objects = nil
		selectedCount := 0
		for _, item := range queue {
			it := item
			if it.selected {
				selectedCount++
			}
			chk := widget.NewCheck(filepath.Base(it.path), func(checked bool) {
				it.selected = checked
				sel := 0
				for _, q := range queue {
					if q.selected {
						sel++
					}
				}
				if importBtn != nil {
					importBtn.SetText(fmt.Sprintf("Import Selected (%d)", sel))
					if sel == 0 {
						importBtn.Disable()
					} else {
						importBtn.Enable()
					}
				}
			})
			chk.SetChecked(it.selected)
			listContainer.Add(chk)
		}
		if len(queue) == 0 {
			countLabel.SetText(fmt.Sprintf("Target folder: %s | No PDF files queued yet.", destText))
		} else {
			countLabel.SetText(fmt.Sprintf("Target folder: %s | %d file(s) queued", destText, len(queue)))
		}
		if importBtn != nil {
			importBtn.SetText(fmt.Sprintf("Import Selected (%d)", selectedCount))
			if selectedCount == 0 {
				importBtn.Disable()
			} else {
				importBtn.Enable()
			}
		}
		listContainer.Refresh()
	}

	enqueuePaths := func(paths []string) int {
		added := 0
		for _, p := range paths {
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			queue = append(queue, &queuedPDFItem{path: p, selected: true})
			added++
		}
		refreshList()
		return added
	}

	addFileBtn := NewTouchButtonWithIcon("Add PDF File", theme.ContentAddIcon(), func() {
		fileDialog := dialog.NewFileOpen(func(reader fyne.URIReadCloser, err error) {
			if err != nil || reader == nil {
				return
			}
			defer reader.Close()
			enqueuePaths([]string{reader.URI().Path()})
		}, w)
		fileDialog.SetFilter(storage.NewExtensionFileFilter([]string{".pdf"}))
		fileDialog.Show()
	})

	scanFolderBtn := NewTouchButtonWithIcon("Scan Folder", theme.FolderOpenIcon(), func() {
		folderDialog := dialog.NewFolderOpen(func(list fyne.ListableURI, err error) {
			if err != nil {
				dialog.ShowError(err, w)
				return
			}
			if list == nil {
				return
			}
			pdfs, scanErr := scanPDFsInDir(list.Path())
			if scanErr != nil {
				dialog.ShowError(scanErr, w)
				return
			}
			if len(pdfs) == 0 {
				dialog.ShowInformation("No PDFs Found", "No PDF files found in the selected folder.", w)
				return
			}
			enqueuePaths(pdfs)
		}, w)
		folderDialog.Show()
	})

	selectAllBtn := NewTouchButton("Select All", func() {
		for _, item := range queue {
			item.selected = true
		}
		refreshList()
	})

	clearBtn := NewTouchButton("Clear", func() {
		queue = nil
		seen = make(map[string]bool)
		refreshList()
	})

	importBtn = NewTouchButtonWithIcon("Import Selected (0)", theme.ConfirmIcon(), func() {
		var selectedPaths []string
		for _, item := range queue {
			if item.selected {
				selectedPaths = append(selectedPaths, item.path)
			}
		}
		if len(selectedPaths) == 0 {
			return
		}
		imported, failed := importPDFBatch(db, selectedPaths, targetFolder)
		if d != nil {
			d.Hide()
		}
		if onImported != nil && imported > 0 {
			onImported()
		}
		if len(failed) > 0 {
			dialog.ShowInformation("Batch Import Complete", fmt.Sprintf("Imported %d of %d score(s).\nFailed: %s", imported, len(selectedPaths), strings.Join(failed, ", ")), w)
		} else {
			dialog.ShowInformation("Batch Import Complete", fmt.Sprintf("Imported %d score(s) successfully.", imported), w)
		}
	})
	importBtn.Importance = widget.HighImportance
	importBtn.Disable()

	cancelBtn := NewTouchButtonWithIcon("Cancel", theme.CancelIcon(), func() {
		if d != nil {
			d.Hide()
		}
	})

	pickRow := container.NewHBox(addFileBtn, scanFolderBtn, layout.NewSpacer(), selectAllBtn, clearBtn)
	scroll := container.NewVScroll(listContainer)
	scroll.SetMinSize(fyne.NewSize(460, 210))

	actionRow := container.NewHBox(layout.NewSpacer(), cancelBtn, importBtn)
	content := container.NewVBox(
		countLabel,
		pickRow,
		widget.NewSeparator(),
		scroll,
		widget.NewSeparator(),
		actionRow,
	)

	d = dialog.NewCustomWithoutButtons("Batch Import Scores", container.NewPadded(content), w)
	winSize := w.Canvas().Size()
	targetWidth := float32(520)
	targetHeight := float32(420)
	if winSize.Width > 0 && winSize.Width < targetWidth {
		targetWidth = winSize.Width * 0.95
	}
	if winSize.Height > 0 && winSize.Height < targetHeight {
		targetHeight = winSize.Height * 0.95
	}
	d.Resize(fyne.NewSize(targetWidth, targetHeight))
	d.Show()
}
