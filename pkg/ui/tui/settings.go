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
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/client"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rs/zerolog/log"
)

// PageSettingsBackupSnapshots shows one source device's cloud snapshots.
const PageSettingsBackupSnapshots = "settings_backup_snapshots"

// remoteBackupSource groups an account's cloud snapshots by the device that
// created them, snapshots newest first.
type remoteBackupSource struct {
	Device  RemoteBackupSourceDevice
	Backups []RemoteBackupItem
}

// backupCategoryOrder defines the display order for backup categories across
// list, detail, and confirmation views.
var backupCategoryOrder = []string{"zaparoo", "settings", "inputs", "saves", "savestates"}

// backupCategoryLabel names a backup category for display.
func backupCategoryLabel(category string) string {
	switch category {
	case "zaparoo":
		return "Zaparoo"
	case "settings":
		return i18n.T("Settings")
	case "inputs":
		return i18n.T("Inputs")
	case "saves":
		return i18n.T("Saves")
	case "savestates":
		return i18n.T("Save states")
	default:
		return category
	}
}

// BuildSettingsMainMenu creates the top-level settings menu: device, data and
// connection pages in the left column, system pages in the right.
func BuildSettingsMainMenu(
	cfg *config.Instance,
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
	rebuildMainPage func(),
	logDestPath string,
	logDestName string,
) {
	svc := NewSettingsService(client.NewLocalAPIClient(cfg))
	BuildSettingsMainMenuWithService(cfg, svc, pages, app, pl, rebuildMainPage, logDestPath, logDestName)
}

// BuildSettingsMainMenuWithService creates the settings menu using the given SettingsService.
func BuildSettingsMainMenuWithService(
	cfg *config.Instance,
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
	rebuildMainPage func(),
	logDestPath string,
	logDestName string,
) {
	// Create page frame
	frame := NewPageFrame(app).
		SetTitle(i18n.T("Settings"))

	goBack := func() {
		if rebuildMainPage != nil {
			rebuildMainPage()
		} else {
			pages.SwitchToPage(PageMain)
		}
	}
	frame.SetOnEscape(goBack)

	// Create button bar
	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	newColumn := func() *SettingsList {
		column := NewSettingsList(pages, PageMain)
		if rebuildMainPage != nil {
			column.SetRebuildPrevious(rebuildMainPage)
		}
		column.SetDynamicHelpMode(true).
			SetHelpCallback(func(desc string) {
				frame.SetHelpText(desc)
			})
		return column
	}
	left := newColumn()
	right := newColumn()

	rebuildSettingsMain := func() {
		BuildSettingsMainMenuWithService(cfg, svc, pages, app, pl, rebuildMainPage, logDestPath, logDestName)
	}

	left.AddHeader(i18n.T("Device")).
		AddNavAction(i18n.T("Readers"), i18n.T("Reader connections and scanning"), func() {
			buildReadersSettingsMenu(cfg, svc, pages, app, pl)
		}).
		AddNavAction(i18n.T("Audio"), i18n.T("Sound and feedback settings"), func() {
			buildAudioSettingsMenu(svc, pages, app)
		}).
		AddNavAction(i18n.T("Profiles"), i18n.T("Profile-wide launch behavior"), func() {
			buildProfilesSettingsMenu(svc, pages, app)
		}).
		AddNavAction(i18n.T("Kiosk mode"), i18n.T("Lock this device for kids or for public use"), func() {
			buildKioskSettingsMenu(svc, pages, app, rebuildMainPage)
		}).
		AddNavAction(i18n.T("TUI"), i18n.T("Theme and display preferences"), func() {
			buildTUISettingsMenu(pages, app, pl, rebuildSettingsMain, 0)
		}).
		AddHeader(i18n.T("Data & connections")).
		AddNavAction(i18n.T("Backup"), i18n.T("Back up and restore this device"), func() {
			buildBackupSettingsMenu(svc, pages, app, func() { pages.SwitchToPage(PageSettingsMain) })
		}).
		AddNavAction(i18n.T("Clients"), i18n.T("Pair and revoke client devices"), func() {
			BuildClientsPage(svc, pages, app)
		}).
		AddNavAction(i18n.T("Online"), i18n.T("Zaparoo Online account and cloud features"), func() {
			buildOnlineSettingsMenu(svc, pages, app, func() { pages.SwitchToPage(PageSettingsMain) })
		}).
		AddNavAction(i18n.T("Media servers"), i18n.T("Link Plex, Jellyfin and RomM servers"), func() {
			buildMediaServersMenu(svc, pages, app, func() { pages.SwitchToPage(PageSettingsMain) })
		})

	right.AddHeader(i18n.T("System")).
		AddNavAction(i18n.T("Advanced"), i18n.T("Debug and system options"), func() {
			buildAdvancedSettingsMenu(svc, pages, app)
		}).
		AddNavAction(i18n.T("Logs"), i18n.T("View and export log files"), func() {
			BuildExportLogModal(pages, app, pl, logDestPath, logDestName, func() {
				pages.SwitchToPage(PageSettingsMain)
			})
		}).
		AddNavAction(i18n.T("Credits"), i18n.T("Contributors and third-party software"), func() {
			buildCreditsPage(pages, app)
		}).
		AddNavAction(i18n.T("About"), i18n.T("Version and license"), func() {
			buildAboutPage(pages, app)
		})

	frame.SetContent(NewSettingsColumns(app, left, right))
	frame.SetupContentToButtonNavigation()

	pages.AddAndSwitchToPage(PageSettingsMain, frame, true)
}

// buildProfilesSettingsMenu creates profile-wide behavior settings.
func buildProfilesSettingsMenu(svc SettingsService, pages *tview.Pages, app *tview.Application) {
	ctx, cancel := tuiContext()
	settings, err := svc.GetSettings(ctx)
	cancel()
	if err != nil {
		ShowErrorModal(pages, app, i18n.T("Failed to load profile settings"), func() {
			pages.SwitchToPage(PageSettingsMain)
		})
		return
	}
	ctx, cancel = tuiContext()
	profiles, err := svc.GetProfiles(ctx)
	cancel()
	if err != nil {
		ShowErrorModal(pages, app, i18n.T("Failed to load profiles"), func() {
			pages.SwitchToPage(PageSettingsMain)
		})
		return
	}

	frame := NewPageFrame(app).SetTitle(i18n.T("Settings"), i18n.T("Profiles"))
	goBack := func() { pages.SwitchToPage(PageSettingsMain) }
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	requireForLaunch := settings.ProfilesRequireForLaunch
	menu := NewSettingsList(pages, PageSettingsMain)
	menu.SetDynamicHelpMode(true).
		SetHelpCallback(func(help string) {
			frame.SetHelpText(help)
		})
	menu.AddToggle(
		i18n.T("Require profile for launch"),
		i18n.T("Block launches until a profile is active; switch cards still work"),
		&requireForLaunch,
		func(value bool) {
			restore := func() {
				requireForLaunch = !value
				menu.refreshAllItems(menu.GetCurrentItem())
				app.SetFocus(menu.List)
			}
			promptProfileManagement(svc, pages, app, profiles.Profiles, func() {
				ctx, cancel := tuiContext()
				err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
					ProfilesRequireForLaunch: &value,
				})
				cancel()
				if err != nil {
					restore()
					ShowErrorModal(pages, app, i18n.T("Failed to save profile settings"), func() {
						app.SetFocus(menu.List)
					})
					return
				}
				app.SetFocus(menu.List)
			}, restore)
		},
	)

	frame.SetContent(menu.List)
	menu.TriggerInitialHelp()
	frame.SetupContentToButtonNavigation()
	pages.AddAndSwitchToPage(PageSettingsProfiles, frame, true)
}

// buildAudioSettingsMenu creates the audio settings submenu.
func buildAudioSettingsMenu(svc SettingsService, pages *tview.Pages, app *tview.Application) {
	ctx, cancel := tuiContext()
	defer cancel()
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("error fetching settings")
		ShowErrorModal(pages, app, i18n.T("Failed to load audio settings"), func() {
			pages.SwitchToPage(PageSettingsMain)
		})
		return
	}

	// Create page frame
	frame := NewPageFrame(app).
		SetTitle(i18n.T("Settings"), i18n.T("Audio"))

	goBack := func() {
		pages.SwitchToPage(PageSettingsMain)
	}
	frame.SetOnEscape(goBack)

	// Create button bar
	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	audioFeedback := settings.AudioScanFeedback

	menu := NewSettingsList(pages, PageSettingsMain)

	// Enable dynamic help mode
	menu.SetDynamicHelpMode(true).
		SetHelpCallback(func(desc string) {
			frame.SetHelpText(desc)
		})

	audioDesc := i18n.T("Play sound when token is scanned")
	menu.AddToggle(i18n.T("Audio feedback on scan"), audioDesc, &audioFeedback, func(value bool) {
		ctx, cancel := tuiContext()
		defer cancel()
		err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
			AudioScanFeedback: &value,
		})
		if err != nil {
			log.Warn().Err(err).Msg("error updating audio feedback")
			ShowErrorModal(pages, app, i18n.T("Failed to save audio settings"), func() {
				app.SetFocus(menu.List)
			})
		}
	})

	// Set content and trigger initial help
	frame.SetContent(menu.List)
	menu.TriggerInitialHelp()
	frame.SetupContentToButtonNavigation()

	pages.AddAndSwitchToPage(PageSettingsAudioMenu, frame, true)
}

// exitDelayLabels extracts display labels from ExitDelayOptions.
func exitDelayLabels() []string {
	labels := make([]string, len(ExitDelayOptions))
	for i, opt := range ExitDelayOptions {
		seconds := int(opt.Value)
		labels[i] = i18n.Tn("%d second", "%d seconds", seconds, seconds)
	}
	return labels
}

// findExitDelayIndex finds the index of the given delay value in ExitDelayOptions.
func findExitDelayIndex(delay float32) int {
	for i, opt := range ExitDelayOptions {
		if opt.Value == delay {
			return i
		}
	}
	return 0
}

