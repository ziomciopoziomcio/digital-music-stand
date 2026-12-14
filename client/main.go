package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"github.com/golang-jwt/jwt/v5"
	"github.com/ziomciopoziomcio/digital-music-stand/client/system"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ziomciopoziomcio/digital-music-stand/client/localdb"
	"github.com/ziomciopoziomcio/digital-music-stand/client/network"
	"github.com/ziomciopoziomcio/digital-music-stand/client/plugins"
	"github.com/ziomciopoziomcio/digital-music-stand/client/profiles"
	"github.com/ziomciopoziomcio/digital-music-stand/client/remote"
	"github.com/ziomciopoziomcio/digital-music-stand/client/ui"
	"github.com/ziomciopoziomcio/digital-music-stand/client/updater"
	"github.com/ziomciopoziomcio/digital-music-stand/client/webserver"
	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/bandpb"
	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/concertpb"
	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/scorepb"
	"github.com/ziomciopoziomcio/digital-music-stand/contracts/gen/userpb"
)

var AppVersion = "client-v0.1.0-alpha.1"

func main() {
	if updater.HandleUpdaterArgs(os.Args[1:]) {
		return
	}

	myApp := app.NewWithID("com.digitalmusicstand.client")
	_ = ui.ForceEnglishLocale()
	myWindow := myApp.NewWindow("Digital Music Stand")

	ui.ApplyAppTheme(myApp, "blue")

	homeDir, err := os.UserHomeDir()
	if err != nil {
		log.Fatalf("Fatal: %v", err)
	}
	appDataDir := filepath.Join(homeDir, ".digitalmusicstand")

	logFile, err := system.InitLogger(appDataDir)
	if err == nil && logFile != nil {
		defer logFile.Close()
	}

	pm, err := profiles.NewManager(appDataDir)
	if err != nil {
		log.Fatalf("Fatal: %v", err)
	}

	ui.ApplyAppTheme(myApp, "blue")
	ui.ShowProfileSelector(myWindow, myApp, pm, func(profileID string) {
		launchProfileSession(myWindow, myApp, pm, profileID)
	})

	myWindow.Resize(fyne.NewSize(800, 480))
	myWindow.SetFullScreen(true)
	myWindow.Show()
	InitPlatformWindow(myWindow)
	myApp.Run()
}

