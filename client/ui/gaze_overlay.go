package ui

import (
	"image/color"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"github.com/ziomciopoziomcio/digital-music-stand/client/eyetrack"
)

const (
	defaultDwellDuration    = 3000 * time.Millisecond
	defaultCooldownDuration = 1000 * time.Millisecond
	defaultDropoutGrace     = 350 * time.Millisecond
	defaultMaxHeadYaw       = eyetrack.DefaultMaxHeadYaw
)

type gazeStateMachine struct {
	requiredDwellTime time.Duration
	cooldownDuration  time.Duration
	dropoutGrace      time.Duration
	maxHeadYaw        float64
	currentTarget     string
	gazeStart         time.Time
	cooldownUntil     time.Time
	lastValidFrame    time.Time
	lastNormX         float64
}

func newGazeStateMachine() *gazeStateMachine {
	return &gazeStateMachine{
		requiredDwellTime: defaultDwellDuration,
		cooldownDuration:  defaultCooldownDuration,
		dropoutGrace:      defaultDropoutGrace,
		maxHeadYaw:        defaultMaxHeadYaw,
	}
}

func (g *gazeStateMachine) step(point eyetrack.GazePoint, now time.Time, enabled, locked bool, minX, maxX float64) (zone string, progress float64, triggered string) {
	if !enabled || locked {
		g.currentTarget = ""
		g.gazeStart = time.Time{}
		g.lastValidFrame = time.Time{}
		return "", 0, ""
	}

	if maxX <= minX {
		maxX = minX + 0.1
	}

	if !g.cooldownUntil.IsZero() && now.Before(g.cooldownUntil) {
		g.currentTarget = ""
		g.lastValidFrame = time.Time{}
		return "", 0, ""
	}
	g.cooldownUntil = time.Time{}

	if !point.IsFaceDetected() {
		if g.currentTarget != "" && !g.lastValidFrame.IsZero() && now.Sub(g.lastValidFrame) <= g.dropoutGrace {
			heldElapsed := g.lastValidFrame.Sub(g.gazeStart)
			heldProg := float64(heldElapsed) / float64(g.requiredDwellTime)
			if heldProg >= 1 {
				heldProg = 0.99
			}
			if heldProg < 0 {
				heldProg = 0
			}
			return g.currentTarget, heldProg, ""
		}
		g.currentTarget = ""
		g.gazeStart = time.Time{}
		return "", 0, ""
	}

	if !point.IsFaceFrontal(g.maxHeadYaw) {
		g.currentTarget = ""
		g.gazeStart = time.Time{}
		g.lastValidFrame = time.Time{}
		return "", 0, ""
	}

	g.lastValidFrame = now

	normX := (point.X - minX) / (maxX - minX)
	if normX < 0 {
		normX = 0
	}
	if normX > 1 {
		normX = 1
	}
	g.lastNormX = normX

	newTarget := ""
	if normX < 0.20 {
		newTarget = "PREV"
	} else if normX > 0.80 {
		newTarget = "NEXT"
	}

	if newTarget != g.currentTarget {
		g.currentTarget = newTarget
		g.gazeStart = now
		return newTarget, 0, ""
	}

	if g.currentTarget == "" {
		return "", 0, ""
	}

	elapsed := now.Sub(g.gazeStart)
	progress = float64(elapsed) / float64(g.requiredDwellTime)
	if progress > 1 {
		progress = 1
	}

	if elapsed >= g.requiredDwellTime {
		triggeredZone := g.currentTarget
		g.currentTarget = ""
		g.gazeStart = now
		g.cooldownUntil = now.Add(g.cooldownDuration)
		return triggeredZone, 1, triggeredZone
	}

	return g.currentTarget, progress, ""
}

