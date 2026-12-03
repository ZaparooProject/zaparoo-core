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
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/rivo/tview"
	"github.com/rs/zerolog/log"
)

// onlinePageData bundles the API responses the online settings page renders.
// activity is nil when the remote status could not be loaded; the page still
// renders and shows the status as unknown.
type onlinePageData struct {
	status   *models.BackupStatusResponse
	online   *models.OnlineStatusResponse
	settings *models.SettingsResponse
	activity *models.RemoteActivityResponse
}

// customBaseURLHost returns the display host for a non-default Online base
// URL value, or "" when it is empty or the official default. Falls back to
// the raw value if it doesn't parse as a URL.
func customBaseURLHost(value string) string {
	if config.IsDefaultOnlineBaseURL(value) {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" {
		return value
	}
	return parsed.Host
}

// onlineServerHost returns the online server host to display when a custom
// server is configured, or "" when using the official default.
func onlineServerHost(settings *models.SettingsResponse) string {
	if settings == nil || settings.OnlineBaseURL == nil {
		return ""
	}
	return customBaseURLHost(*settings.OnlineBaseURL)
}

// buildOnlineSettingsMenu loads account status in the background, then shows
// the Zaparoo Online settings page. goBack runs when the page is dismissed.
func buildOnlineSettingsMenu(svc SettingsService, pages *tview.Pages, app *tview.Application, goBack func()) {
	loadSettingsPage(pages, app, PageSettingsOnline,
		[]string{i18n.T("Settings"), i18n.T("Online")},
		i18n.T("Loading online status..."),
		i18n.T("Failed to load online status"),
		tuiContext, goBack,
		func(ctx context.Context) (*onlinePageData, error) {
			online, err := svc.GetOnlineStatus(ctx)
			if err != nil {
				return nil, fmt.Errorf("get online status: %w", err)
			}
			status, err := svc.GetBackupStatus(ctx)
			if err != nil {
				return nil, fmt.Errorf("get backup status: %w", err)
			}
			settings, err := svc.GetSettings(ctx)
			if err != nil {
				return nil, fmt.Errorf("get settings: %w", err)
			}
			activity, err := svc.GetRemoteActivity(ctx)
			if err != nil {
				log.Warn().Err(err).Msg("error loading remote control status")
				activity = nil
			}
			return &onlinePageData{status: status, online: online, settings: settings, activity: activity}, nil
		},
		func(data *onlinePageData) {
			renderOnlineSettingsMenu(svc, pages, app, data, goBack)
		},
	)
}

// Warp availability values, read from the account features by
// warpFromOnline. An empty value means no check has succeeded yet.
const (
	warpAvailable   = "available"
	warpUnavailable = "unavailable"
)

// warpFromOnline reads Warp from the online status: available when the
// account lists the cloud backup feature, unavailable when a check succeeded
// without it, and unknown ("") before any check has.
func warpFromOnline(online *models.OnlineStatusResponse) string {
	if online == nil || online.FeaturesCheckedAt == nil {
		return ""
	}
	if slices.Contains(online.Features, models.OnlineFeatureCloudBackup) {
		return warpAvailable
	}
	return warpUnavailable
}

// warpCheckAttempts and warpCheckInterval bound how long turning every
// feature on waits for an unknown Warp status to resolve. Core refreshes
// it in the background with a single request, so this is normally one
// round trip.
const (
	warpCheckAttempts = 5
	warpCheckInterval = time.Second
)

func onlineLinkFirstDesc() string {
	return i18n.T("Link your Zaparoo Online account first")
}

func autoBackupDescription() string {
	return i18n.T("Backs up your saves every time you finish playing")
}

// warpUnknownBackupSkipped tells the user why turning every feature on left
// cloud backup off.
func warpUnknownBackupSkipped() string {
	return i18n.T("Cloud backup wasn't turned on because your\nZaparoo Warp status couldn't be checked.\n\nYou can turn it on in Settings > Online.") //nolint:revive // a msgid must be a single literal
}