func launchProfileSession(myWindow fyne.Window, myApp fyne.App, pm *profiles.Manager, profileID string) {
	sessionCtx, cancelSession := context.WithCancel(context.Background())

	prefToken := profileID + "_jwt_token"
	prefRefresh := profileID + "_refresh_token"
	prefServer := profileID + "_server_addr"
	prefTheme := profileID + "_theme_color"

	themeColor := myApp.Preferences().StringWithFallback(prefTheme, "blue")
	ui.ApplyAppTheme(myApp, themeColor)

	prefMixerPlugin := profileID + "_mixer_plugin"
	prefMixerIP := profileID + "_mixer_ip"
	savedMixer := myApp.Preferences().StringWithFallback(prefMixerPlugin, "None")
	savedIP := myApp.Preferences().StringWithFallback(prefMixerIP, "192.168.1.100")

	if savedMixer != "None" && savedMixer != "" {
		go func() {
			if m, err := plugins.GetMixer(savedMixer); err == nil {
				_ = m.Connect(savedIP)
				plugins.SetActiveMixer(m)
			}
		}()
	}

	profilePath := pm.GetProfilePath(profileID)
	dbPath := filepath.Join(profilePath, "musicstand.db")
	scoresPath := filepath.Join(profilePath, "scores")

	dbMgr, err := localdb.NewDBManager(dbPath)
	if err != nil {
		panic(err)
	}
	dbMgr.SetScoresDir(scoresPath)

	wsMgr := webserver.NewManager(scoresPath)
	wsMgr.Start(8088)

	profileName := "Unknown"
	if profilesList, err := pm.GetProfiles(); err == nil {
		for _, p := range profilesList {
			if p.ID == profileID {
				profileName = p.Name
				break
			}
		}
	}

	remoteServer := remote.NewServer(8089, dbMgr, profileName)
	remoteServer.Start()

	go func() {
		for req := range remoteServer.PairRequestChan {
			ip := strings.Split(req.IP, ":")[0]
			ui.ShowConfirm("Mobile Pilot Connection", fmt.Sprintf("Mobile device at IP %s is trying to connect. Allow?", ip), func(ok bool) {
				req.ResponseChan <- ok
			}, myWindow)
		}
	}()

	netMgr, pwrMgr, medMgr, devMgr := InitManagers()
	mainWrapper := container.NewMax()

	var showDashboard func()
	var showSettings func()
	var showLogin func()
	var showPractice func()
	var showConcert func()
	var showConcertSetup func(editingConcert *localdb.Concert)
	var showPairing func()
	var showInbox func()
	var showProfile func()
	var showLockScreen func()

	var performFullSync func(server string) bool
	var isServerOnline bool
	var currentView string

	setServerOnline := func(online bool) {
		if isServerOnline != online {
			isServerOnline = online
			if currentView == "dashboard" && showDashboard != nil {
				showDashboard()
			}
		}
	}

	hasCredentials := func() bool {
		token := myApp.Preferences().String(prefToken)
		server := myApp.Preferences().String(prefServer)
		return len(token) > 50 && server != ""
	}

	isCloudConnected := func() bool {
		return hasCredentials() && isServerOnline
	}

	cleanupSessionResources := func() {
		cancelSession()
		if m := plugins.GetActiveMixer(); m != nil {
			m.Disconnect()
			plugins.SetActiveMixer(nil)
		}
		_ = wsMgr.Stop()
		remoteServer.Stop()
		_ = dbMgr.Close()
	}

	onSwitchProfile := func() {
		cleanupSessionResources()
		ui.ApplyAppTheme(myApp, "blue")
		ui.ShowProfileSelector(myWindow, myApp, pm, func(newProfileID string) {
			launchProfileSession(myWindow, myApp, pm, newProfileID)
		})
	}

	onDeleteActiveProfile := func() {
		cleanupSessionResources()
		if err := pm.DeleteProfile(profileID); err != nil {
			dialog.ShowError(fmt.Errorf("failed to delete profile: %w", err), myWindow)
		} else {
			ui.ClearProfilePreferences(myApp, profileID)
		}
		ui.ApplyAppTheme(myApp, "blue")
		ui.ShowProfileSelector(myWindow, myApp, pm, func(newProfileID string) {
			launchProfileSession(myWindow, myApp, pm, newProfileID)
		})
	}

	performFullSync = func(server string) bool {
		currentToken := myApp.Preferences().String(prefToken)
		if currentToken == "" {
			setServerOnline(false)
			return false
		}

		conn, err := network.NewGRPCClient(server, currentToken)
		if err != nil {
			setServerOnline(false)
			return true
		}
		defer conn.Close()

		userClient := userpb.NewUserServiceClient(conn)
		_, profileErr := userClient.GetProfile(sessionCtx, &userpb.GetProfileRequest{})

		if profileErr != nil {
			st, ok := status.FromError(profileErr)
			if ok && (st.Code() == codes.Unavailable || st.Code() == codes.DeadlineExceeded) {
				setServerOnline(false)
				return true
			}

			if ok && st.Code() == codes.Unauthenticated {
				refreshToken := myApp.Preferences().String(prefRefresh)
				if refreshToken != "" {
					newJwt, newRef, err := network.RefreshSession(server, refreshToken)
					if err == nil {
						myApp.Preferences().SetString(prefToken, newJwt)
						myApp.Preferences().SetString(prefRefresh, newRef)
						return performFullSync(server)
					}
				}
			}

			myApp.Preferences().SetString(prefToken, "")
			myApp.Preferences().SetString(prefRefresh, "")
			setServerOnline(false)
			return false
		}

		scoreClient := scorepb.NewScoreServiceClient(conn)
		concertClient := concertpb.NewConcertServiceClient(conn)
		bandClient := bandpb.NewBandServiceClient(conn)

		if err := network.SynchronizeScores(sessionCtx, scoreClient, dbMgr, scoresPath); err != nil {
			log.Printf("Score sync error: %v", err)
		}
		if err := network.SynchronizeConcerts(sessionCtx, concertClient, dbMgr); err != nil {
			log.Printf("Concert sync error: %v", err)
		}
		if err := network.SynchronizeInvitations(sessionCtx, bandClient, dbMgr); err != nil {
			log.Printf("Band invite sync error: %v", err)
		}
		if err := network.SynchronizeConcertInvitations(sessionCtx, concertClient, dbMgr); err != nil {
			log.Printf("Concert invite sync error: %v", err)
		}
		if err := network.SynchronizeScoreInvitations(sessionCtx, scoreClient, dbMgr); err != nil {
			log.Printf("Score invite sync error: %v", err)
		}

		setServerOnline(true)
		return true
	}

	forceSync := func() {
		server := myApp.Preferences().String(prefServer)
		if hasCredentials() {
			go func() {
				performFullSync(server)
			}()
		}
	}

	wsMgr.SetOnFileUploaded(func(title, savedPath string) {
		if _, err := dbMgr.AddScore(title, savedPath); err != nil {
			log.Printf("Failed to import uploaded score %q: %v", title, err)
			return
		}
		_ = os.Remove(savedPath)
		forceSync()
	})

	startBackgroundSyncLoop := func(server string) {
		go func() {
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()

			lastSync := time.Now().Add(-10 * time.Minute)

			for {
				token := myApp.Preferences().String(prefToken)
				if token == "" {
					setServerOnline(false)
					select {
					case <-sessionCtx.Done():
						return
					case <-ticker.C:
					}
					continue
				}

				conn, err := network.NewGRPCClient(server, token)
				if err != nil {
					setServerOnline(false)
					select {
					case <-sessionCtx.Done():
						return
					case <-ticker.C:
					}
					continue
				}

				userClient := userpb.NewUserServiceClient(conn)
				_, err = userClient.GetProfile(sessionCtx, &userpb.GetProfileRequest{})
				conn.Close()

				wasOnline := isServerOnline
				if err != nil {
					setServerOnline(false)
				} else {
					setServerOnline(true)
					if !wasOnline || time.Since(lastSync) > 5*time.Minute {
						performFullSync(server)
						lastSync = time.Now()
					}
				}

				select {
				case <-sessionCtx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}

	showDashboard = func() {
		currentView = "dashboard"
		dash := ui.BuildDashboard(myWindow, myApp, showSettings, showLogin, showPractice, showConcert, showPairing, showInbox, showProfile, isCloudConnected, hasCredentials, forceSync)
		mainWrapper.Objects = []fyne.CanvasObject{dash}
		mainWrapper.Refresh()
	}

	showLockScreen = func() {
		currentView = "lockscreen"
		profileInfo, err := pm.GetProfiles()
		hasPin := false
		if err == nil {
			for _, p := range profileInfo {
				if p.ID == profileID && p.PinHash != "" {
					hasPin = true
					break
				}
			}
		}

		if !hasPin {
			dialog.ShowInformation("No PIN", "Profile has no PIN set.", myWindow)
			return
		}

		var previousView fyne.CanvasObject
		if len(mainWrapper.Objects) > 0 {
			previousView = mainWrapper.Objects[0]
		}

		if ui.SetQuickSettingsVisible != nil {
			ui.SetQuickSettingsVisible(false)
		}

		lockView := ui.BuildLockScreen(myWindow, myApp,
			func(enteredPin string) bool {
				return pm.VerifyPin(profileID, enteredPin)
			},
			func() {
				if ui.SetQuickSettingsVisible != nil {
					ui.SetQuickSettingsVisible(true)
				}
				if previousView != nil {
					mainWrapper.Objects = []fyne.CanvasObject{previousView}
					mainWrapper.Refresh()
				} else {
					showDashboard()
				}
			},
		)

		mainWrapper.Objects = []fyne.CanvasObject{lockView}
		mainWrapper.Refresh()
	}

	showSettings = func() {
		currentView = "settings"
		settingsView := ui.BuildSettings(
			myWindow,
			myApp,
			AppVersion,
			showDashboard,
			netMgr,
			pwrMgr,
			medMgr,
			devMgr,
			pm,
			profileID,
			func(newName string) {
				remoteServer.SetProfileName(newName)
			},
			onDeleteActiveProfile,
		)
		mainWrapper.Objects = []fyne.CanvasObject{settingsView}
		mainWrapper.Refresh()
	}

	showLogin = func() {
		currentView = "login"
		loginView := ui.BuildLoginScreen(
			myWindow,
			myApp,
			func(server, email, password string) error {
				token, refreshToken, err := network.Authenticate(server, email, password)
				if err == nil {
					myApp.Preferences().SetString(prefToken, token)
					myApp.Preferences().SetString(prefRefresh, refreshToken)
					myApp.Preferences().SetString(prefServer, server)
					startBackgroundSyncLoop(server)
					showDashboard()
				}
				return err
			},
			func(server, email, password, name, surname string) (string, error) {
				conn, err := network.NewGRPCClient(server, "")
				if err != nil {
					return "", err
				}
				defer conn.Close()

				client := userpb.NewUserServiceClient(conn)
				resp, err := client.RegisterUser(sessionCtx, &userpb.RegisterUserRequest{
					Email:    email,
					Password: password,
					Name:     name,
					Surname:  surname,
				})
				if err != nil {
					return "", err
				}
				return resp.GetMessage(), nil
			},
			func(server, email string) (string, error) {
				conn, err := network.NewGRPCClient(server, "")
				if err != nil {
					return "", err
				}
				defer conn.Close()

				client := userpb.NewUserServiceClient(conn)
				resp, err := client.ResetPassword(sessionCtx, &userpb.ResetPasswordRequest{
					Email: email,
				})
				if err != nil {
					return "", err
				}
				return resp.GetMessage(), nil
			},
			showDashboard,
		)

		mainWrapper.Objects = []fyne.CanvasObject{loginView}
		mainWrapper.Refresh()
	}

	showPractice = func() {
		currentView = "practice"
		practiceView := ui.BuildPracticeMode(myWindow, myApp, dbMgr, profilePath, prefToken, prefServer, forceSync, showDashboard)
		mainWrapper.Objects = []fyne.CanvasObject{practiceView}
		mainWrapper.Refresh()
	}

	showConcert = func() {
		currentView = "concert"
		refreshToken := myApp.Preferences().String(prefRefresh)

		if refreshToken != "" {
			token, _, err := new(jwt.Parser).ParseUnverified(refreshToken, jwt.MapClaims{})
			if err == nil {
				if claims, ok := token.Claims.(jwt.MapClaims); ok {
					if exp, ok := claims["exp"].(float64); ok {
						if time.Until(time.Unix(int64(exp), 0)) < 24*time.Hour {
							ui.ShowConfirm("Warning",
								"Session expiring soon.",
								func(confirm bool) {
									if confirm {
										verifyPin := func(pin string) bool {
											return pm.VerifyPin(profileID, pin)
										}
										concertView := ui.BuildConcertMode(myWindow, myApp, dbMgr, remoteServer, showDashboard, showConcertSetup, forceSync, forceSync, showLockScreen, verifyPin, prefToken, prefServer, profilePath)
										mainWrapper.Objects = []fyne.CanvasObject{concertView}
										mainWrapper.Refresh()
									}
								}, myWindow)
							return
						}
					}
				}
			}
		}

		verifyPin := func(pin string) bool {
			return pm.VerifyPin(profileID, pin)
		}

		concertView := ui.BuildConcertMode(myWindow, myApp, dbMgr, remoteServer, showDashboard, showConcertSetup, forceSync, forceSync, showLockScreen, verifyPin, prefToken, prefServer, profilePath)
		mainWrapper.Objects = []fyne.CanvasObject{concertView}
		mainWrapper.Refresh()
	}

	showConcertSetup = func(editingConcert *localdb.Concert) {
		currentView = "concert_setup"
		setupView := ui.BuildConcertSetup(myWindow, dbMgr, editingConcert, func(id, name, location, startTime string, setlist []localdb.SetlistItem) error {
			if id == "" {
				_, err := dbMgr.AddConcert(name, location, startTime, setlist)
				if err != nil {
					return err
				}
			} else {
				err := dbMgr.UpdateConcert(id, name, location, startTime, setlist)
				if err != nil {
					return err
				}
			}
			forceSync()
			return nil
		}, showConcert)
		mainWrapper.Objects = []fyne.CanvasObject{setupView}
		mainWrapper.Refresh()
	}

	showPairing = func() {
		currentView = "pairing"
		ui.ShowPairingDialog(myWindow, wsMgr)
	}

	showInbox = func() {
		currentView = "inbox"
		inboxView := ui.BuildInbox(myWindow, dbMgr, showDashboard, func(notif localdb.Notification, accept bool) {
			token := myApp.Preferences().String(prefToken)
			server := myApp.Preferences().String(prefServer)

			if token != "" && server != "" {
				go func() {
					conn, err := network.NewGRPCClient(server, token)
					if err != nil {
						return
					}
					defer conn.Close()

					invID, _ := strconv.ParseUint(notif.ReferenceID, 10, 32)
					switch notif.Type {
					case "band_invite":
						bandClient := bandpb.NewBandServiceClient(conn)
						_, _ = bandClient.RespondToInvitation(sessionCtx, &bandpb.RespondToInvitationRequest{
							InvitationId: uint32(invID),
							Accept:       accept,
						})
					case "concert_invite":
						concertClient := concertpb.NewConcertServiceClient(conn)
						_, _ = concertClient.RespondToConcertInvitation(sessionCtx, &concertpb.RespondToConcertInvitationRequest{
							InvitationId: uint32(invID),
							Accept:       accept,
						})
					case "score_invite":
						scoreClient := scorepb.NewScoreServiceClient(conn)
						_, _ = scoreClient.RespondToScoreInvitation(sessionCtx, &scorepb.RespondToScoreInvitationRequest{
							InvitationId: uint32(invID),
							Accept:       accept,
						})
					}

					if accept {
						forceSync()
					}
				}()
			}
		})
		mainWrapper.Objects = []fyne.CanvasObject{inboxView}
		mainWrapper.Refresh()
	}

	showProfile = func() {
		currentView = "profile"
		profileView := ui.BuildProfile(
			myWindow,
			myApp,
			showDashboard,
			func() {
				myApp.Preferences().SetString(prefToken, "")
				myApp.Preferences().SetString(prefRefresh, "")
				setServerOnline(false)
				showProfile()
			},
			func() ([]ui.BandInfo, error) {
				token := myApp.Preferences().String(prefToken)
				server := myApp.Preferences().String(prefServer)
				if token == "" || server == "" {
					return nil, fmt.Errorf("not logged in")
				}
				conn, err := network.NewGRPCClient(server, token)
				if err != nil {
					return nil, err
				}
				defer conn.Close()
				bandClient := bandpb.NewBandServiceClient(conn)
				resp, err := bandClient.ListMyBands(sessionCtx, &bandpb.ListMyBandsRequest{})
				if err != nil {
					return nil, err
				}
				var bands []ui.BandInfo
				for _, b := range resp.GetBands() {
					bands = append(bands, ui.BandInfo{ID: b.Id, Name: b.Name, IsManager: b.IsManager})
				}
				return bands, nil
			},
			func(name string) error {
				token := myApp.Preferences().String(prefToken)
				server := myApp.Preferences().String(prefServer)
				if token == "" || server == "" {
					return fmt.Errorf("not logged in")
				}
				conn, err := network.NewGRPCClient(server, token)
				if err != nil {
					return err
				}
				defer conn.Close()
				bandClient := bandpb.NewBandServiceClient(conn)
				_, err = bandClient.CreateBand(sessionCtx, &bandpb.CreateBandRequest{Name: name})
				return err
			},
			func(bandID uint32, email string) error {
				token := myApp.Preferences().String(prefToken)
				server := myApp.Preferences().String(prefServer)
				if token == "" || server == "" {
					return fmt.Errorf("not logged in")
				}
				conn, err := network.NewGRPCClient(server, token)
				if err != nil {
					return err
				}
				defer conn.Close()
				bandClient := bandpb.NewBandServiceClient(conn)
				_, err = bandClient.InviteMember(sessionCtx, &bandpb.InviteMemberRequest{BandId: bandID, InviteeEmail: email})
				return err
			},
			func(oldPassword, newPassword string) error {
				token := myApp.Preferences().String(prefToken)
				server := myApp.Preferences().String(prefServer)
				if token == "" || server == "" {
					return fmt.Errorf("not logged in")
				}
				conn, err := network.NewGRPCClient(server, token)
				if err != nil {
					return err
				}
				defer conn.Close()
				userClient := userpb.NewUserServiceClient(conn)
				_, err = userClient.ChangePassword(sessionCtx, &userpb.ChangePasswordRequest{OldPassword: oldPassword, NewPassword: newPassword})
				return err
			},
			func(password string) error {
				token := myApp.Preferences().String(prefToken)
				server := myApp.Preferences().String(prefServer)
				if token == "" || server == "" {
					return fmt.Errorf("not logged in")
				}
				conn, err := network.NewGRPCClient(server, token)
				if err != nil {
					return err
				}
				defer conn.Close()
				userClient := userpb.NewUserServiceClient(conn)
				_, err = userClient.DeleteAccount(sessionCtx, &userpb.DeleteAccountRequest{Password: password})
				return err
			},
			func(bandID uint32) ([]ui.MemberInfo, error) {
				token := myApp.Preferences().String(prefToken)
				server := myApp.Preferences().String(prefServer)
				if token == "" || server == "" {
					return nil, fmt.Errorf("not logged in")
				}
				conn, err := network.NewGRPCClient(server, token)
				if err != nil {
					return nil, err
				}
				defer conn.Close()
				bandClient := bandpb.NewBandServiceClient(conn)
				resp, err := bandClient.ListBandMembers(sessionCtx, &bandpb.ListBandMembersRequest{BandId: bandID})
				if err != nil {
					return nil, err
				}
				var members []ui.MemberInfo
				for _, m := range resp.GetMembers() {
					members = append(members, ui.MemberInfo{UserID: m.GetUserId(), Email: m.GetEmail(), Name: m.GetName(), Surname: m.GetSurname(), Role: m.GetRole()})
				}
				return members, nil
			},
			func(bandID uint32, userID uint32, email string) error {
				token := myApp.Preferences().String(prefToken)
				server := myApp.Preferences().String(prefServer)
				if token == "" || server == "" {
					return fmt.Errorf("not logged in")
				}
				conn, err := network.NewGRPCClient(server, token)
				if err != nil {
					return err
				}
				defer conn.Close()
				bandClient := bandpb.NewBandServiceClient(conn)
				_, err = bandClient.RemoveMember(sessionCtx, &bandpb.RemoveMemberRequest{BandId: bandID, UserId: userID, Email: email})
				return err
			},
			hasCredentials(),
			myApp.Preferences().String(prefServer),
		)
		mainWrapper.Objects = []fyne.CanvasObject{profileView}
		mainWrapper.Refresh()
	}

	appWithQuickSettings := ui.WrapWithQuickSettings(myWindow, myApp, mainWrapper, profileID, showLockScreen, onSwitchProfile, isCloudConnected, medMgr)

	showDashboard()
	myWindow.SetContent(appWithQuickSettings)

	savedServer := myApp.Preferences().String(prefServer)
	if hasCredentials() {
		startBackgroundSyncLoop(savedServer)
	}
}
