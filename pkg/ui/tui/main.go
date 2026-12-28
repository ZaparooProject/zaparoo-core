// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later
//
// This file is part of Zaparoo Core.
//
// Zaparoo Core is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// Zaparoo Core is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.

package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/client"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rs/zerolog/log"
)

func mainAppFooterText() string {
	return i18n.T("Connect with the Zaparoo App (iOS/Android):") +
		" [::bu:https://zaparoo.app/]https://zaparoo.app/[::BU:-]"
}

const (
	PageMain                   = "main"
	PageSettingsMain           = "settings_main"
	PageSettingsBasic          = "settings_basic"
	PageSettingsAdvanced       = "settings_advanced"
	PageSettingsBackup         = "settings_backup"
	PageSettingsBackupList     = "settings_backup_list"
	PageSettingsOnline         = "settings_online"
	PageSettingsRemoteActivity = "settings_remote_activity"
	PageSettingsReaderList     = "settings_reader_list"
	PageSettingsReaderEdit     = "settings_reader_edit"
	PageSettingsIgnoreSystems  = "settings_ignore_systems"
	PageSettingsTagsWrite      = "settings_tags_write"
	PageSettingsAudio          = "settings_audio"
	PageSettingsReaders        = "settings_readers"
	PageSettingsScanMode       = "settings_readers_scanMode"
	PageSettingsAudioMenu      = "settings_audio_menu"
	PageSettingsReadersMenu    = "settings_readers_menu"
	PageSettingsTUI            = "settings_tui"
	PageSettingsProfiles       = "settings_profiles"
	PageSettingsAbout          = "settings_about"
	PageSettingsCredits        = "settings_credits"
	PageSettingsCreditsViewer  = "settings_credits_viewer"
	PageSettingsMediaServers   = "settings_media_servers"
	PageSearchMedia            = "search_media"
	PageExportLog              = "export_log"
	PageGenerateDB             = "generate_db"
	PageProfilesList           = "profiles_list"
	PageProfilesEdit           = "profiles_edit"
	PageClients                = "clients"
)

// ButtonGridItem represents a button in the grid with its help text.
type ButtonGridItem struct {
	Button   *tview.Button
	HelpText string
	Disabled bool
}

// ButtonGrid is a 2-row button grid for the main menu.
type ButtonGrid struct {
	*tview.Box
	app        *tview.Application
	onHelp     func(string)
	onEscape   func()
	buttons    [][]*ButtonGridItem
	focusedRow int
	focusedCol int
	cols       int
}

// NewButtonGrid creates a new 2-row button grid.
func NewButtonGrid(app *tview.Application, cols int) *ButtonGrid {
	return &ButtonGrid{
		Box:     tview.NewBox(),
		app:     app,
		buttons: make([][]*ButtonGridItem, 2),
		cols:    cols,
	}
}

// AddRow adds a row of buttons to the grid.
func (bg *ButtonGrid) AddRow(items ...*ButtonGridItem) *ButtonGrid {
	row := 0
	if len(bg.buttons[0]) > 0 {
		row = 1
	}
	bg.buttons[row] = items
	return bg
}

// SetOnHelp sets the callback for help text changes.
func (bg *ButtonGrid) SetOnHelp(fn func(string)) *ButtonGrid {
	bg.onHelp = fn
	return bg
}

// SetOnEscape sets the callback for escape key.
func (bg *ButtonGrid) SetOnEscape(fn func()) *ButtonGrid {
	bg.onEscape = fn
	return bg
}

// triggerHelp calls the help callback with current button's help text.
func (bg *ButtonGrid) triggerHelp() {
	if bg.onHelp != nil && len(bg.buttons) > bg.focusedRow && len(bg.buttons[bg.focusedRow]) > bg.focusedCol {
		item := bg.buttons[bg.focusedRow][bg.focusedCol]
		if item != nil {
			bg.onHelp(item.HelpText)
		}
	}
}

// FocusFirst sets focus to first enabled button.
func (bg *ButtonGrid) FocusFirst() {
	bg.focusedRow = 0
	bg.focusedCol = 0
	if !bg.isCurrentEnabled() {
		bg.findNextEnabled(1, 0)
	}
	bg.triggerHelp()
}