// buildReadersSettingsMenu creates the readers settings submenu.
func buildReadersSettingsMenu(
	cfg *config.Instance,
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
) {
	ctx, cancel := tuiContext()
	defer cancel()
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("error fetching settings")
		ShowErrorModal(pages, app, i18n.T("Failed to load reader settings"), func() {
			pages.SwitchToPage(PageSettingsMain)
		})
		return
	}

	// Create page frame
	frame := NewPageFrame(app).
		SetTitle(i18n.T("Settings"), i18n.T("Readers"))

	goBack := func() {
		pages.SwitchToPage(PageSettingsMain)
	}
	frame.SetOnEscape(goBack)

	// Create button bar
	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	autoDetect := settings.ReadersAutoDetect

	scanModeOptions := []string{i18n.T("Tap"), i18n.T("Hold")}
	scanModeValues := []string{config.ScanModeTap, config.ScanModeHold}
	scanModeIndex := 0
	if settings.ReadersScanMode == config.ScanModeHold {
		scanModeIndex = 1
	}

	exitDelayIndex := findExitDelayIndex(settings.ReadersScanExitDelay)

	menu := NewSettingsList(pages, PageSettingsMain)

	// Enable dynamic help mode
	menu.SetDynamicHelpMode(true).
		SetHelpCallback(func(desc string) {
			frame.SetHelpText(desc)
		})

	autoDetectDesc := i18n.T("Automatically find connected readers")
	menu.AddToggle(i18n.T("Auto-detect readers"), autoDetectDesc, &autoDetect, func(value bool) {
		ctx, cancel := tuiContext()
		defer cancel()
		err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
			ReadersAutoDetect: &value,
		})
		if err != nil {
			log.Warn().Err(err).Msg("error updating auto-detect")
			ShowErrorModal(pages, app, i18n.T("Failed to save auto-detect setting"), func() {
				app.SetFocus(menu.List)
			})
		}
	})

	scanModeIdx := menu.GetItemCount()
	scanModeDesc := i18n.T("Tap: tap to launch, Hold: exits when removed")
	menu.AddCycle(i18n.T("Scan mode"), scanModeDesc, scanModeOptions, &scanModeIndex, func(_ string, idx int) {
		mode := scanModeValues[idx]
		ctx, cancel := tuiContext()
		defer cancel()
		err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
			ReadersScanMode: &mode,
		})
		if err != nil {
			log.Warn().Err(err).Msg("error updating scan mode")
			ShowErrorModal(pages, app, i18n.T("Failed to save scan mode"), func() {
				app.SetFocus(menu.List)
			})
		}
	})

	exitDelayIdx := menu.GetItemCount()
	exitDelayDesc := i18n.T("Time to wait before exiting in Hold mode")
	exitLabels := exitDelayLabels()
	menu.AddCycle(i18n.T("Exit delay"), exitDelayDesc, exitLabels, &exitDelayIndex, func(_ string, idx int) {
		delayF := ExitDelayOptions[idx].Value
		ctx, cancel := tuiContext()
		defer cancel()
		err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
			ReadersScanExitDelay: &delayF,
		})
		if err != nil {
			log.Warn().Err(err).Msg("error updating exit delay")
			ShowErrorModal(pages, app, i18n.T("Failed to save exit delay"), func() {
				app.SetFocus(menu.List)
			})
		}
	})

	menu.AddNavAction(i18n.T("Manage readers"), i18n.T("Add, edit, or remove manual reader connections"), func() {
		buildReaderListPage(cfg, svc, pages, app, pl)
	})

	cycleIndices := map[int]func(delta int){
		scanModeIdx: func(delta int) {
			scanModeIndex = (scanModeIndex + delta + len(scanModeOptions)) % len(scanModeOptions)
			mode := scanModeValues[scanModeIndex]
			ctx, cancel := tuiContext()
			defer cancel()
			err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
				ReadersScanMode: &mode,
			})
			if err != nil {
				log.Warn().Err(err).Msg("error updating scan mode")
				ShowErrorModal(pages, app, i18n.T("Failed to save scan mode"), func() {
					app.SetFocus(menu.List)
				})
			}
			menu.refreshAllItems(menu.GetCurrentItem())
		},
		exitDelayIdx: func(delta int) {
			exitDelayIndex = (exitDelayIndex + delta + len(ExitDelayOptions)) % len(ExitDelayOptions)
			delayF := ExitDelayOptions[exitDelayIndex].Value
			ctx, cancel := tuiContext()
			defer cancel()
			err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
				ReadersScanExitDelay: &delayF,
			})
			if err != nil {
				log.Warn().Err(err).Msg("error updating exit delay")
				ShowErrorModal(pages, app, i18n.T("Failed to save exit delay"), func() {
					app.SetFocus(menu.List)
				})
			}
			menu.refreshAllItems(menu.GetCurrentItem())
		},
	}

	menu.SetupCycleKeys(cycleIndices)

	// Set content and trigger initial help
	frame.SetContent(menu.List)
	menu.TriggerInitialHelp()
	frame.SetupContentToButtonNavigation()

	pages.AddAndSwitchToPage(PageSettingsReadersMenu, frame, true)
}

// buildBackupSettingsMenu loads backup status in the background, then shows
// the backup settings submenu. goBack runs when the page is dismissed, so
// the page returns to wherever it was opened from.
func buildBackupSettingsMenu(svc SettingsService, pages *tview.Pages, app *tview.Application, goBack func()) {
	loadSettingsPage(pages, app, PageSettingsBackup,
		[]string{i18n.T("Settings"), i18n.T("Backup")},
		i18n.T("Loading backup status..."),
		i18n.T("Failed to load backup status"),
		tuiContext, goBack,
		func(ctx context.Context) (*models.BackupStatusResponse, error) {
			status, err := svc.GetBackupStatus(ctx)
			if err != nil {
				return nil, fmt.Errorf("get backup status: %w", err)
			}
			return status, nil
		},
		func(status *models.BackupStatusResponse) {
			renderBackupSettingsMenu(svc, pages, app, status, goBack)
		},
	)
}

// renderBackupSettingsMenu shows the backup settings submenu: a Local
// section for portable ZIP backups and a Cloud section for Zaparoo Online
// backups (or a pointer to account linking when no account is linked).
func renderBackupSettingsMenu(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	status *models.BackupStatusResponse,
	goBack func(),
) {
	frame := NewPageFrame(app).SetTitle(i18n.T("Settings"), i18n.T("Backup"))
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app).AddButton(i18n.T("Back"), goBack).SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	menu := NewSettingsList(pages, PageSettingsMain).SetRebuildPrevious(goBack)
	menu.SetDynamicHelpMode(true).SetHelpCallback(func(desc string) { frame.SetHelpText(desc) })
	menu.SetOnNavigateOut(frame.FocusButtonBar)

	rebuild := func() { buildBackupSettingsMenu(svc, pages, app, goBack) }

	if status.ActiveOperation != "" {
		description := i18n.T("Backup service is busy")
		if status.ActiveSince != nil {
			description = i18n.Tf("Backup service is busy since %s", *status.ActiveSince)
		}
		menu.AddNavAction(i18n.T("Active operation"), description, func() {
			ShowInfoModal(
				pages, app, i18n.T("Backup in progress"), i18n.Tf("%s is currently running.", status.ActiveOperation),
				func() { app.SetFocus(menu.List) },
			)
		})
	}

	menu.AddHeader(i18n.T("Local"))
	menu.AddNavAction(i18n.T("Back up now"), i18n.T("Create a portable local backup ZIP"), func() {
		runBackupAction(
			pages,
			app,
			menu.List,
			i18n.T("Creating backup"),
			i18n.T("Creating local backup ZIP..."),
			func(ctx context.Context) (string, error) {
				name, backupErr := svc.CreateBackup(ctx)
				if backupErr != nil {
					return "", fmt.Errorf("create local backup: %w", backupErr)
				}
				return backupLabelFromName(name), nil
			},
			func(label string) {
				ShowInfoModal(pages, app, i18n.T("Backup created"), label, rebuild)
			},
		)
	})
	menu.AddNavAction(i18n.T("View backups"), backupStatusDescription(&status.Local), func() {
		buildBackupListPage(svc, pages, app, rebuild)
	})

	menu.AddHeader(i18n.T("Cloud"))
	if status.Remote.Linked {
		addCloudBackupItems(svc, pages, app, menu, status, rebuild)
	} else {
		linkDesc := i18n.T("Link a Zaparoo Online account to enable cloud backup")
		menu.AddNavAction(i18n.T("Link account"), linkDesc, func() {
			buildOnlineSettingsMenu(svc, pages, app, rebuild)
		})
	}

	frame.SetContent(menu.List)
	menu.TriggerInitialHelp()
	frame.SetupContentToButtonNavigation()
	pages.AddAndSwitchToPage(PageSettingsBackup, frame, true)
}

// addAutoBackupToggle adds the Auto Backup toggle. The caller disables it
// while the schedule is manual; the stored value is kept either way.
func addAutoBackupToggle(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	menu *SettingsList,
	status *models.BackupStatusResponse,
	description string,
	refocus func(),
) {
	autoBackup := status.Remote.AutoBackup == nil || *status.Remote.AutoBackup
	menu.AddToggle(i18n.T("Auto Backup"), description, &autoBackup, func(value bool) {
		ctx, cancel := tuiContext()
		defer cancel()
		err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{BackupRemoteAutoBackup: &value})
		if err != nil {
			autoBackup = !value
			menu.Redraw()
			log.Warn().Err(err).Msg("error updating auto backup setting")
			ShowErrorModal(pages, app, i18n.T("Failed to save auto backup setting"), refocus)
		}
	})
}