// onlineFeatures holds the per-feature consent settings grouped by the
// "All online features" row.
type onlineFeatures struct {
	remoteControl bool
	playHistory   bool
	library       bool
	cloudBackup   bool
}

// onlineFeaturesFromSettings reads the current consent settings. Cloud
// backup falls back to the backup status when settings omit it.
func onlineFeaturesFromSettings(
	settings *models.SettingsResponse, status *models.BackupStatusResponse,
) onlineFeatures {
	var features onlineFeatures
	if status != nil {
		features.cloudBackup = status.Remote.Enabled
	}
	if settings == nil {
		return features
	}
	if settings.RemoteControlEnabled != nil {
		features.remoteControl = *settings.RemoteControlEnabled
	}
	if settings.PlaytimeSyncEnabled != nil {
		features.playHistory = *settings.PlaytimeSyncEnabled
	}
	if settings.LibrarySyncEnabled != nil {
		features.library = *settings.LibrarySyncEnabled
	}
	if settings.BackupRemoteEnabled != nil {
		features.cloudBackup = *settings.BackupRemoteEnabled
	}
	return features
}

// triState summarizes the features this device can use. Cloud backup only
// counts when the account has Warp, so an account without it reads as all
// on once everything else is.
func (f onlineFeatures) triState(warp string) TriState {
	values := []bool{f.remoteControl, f.playHistory, f.library}
	if warp == warpAvailable {
		values = append(values, f.cloudBackup)
	}
	on := 0
	for _, value := range values {
		if value {
			on++
		}
	}
	switch on {
	case 0:
		return TriStateOff
	case len(values):
		return TriStateOn
	default:
		return TriStateMixed
	}
}

// allOnlineFeaturesUpdate builds the single settings update that turns every
// feature on or off. Turning off covers all four. Turning on includes cloud
// backup only when Warp is confirmed active, since scheduled backups without
// it fail; otherwise cloud backup is left as it is.
func allOnlineFeaturesUpdate(
	current onlineFeatures, on bool, warp string,
) (onlineFeatures, *models.UpdateSettingsParams) {
	value := on
	params := &models.UpdateSettingsParams{
		RemoteControlEnabled: &value,
		PlaytimeSyncEnabled:  &value,
		LibrarySyncEnabled:   &value,
	}
	next := current
	next.remoteControl, next.playHistory, next.library = on, on, on
	if !on || warp == warpAvailable {
		params.BackupRemoteEnabled = &value
		next.cloudBackup = on
	}
	return next, params
}

// resolveWarpAvailability re-reads the online status while Warp
// availability is unknown, giving Core's background check time to finish.
// It returns the last availability seen, which is still unknown if the
// check did not complete in time.
func resolveWarpAvailability(
	ctx context.Context, svc SettingsService, current string, attempts int, interval time.Duration,
) string {
	for range attempts {
		if current == warpAvailable || current == warpUnavailable {
			return current
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return current
		case <-timer.C:
		}
		online, err := svc.GetOnlineStatus(ctx)
		if err != nil {
			log.Debug().Err(err).Msg("error re-reading online status for Warp availability")
			continue
		}
		current = warpFromOnline(online)
	}
	return current
}

// setAllOnlineFeatures turns every online feature on or off in one settings
// update and calls onDone on the UI thread with the resulting features. When
// turning on with Warp availability still unknown, it first waits for the
// check behind a cancellable "checking" modal; cancelling makes no change.
// If the check never finishes, the other features still turn on and a modal
// says cloud backup did not.
func setAllOnlineFeatures(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	current onlineFeatures,
	on bool,
	warp string,
	onDone func(onlineFeatures, error),
) {
	if !on || warp == warpAvailable || warp == warpUnavailable {
		applyAllOnlineFeatures(svc, pages, app, current, on, warp, onDone)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), warpCheckAttempts*warpCheckInterval+TUIRequestTimeout)
	cancelled := false
	closeWaiting := ShowWaitingModal(pages, app, i18n.T("Checking Zaparoo Warp..."), func() {
		cancelled = true
		cancel()
		onDone(current, nil)
	})
	go func() {
		defer cancel()
		resolved := resolveWarpAvailability(ctx, svc, warp, warpCheckAttempts, warpCheckInterval)
		app.QueueUpdateDraw(func() {
			if cancelled {
				return
			}
			closeWaiting()
			applyAllOnlineFeatures(svc, pages, app, current, on, resolved, onDone)
		})
	}()
}