// SetFocus sets focus to a specific button position.
func (bg *ButtonGrid) SetFocus(row, col int) {
	bg.focusedRow = row
	bg.focusedCol = col
	if !bg.isCurrentEnabled() {
		bg.FocusFirst()
		return
	}
	bg.triggerHelp()
}

// GetFocus returns the current focused button position.
func (bg *ButtonGrid) GetFocus() (row, col int) {
	return bg.focusedRow, bg.focusedCol
}

// findNextEnabled moves to next enabled button in given direction.
func (bg *ButtonGrid) findNextEnabled(colDir, rowDir int) bool {
	startRow, startCol := bg.focusedRow, bg.focusedCol
	for {
		bg.focusedCol += colDir
		bg.focusedRow += rowDir

		if bg.focusedCol >= bg.cols {
			bg.focusedCol = 0
			bg.focusedRow++
		} else if bg.focusedCol < 0 {
			bg.focusedCol = bg.cols - 1
			bg.focusedRow--
		}

		if bg.focusedRow >= 2 {
			bg.focusedRow = 0
		} else if bg.focusedRow < 0 {
			bg.focusedRow = 1
		}

		if bg.focusedRow == startRow && bg.focusedCol == startCol {
			return false
		}

		if len(bg.buttons) > bg.focusedRow && len(bg.buttons[bg.focusedRow]) > bg.focusedCol {
			item := bg.buttons[bg.focusedRow][bg.focusedCol]
			if item != nil && !item.Disabled {
				return true
			}
		}
	}
}

// Draw renders the button grid.
func (bg *ButtonGrid) Draw(screen tcell.Screen) {
	bg.DrawForSubclass(screen, bg)

	x, y, width, height := bg.GetInnerRect()
	if width <= 0 || height < 2 || len(bg.buttons) < 2 {
		return
	}

	hasFocus := bg.HasFocus()
	buttonWidth := width / bg.cols
	spacing := 1

	for rowIdx, row := range bg.buttons {
		if row == nil {
			continue
		}
		rowY := y + rowIdx
		if rowIdx >= height {
			break
		}

		for colIdx, item := range row {
			if item == nil || item.Button == nil {
				continue
			}

			btnX := x + colIdx*(buttonWidth+spacing)
			btnWidth := buttonWidth
			if colIdx == len(row)-1 {
				btnWidth = width - colIdx*(buttonWidth+spacing)
			}

			item.Button.SetRect(btnX, rowY, btnWidth, 1)

			if hasFocus && rowIdx == bg.focusedRow && colIdx == bg.focusedCol {
				item.Button.Focus(func(_ tview.Primitive) {})
			} else {
				item.Button.Blur()
			}

			item.Button.Draw(screen)
		}
	}
}

// Focus implements tview.Primitive.
func (bg *ButtonGrid) Focus(delegate func(p tview.Primitive)) {
	bg.triggerHelp()
	bg.Box.Focus(delegate)
}

// InputHandler handles keyboard input.
func (bg *ButtonGrid) InputHandler() func(event *tcell.EventKey, setFocus func(p tview.Primitive)) {
	return bg.WrapInputHandler(func(event *tcell.EventKey, setFocus func(p tview.Primitive)) {
		switch event.Key() {
		case tcell.KeyLeft, tcell.KeyBacktab:
			oldCol := bg.focusedCol
			bg.focusedCol--
			if bg.focusedCol < 0 {
				bg.focusedCol = bg.cols - 1
			}
			if !bg.isCurrentEnabled() {
				bg.focusedCol = oldCol
				bg.findNextEnabled(-1, 0)
			}
			bg.triggerHelp()

		case tcell.KeyRight, tcell.KeyTab:
			oldCol := bg.focusedCol
			bg.focusedCol++
			if bg.focusedCol >= bg.cols {
				bg.focusedCol = 0
			}
			if !bg.isCurrentEnabled() {
				bg.focusedCol = oldCol
				bg.findNextEnabled(1, 0)
			}
			bg.triggerHelp()

		case tcell.KeyUp:
			oldRow := bg.focusedRow
			bg.focusedRow--
			if bg.focusedRow < 0 {
				bg.focusedRow = 1
			}
			if !bg.isCurrentEnabled() {
				bg.focusedRow = oldRow
			}
			bg.triggerHelp()

		case tcell.KeyDown:
			oldRow := bg.focusedRow
			bg.focusedRow++
			if bg.focusedRow >= 2 {
				bg.focusedRow = 0
			}
			if !bg.isCurrentEnabled() {
				bg.focusedRow = oldRow
			}
			bg.triggerHelp()

		case tcell.KeyEnter:
			if bg.isCurrentEnabled() {
				item := bg.buttons[bg.focusedRow][bg.focusedCol]
				if handler := item.Button.InputHandler(); handler != nil {
					handler(event, setFocus)
				}
			}

		case tcell.KeyEscape:
			if bg.onEscape != nil {
				bg.onEscape()
			}

		default:
		}
	})
}