// addCloudBackupItems adds the Cloud section items available while a
// Zaparoo Online account is linked.
func addCloudBackupItems(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	menu *SettingsList,
	status *models.BackupStatusResponse,
	rebuild func(),
) {
	enabled := status.Remote.Enabled
	menu.AddToggle(
		i18n.T("Automatic backup"), i18n.T("Back up this device to the cloud on a schedule"), &enabled,
		func(value bool) {
			ctx, cancel := tuiContext()
			defer cancel()
			err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{BackupRemoteEnabled: &value})
			if err != nil {
				enabled = !value
				menu.refreshAllItems(menu.GetCurrentItem())
				log.Warn().Err(err).Msg("error updating cloud backup setting")
				ShowErrorModal(
					pages, app, i18n.T("Failed to save cloud backup setting"), func() { app.SetFocus(menu.List) },
				)
			}
		},
	)
	scheduleValues := []string{"daily", "weekly", "manual"}
	scheduleOptions := []string{i18n.T("daily"), i18n.T("weekly"), i18n.T("manual")}
	scheduleIndex := 0
	for i, option := range scheduleValues {
		if option == status.Remote.Schedule {
			scheduleIndex = i
			break
		}
	}
	savedScheduleIndex := scheduleIndex
	autoBackupIndex := -1
	menu.AddCycle(
		i18n.T("Schedule"),
		i18n.T("How often automatic cloud backup runs"),
		scheduleOptions,
		&scheduleIndex,
		func(_ string, index int) {
			value := scheduleValues[index]
			ctx, cancel := tuiContext()
			defer cancel()
			err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{BackupRemoteSchedule: &value})
			if err != nil {
				scheduleIndex = savedScheduleIndex
				menu.Redraw()
				log.Warn().Err(err).Msg("error updating cloud backup schedule")
				ShowErrorModal(pages, app, i18n.T("Failed to save cloud backup schedule"), func() {
					app.SetFocus(menu.List)
				})
				return
			}
			savedScheduleIndex = index
			menu.SetItemDisabled(autoBackupIndex, value == config.BackupRemoteScheduleManual)
		},
	)
	autoBackupIndex = menu.GetItemCount()
	addAutoBackupToggle(svc, pages, app, menu, status, autoBackupDescription(), func() { app.SetFocus(menu.List) })
	menu.SetLastItemDisabled(status.Remote.Schedule == config.BackupRemoteScheduleManual)
	cloudUploadDescription := i18n.T("Upload a backup of this device to the cloud")
	if status.Remote.Availability == "unavailable" {
		cloudUploadDescription = i18n.T("Warp is required to create cloud backups")
	}
	// The cached availability is a display hint only: the upload itself does
	// a fresh subscription check server-side, so a just-activated Warp
	// subscription works immediately instead of waiting out the cache TTL.
	menu.AddNavAction(i18n.T("Back up now"), cloudUploadDescription, func() {
		runBackupAction(
			pages,
			app,
			menu.List,
			i18n.T("Creating cloud backup"),
			i18n.T("Uploading backup to the cloud..."),
			func(ctx context.Context) (string, error) {
				run, backupErr := svc.RunRemoteBackup(ctx)
				if backupErr != nil {
					return "", fmt.Errorf("create cloud backup: %w", backupErr)
				}
				return remoteBackupRunLabel(run), nil
			},
			func(label string) {
				ShowInfoModal(pages, app, i18n.T("Cloud backup"), label, rebuild)
			},
		)
	})
	menu.AddNavAction(i18n.T("View backups"), i18n.T("List and restore cloud backup snapshots"), func() {
		buildRemoteBackupListPage(svc, pages, app, rebuild)
	})
	menu.AddNavAction(i18n.T("Status"), backupStatusDescription(&status.Remote), func() {
		ShowInfoModal(pages, app, i18n.T("Cloud backup"), backupStatusText(&status.Remote), func() {
			app.SetFocus(menu.List)
		})
	})
}

const (
	backupProgressModalPage = "backup_progress_modal"
	// Sized to fit the five-line progress text plus border within the
	// 75-column CRT view.
	backupProgressModalWidth  = 51
	backupProgressModalHeight = 7
)

func backupActionErrorText(title string, err error) string {
	message := strings.ToLower(err.Error())
	var guidance string
	switch {
	case strings.Contains(message, "backup operation ") && strings.Contains(message, " has been running since "):
		guidance = i18n.T("Another backup or restore is already running. Wait for it to finish, then try again.")
	case strings.Contains(message, "cannot restore backup while media is active"):
		guidance = i18n.T("Stop active media before restoring this backup.")
	case strings.Contains(message, "zaparoo is busy with another request or a media launch"):
		guidance = i18n.T("Something else was using Zaparoo. Wait a moment, then try restoring again.")
	case strings.Contains(message, "until zaparoo restarts to finish the previous restore"):
		guidance = i18n.T("Restart Zaparoo Core before starting another backup or restore operation.")
	case strings.Contains(message, "cannot restore backup while media is launching") ||
		strings.Contains(message, "media launch is in progress"):
		guidance = i18n.T("Wait for media launch to finish, then try restoring again.")
	case strings.Contains(message, "remote backup is not available for this account"):
		guidance = i18n.T("Cloud backup requires an active Zaparoo Warp subscription.")
	case strings.Contains(message, "backup restore rollback requires recovery") ||
		strings.Contains(message, "pending backup restore transaction exists"):
		guidance = i18n.T("Restart Zaparoo Core to complete restore recovery, then try again.")
	case strings.Contains(message, "backup restore restart is pending"):
		guidance = i18n.T("Restart Zaparoo Core before starting another backup or restore operation.")
	case strings.Contains(message, "remote backup rate limited"):
		guidance = i18n.T("A backup was uploaded recently. Wait a few minutes, then try again.")
	case strings.Contains(message, "remote backup is unlinked") || strings.Contains(message, "device not linked"):
		guidance = i18n.T("Relink this device to Zaparoo Online, then try again.")
	case strings.Contains(message, "insufficient disk space"):
		guidance = i18n.T("Free storage space on this device, then try again.")
	default:
		guidance = i18n.T("Check Core logs for details, then try again.")
	}
	return i18n.Tf("%s failed.\n\n%s", title, guidance)
}

func runBackupAction(
	pages *tview.Pages,
	app *tview.Application,
	focus tview.Primitive,
	title string,
	message string,
	run func(context.Context) (string, error),
	onSuccess func(string),
) {
	ctx, cancel := backupContext()
	started := time.Now()
	done := make(chan struct{})

	// Deliberately blocking: no buttons, and all input is swallowed.
	// Backups and restores are foreground operations whose outcome must
	// always be reported, and a restore ends in a Core restart. A plain
	// bordered TextView is used instead of tview.Modal so no empty button
	// row is reserved.
	modal := tview.NewTextView().
		SetTextAlign(tview.AlignCenter).
		SetText(backupProgressText(message, started))
	modal.SetInputCapture(func(_ *tcell.EventKey) *tcell.EventKey { return nil })
	modal.SetBorder(true)
	SetBoxTitle(modal.Box, title)
	modal.SetTitleAlign(tview.AlignCenter)
	pages.AddPage(backupProgressModalPage,
		CenterWidget(backupProgressModalWidth, backupProgressModalHeight, modal), true, true)
	app.SetFocus(modal)

	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				app.QueueUpdateDraw(func() {
					modal.SetText(backupProgressText(message, started))
				})
			}
		}
	}()

	go func() {
		label, err := run(ctx)
		cancel()
		close(done)
		app.QueueUpdateDraw(func() {
			pages.HidePage(backupProgressModalPage)
			pages.RemovePage(backupProgressModalPage)
			if err != nil {
				log.Warn().Err(err).Msg("error running backup action")
				ShowErrorModal(pages, app, backupActionErrorText(title, err), func() { app.SetFocus(focus) })
				return
			}
			onSuccess(label)
		})
	}()
}

func backupProgressText(message string, started time.Time) string {
	return i18n.Tf(
		"%s\n\nElapsed: %s\n\nTime depends on save data size.",
		message,
		time.Since(started).Round(time.Second),
	)
}

const authLinkModalPage = "authLinkModal"

// authLinkRequest describes one link flow: which service, the server it
// lives on, and what to show once it is approved.
type authLinkRequest struct {
	onApproved func(svc SettingsService, pages *tview.Pages, app *tview.Application, onDone func())
	message    func(link *models.AuthLinkStatusResponse) string
	provider   string
	serverURL  string
	title      string
}

// startAuthLinkFlow runs the reverse device link flow: display the user code
// and verification URL, then wait for the link to be approved online. onDone
// rebuilds the caller's menu when the flow ends, whatever the outcome.
func startAuthLinkFlow(svc SettingsService, pages *tview.Pages, app *tview.Application, onDone func()) {
	runAuthLinkFlow(svc, pages, app, &authLinkRequest{
		title:      i18n.T("Link with Zaparoo Online"),
		onApproved: showLinkedDialog,
	}, onDone)
}

func runAuthLinkFlow(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	req *authLinkRequest,
	onDone func(),
) {
	done := make(chan struct{})
	closeModal := func() {
		pages.HidePage(authLinkModalPage)
		pages.RemovePage(authLinkModalPage)
	}

	// The link starts off the UI goroutine, since the server may be slow to
	// answer. These are only touched on the UI goroutine.
	var started, dismissed bool
	dialog := NewDialog().
		SetText(i18n.T("Starting link...")).
		SetTextAlign(tview.AlignLeft).
		SetTitle(req.title).
		AddButtons([]string{i18n.T("Cancel")})
	dialog.SetDoneFunc(func(_ int) {
		if dismissed {
			return
		}
		dismissed = true
		closeModal()
		if started {
			close(done)
			cancelAuthLink(svc)
		}
		onDone()
	})
	pages.AddPage(authLinkModalPage, dialog, true, true)
	app.SetFocus(dialog)

	go func() {
		ctx, cancel := tuiContext()
		link, err := svc.StartAuthLink(ctx, req.provider, req.serverURL)
		cancel()
		app.QueueUpdateDraw(func() {
			if dismissed {
				// Cancelled while starting: stop the link this call began.
				if err == nil {
					go cancelAuthLink(svc)
				}
				return
			}
			if err != nil {
				dismissed = true
				closeModal()
				log.Warn().Err(err).Str("provider", req.provider).Msg("error starting device link")
				message := i18n.T("Failed to start device linking")
				if rpcErr, ok := errors.AsType[*client.RPCError](err); ok && req.provider != "" {
					message = i18n.Tf("Failed to start linking: %s", rpcErr.Message)
				}
				ShowErrorModal(pages, app, message, onDone)
				return
			}
			started = true
			text := authLinkMessage(link.VerificationURL, link.UserCode)
			if req.message != nil {
				text = req.message(link)
			}
			dialog.SetText(text)
			go pollAuthLinkStatus(svc, pages, app, done, closeModal, req.onApproved, onDone)
		})
	}()
}

func cancelAuthLink(svc SettingsService) {
	ctx, cancel := tuiContext()
	defer cancel()
	if err := svc.CancelAuthLink(ctx); err != nil {
		log.Warn().Err(err).Msg("error cancelling device link")
	}
}

// authLinkMessage lays out the link instructions so the two things the user
// must act on — the address and the code — stand out from the fixed text.
func authLinkMessage(verificationURL, userCode string) string {
	t := CurrentTheme()
	accent := colorToHex(t.LabelColor)
	dim := colorToHex(t.SecondaryTextColor)
	displayURL := strings.TrimPrefix(strings.TrimPrefix(verificationURL, "https://"), "http://")
	return i18n.Tf(
		"On your phone or computer, open:\n  [%s::b]%s[-::-]\n\nand enter this code:\n  [%s::b]%s[-::-]\n\n[%s]Waiting for approval...[-::-]", //nolint:revive // a msgid must be a single literal
		accent, displayURL, accent, userCode, dim,
	)
}