// applyAllOnlineFeatures saves the update and calls onDone with the result.
// Turning on with Warp still unknown leaves cloud backup off, so onDone waits
// until the user has dismissed a modal saying so.
func applyAllOnlineFeatures(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	current onlineFeatures,
	on bool,
	warp string,
	onDone func(onlineFeatures, error),
) {
	next, params := allOnlineFeaturesUpdate(current, on, warp)
	ctx, cancel := tuiContext()
	defer cancel()
	if err := svc.UpdateSettings(ctx, params); err != nil {
		log.Warn().Err(err).Bool("on", on).Msg("error updating all online features")
		onDone(current, err)
		return
	}
	if on && warp != warpAvailable && warp != warpUnavailable {
		ShowInfoModal(pages, app, i18n.T("Cloud backup"), warpUnknownBackupSkipped(), func() {
			onDone(next, nil)
		})
		return
	}
	onDone(next, nil)
}

// renderOnlineSettingsMenu shows the Zaparoo Online page in two columns.
// The left column holds what most people need: the account, the switch for
// every online feature, and cloud backup scheduling. The right column holds
// the individual features and remote control status. Features stay disabled
// until an account is linked, because linking resets every one of them.
func renderOnlineSettingsMenu(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	data *onlinePageData,
	goBack func(),
) {
	frame := NewPageFrame(app).SetTitle(i18n.T("Settings"), i18n.T("Online"))
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app).AddButton(i18n.T("Back"), goBack).SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	newColumn := func() *SettingsList {
		column := NewSettingsList(pages, PageSettingsMain).SetRebuildPrevious(goBack)
		column.SetDynamicHelpMode(true).SetHelpCallback(func(desc string) { frame.SetHelpText(desc) })
		return column
	}
	left := newColumn()
	right := newColumn()
	var columns *SettingsColumns
	refocus := func() { app.SetFocus(columns) }

	rebuild := func() { buildOnlineSettingsMenu(svc, pages, app, goBack) }
	status := data.status
	linked := data.online.Linked
	serverHost := onlineServerHost(data.settings)
	if serverHost != "" {
		frame.SetInfoText("[" + CurrentTheme().WarningColorName + "]" +
			i18n.Tf("Custom server: %s. All online features use it.", serverHost) + "[-]")
	}
	features := onlineFeaturesFromSettings(data.settings, status)
	warp := warpFromOnline(data.online)

	left.AddHeader(i18n.T("Account"))
	if linked {
		addOnlineAccountItems(pages, app, left, data.online, serverHost, refocus)
	} else {
		left.AddValueAction(i18n.T("Status"),
			i18n.T("Link a Zaparoo Online account to use online features"),
			func() string { return i18n.T("Not linked") }, nil)
		linkDesc := i18n.T("Connect this device to your Zaparoo Online account")
		if serverHost != "" {
			linkDesc = i18n.Tf("Connect this device to %s", serverHost)
		}
		left.AddNavAction(i18n.T("Link account"), linkDesc, func() {
			startAuthLinkFlow(svc, pages, app, rebuild)
		})
	}
	allDesc := i18n.T("Turn every online feature on or off. Each can still be changed on its own")
	if !linked {
		allDesc = onlineLinkFirstDesc()
	}
	left.AddTriState(i18n.T("All online features"), allDesc,
		func() TriState { return features.triState(warp) },
		func(on bool) {
			setAllOnlineFeatures(svc, pages, app, features, on, warp, func(next onlineFeatures, err error) {
				features = next
				left.Redraw()
				right.Redraw()
				if err != nil {
					ShowErrorModal(pages, app, i18n.T("Failed to save online features"), refocus)
					return
				}
				refocus()
			})
		}).SetLastItemDisabled(!linked)
	if linked {
		addOnlineUnlinkItem(svc, pages, app, left, rebuild, refocus)
	}

	left.AddHeader(i18n.T("Backup"))
	// The cycle shows translated names; the setting stores the schedule ID at
	// the same index.
	scheduleOptions := []string{"daily", "weekly", "manual"}
	scheduleLabels := []string{i18n.T("daily"), i18n.T("weekly"), i18n.T("manual")}
	scheduleIndex := max(slices.Index(scheduleOptions, status.Remote.Schedule), 0)
	savedScheduleIndex := scheduleIndex
	scheduleDesc := i18n.T("How often automatic cloud backup runs")
	if !linked {
		scheduleDesc = onlineLinkFirstDesc()
	}
	autoBackupIndex := -1
	left.AddCycle(i18n.T("Schedule"), scheduleDesc, scheduleLabels, &scheduleIndex, func(_ string, index int) {
		value := scheduleOptions[index]
		ctx, cancel := tuiContext()
		defer cancel()
		if err := svc.UpdateSettings(ctx, &models.UpdateSettingsParams{BackupRemoteSchedule: &value}); err != nil {
			scheduleIndex = savedScheduleIndex
			left.Redraw()
			log.Warn().Err(err).Msg("error updating cloud backup schedule")
			ShowErrorModal(pages, app, i18n.T("Failed to save cloud backup schedule"), refocus)
			return
		}
		savedScheduleIndex = index
		left.SetItemDisabled(autoBackupIndex, value == config.BackupRemoteScheduleManual)
	}).SetLastItemDisabled(!linked)
	autoBackupIndex = left.GetItemCount()
	autoBackupDesc := autoBackupDescription()
	if !linked {
		autoBackupDesc = onlineLinkFirstDesc()
	}
	addAutoBackupToggle(svc, pages, app, left, status, autoBackupDesc, refocus)
	left.SetLastItemDisabled(!linked || status.Remote.Schedule == config.BackupRemoteScheduleManual)
	left.AddNavAction(i18n.T("Manage backups"),
		i18n.T("Back up now, view and restore local and cloud backups"), func() {
			buildBackupSettingsMenu(svc, pages, app, rebuild)
		})

	featureToggle := func(
		label, description, logName, failedMsg string,
		value *bool,
		params func(*bool) *models.UpdateSettingsParams,
	) {
		if !linked {
			description = onlineLinkFirstDesc()
		}
		right.AddToggle(label, description, value, func(next bool) {
			ctx, cancel := tuiContext()
			defer cancel()
			if err := svc.UpdateSettings(ctx, params(&next)); err != nil {
				*value = !next
				right.Redraw()
				log.Warn().Err(err).Msgf("error updating %s setting", logName)
				ShowErrorModal(pages, app, failedMsg, refocus)
			}
			left.Redraw()
		}).SetLastItemDisabled(!linked)
	}

	right.AddHeader(i18n.T("Features"))
	featureToggle(i18n.T("Remote control"),
		i18n.T("Allow your linked Zaparoo Online account to send approved commands to this device"),
		"remote control", i18n.T("Failed to save remote control setting"), &features.remoteControl,
		func(v *bool) *models.UpdateSettingsParams {
			return &models.UpdateSettingsParams{RemoteControlEnabled: v}
		})
	featureToggle(i18n.T("Play history sync"),
		i18n.T("Upload play history to your linked Zaparoo Online account"),
		"play history sync", i18n.T("Failed to save play history sync setting"), &features.playHistory,
		func(v *bool) *models.UpdateSettingsParams {
			return &models.UpdateSettingsParams{PlaytimeSyncEnabled: v}
		})
	featureToggle(i18n.T("Library sync"),
		i18n.T("Sync your game list, favorites, likes and decks with your linked Zaparoo Online account"),
		"library sync", i18n.T("Failed to save library sync setting"), &features.library,
		func(v *bool) *models.UpdateSettingsParams { return &models.UpdateSettingsParams{LibrarySyncEnabled: v} })
	cloudBackupDesc := i18n.T("Back up this device to the cloud on a schedule")
	if warp == warpUnavailable {
		cloudBackupDesc = i18n.T("Back up this device to the cloud on a schedule. Requires Zaparoo Warp")
	}
	featureToggle(i18n.T("Cloud backup"), cloudBackupDesc,
		"cloud backup", i18n.T("Failed to save cloud backup setting"), &features.cloudBackup,
		func(v *bool) *models.UpdateSettingsParams {
			return &models.UpdateSettingsParams{BackupRemoteEnabled: v}
		})

	right.AddHeader(i18n.T("Remote"))
	right.AddValueAction(i18n.T("Status"),
		i18n.T("Whether Zaparoo Online can currently send commands to this device"),
		func() string { return remoteStatusValue(data.activity) },
		func() {
			ShowInfoModal(pages, app, i18n.T("Remote control"), remoteStatusDetail(data.activity), refocus)
		})
	right.AddNavAction(i18n.T("Activity"),
		i18n.T("See what a linked account's remote commands have done on this device"), func() {
			buildRemoteActivityPage(svc, pages, app, rebuild)
		})

	columns = NewSettingsColumns(app, left, right)
	frame.SetContent(columns)
	frame.SetupContentToButtonNavigation()
	pages.AddAndSwitchToPage(PageSettingsOnline, frame, true)
}