// isCurrentEnabled checks if the currently focused button is enabled.
func (bg *ButtonGrid) isCurrentEnabled() bool {
	if len(bg.buttons) > bg.focusedRow && len(bg.buttons[bg.focusedRow]) > bg.focusedCol {
		item := bg.buttons[bg.focusedRow][bg.focusedCol]
		return item != nil && !item.Disabled
	}
	return false
}

// MouseHandler handles mouse input.
func (bg *ButtonGrid) MouseHandler() func(
	action tview.MouseAction,
	event *tcell.EventMouse,
	setFocus func(p tview.Primitive),
) (bool, tview.Primitive) {
	return bg.WrapMouseHandler(func(
		action tview.MouseAction,
		event *tcell.EventMouse,
		setFocus func(p tview.Primitive),
	) (bool, tview.Primitive) {
		// Handle mouse down to show highlight immediately during press
		if action == tview.MouseLeftDown {
			mouseX, mouseY := event.Position()
			for rowIdx, row := range bg.buttons {
				for colIdx, item := range row {
					if item == nil || item.Button == nil || item.Disabled {
						continue
					}
					bx, by, bw, bh := item.Button.GetRect()
					if mouseX >= bx && mouseX < bx+bw && mouseY >= by && mouseY < by+bh {
						bg.focusedRow = rowIdx
						bg.focusedCol = colIdx
						setFocus(bg)
						bg.triggerHelp()
						return true, nil
					}
				}
			}
			return false, nil
		}

		// Handle click to trigger action
		if action == tview.MouseLeftClick {
			mouseX, mouseY := event.Position()
			for rowIdx, row := range bg.buttons {
				for colIdx, item := range row {
					if item == nil || item.Button == nil || item.Disabled {
						continue
					}
					bx, by, bw, bh := item.Button.GetRect()
					if mouseX >= bx && mouseX < bx+bw && mouseY >= by && mouseY < by+bh {
						bg.focusedRow = rowIdx
						bg.focusedCol = colIdx
						setFocus(bg)
						bg.triggerHelp()
						if handler := item.Button.InputHandler(); handler != nil {
							handler(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), setFocus)
						}
						return true, bg
					}
				}
			}
		}
		return false, nil
	})
}

// MainFrame wraps the main page content and adds keyboard hints to the bottom border.
type MainFrame struct {
	*tview.Box
	content tview.Primitive
}

// NewMainFrame creates a wrapper that adds hints to the main page.
func NewMainFrame(content tview.Primitive) *MainFrame {
	return &MainFrame{
		Box:     tview.NewBox(),
		content: content,
	}
}

// Draw renders the wrapped content and adds hints to the bottom border.
func (mf *MainFrame) Draw(screen tcell.Screen) {
	x, y, width, height := mf.GetRect()
	if mf.content != nil {
		mf.content.SetRect(x, y, width, height)
		mf.content.Draw(screen)
	}

	if height > 2 && width > 4 {
		bottomY := y + height - 1

		hints := defaultHintsRunes()
		availableWidth := width - 4
		if len(hints) > availableWidth {
			hints = hints[:availableWidth]
		}

		startX := x + (width-len(hints))/2
		t := CurrentTheme()
		style := tcell.StyleDefault.
			Foreground(t.BorderColor).
			Background(t.PrimitiveBackgroundColor)

		clearStart := startX - 1
		clearEnd := startX + len(hints) + 1
		for i := clearStart; i < clearEnd; i++ {
			screen.SetContent(i, bottomY, ' ', nil, style)
		}

		for i, r := range hints {
			screen.SetContent(startX+i, bottomY, r, nil, style)
		}
	}
}