// pollAuthLinkStatus watches the link flow until it reaches a terminal state
// and swaps the waiting modal for the outcome.
func pollAuthLinkStatus(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	done <-chan struct{},
	closeModal func(),
	onApproved func(svc SettingsService, pages *tview.Pages, app *tview.Application, onDone func()),
	onDone func(),
) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	consecutiveFailures := 0
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
		}

		ctx, cancel := tuiContext()
		status, err := svc.GetAuthLinkStatus(ctx)
		cancel()
		consecutiveFailures = logAuthLinkStatusPollResult(err, consecutiveFailures)
		if err != nil {
			continue
		}
		switch status.Status {
		case models.AuthLinkStatusPending:
			continue
		case models.AuthLinkStatusApproved:
			app.QueueUpdateDraw(func() {
				closeModal()
				onApproved(svc, pages, app, onDone)
			})
			return
		default:
			reason := status.Error
			if reason == "" {
				reason = i18n.T("Device linking did not complete.")
			}
			app.QueueUpdateDraw(func() {
				closeModal()
				ShowErrorModal(pages, app, reason, onDone)
			})
			return
		}
	}
}

const linkedModalPage = "linked_modal"

// showLinkedDialog confirms a completed link and offers to turn every online
// feature on at once. Linking resets them all, so this is the point where
// people choose. "Let me choose" (or Escape) changes nothing.
func showLinkedDialog(svc SettingsService, pages *tview.Pages, app *tview.Application, onDone func()) {
	dialog := NewDialog().
		SetText(i18n.T("This device is now linked to Zaparoo Online.\n\nTurn on every online feature now? Each one can be\nswitched off on its own from the Online page.\n\nExisting cloud backups are under Settings > Backup.")). //nolint:revive // a msgid must be a single literal
		SetTitle(i18n.T("Device linked")).
		AddButtons([]string{i18n.T("Turn on everything"), i18n.T("Let me choose")}).
		SetDoneFunc(func(buttonIndex int) {
			pages.HidePage(linkedModalPage)
			pages.RemovePage(linkedModalPage)
			if buttonIndex != 0 {
				onDone()
				return
			}
			var warp string
			ctx, cancel := tuiContext()
			online, err := svc.GetOnlineStatus(ctx)
			cancel()
			if err != nil {
				log.Warn().Err(err).Msg("error reading online status after linking")
			} else {
				warp = warpFromOnline(online)
			}
			setAllOnlineFeatures(svc, pages, app, onlineFeatures{}, true, warp,
				func(_ onlineFeatures, err error) {
					if err != nil {
						ShowErrorModal(pages, app, i18n.T("Failed to turn on online features"), onDone)
						return
					}
					onDone()
				})
		})
	pages.AddPage(linkedModalPage, dialog, true, true)
	app.SetFocus(dialog)
}

func logAuthLinkStatusPollResult(err error, consecutiveFailures int) int {
	if err != nil {
		consecutiveFailures++
		if consecutiveFailures == 1 {
			log.Warn().Err(err).Msg("error polling device link status")
		} else {
			log.Debug().Err(err).Int("consecutive_failures", consecutiveFailures).
				Msg("device link status polling still failing")
		}
		return consecutiveFailures
	}
	if consecutiveFailures > 0 {
		log.Info().Int("failures", consecutiveFailures).Msg("device link status polling recovered")
	}
	return 0
}

func buildBackupListPage(svc SettingsService, pages *tview.Pages, app *tview.Application, goBack func()) {
	loadSettingsPage(pages, app, PageSettingsBackupList,
		[]string{i18n.T("Settings"), i18n.T("Backup"), i18n.T("Local")},
		i18n.T("Loading backups..."),
		i18n.T("Failed to list backups"),
		tuiContext, goBack,
		func(ctx context.Context) ([]map[string]any, error) {
			backups, err := svc.ListBackups(ctx)
			if err != nil {
				return nil, fmt.Errorf("list backups: %w", err)
			}
			return backups, nil
		},
		func(backups []map[string]any) {
			renderBackupListPage(svc, pages, app, backups, goBack)
		},
	)
}

func renderBackupListPage(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	backups []map[string]any,
	goBack func(),
) {
	frame := NewPageFrame(app).SetTitle(i18n.T("Settings"), i18n.T("Backup"), i18n.T("Local"))
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app).AddButton(i18n.T("Back"), goBack).SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	list := tview.NewList()
	list.SetSecondaryTextColor(CurrentTheme().SecondaryTextColor)
	list.ShowSecondaryText(true)
	list.SetSelectedFocusOnly(true)
	for _, backup := range backups {
		name := backupString(backup, "name")
		if name == "" {
			continue
		}
		secondary := formatBackupSize(backup, "size")
		backupName := name
		backupInfo := backup
		list.AddItem(backupDisplayLabel(name, backupString(backup, "createdAt")), secondary, 0, func() {
			showBackupManageModal(svc, pages, app, list, backupInfo, backupName, goBack)
		})
	}
	if len(backups) == 0 {
		list.AddItem(i18n.T("(no backups found)"), i18n.T("Create a backup first"), 0, nil)
	}

	frame.SetContent(list)
	frame.SetupContentToButtonNavigation()
	pages.AddAndSwitchToPage(PageSettingsBackupList, frame, true)
	frame.FocusContent()
}

const backupManageModalPage = "backup_manage_modal"

func showBackupManageModal(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	focus tview.Primitive,
	backup map[string]any,
	backupName string,
	onRestored func(),
) {
	label := backupDisplayLabel(backupName, backupString(backup, "createdAt"))
	showBackupModal(
		pages, app, i18n.T("Backup details"), i18n.T("Loading backup manifest..."), []string{i18n.T("Back")},
		func(_ int) { app.SetFocus(focus) },
	)

	go func() {
		ctx, cancel := backupContext()
		details, err := svc.InspectBackup(ctx, backupName)
		cancel()
		app.QueueUpdateDraw(func() {
			if err != nil {
				log.Warn().Err(err).Str("name", backupName).Msg("error inspecting backup")
				showBackupModal(
					pages,
					app,
					i18n.T("Backup details"),
					i18n.Tf("%s\n\nUnable to read backup manifest.\n\nRestore is disabled for this backup.", label),
					[]string{i18n.T("Back")},
					func(_ int) { app.SetFocus(focus) },
				)
				return
			}
			showBackupDetailsActions(svc, pages, app, focus, details, backupName, onRestored)
		})
	}()
}

func showBackupDetailsActions(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	focus tview.Primitive,
	backup map[string]any,
	backupName string,
	onRestored func(),
) {
	label := backupDisplayLabel(backupName, backupString(backup, "createdAt"))
	showBackupModal(
		pages,
		app,
		i18n.T("Backup details"),
		formatBackupDetails(label, backup),
		[]string{i18n.T("Restore"), i18n.T("Delete"), i18n.T("Back")},
		func(buttonIndex int) {
			switch buttonIndex {
			case 0:
				showBackupRestoreConfirm(svc, pages, app, focus, backupName, onRestored)
			case 1:
				showBackupDeleteConfirm(svc, pages, app, focus, label, backupName, onRestored)
			default:
				app.SetFocus(focus)
			}
		},
	)
}

func showBackupModal(
	pages *tview.Pages,
	app *tview.Application,
	title string,
	message string,
	buttons []string,
	onDone func(int),
) {
	dialog := NewDialog().
		SetText(message).
		SetTitle(title).
		AddButtons(buttons).
		SetDoneFunc(func(buttonIndex int) {
			pages.HidePage(backupManageModalPage)
			pages.RemovePage(backupManageModalPage)
			onDone(buttonIndex)
		})
	pages.RemovePage(backupManageModalPage)
	pages.AddPage(backupManageModalPage, dialog, true, true)
	app.SetFocus(dialog)
}

func showBackupDeleteConfirm(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	focus tview.Primitive,
	label string,
	backupName string,
	onDeleted func(),
) {
	ShowConfirmModal(pages, app, i18n.Tf("Delete %s?", label), func() {
		ctx, cancel := tuiContext()
		defer cancel()
		if err := svc.DeleteBackup(ctx, backupName); err != nil {
			log.Warn().Err(err).Msg("error deleting backup")
			ShowErrorModal(pages, app, i18n.T("Failed to delete backup"), func() { app.SetFocus(focus) })
			return
		}
		ShowInfoModal(pages, app, i18n.T("Backup deleted"), label, onDeleted)
	}, func() { app.SetFocus(focus) })
}

const (
	coreRestartModalPage    = "core_restart_modal"
	coreRestartPollInterval = time.Second
	// coreRestartNoDownGrace ends the wait when the API never drops: the
	// restart finished before polling started, or is not coming.
	coreRestartNoDownGrace = 15 * time.Second
	coreRestartTimeout     = 90 * time.Second
)

// waitForCoreRestart blocks the UI while Core restarts after a restore.
// The service restarts a few seconds after the restore response, so wait
// for the API to drop and come back before running onDone; if it never
// drops, give up waiting after a grace period. onDone always runs.
func waitForCoreRestart(svc SettingsService, pages *tview.Pages, app *tview.Application, onDone func()) {
	waitForCoreRestartWith(
		svc, pages, app, coreRestartPollInterval, coreRestartNoDownGrace, coreRestartTimeout, onDone,
	)
}