func NewGazeOverlay(w fyne.Window, app fyne.App, onPrev, onNext func(), isLocked func() bool) (*fyne.Container, func()) {
	tracker := eyetrack.GetTracker()

	leftZone := canvas.NewRectangle(color.Transparent)
	rightZone := canvas.NewRectangle(color.Transparent)

	gazeProgressCircle := canvas.NewCircle(theme.PrimaryColor())
	gazeProgressCircle.Hide()

	overlay := container.NewWithoutLayout(leftZone, rightZone, gazeProgressCircle)
	stopChan := make(chan struct{})

	go func() {
		syncTracker := func() {
			if app.Preferences().BoolWithFallback("eyetrack_enabled", false) {
				camID := app.Preferences().IntWithFallback("eyetrack_camera", 0)
				_ = tracker.Start(camID, false)
			} else {
				tracker.Stop()
			}
		}
		syncTracker()

		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopChan:
				tracker.Stop()
				return
			case <-ticker.C:
				syncTracker()
			}
		}
	}()

	go func() {
		sm := newGazeStateMachine()
		var lastZone string

		for {
			select {
			case <-stopChan:
				return
			case point := <-tracker.GazeChan:
				enabled := app.Preferences().BoolWithFallback("eyetrack_enabled", false)
				winSize := w.Canvas().Size()
				locked := (isLocked != nil && isLocked()) || winSize.Width == 0 || winSize.Height == 0

				if !enabled || locked {
					sm.step(point, time.Now(), false, true, 0.3, 0.7)
					lastZone = ""
					leftZone.FillColor = color.Transparent
					rightZone.FillColor = color.Transparent
					gazeProgressCircle.Hide()
					overlay.Refresh()
					continue
				}

				leftZone.Resize(fyne.NewSize(winSize.Width*0.2, winSize.Height))
				leftZone.Move(fyne.NewPos(0, 0))

				rightZone.Resize(fyne.NewSize(winSize.Width*0.2, winSize.Height))
				rightZone.Move(fyne.NewPos(winSize.Width*0.8, 0))

				minX := app.Preferences().FloatWithFallback("eyetrack_min_x", 0.3)
				maxX := app.Preferences().FloatWithFallback("eyetrack_max_x", 0.7)

				zone, progress, triggered := sm.step(point, time.Now(), enabled, false, minX, maxX)
				activeColor := color.NRGBA{R: 56, G: 189, B: 248, A: 60}

				if zone != lastZone && triggered == "" {
					lastZone = zone
					gazeProgressCircle.Hide()

					if zone == "PREV" {
						leftZone.FillColor = activeColor
						rightZone.FillColor = color.Transparent
					} else if zone == "NEXT" {
						leftZone.FillColor = color.Transparent
						rightZone.FillColor = activeColor
					} else {
						leftZone.FillColor = color.Transparent
						rightZone.FillColor = color.Transparent
					}

					leftZone.Refresh()
					rightZone.Refresh()
					overlay.Refresh()
					continue
				}

				if triggered != "" {
					gazeProgressCircle.Hide()
					successColor := color.NRGBA{R: 34, G: 197, B: 94, A: 100}
					if triggered == "PREV" {
						leftZone.FillColor = successColor
						leftZone.Refresh()
						if onPrev != nil {
							onPrev()
						}
					} else {
						rightZone.FillColor = successColor
						rightZone.Refresh()
						if onNext != nil {
							onNext()
						}
					}
					lastZone = ""
					continue
				}

				if zone != "" {
					size := float32(120 * progress)
					var circleX float32
					if zone == "PREV" {
						circleX = (winSize.Width * 0.1) - (size / 2)
					} else {
						circleX = (winSize.Width * 0.9) - (size / 2)
					}

					gazeProgressCircle.Resize(fyne.NewSize(size, size))
					gazeProgressCircle.Move(fyne.NewPos(circleX, winSize.Height/2-size/2))
					gazeProgressCircle.Show()
					gazeProgressCircle.Refresh()
				}
			}
		}
	}()

	stopFunc := func() {
		close(stopChan)
	}

	return overlay, stopFunc
}