// Focus delegates to the wrapped content.
func (mf *MainFrame) Focus(delegate func(p tview.Primitive)) {
	if mf.content != nil {
		delegate(mf.content)
	}
}

// HasFocus returns whether the wrapped content has focus.
func (mf *MainFrame) HasFocus() bool {
	if mf.content != nil {
		return mf.content.HasFocus()
	}
	return false
}

// InputHandler delegates to the wrapped content.
func (mf *MainFrame) InputHandler() func(event *tcell.EventKey, setFocus func(p tview.Primitive)) {
	if mf.content != nil {
		return mf.content.InputHandler()
	}
	return nil
}

// MouseHandler delegates to the wrapped content.
func (mf *MainFrame) MouseHandler() func(
	action tview.MouseAction,
	event *tcell.EventMouse,
	setFocus func(p tview.Primitive),
) (bool, tview.Primitive) {
	if mf.content != nil {
		return mf.content.MouseHandler()
	}
	return nil
}

// mainPageState manages the notification listener lifecycle for the main page.
// This encapsulates the cancel function to prevent race conditions when
// the main page is rebuilt.
type mainPageState struct {
	cancel context.CancelFunc
	mu     syncutil.Mutex
}

// Cancel cancels any running notification listener.
func (s *mainPageState) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

// SetCancel stores a new cancel function, canceling any previous one first.
func (s *mainPageState) SetCancel(cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	s.cancel = cancel
}

var mainPageNotifyState = &mainPageState{}