func waitForCoreRestartWith(
	svc SettingsService, pages *tview.Pages, app *tview.Application,
	pollInterval, noDownGrace, timeout time.Duration, onDone func(),
) {
	modal := tview.NewTextView().
		SetTextAlign(tview.AlignCenter).
		SetText(i18n.T("Core is restarting.\n\nWaiting for it to come back..."))
	modal.SetInputCapture(func(_ *tcell.EventKey) *tcell.EventKey { return nil })
	modal.SetBorder(true)
	SetBoxTitle(modal.Box, i18n.T("Restore"))
	modal.SetTitleAlign(tview.AlignCenter)
	pages.AddPage(coreRestartModalPage, CenterWidget(45, 5, modal), true, true)
	app.SetFocus(modal)

	go func() {
		started := time.Now()
		sawDown := false
		cameBack := false
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := tuiContext()
			_, err := svc.GetSettings(ctx)
			cancel()
			elapsed := time.Since(started)
			if err != nil {
				sawDown = true
				if elapsed < timeout {
					continue
				}
			} else {
				if !sawDown && elapsed < noDownGrace {
					continue
				}
				cameBack = true
			}
			break
		}
		app.QueueUpdateDraw(func() {
			pages.HidePage(coreRestartModalPage)
			pages.RemovePage(coreRestartModalPage)
			// End with a modal that requires an explicit OK: an
			// auto-dismissing wait hands focus straight to the rebuilt
			// menu, where a stray Enter lands on its first action.
			message := i18n.T("Core restarted successfully.")
			if !cameBack {
				message = i18n.T("Core has not come back yet.\nCheck the service status before continuing.")
			}
			ShowInfoModal(pages, app, i18n.T("Restore"), message, onDone)
		})
	}()
}

func showBackupRestoreConfirm(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	focus tview.Primitive,
	backupName string,
	onRestored func(),
) {
	label := backupLabelFromName(backupName)
	ShowConfirmModal(
		pages, app,
		i18n.Tf("Restore %s?\n\nCore will restart after restore.", label),
		func() {
			runBackupAction(
				pages,
				app,
				focus,
				i18n.T("Restoring backup"),
				i18n.T("Restoring local backup..."),
				func(ctx context.Context) (string, error) {
					if err := svc.RestoreBackup(ctx, backupName); err != nil {
						return "", fmt.Errorf("restore local backup: %w", err)
					}
					return label, nil
				},
				func(restoredLabel string) {
					ShowInfoModal(pages, app, i18n.T("Backup restored"), restoredLabel, func() {
						waitForCoreRestart(svc, pages, app, onRestored)
					})
				},
			)
		}, func() { app.SetFocus(focus) })
}

func buildRemoteBackupListPage(svc SettingsService, pages *tview.Pages, app *tview.Application, goBack func()) {
	loadSettingsPage(pages, app, PageSettingsBackupList,
		[]string{i18n.T("Settings"), i18n.T("Backup"), i18n.T("Cloud")},
		i18n.T("Loading cloud backups..."),
		i18n.T("Failed to list cloud backups"),
		backupContext, goBack,
		func(ctx context.Context) ([]RemoteBackupItem, error) {
			backups, err := svc.ListRemoteBackups(ctx)
			if err != nil {
				return nil, fmt.Errorf("list cloud backups: %w", err)
			}
			return backups, nil
		},
		func(backups []RemoteBackupItem) {
			renderRemoteBackupListPage(svc, pages, app, backups, goBack)
		},
	)
}

// groupRemoteBackupsBySource organizes the account catalog into one entry
// per source device: this device first, then other linked devices, then
// unlinked devices. Items without source metadata (legacy API or current
// device) join this device's group. Snapshots sort newest first; groups
// within a tier sort by latest snapshot, then name, then ID.
func groupRemoteBackupsBySource(items []RemoteBackupItem) []remoteBackupSource {
	const currentKey = "\x00current"
	groups := make(map[string]*remoteBackupSource)
	order := make([]string, 0, len(items))
	for _, item := range items {
		key := currentKey
		device := RemoteBackupSourceDevice{Current: true, Linked: true}
		if item.SourceDevice != nil {
			device = *item.SourceDevice
			if !device.Current {
				key = device.ID
			}
		}
		group, ok := groups[key]
		if !ok {
			group = &remoteBackupSource{Device: device}
			groups[key] = group
			order = append(order, key)
		}
		if group.Device.Name == "" && device.Name != "" {
			// A legacy item may create the current group before an item
			// carrying full source metadata for this device arrives.
			group.Device = device
		}
		group.Backups = append(group.Backups, item)
	}

	sources := make([]remoteBackupSource, 0, len(order))
	for _, key := range order {
		group := groups[key]
		slices.SortStableFunc(group.Backups, func(a, b RemoteBackupItem) int {
			return b.CreatedAt.Compare(a.CreatedAt)
		})
		sources = append(sources, *group)
	}
	tier := func(s *remoteBackupSource) int {
		switch {
		case s.Device.Current:
			return 0
		case s.Device.Linked:
			return 1
		default:
			return 2
		}
	}
	slices.SortStableFunc(sources, func(a, b remoteBackupSource) int {
		if t := tier(&a) - tier(&b); t != 0 {
			return t
		}
		if c := b.Backups[0].CreatedAt.Compare(a.Backups[0].CreatedAt); c != 0 {
			return c
		}
		if c := strings.Compare(a.Device.Name, b.Device.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Device.ID, b.Device.ID)
	})
	return sources
}

// remoteBackupSourceLabel renders a source device's list label: this device
// first-person, unlinked devices marked so the user knows the source is no
// longer attached to the account.
func remoteBackupSourceLabel(device *RemoteBackupSourceDevice) string {
	switch {
	case device.Current && device.Name == "":
		return i18n.T("This device")
	case device.Current:
		return i18n.Tf("%s (this device)", device.Name)
	case device.Name == "":
		return i18n.T("Unnamed device")
	case !device.Linked:
		return i18n.Tf("%s (unlinked)", device.Name)
	default:
		return device.Name
	}
}

func renderRemoteBackupListPage(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	backups []RemoteBackupItem,
	goBack func(),
) {
	frame := NewPageFrame(app).SetTitle(i18n.T("Settings"), i18n.T("Backup"), i18n.T("Cloud"))
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app).AddButton(i18n.T("Back"), goBack).SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	list := tview.NewList()
	list.SetSecondaryTextColor(CurrentTheme().SecondaryTextColor)
	list.ShowSecondaryText(true)
	list.SetSelectedFocusOnly(true)
	for _, source := range groupRemoteBackupsBySource(backups) {
		secondary := i18n.Tn("%d backup  Latest %s", "%d backups  Latest %s", len(source.Backups),
			len(source.Backups), formatBackupTime(source.Backups[0].CreatedAt))
		list.AddItem(remoteBackupSourceLabel(&source.Device), secondary, 0, func() {
			renderRemoteBackupSnapshotsPage(svc, pages, app, &source, func() {
				pages.SwitchToPage(PageSettingsBackupList)
				app.SetFocus(list)
			}, goBack)
		})
	}
	if len(backups) == 0 {
		list.AddItem(i18n.T("(no cloud backups found)"), i18n.T("Create a cloud backup first"), 0, nil)
	}

	frame.SetContent(list)
	frame.SetupContentToButtonNavigation()
	pages.AddAndSwitchToPage(PageSettingsBackupList, frame, true)
	frame.FocusContent()
}

// renderRemoteBackupSnapshotsPage lists one source device's snapshots,
// newest first. goBack returns to the source list; onRestored runs after a
// completed restore (Core restart flow).
func renderRemoteBackupSnapshotsPage(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	source *remoteBackupSource,
	goBack func(),
	onRestored func(),
) {
	frame := NewPageFrame(app).SetTitle(i18n.T("Settings"), i18n.T("Cloud"), remoteBackupSourceLabel(&source.Device))
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app).AddButton(i18n.T("Back"), goBack).SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	list := tview.NewList()
	list.SetSecondaryTextColor(CurrentTheme().SecondaryTextColor)
	list.ShowSecondaryText(true)
	list.SetSelectedFocusOnly(true)
	for _, backup := range source.Backups {
		if backup.ID == "" {
			continue
		}
		label := i18n.Tf("Cloud backup %s", formatBackupTime(backup.CreatedAt))
		secondary := remoteBackupTypeLabel(backup.BackupType)
		if backup.SizeBytes > 0 {
			secondary += "  " + formatHumanBytes(backup.SizeBytes)
		}
		if backup.Incompatible {
			// Committed by a newer Core: listed, but refuses to restore.
			list.AddItem(i18n.Tf("%s (requires newer Core)", label), secondary, 0, func() {
				ShowInfoModal(pages, app, i18n.T("Incompatible backup"),
					i18n.T("This backup was made by a newer Core version and cannot be restored until this device is updated."), func() { app.SetFocus(list) }) //nolint:revive // a msgid must be a single literal
			})
			continue
		}
		item := backup
		list.AddItem(label, secondary, 0, func() {
			showRemoteBackupRestoreConfirm(svc, pages, app, list, &item, &source.Device, onRestored)
		})
	}

	frame.SetContent(list)
	frame.SetupContentToButtonNavigation()
	pages.AddAndSwitchToPage(PageSettingsBackupSnapshots, frame, true)
	frame.FocusContent()
}

func remoteBackupTypeLabel(backupType string) string {
	switch backupType {
	case "scheduled":
		return i18n.T("Scheduled")
	case "manual":
		return i18n.T("Manual")
	default:
		return i18n.T("Backup")
	}
}

func remoteBackupRunLabel(run *RemoteBackupRun) string {
	label := i18n.T("Backed up this device.")
	if run.NoChanges {
		label = i18n.T("This device is already backed up.")
	}
	if !run.Backup.CreatedAt.IsZero() {
		label += "\n" + i18n.Tf("Snapshot: %s", formatBackupTime(run.Backup.CreatedAt))
	}
	return label
}

// remoteBackupOverwriteSummary names the categories a restore replaces on
// this device, in display order.
func remoteBackupOverwriteSummary(categories map[string]RemoteBackupCategory) string {
	names := make([]string, 0, len(categories))
	for _, category := range backupCategoryOrder {
		if _, ok := categories[category]; ok {
			names = append(names, backupCategoryLabel(category))
		}
	}
	if len(names) == 0 {
		return i18n.T("Backup data")
	}
	return strings.Join(names, ", ")
}