// addOnlineAccountItems adds the Account section status items shown while an
// account is linked: link status and Warp subscription state.
func addOnlineAccountItems(
	pages *tview.Pages,
	app *tview.Application,
	menu *SettingsList,
	online *models.OnlineStatusResponse,
	serverHost string,
	refocus func(),
) {
	deviceName := ""
	if online.DeviceName != nil {
		deviceName = *online.DeviceName
	}
	accountLabel, accountValue := i18n.T("Status"), i18n.T("Linked")
	if deviceName != "" {
		accountLabel, accountValue = i18n.T("Linked as"), deviceName
	}
	accountDesc := i18n.T("This device is linked to Zaparoo Online")
	accountDetail := i18n.T("This device is linked to Zaparoo Online.")
	if serverHost != "" {
		accountDesc = i18n.Tf("This device is linked to %s", serverHost)
		accountDetail = i18n.Tf("This device is linked to %s.", serverHost)
	}
	if deviceName != "" {
		accountDetail += "\n\n" + i18n.Tf("Device name: %s", deviceName)
	}
	if since := formatLinkedSince(online.LinkedAt); since != "" {
		accountDetail += "\n" + i18n.Tf("Linked since: %s", since)
	}
	menu.AddValueAction(accountLabel, accountDesc, func() string { return accountValue }, func() {
		ShowInfoModal(pages, app, "Zaparoo Online", accountDetail, refocus)
	})

	var warpValue, warpDetail string
	switch warpFromOnline(online) {
	case warpAvailable:
		warpValue = i18n.T("Active")
		warpDetail = i18n.T("Your Zaparoo Warp subscription is active.\n\nCloud backup and other premium features are enabled.") //nolint:revive // a msgid must be a single literal
	case warpUnavailable:
		warpValue = i18n.T("Not active")
		warpDetail = i18n.T("Cloud backup uploads require an active\nZaparoo Warp subscription.\n\nExisting cloud backups can still be restored.") //nolint:revive // a msgid must be a single literal
	default:
		warpValue = i18n.T("Checking...")
		warpDetail = i18n.T("Warp subscription status is being checked.\n\nIt refreshes automatically in the background.") //nolint:revive // a msgid must be a single literal
	}
	menu.AddValueAction("Warp", i18n.T("Premium subscription powering cloud features"),
		func() string { return warpValue }, func() {
			ShowInfoModal(pages, app, "Zaparoo Warp", warpDetail, refocus)
		})
}