func BuildMainPage(
	cfg *config.Instance,
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
	isRunning func() bool,
	logDestPath string,
	logDestName string,
	session *Session,
) tview.Primitive {
	if session == nil {
		session = defaultSession
	}
	mainPageNotifyState.Cancel()

	notifyCtx, notifyCancel := context.WithCancel(context.Background())
	mainPageNotifyState.SetCancel(notifyCancel)

	condition := resolveServiceCondition(cfg, isRunning)
	svcRunning := condition == serviceRunning
	log.Debug().Int("condition", int(condition)).Msg("TUI: service status check")

	apiClient := client.NewLocalAPIClient(cfg)
	svc := NewSettingsService(apiClient)

	main := tview.NewFlex().SetDirection(tview.FlexRow)
	main.SetTitle(" Zaparoo Core v" + config.AppVersion + " (" + pl.ID() + ") ").
		SetBorder(true).
		SetTitleAlign(tview.AlignCenter)

	introText := tview.NewTextView().
		SetText(i18n.T("Visit [::bu:https://zaparoo.org]zaparoo.org[::BU:-] for guides and support.") + "\n").
		SetDynamicColors(true).
		SetWordWrap(true)

	statusText := tview.NewTextView().SetDynamicColors(true)
	svcStatus := serviceStatusText(cfg, pl, condition)

	ip := helpers.GetLocalIP()
	var ipDisplay string
	if ip == "" {
		ipDisplay = i18n.T("Unknown")
	} else {
		ipDisplay = ip
	}

	webUI := webUIAddress(cfg)

	statusText.SetText(fmt.Sprintf(
		"%s %s\n%s %s\n%s %s\n%s\n[:::%s]%s[:::-]",
		FormatLabel(i18n.T("Service")), svcStatus,
		FormatLabel(i18n.T("Address")), ipDisplay,
		FormatLabel(i18n.T("Version")), updateStatusLine(cfg),
		FormatLabel(i18n.T("Web UI")),
		webUI, webUI,
	))

	leftColumn := tview.NewFlex().SetDirection(tview.FlexRow)
	leftColumn.AddItem(introText, 3, 0, false)
	leftColumn.AddItem(statusText, 0, 1, false)

	scanningArea := NewScanningArea(app)

	if svcRunning {
		ctx, cancel := tuiContext()
		readers, err := svc.GetReaders(ctx)
		cancel()
		if err != nil {
			log.Warn().Err(err).Msg("failed to get readers")
		} else {
			driver := ""
			if len(readers.Readers) > 0 {
				driver = readers.Readers[0].Driver
			}
			scanningArea.SetReaderInfo(len(readers.Readers), driver)
		}

		ctx, cancel = tuiContext()
		tokens, err := svc.GetTokens(ctx)
		cancel()
		if err == nil && len(tokens.Active) > 0 {
			scanningArea.SetTokenInfo(
				tokens.Active[0].ScanTime.Format("2006-01-02 15:04:05"),
				tokens.Active[0].UID,
				tokens.Active[0].Text,
			)
		}

		go func() {
			log.Debug().Msg("starting notification listener")
			retryDelay := time.Second
			const maxRetryDelay = 30 * time.Second

			for {
				select {
				case <-notifyCtx.Done():
					log.Debug().Msg("notification listener cancelled")
					return
				default:
				}

				notifyType, resp, err := client.WaitNotifications(
					notifyCtx, -1, cfg,
					models.NotificationTokensAdded,
					models.NotificationTokensRemoved,
					models.NotificationReadersConnected,
					models.NotificationReadersDisconnected,
					models.NotificationKioskState,
				)
				switch {
				case errors.Is(err, client.ErrRequestTimeout):
					retryDelay = time.Second
					continue
				case errors.Is(err, client.ErrRequestCancelled):
					log.Debug().Msg("notification listener: request cancelled")
					return
				case err != nil:
					log.Warn().Err(err).Dur("retry_in", retryDelay).Msg("notification listener error, retrying")
					select {
					case <-notifyCtx.Done():
						return
					case <-time.After(retryDelay):
					}
					retryDelay *= 2
					if retryDelay > maxRetryDelay {
						retryDelay = maxRetryDelay
					}
					continue
				}

				retryDelay = time.Second

				log.Debug().Str("type", notifyType).Msg("received notification")

				switch notifyType {
				case models.NotificationTokensAdded:
					var token models.TokenResponse
					if err := json.Unmarshal([]byte(resp), &token); err != nil {
						log.Error().Err(err).Str("resp", resp).Msg("error unmarshalling token notification")
						continue
					}
					app.QueueUpdateDraw(func() {
						scanningArea.SetTokenInfo(
							token.ScanTime.Format("2006-01-02 15:04:05"),
							token.UID,
							token.Text,
						)
					})

				case models.NotificationTokensRemoved:
					app.QueueUpdateDraw(func() {
						scanningArea.ClearToken()
					})

				case models.NotificationReadersConnected, models.NotificationReadersDisconnected:
					ctx, cancel := tuiContext()
					readers, err := svc.GetReaders(ctx)
					cancel()
					if err != nil {
						log.Warn().Err(err).Msg("failed to refresh reader status")
						continue
					}
					driver := ""
					if len(readers.Readers) > 0 {
						driver = readers.Readers[0].Driver
					}
					app.QueueUpdateDraw(func() {
						scanningArea.SetReaderInfo(len(readers.Readers), driver)
					})

				case models.NotificationKioskState:
					// The lock changed under this screen: a temporary unlock
					// ran out, or an app locked or unlocked the device. The
					// main page is rebuilt so its buttons match. Any other
					// page is left alone and rebuilds this one on return.
					app.QueueUpdateDraw(func() {
						if name, _ := pages.GetFrontPage(); name == PageMain {
							BuildMainPage(cfg, pages, app, pl, isRunning, logDestPath, logDestName, session)
						}
					})
				}
			}
		}()
	}

	rightColumn := tview.NewFlex().SetDirection(tview.FlexRow)
	rightColumn.AddItem(scanningArea, 0, 1, false)

	divider := NewVerticalDivider()
	contentFlex := tview.NewFlex().SetDirection(tview.FlexColumn)
	contentFlex.AddItem(leftColumn, 0, 1, false)
	contentFlex.AddItem(divider, 1, 0, false)
	contentFlex.AddItem(rightColumn, 0, 1, false)

	helpText := tview.NewTextView().SetTextAlign(tview.AlignCenter)

	rebuildMainPage := func() {
		BuildMainPage(cfg, pages, app, pl, isRunning, logDestPath, logDestName, session)
	}

	buttonGrid := NewButtonGrid(app, 3)

	saveFocus := func() {
		row, col := buttonGrid.GetFocus()
		session.SetMainMenuFocus(row, col)
	}

	searchButton := tview.NewButton(i18n.T("Search media")).SetSelectedFunc(func() {
		saveFocus()
		BuildSearchMedia(svc, pages, app, session)
	})
	writeButton := tview.NewButton(i18n.T("Custom write")).SetSelectedFunc(func() {
		saveFocus()
		BuildTagsWriteMenu(svc, pages, app, session)
	})
	updateDBButton := tview.NewButton(i18n.T("Manage media")).SetSelectedFunc(func() {
		saveFocus()
		BuildGenerateDBPage(cfg, pages, app)
	})
	// While the service is not running, Settings is disabled and the log page
	// is the one thing inside it anybody needs — so the slot becomes that page
	// rather than a dead button. This is the state where a user has to get
	// their log to somebody, and Settings was the only door to it.
	settingsButton := tview.NewButton(i18n.T("Settings")).SetSelectedFunc(func() {
		saveFocus()
		BuildSettingsMainMenu(cfg, pages, app, pl, rebuildMainPage, logDestPath, logDestName)
	})
	settingsHelp := i18n.T("Manage settings for Core service")
	if !svcRunning {
		settingsButton = tview.NewButton(i18n.T("Logs")).SetSelectedFunc(func() {
			saveFocus()
			BuildExportLogModal(pages, app, pl, logDestPath, logDestName, rebuildMainPage)
		})
		settingsHelp = i18n.T("View and upload log files to report a problem")
	}
	profilesButton := tview.NewButton(i18n.T("Profiles")).SetSelectedFunc(func() {
		saveFocus()
		BuildProfilesPage(svc, pages, app)
	})
	exitButton := tview.NewButton(i18n.T("Exit")).SetSelectedFunc(func() {
		notifyCancel()
		app.Stop()
	})

	// A locked device offers nothing here that changes it: Core would
	// refuse each of these anyway, so they are shown as unavailable and the
	// Settings slot becomes the way to unlock.
	var kioskState *models.KioskResponse
	if svcRunning {
		kioskCtx, kioskCancel := tuiContext()
		state, kioskErr := svc.GetKiosk(kioskCtx)
		kioskCancel()
		if kioskErr != nil {
			log.Debug().Err(kioskErr).Msg("TUI: could not read kiosk state")
		} else {
			kioskState = state
		}
	}
	locked := kioskLocked(kioskState)
	if locked {
		canUnlock := kioskState.Settings != nil && kioskState.Settings.DeviceUnlock
		settingsButton = tview.NewButton(i18n.T("Unlock")).SetSelectedFunc(func() {
			saveFocus()
			promptKioskUnlock(svc, pages, app, rebuildMainPage, rebuildMainPage)
		})
		settingsHelp = i18n.T("This device is locked. Enter an administrator PIN to unlock it")
		if !canUnlock {
			settingsButton = tview.NewButton(i18n.T("Locked"))
			settingsButton.SetDisabled(true)
			settingsHelp = i18n.T("This device is locked. Unlock it from an app paired as administrator")
		}
	}

	disableRow1 := !svcRunning || locked
	if disableRow1 {
		searchButton.SetDisabled(true)
		writeButton.SetDisabled(true)
		updateDBButton.SetDisabled(true)
		profilesButton.SetDisabled(true)
	}

	exitHelpText := i18n.T("Exit TUI app")
	if svcRunning {
		exitHelpText = i18n.T("Exit TUI app (service will continue running)")
	}

	buttonGrid.AddRow(
		&ButtonGridItem{searchButton, i18n.T("Search for media and write to a token"), disableRow1},
		&ButtonGridItem{updateDBButton, i18n.T("Update media index and scrape metadata"), disableRow1},
		&ButtonGridItem{writeButton, i18n.T("Write custom ZapScript to a token"), disableRow1},
	)
	buttonGrid.AddRow(
		&ButtonGridItem{settingsButton, settingsHelp, false},
		&ButtonGridItem{profilesButton, i18n.T("Manage device profiles and write switch cards"), disableRow1},
		&ButtonGridItem{exitButton, exitHelpText, false},
	)
	buttonGrid.SetOnHelp(func(text string) {
		helpText.SetText(text)
	})
	buttonGrid.SetOnEscape(func() {
		notifyCancel()
		app.Stop()
	})
	focusRow, focusCol := session.GetMainMenuFocus()
	buttonGrid.SetFocus(focusRow, focusCol)

	appFooterText := tview.NewTextView().
		SetText(mainAppFooterText()).
		SetDynamicColors(true).
		SetTextAlign(tview.AlignCenter)

	main.AddItem(contentFlex, 0, 1, false)
	main.AddItem(helpText, 1, 0, false)
	main.AddItem(buttonGrid, 2, 0, true)
	main.AddItem(appFooterText, 1, 0, false)

	wrappedMain := NewMainFrame(main)
	pageDefaults(PageMain, pages, wrappedMain)
	return wrappedMain
}