// showRemoteBackupRestoreConfirm explains exactly what a restore does before
// running it: the snapshot is copied onto this device, the source backup and
// device are untouched, and this device keeps its own Online identity.
func showRemoteBackupRestoreConfirm(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	focus tview.Primitive,
	backup *RemoteBackupItem,
	source *RemoteBackupSourceDevice,
	onRestored func(),
) {
	sourceName := remoteBackupSourceLabel(source)
	message := i18n.Tf("Restore backup from %s?\n\nSnapshot: %s\nOverwrites: %s\n\nThe source backup is not changed. This device\nkeeps its own Zaparoo Online identity. A local\nsafety backup is created first.\n\nCore restarts after restore.", //nolint:revive // a msgid must be a single literal
		sourceName, formatBackupTime(backup.CreatedAt), remoteBackupOverwriteSummary(backup.Categories))
	backupID := backup.ID
	restoredLabel := i18n.Tf("Restored backup from %s.\nSnapshot: %s",
		sourceName, formatBackupTime(backup.CreatedAt))
	ShowConfirmModal(
		pages, app,
		message,
		func() {
			runBackupAction(
				pages,
				app,
				focus,
				i18n.T("Restoring cloud backup"),
				i18n.T("Downloading and restoring cloud backup..."),
				func(ctx context.Context) (string, error) {
					if err := svc.RestoreRemoteBackup(ctx, backupID); err != nil {
						return "", fmt.Errorf("restore cloud backup: %w", err)
					}
					return restoredLabel, nil
				},
				func(label string) {
					ShowInfoModal(pages, app, i18n.T("Cloud backup restored"), label, func() {
						waitForCoreRestart(svc, pages, app, onRestored)
					})
				},
			)
		}, func() { app.SetFocus(focus) })
}

func backupStatusDescription(status *models.BackupStatusEntry) string {
	if status.Availability == "unavailable" {
		return i18n.T("Warp unavailable; restore remains available")
	}
	if status.LastStatus == "partial" {
		return i18n.Tn("Completed with %d warning", "Completed with %d warnings",
			status.SkippedFiles, status.SkippedFiles)
	}
	if status.LastStatus == "" || status.LastStatus == "never" {
		return i18n.T("No successful backup yet")
	}
	if status.LastSuccessAt != nil && *status.LastSuccessAt != "" {
		return i18n.Tf("Last success: %s", *status.LastSuccessAt)
	}
	return i18n.Tf("Last status: %s", status.LastStatus)
}

func backupStatusText(status *models.BackupStatusEntry) string {
	lines := []string{i18n.Tf("Status: %s", status.LastStatus)}
	if status.Schedule != "" {
		lines = append(lines, i18n.Tf("Schedule: %s", status.Schedule))
	}
	if status.Availability != "" {
		lines = append(lines, i18n.Tf("Warp availability: %s", status.Availability))
	}
	if status.AvailabilityCheckedAt != nil {
		lines = append(lines, i18n.Tf("Availability checked: %s", *status.AvailabilityCheckedAt))
	}
	if status.LastSuccessAt != nil {
		lines = append(lines, i18n.Tf("Last success: %s", *status.LastSuccessAt))
	}
	if status.LastError != "" {
		lines = append(lines, i18n.Tf("Last error: %s", status.LastError))
	}
	lines = append(lines, backupProtectionLines(status)...)
	if status.SkippedFiles > 0 {
		lines = append(lines, i18n.Tf("Skipped paths: %d", status.SkippedFiles))
	}
	for _, warning := range status.Warnings {
		lines = append(lines, i18n.Tf("Warning: %s (%s)", warning.Path, warning.Reason))
	}
	for _, category := range []string{"zaparoo", "settings", "inputs", "saves", "savestates"} {
		entry, ok := status.Categories[category]
		if !ok {
			continue
		}
		lines = append(lines, i18n.Tn("%s: %d file, %d bytes", "%s: %d files, %d bytes", int(entry.Files),
			category, entry.Files, entry.Bytes))
	}
	return strings.Join(lines, "\n")
}

// backupProtectionLines renders the Online service's view of this device's
// backups. Nothing is shown when the service does not provide it.
func backupProtectionLines(status *models.BackupStatusEntry) []string {
	var lines []string
	if p := status.Protection; p != nil {
		lines = append(lines,
			i18n.Tf("Protection: %s", backupProtectionStateLabel(p.State)),
			i18n.Tf("Recovery points: %d", p.RecoveryPoints),
		)
		if p.LastVerifiedAt != nil {
			if verified, ok := formatBackupTimestamp(*p.LastVerifiedAt); ok {
				lines = append(lines, i18n.Tf("Last verified: %s", verified))
			}
		}
	}
	if a := status.LastAttempt; a != nil {
		attempt := backupAttemptStatusLabel(a.Status)
		if a.Reason != "" {
			attempt = i18n.Tf("%s (%s)", attempt, strings.ReplaceAll(a.Reason, "_", " "))
		}
		if at, ok := formatBackupTimestamp(a.At); ok {
			attempt = i18n.Tf("%s, %s", attempt, at)
		}
		attempt = i18n.Tf("Last attempt: %s", attempt)
		lines = append(lines, attempt)
	}
	return lines
}

func backupAttemptStatusLabel(status string) string {
	switch status {
	case "failed":
		return i18n.T("Failed")
	case "skipped":
		return i18n.T("Skipped")
	default:
		return i18n.T("Unknown")
	}
}

func backupProtectionStateLabel(state string) string {
	switch state {
	case "never":
		return i18n.T("Never backed up")
	case "removed":
		return i18n.T("Backups removed")
	case "failed":
		return i18n.T("Last backup failed")
	case "stale":
		return i18n.T("Out of date")
	case "protected":
		return i18n.T("Protected")
	default:
		return i18n.T("Unknown")
	}
}

func formatBackupDetails(label string, backup map[string]any) string {
	lines := []string{label}
	if createdAt, ok := formatBackupTimestamp(backupString(backup, "createdAt")); ok {
		lines = append(lines, i18n.Tf("Created: %s", createdAt))
	}
	if size := formatBackupSize(backup, "size"); size != "" {
		lines = append(lines, i18n.Tf("Size: %s", size))
	}
	if status := backupString(backup, "status"); status != "" {
		lines = append(lines, i18n.Tf("Status: %s", status))
	}
	if errText := backupString(backup, "error"); errText != "" {
		lines = append(lines, i18n.Tf("Error: %s", errText))
	}
	if categoryLines := formatBackupCategories(backup); len(categoryLines) > 0 {
		lines = append(lines, "", i18n.T("Manifest:"))
		lines = append(lines, categoryLines...)
	}
	if warningLines := formatBackupWarnings(backup); len(warningLines) > 0 {
		lines = append(lines, "", i18n.T("Warnings:"))
		lines = append(lines, warningLines...)
	}
	return strings.Join(lines, "\n")
}

func formatBackupCategories(backup map[string]any) []string {
	raw, ok := backup["categories"].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	lines := make([]string, 0, len(raw))
	for _, category := range backupCategoryOrder {
		entry, ok := raw[category].(map[string]any)
		if !ok {
			continue
		}
		name := backupCategoryLabel(category)
		files, _ := backupAnyInt64(entry["files"])
		bytes, _ := backupAnyInt64(entry["bytes"])
		lines = append(lines, i18n.Tn("%s: %d file, %s", "%s: %d files, %s", int(files),
			name, files, formatHumanBytes(bytes)))
	}
	return lines
}

func formatBackupWarnings(backup map[string]any) []string {
	raw, ok := backup["warnings"].([]any)
	if !ok {
		return nil
	}
	lines := make([]string, 0, len(raw))
	for _, item := range raw {
		warning, ok := item.(map[string]any)
		if !ok {
			continue
		}
		path := backupString(warning, "path")
		reason := backupString(warning, "reason")
		if path == "" || reason == "" {
			continue
		}
		lines = append(lines, path+" ("+reason+")")
	}
	return lines
}

func backupDisplayLabel(name, createdAt string) string {
	if label, ok := formatBackupTimestamp(createdAt); ok {
		return i18n.Tf("Local backup %s", label)
	}
	return backupLabelFromName(name)
}

func backupLabelFromName(name string) string {
	if label, ok := timestampFromBackupName(name); ok {
		return i18n.Tf("Local backup %s", label)
	}
	if name == "" {
		return i18n.T("Local backup")
	}
	return name
}

func timestampFromBackupName(name string) (string, bool) {
	trimmed := strings.TrimPrefix(name, "backup-")
	parts := strings.SplitN(trimmed, "-", 3)
	if len(parts) < 2 {
		return "", false
	}
	parsed, err := time.ParseInLocation("20060102150405", parts[0]+parts[1], time.UTC)
	if err != nil {
		return "", false
	}
	return formatBackupTime(parsed), true
}

func formatBackupTimestamp(value string) (string, bool) {
	if value == "" {
		return "", false
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return "", false
	}
	return formatBackupTime(parsed), true
}

func formatBackupTime(value time.Time) string {
	return value.UTC().Format("2006-01-02 15:04:05 UTC")
}

func formatBackupSize(backup map[string]any, key string) string {
	value, ok := backup[key]
	if !ok || value == nil {
		return ""
	}
	bytes, ok := backupAnyInt64(value)
	if !ok {
		return ""
	}
	return formatHumanBytes(bytes)
}

func formatHumanBytes(bytes int64) string {
	if bytes < 0 {
		bytes = 0
	}
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	value := float64(bytes)
	unitIndex := -1
	for value >= 1024 && unitIndex < len(units)-1 {
		value /= 1024
		unitIndex++
	}
	value = math.Ceil(value*10) / 10
	if value == math.Trunc(value) {
		return fmt.Sprintf("%.0f %s", value, units[unitIndex])
	}
	return fmt.Sprintf("%.1f %s", value, units[unitIndex])
}