// addOnlineUnlinkItem adds the Unlink account action and its confirmation.
func addOnlineUnlinkItem(
	svc SettingsService,
	pages *tview.Pages,
	app *tview.Application,
	menu *SettingsList,
	rebuild func(),
	refocus func(),
) {
	menu.AddNavAction(i18n.T("Unlink account"), i18n.T("Remove this device's Zaparoo Online credentials"), func() {
		ShowConfirmModal(pages, app,
			i18n.T("Unlink from Zaparoo Online?\n\nThis turns off remote control, play history\nsync, library sync and cloud backup on this device.\nTurn them back on after linking again."), //nolint:revive // a msgid must be a single literal
			func() {
				ctx, cancel := tuiContext()
				err := svc.Unlink(ctx)
				cancel()
				if err != nil {
					log.Warn().Err(err).Msg("error unlinking from Zaparoo Online")
					ShowErrorModal(pages, app, i18n.T("Failed to unlink"), refocus)
					return
				}
				ShowInfoModal(pages, app, i18n.T("Unlinked"),
					i18n.T("This device's Zaparoo Online\ncredentials were removed."), rebuild)
			},
			refocus,
		)
	})
}

// remoteStatusValue renders the poller's last observation as the short
// value shown on the Remote status menu line.
func remoteStatusValue(activity *models.RemoteActivityResponse) string {
	if activity == nil {
		return i18n.T("Unknown")
	}
	switch activity.Status.State {
	case state.RemoteStateDisabled:
		return i18n.T("Off")
	case state.RemoteStateUnlinked:
		return i18n.T("Not linked")
	case state.RemoteStateConnecting:
		return i18n.T("Connecting")
	case state.RemoteStateWaiting:
		return i18n.T("Waiting for commands")
	case state.RemoteStateNotRemoteDevice:
		return i18n.T("Not the remote device")
	case state.RemoteStateUnavailable:
		return i18n.T("Not available")
	case state.RemoteStateCredentialRejected:
		return i18n.T("Link rejected")
	case state.RemoteStateError:
		return i18n.T("Server unreachable")
	default:
		return i18n.T("Unknown")
	}
}