func BuildMain(
	cfg *config.Instance,
	pl platforms.Platform,
	isRunning func() bool,
	logDestPath string,
	logDestName string,
) (*tview.Application, error) {
	if err := config.LoadTUIConfig(helpers.ConfigDir(pl), pl.ID()); err != nil {
		log.Warn().Err(err).Msg("failed to load TUI config, using defaults")
	} else {
		i18n.SetLanguage(i18n.DrawableLanguage(config.GetTUIConfig().Language, screenGlyphs()))
	}

	tuiCfg := config.GetTUIConfig()
	if !SetCurrentTheme(tuiCfg.Theme) {
		log.Warn().Str("theme", tuiCfg.Theme).Msg("unknown theme, using default")
		SetCurrentTheme("default")
	}

	app := tview.NewApplication()
	app.EnableMouse(tuiCfg.Mouse)

	pages := tview.NewPages()
	BuildMainPage(cfg, pages, app, pl, isRunning, logDestPath, logDestName, nil)

	var rootWidget tview.Primitive
	if tuiCfg.CRTMode {
		rootWidget = CenterWidget(75, 15, pages)
	} else {
		rootWidget = ResponsiveMaxWidget(DefaultMaxWidth, DefaultMaxHeight, pages)
	}
	app.SetRoot(rootWidget, true)

	if isRunning() {
		apiClient := client.NewLocalAPIClient(cfg)
		svc := NewSettingsService(apiClient)
		configDir := helpers.ConfigDir(pl)
		markTUIPrompted := func(update func(*config.TUIConfig)) {
			updated := config.GetTUIConfig()
			update(&updated)
			config.SetTUIConfig(updated)
			go func() {
				if err := config.SaveTUIConfig(configDir); err != nil {
					log.Error().Err(err).Msg("failed to save TUI config")
				}
			}()
		}
		// The secure-device prompt is chained after the error reporting
		// prompt so the two never stack on the same launch.
		showSecureDevicePrompt := func() {
			if config.GetTUIConfig().EncryptionPrompted {
				return
			}
			maybeShowEncryptionPrompt(svc, pages, app, func() {
				markTUIPrompted(func(c *config.TUIConfig) { c.EncryptionPrompted = true })
			})
		}

		if !tuiCfg.ErrorReportingPrompted {
			// Check the service's actual error reporting state via API, not
			// the local config. The service daemon may run as a separate
			// process with different in-memory state than what's on disk.
			ctx, cancel := tuiContext()
			settings, err := svc.GetSettings(ctx)
			cancel()

			switch {
			case err != nil:
				log.Warn().Err(err).Msg("failed to check error reporting state")
			case !settings.ErrorReporting:
				markPrompted := func() {
					markTUIPrompted(func(c *config.TUIConfig) { c.ErrorReportingPrompted = true })
				}
				ShowErrorReportingPrompt(pages, app,
					func() {
						enabled := true
						ctx, cancel := tuiContext()
						defer cancel()
						err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
							ErrorReporting: &enabled,
						})
						if err != nil {
							log.Warn().Err(err).Msg("error enabling error reporting")
							ShowErrorModal(pages, app, i18n.T("Failed to enable error reporting"),
								showSecureDevicePrompt)
							return
						}
						markPrompted()
						showSecureDevicePrompt()
					},
					showSecureDevicePrompt,
					func() {
						markPrompted()
						showSecureDevicePrompt()
					},
				)
			default:
				showSecureDevicePrompt()
			}
		} else {
			showSecureDevicePrompt()
		}
	}

	return app, nil
}