func backupString(backup map[string]any, key string) string {
	value, ok := backup[key]
	if !ok || value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func backupAnyInt64(value any) (int64, bool) {
	switch typed := value.(type) {
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	case float64:
		return int64(typed), true
	default:
		return 0, false
	}
}

// buildAdvancedSettingsMenu creates the advanced settings menu.
func buildAdvancedSettingsMenu(svc SettingsService, pages *tview.Pages, app *tview.Application) {
	ctx, cancel := tuiContext()
	defer cancel()
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("error fetching settings")
		ShowErrorModal(pages, app, i18n.T("Failed to load advanced settings"), func() {
			pages.SwitchToPage(PageSettingsMain)
		})
		return
	}

	// Create page frame
	frame := NewPageFrame(app).
		SetTitle(i18n.T("Settings"), i18n.T("Advanced"))

	goBack := func() {
		pages.SwitchToPage(PageSettingsMain)
	}
	frame.SetOnEscape(goBack)

	// Create button bar
	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	debugLogging := settings.DebugLogging
	errorReporting := settings.ErrorReporting

	// Build ignore systems label with count indicator
	ignoreLabel := i18n.T("Ignore systems")
	ignoreCount := len(settings.ReadersScanIgnoreSystem)
	if ignoreCount > 0 {
		ignoreLabel = i18n.Tn("Ignore systems (%d selected)", "Ignore systems (%d selected)", ignoreCount, ignoreCount)
	}

	menu := NewSettingsList(pages, PageSettingsMain)

	// Enable dynamic help mode
	menu.SetDynamicHelpMode(true).
		SetHelpCallback(func(desc string) {
			frame.SetHelpText(desc)
		})

	menu.AddNavAction(ignoreLabel, i18n.T("Systems to ignore exiting in Hold mode"), func() {
		buildIgnoreSystemsPage(svc, pages, app)
	})

	menu.AddAction(i18n.T("Reload Core"), i18n.T("Reload settings, mappings, and launcher configuration"), func() {
		reloadCtx, reloadCancel := tuiContext()
		go func() {
			err := svc.ReloadCore(reloadCtx)
			reloadCancel()
			app.QueueUpdateDraw(func() {
				if err != nil {
					log.Warn().Err(err).Msg("error reloading Core")
					ShowErrorModal(pages, app, i18n.T("Failed to reload Core"), func() {
						app.SetFocus(menu.List)
					})
					return
				}
				ShowInfoModal(
					pages, app, i18n.T("Core reloaded"),
					i18n.T("Settings, mappings, and launcher configuration reloaded."),
					func() { app.SetFocus(menu.List) },
				)
			})
		}()
	})

	menu.AddToggle(i18n.T("Debug logging"), i18n.T("Enable verbose debug output"), &debugLogging, func(value bool) {
		ctx, cancel := tuiContext()
		defer cancel()
		err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
			DebugLogging: &value,
		})
		if err != nil {
			log.Warn().Err(err).Msg("error updating debug logging")
			ShowErrorModal(pages, app, i18n.T("Failed to save debug logging setting"), func() {
				app.SetFocus(menu.List)
			})
		}
	})

	errorReportingDesc := i18n.T("Send anonymous crash reports to help improve Zaparoo")
	menu.AddToggle(i18n.T("Error reporting"), errorReportingDesc, &errorReporting, func(value bool) {
		// Capture current item index before modal steals focus
		currentIdx := menu.GetCurrentItem()

		if value {
			// Immediately revert the toggle - AddToggle already flipped it
			errorReporting = false
			menu.refreshAllItems(currentIdx)

			// Show confirmation before enabling
			ShowConfirmModal(pages, app,
				i18n.T("Enable anonymous error reporting?\n\nCrash reports help us fix bugs faster.\nReports are anonymized and sent via Sentry. No personal data is collected."), //nolint:revive // a msgid must be a single literal
				func() {
					// User confirmed - now enable it
					enabled := true
					ctx, cancel := tuiContext()
					defer cancel()
					err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
						ErrorReporting: &enabled,
					})
					if err != nil {
						log.Warn().Err(err).Msg("error enabling error reporting")
						ShowErrorModal(pages, app, i18n.T("Failed to save error reporting setting"), func() {
							app.SetFocus(menu.List)
						})
						return
					}
					errorReporting = true
					menu.refreshAllItems(currentIdx)
					app.SetFocus(menu.List)
				},
				func() {
					// User cancelled - already reverted, just restore focus
					app.SetFocus(menu.List)
				},
			)
		} else {
			// Disable without confirmation
			ctx, cancel := tuiContext()
			defer cancel()
			err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
				ErrorReporting: &value,
			})
			if err != nil {
				log.Warn().Err(err).Msg("error disabling error reporting")
				errorReporting = true
				menu.refreshAllItems(currentIdx)
				ShowErrorModal(pages, app, i18n.T("Failed to save error reporting setting"), func() {
					app.SetFocus(menu.List)
				})
			}
		}
	})

	// Set content and trigger initial help
	frame.SetContent(menu.List)
	menu.TriggerInitialHelp()
	frame.SetupContentToButtonNavigation()

	pages.AddAndSwitchToPage(PageSettingsAdvanced, frame, true)
}

// buildReaderListPage creates the reader list management page.
func buildReaderListPage(
	cfg *config.Instance,
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
) {
	ctx, cancel := tuiContext()
	defer cancel()
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("error fetching settings")
		ShowErrorModal(pages, app, i18n.T("Failed to load reader list"), func() {
			pages.SwitchToPage(PageSettingsReadersMenu)
		})
		return
	}

	readers := settings.ReadersConnect

	// Create page frame
	frame := NewPageFrame(app).
		SetTitle(i18n.T("Settings"), i18n.T("Readers"), i18n.T("Manage")).
		SetHelpText(i18n.T("Select a reader to edit, or use Add/Delete"))

	goBack := func() {
		pages.SwitchToPage(PageSettingsReadersMenu)
	}
	frame.SetOnEscape(goBack)

	readerList := tview.NewList()
	readerList.SetSecondaryTextColor(CurrentTheme().SecondaryTextColor)
	readerList.ShowSecondaryText(true)
	readerList.SetSelectedFocusOnly(true)
	readerList.SetFocusFunc(func() {
		frame.SetHelpText(i18n.T("Select a reader to edit, or use Add/Delete"))
	})
	readerList.SetBlurFunc(func() {
		// Keep help text visible when moving to buttons
	})

	refreshList := func() {
		readerList.Clear()
		for i, reader := range readers {
			idx := i
			display := reader.Driver
			if reader.Path != "" {
				display += ":" + reader.Path
			}
			if !reader.IsEnabled() {
				display = i18n.Tf("%s (disabled)", display)
			}
			secondary := ""
			if reader.IDSource != "" {
				t := CurrentTheme()
				secondary = i18n.Tf("[%s::b]ID Source:[-::-] %s", t.LabelColorName, reader.IDSource)
			}
			readerList.AddItem(display, secondary, 0, func() {
				buildReaderEditPage(cfg, svc, pages, app, pl, &readers, idx)
			})
		}
		if len(readers) == 0 {
			readerList.AddItem(i18n.T("(no readers configured)"), i18n.T("Press Add to create one"), 0, nil)
		}
	}
	refreshList()

	buttonBar := NewButtonBar(app)

	buttonBar.AddButtonWithHelp(i18n.T("Add"), i18n.T("Add a new reader connection"), func() {
		buildReaderEditPage(cfg, svc, pages, app, pl, &readers, len(readers))
	})

	buttonBar.AddButtonWithHelp(i18n.T("Delete"), i18n.T("Remove the selected reader"), func() {
		if len(readers) == 0 {
			return
		}
		idx := readerList.GetCurrentItem()
		if idx >= 0 && idx < len(readers) {
			readerName := readers[idx].Driver
			if readers[idx].Path != "" {
				readerName += ":" + readers[idx].Path
			}
			ShowConfirmModal(pages, app, i18n.Tf("Delete reader %s?", readerName), func() {
				// Create updated slice for API call without modifying original yet
				updatedReaders := slices.Delete(slices.Clone(readers), idx, idx+1)
				ctx, cancel := tuiContext()
				defer cancel()
				err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
					ReadersConnect: &updatedReaders,
				})
				if err != nil {
					log.Warn().Err(err).Msg("error deleting reader")
					ShowErrorModal(pages, app, i18n.T("Failed to delete reader"), func() {
						app.SetFocus(readerList)
					})
					return
				}
				// Only update local slice after successful API call
				readers = updatedReaders
				refreshList()
			}, nil)
		}
	})

	buttonBar.AddButtonWithHelp(i18n.T("Back"), i18n.T("Return to reader settings"), goBack)
	buttonBar.SetupNavigation(goBack)
	buttonBar.SetHelpCallback(func(help string) {
		frame.SetHelpText(help)
	})

	frame.SetContent(readerList)
	frame.SetButtonBar(buttonBar)
	frame.SetupContentToButtonNavigation()

	pages.AddAndSwitchToPage(PageSettingsReaderList, frame, true)
}