// remoteStatusDetail renders the explanation shown when the Remote status
// line is selected: what the state means and what, if anything, to do.
func remoteStatusDetail(activity *models.RemoteActivityResponse) string {
	if activity == nil {
		return i18n.T("The remote control status could not be loaded.")
	}
	var detail string
	switch activity.Status.State {
	case state.RemoteStateDisabled:
		detail = i18n.T("Remote control is switched off on this device.")
	case state.RemoteStateUnlinked:
		detail = i18n.T("Link this device to a Zaparoo Online account\nto use remote control.")
	case state.RemoteStateConnecting:
		detail = i18n.T("Connecting to Zaparoo Online.")
	case state.RemoteStateWaiting:
		detail = i18n.T("Zaparoo Online can send commands to this device.")
	case state.RemoteStateNotRemoteDevice:
		detail = i18n.T("Only one device per account can use remote control\nwithout Zaparoo Warp.\n\nChoose this device for remote access on Zaparoo Online.\nIt can take a few minutes to connect afterwards.") //nolint:revive // a msgid must be a single literal
	case state.RemoteStateUnavailable:
		detail = i18n.T("Zaparoo Online reports remote control as unavailable.\nTry again later.")
	case state.RemoteStateCredentialRejected:
		detail = i18n.T("Zaparoo Online rejected this device's credentials.\nUnlink the account and link it again.")
	case state.RemoteStateError:
		detail = i18n.T("Zaparoo Online could not be reached.\nCheck the network connection; the device retries on its own.") //nolint:revive // a msgid must be a single literal
	default:
		detail = i18n.T("Remote control has not reported a status yet.")
	}
	if activity.Status.LastErrorCode != "" {
		detail += "\n\n" + i18n.Tf("Last error: %s", activity.Status.LastErrorCode)
	}
	if activity.Status.LastContactAt != "" {
		detail += "\n" + i18n.Tf("Last contact: %s", formatRemoteActivityTime(activity.Status.LastContactAt))
	}
	return detail
}

// formatLinkedSince renders a stored link timestamp as a short date, or ""
// when missing or unparseable.
func formatLinkedSince(linkedAt *string) string {
	if linkedAt == nil || *linkedAt == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339Nano, *linkedAt)
	if err != nil {
		return ""
	}
	return parsed.UTC().Format("2 Jan 2006")
}