// buildReaderEditPage creates the reader edit form.
func buildReaderEditPage(
	cfg *config.Instance,
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
	readers *[]models.ReaderConnection,
	index int,
) {
	isNew := index >= len(*readers)
	var reader models.ReaderConnection
	if !isNew {
		reader = (*readers)[index]
	} else {
		reader = models.ReaderConnection{Driver: "pn532"}
	}

	// Get available drivers from platform
	supportedReaders := pl.SupportedReaders(cfg)
	availableDrivers := make([]string, 0, len(supportedReaders))
	for _, r := range supportedReaders {
		availableDrivers = append(availableDrivers, r.Metadata().ID)
	}

	if len(availableDrivers) == 0 {
		ShowErrorModal(pages, app, i18n.T("No reader drivers available for this platform"), func() {
			buildReaderListPage(cfg, svc, pages, app, pl)
		})
		return
	}

	goBack := func() {
		buildReaderListPage(cfg, svc, pages, app, pl)
	}

	// Create page frame
	var titlePart string
	if isNew {
		titlePart = i18n.T("Add")
	} else {
		titlePart = i18n.T("Edit")
	}
	frame := NewPageFrame(app).
		SetTitle(i18n.T("Settings"), i18n.T("Readers"), titlePart).
		SetHelpText(i18n.T("Use ←→ to change driver, Tab to move between fields"))

	frame.SetOnEscape(goBack)

	driverIndex := 0
	for i, d := range availableDrivers {
		if d == reader.Driver {
			driverIndex = i
			break
		}
	}

	driverDisplay := tview.NewTextView().SetDynamicColors(true)
	updateDriverDisplay := func() {
		t := CurrentTheme()
		driverDisplay.SetText(i18n.Tf(
			"[%s::b]Driver:[-::-] < %s >",
			t.LabelColorName, availableDrivers[driverIndex],
		))
	}
	updateDriverDisplay()

	pathInput := tview.NewInputField().
		SetText(reader.Path).
		SetFieldWidth(30)
	SetInputLabel(pathInput, i18n.T("Path"))
	setupInputFieldFocus(pathInput)

	idSourceInput := tview.NewInputField().
		SetText(reader.IDSource).
		SetFieldWidth(20)
	SetInputLabel(idSourceInput, i18n.T("ID Source"))
	setupInputFieldFocus(idSourceInput)

	enabledVal := reader.Enabled == nil || *reader.Enabled
	enabledDisplay := tview.NewTextView().SetDynamicColors(true)
	updateEnabledDisplay := func() {
		t := CurrentTheme()
		label := i18n.T("Yes")
		if !enabledVal {
			label = i18n.T("No")
		}
		enabledDisplay.SetText(i18n.Tf(
			"[%s::b]Enabled:[-::-] < %s >",
			t.LabelColorName, label,
		))
	}
	updateEnabledDisplay()

	buttonBar := NewButtonBar(app)

	buttonBar.AddButtonWithHelp(i18n.T("Save"), i18n.T("Save reader configuration"), func() {
		reader.Driver = availableDrivers[driverIndex]
		reader.Path = pathInput.GetText()
		reader.IDSource = idSourceInput.GetText()
		if !enabledVal {
			f := false
			reader.Enabled = &f
		} else if reader.Enabled != nil && !*reader.Enabled {
			reader.Enabled = nil
		}

		if isNew || index >= len(*readers) {
			*readers = append(*readers, reader)
		} else {
			(*readers)[index] = reader
		}

		ctx, cancel := tuiContext()
		defer cancel()
		err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
			ReadersConnect: readers,
		})
		if err != nil {
			log.Warn().Err(err).Msg("error saving reader")
			ShowErrorModal(pages, app, i18n.T("Failed to save reader"), func() {
				app.SetFocus(driverDisplay)
			})
			return
		}
		goBack()
	})

	buttonBar.AddButtonWithHelp(i18n.T("Cancel"), i18n.T("Discard changes and go back"), goBack)
	buttonBar.SetupNavigation(goBack)
	buttonBar.SetHelpCallback(func(help string) {
		frame.SetHelpText(help)
	})

	// Create form content wrapper
	formContent := tview.NewFlex().SetDirection(tview.FlexRow)
	formContent.AddItem(driverDisplay, 1, 0, true)
	formContent.AddItem(pathInput, 1, 0, false)
	formContent.AddItem(idSourceInput, 1, 0, false)
	formContent.AddItem(enabledDisplay, 1, 0, false)

	focusOrder := []tview.Primitive{driverDisplay, pathInput, idSourceInput, enabledDisplay, buttonBar}

	setFocus := func(idx int) {
		if idx < 0 {
			idx = len(focusOrder) - 1
		} else if idx >= len(focusOrder) {
			idx = 0
		}
		app.SetFocus(focusOrder[idx])
	}

	driverDisplay.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		key := event.Key()
		if key == tcell.KeyLeft {
			driverIndex = (driverIndex - 1 + len(availableDrivers)) % len(availableDrivers)
			updateDriverDisplay()
			return nil
		}
		if key == tcell.KeyRight {
			driverIndex = (driverIndex + 1) % len(availableDrivers)
			updateDriverDisplay()
			return nil
		}
		if key == tcell.KeyDown || key == tcell.KeyEnter || key == tcell.KeyTab {
			setFocus(1)
			return nil
		}
		if key == tcell.KeyUp || key == tcell.KeyBacktab {
			frame.FocusButtonBar()
			return nil
		}
		if key == tcell.KeyEscape {
			goBack()
			return nil
		}
		return event
	})

	pathInput.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		key := event.Key()
		if key == tcell.KeyEnter && config.GetTUIConfig().OnScreenKeyboard {
			ShowOSKModal(
				pages,
				app,
				pathInput.GetText(),
				func(text string) {
					pathInput.SetText(text)
					app.SetFocus(pathInput)
				},
				func() {
					app.SetFocus(pathInput)
				},
			)
			return nil
		}
		if key == tcell.KeyUp || key == tcell.KeyBacktab {
			setFocus(0)
			return nil
		}
		if key == tcell.KeyDown || key == tcell.KeyTab {
			setFocus(2)
			return nil
		}
		if key == tcell.KeyEscape {
			goBack()
			return nil
		}
		return event
	})

	idSourceInput.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		key := event.Key()
		if key == tcell.KeyEnter && config.GetTUIConfig().OnScreenKeyboard {
			ShowOSKModal(
				pages,
				app,
				idSourceInput.GetText(),
				func(text string) {
					idSourceInput.SetText(text)
					app.SetFocus(idSourceInput)
				},
				func() {
					app.SetFocus(idSourceInput)
				},
			)
			return nil
		}
		if key == tcell.KeyUp || key == tcell.KeyBacktab {
			setFocus(1)
			return nil
		}
		if key == tcell.KeyDown || key == tcell.KeyTab {
			setFocus(3)
			return nil
		}
		if key == tcell.KeyEscape {
			goBack()
			return nil
		}
		return event
	})

	enabledDisplay.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		key := event.Key()
		if key == tcell.KeyLeft || key == tcell.KeyRight {
			enabledVal = !enabledVal
			updateEnabledDisplay()
			return nil
		}
		if key == tcell.KeyDown || key == tcell.KeyEnter || key == tcell.KeyTab {
			setFocus(4)
			return nil
		}
		if key == tcell.KeyUp || key == tcell.KeyBacktab {
			setFocus(2)
			return nil
		}
		if key == tcell.KeyEscape {
			goBack()
			return nil
		}
		return event
	})

	buttonBar.SetOnUp(func() {
		setFocus(3) // enabledDisplay
	})
	buttonBar.SetOnDown(func() {
		setFocus(0) // driverDisplay (wrap)
	})

	frame.SetContent(formContent)
	frame.SetButtonBar(buttonBar)

	pages.AddAndSwitchToPage(PageSettingsReaderEdit, frame, true)
	app.SetFocus(driverDisplay)
}

// buildIgnoreSystemsPage creates the ignore systems multi-select page.
func buildIgnoreSystemsPage(svc SettingsService, pages *tview.Pages, app *tview.Application) {
	ctx, cancel := tuiContext()
	defer cancel()
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("error fetching settings")
		ShowErrorModal(pages, app, i18n.T("Failed to load settings"), func() {
			pages.SwitchToPage(PageSettingsAdvanced)
		})
		return
	}

	systems, err := svc.GetSystems(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("error fetching systems")
		ShowErrorModal(pages, app, i18n.T("Failed to load systems list"), func() {
			pages.SwitchToPage(PageSettingsAdvanced)
		})
		return
	}

	items := make([]SystemItem, len(systems))
	for i := range systems {
		sys := &systems[i]
		label := sys.Name
		if label == "" {
			label = sys.ID
		}
		items[i] = SystemItem{ID: sys.ID, Name: label}
	}

	// Create page frame
	frame := NewPageFrame(app).
		SetTitle(i18n.T("Settings"), i18n.T("Advanced"), i18n.T("Ignore Systems")).
		SetHelpText(i18n.T("Select systems to ignore during media scanning"))

	goBack := func() {
		buildAdvancedSettingsMenu(svc, pages, app)
	}
	frame.SetOnEscape(goBack)

	// Create button bar
	buttonBar := NewButtonBar(app)

	var systemSelector *SystemSelector
	systemSelector = NewSystemSelector(&SystemSelectorConfig{
		Mode:     SystemSelectorMulti,
		Systems:  items,
		Selected: settings.ReadersScanIgnoreSystem,
		OnMulti: func(_ []string) {
			// Update button label when selection changes
			count := systemSelector.GetSelectedCount()
			if count > 0 {
				buttonBar.UpdateButtonLabel(0, i18n.Tf("Done (%d)", count))
			} else {
				buttonBar.UpdateButtonLabel(0, i18n.T("Done"))
			}
		},
	})

	saveAndExit := func() {
		selected := systemSelector.GetSelected()
		ctx, cancel := tuiContext()
		defer cancel()
		err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{
			ReadersScanIgnoreSystem: &selected,
		})
		if err != nil {
			log.Warn().Err(err).Msg("error updating ignored systems")
			ShowErrorModal(pages, app, i18n.T("Failed to save ignored systems"), func() {
				app.SetFocus(systemSelector)
			})
			return
		}
		buildAdvancedSettingsMenu(svc, pages, app)
	}

	// Update initial button label if items are selected
	count := systemSelector.GetSelectedCount()
	initialLabel := i18n.T("Done")
	if count > 0 {
		initialLabel = i18n.Tf("Done (%d)", count)
	}

	buttonBar.AddButtonWithHelp(initialLabel, i18n.T("Save ignored systems and return"), saveAndExit).
		AddButtonWithHelp(i18n.T("Back"), i18n.T("Discard changes and return"), goBack).
		SetupNavigation(goBack)
	buttonBar.SetHelpCallback(func(help string) {
		frame.SetHelpText(help)
	})
	frame.SetButtonBar(buttonBar)

	// Setup navigation from list to button bar (with wrap)
	systemSelector.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		key := event.Key()
		if key == tcell.KeyTab {
			frame.FocusButtonBar()
			return nil
		}
		if key == tcell.KeyDown {
			if systemSelector.GetCurrentItem() == systemSelector.GetItemCount()-1 {
				frame.FocusButtonBar()
				return nil
			}
		}
		if key == tcell.KeyUp {
			if systemSelector.GetCurrentItem() == 0 {
				frame.FocusButtonBar()
				return nil
			}
		}
		return event
	})

	// Setup navigation from button bar back to list (with wrap and correct position)
	buttonBar.SetOnUp(func() {
		systemSelector.SetCurrentItem(systemSelector.GetItemCount() - 1) // Last item
		app.SetFocus(systemSelector)
	})
	buttonBar.SetOnDown(func() {
		systemSelector.SetCurrentItem(0) // First item (wrap)
		app.SetFocus(systemSelector)
	})

	frame.SetContent(systemSelector)
	pages.AddAndSwitchToPage(PageSettingsIgnoreSystems, frame, true)
}

// buildAboutPage creates the About page with version and license.
func buildAboutPage(pages *tview.Pages, app *tview.Application) {
	frame := NewPageFrame(app).
		SetTitle(i18n.T("About"))

	goBack := func() {
		pages.SwitchToPage(PageSettingsMain)
	}
	frame.SetOnEscape(goBack)

	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	t := CurrentTheme()

	content := tview.NewTextView().
		SetDynamicColors(true).
		SetScrollable(false)

	aboutText := i18n.Tf(`[%s::b]Zaparoo Core[-::-]
Version %s

[%s::b]Copyright[-::-]
© %d The Zaparoo Project Contributors

[%s::b]License[-::-]
GNU General Public License v3.0 or later (GPL-3.0-or-later)

This is free software: you are free to change and redistribute it.
There is NO WARRANTY, to the extent permitted by law.`,
		t.AccentColorName,
		config.AppVersion,
		t.AccentColorName,
		time.Now().Year(),
		t.AccentColorName,
	)

	content.SetText(aboutText)

	frame.SetContent(content)
	pages.AddAndSwitchToPage(PageSettingsAbout, frame, true)
	app.SetFocus(buttonBar)
}
