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
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/kiosk"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rs/zerolog/log"
)

const (
	PageSettingsKiosk        = "settings_kiosk"
	PageSettingsKioskContent = "settings_kiosk_content"
	PageSettingsKioskProfile = "settings_kiosk_profile"
	PageSettingsKioskSystems = "settings_kiosk_systems"
)

// kioskLocked reports whether a lock state is an enforcing lock.
func kioskLocked(state *models.KioskResponse) bool {
	return state != nil && state.State == string(kiosk.StateLocked)
}

func kioskActive(state *models.KioskResponse) bool {
	return state != nil && state.State != string(kiosk.StateOff)
}

// kioskWaysAroundText lists, in plain words, what someone at the device can
// still do while it is locked.
func kioskWaysAroundText(seal *models.KioskSeal) string {
	if seal.Sealed {
		return i18n.T("Nothing outside Zaparoo can be opened on this device.")
	}
	ways := make([]string, 0, len(seal.Unsealed))
	for _, reason := range seal.Unsealed {
		switch reason {
		case platforms.KioskUnsealedHostMenus:
			ways = append(ways, i18n.T("Open this device's own menus"))
		case platforms.KioskUnsealedMainLock:
			ways = append(ways, i18n.T("Open the MiSTer menu"))
		case platforms.KioskUnsealedMainControls:
			ways = append(ways, i18n.T("Leave a game with a keyboard or button shortcut"))
		case platforms.KioskUnsealedFrontend:
			ways = append(ways, i18n.T("See the settings in Zaparoo Frontend"))
		case platforms.KioskUnsealedIdleReset:
			ways = append(ways, i18n.T("Leave a game running (idle reset does not work here)"))
		default:
			ways = append(ways, reason)
		}
	}
	return i18n.Tf("While this device is locked, people can still:\n\n%s", strings.Join(ways, "\n"))
}

func kioskStateText(state *models.KioskResponse) string {
	switch state.State {
	case string(kiosk.StateLocked):
		return i18n.T("Locked")
	case string(kiosk.StateUnlocked):
		if state.UnlockUntil != nil {
			if until, err := time.Parse(time.RFC3339, *state.UnlockUntil); err == nil {
				return i18n.Tf("Unlocked until %s", until.In(time.Now().Location()).Format("15:04"))
			}
		}
		return i18n.T("Unlocked")
	default:
		return i18n.T("Off")
	}
}

// promptKioskUnlock asks for an admin profile's PIN and unlocks with it.
// Core checks the PIN; nothing here decides whether it was right.
func promptKioskUnlock(
	svc SettingsService, pages *tview.Pages, app *tview.Application, onUnlocked, onCancel func(),
) {
	ctx, cancel := tuiContext()
	profiles, err := svc.GetProfiles(ctx)
	cancel()
	if err != nil {
		ShowErrorModal(pages, app, i18n.T("Failed to load profiles"), onCancel)
		return
	}
	admins := make([]models.ProfileResponse, 0, len(profiles.Profiles))
	for i := range profiles.Profiles {
		if profiles.Profiles[i].Role == "admin" {
			admins = append(admins, profiles.Profiles[i])
		}
	}
	if len(admins) == 0 {
		ShowErrorModal(pages, app, i18n.T("No administrator profile exists"), onCancel)
		return
	}

	unlockAs := func(admin *models.ProfileResponse) {
		showProfilePINModal(pages, app, admin.Name, func(pin string) {
			unlockCtx, unlockCancel := tuiContext()
			_, unlockErr := svc.UnlockKiosk(unlockCtx, admin.ProfileID, pin)
			unlockCancel()
			if unlockErr != nil {
				log.Warn().Err(unlockErr).Msg("kiosk unlock refused")
				ShowErrorModal(pages, app, i18n.T("Administrator PIN was not accepted"), onCancel)
				return
			}
			onUnlocked()
		}, onCancel)
	}
	if len(admins) == 1 {
		unlockAs(&admins[0])
		return
	}

	const modalPage = "kiosk_unlock_admin"
	cleanup := func() {
		pages.HidePage(modalPage)
		pages.RemovePage(modalPage)
	}
	menu := NewSettingsList(pages, PageMain)
	menu.SetRebuildPrevious(func() {
		cleanup()
		onCancel()
	})
	menu.SetDynamicHelpMode(true)
	for i := range admins {
		admin := admins[i]
		menu.AddAction(admin.Name, "", func() {
			cleanup()
			unlockAs(&admin)
		})
	}
	menu.List.SetBorder(true).SetTitle(" " + i18n.T("Unlock as") + " ")
	pages.AddPage(modalPage, CenterWidget(40, len(admins)+2, menu.List), true, true)
	app.SetFocus(menu.List)
}

// buildKioskSettingsMenu is the Kiosk page under Settings. It is only
// reachable while the device is not locked, because Settings is not.
func buildKioskSettingsMenu(
	svc SettingsService, pages *tview.Pages, app *tview.Application, rebuildMainPage func(),
) {
	ctx, cancel := tuiContext()
	state, err := svc.GetKiosk(ctx)
	cancel()
	if err != nil {
		ShowErrorModal(pages, app, i18n.T("Failed to load kiosk mode"), func() {
			pages.SwitchToPage(PageSettingsMain)
		})
		return
	}

	frame := NewPageFrame(app).SetTitle(i18n.T("Settings"), i18n.T("Kiosk mode"))
	goBack := func() { pages.SwitchToPage(PageSettingsMain) }
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	menu := NewSettingsList(pages, PageSettingsMain)
	menu.SetDynamicHelpMode(true).
		SetHelpCallback(func(help string) {
			frame.SetHelpText(help)
		})
	rebuild := func() { buildKioskSettingsMenu(svc, pages, app, rebuildMainPage) }
	toMain := func() {
		if rebuildMainPage != nil {
			rebuildMainPage()
			return
		}
		pages.SwitchToPage(PageMain)
	}

	enable := func(preset, summary string) {
		ShowConfirmModal(pages, app, summary, func() {
			enableCtx, enableCancel := tuiContext()
			_, enableErr := svc.EnableKiosk(enableCtx, preset, false)
			enableCancel()
			if enableErr != nil && strings.Contains(enableErr.Error(), kiosk.ErrNothingAllowed.Error()) {
				ShowConfirmModal(pages, app,
					i18n.T("A profile is limited to allowed content, but nothing is allowed for it yet. Nothing will launch on that profile. Lock anyway?"), //nolint:revive // a msgid must be a single literal
					func() {
						retryCtx, retryCancel := tuiContext()
						_, retryErr := svc.EnableKiosk(retryCtx, preset, true)
						retryCancel()
						if retryErr != nil {
							ShowErrorModal(pages, app, kioskEnableError(retryErr), rebuild)
							return
						}
						toMain()
					}, rebuild)
				return
			}
			if enableErr != nil {
				ShowErrorModal(pages, app, kioskEnableError(enableErr), rebuild)
				return
			}
			toMain()
		}, rebuild)
	}

	menu.AddValueAction(i18n.T("State"), i18n.T("The lock's current state"), func() string {
		return kioskStateText(state)
	}, func() {})

	if !kioskActive(state) {
		menu.AddAction(i18n.T("Turn on: Family"),
			i18n.T("Kids play only what you allow, with an administrator PIN to unlock on this device"),
			func() {
				enable(kiosk.PresetFamily,
					i18n.T("Lock this device for family use?\n\nSettings, card writing and profile management will need an administrator PIN. Each profile launches only what you have allowed for it. Apps that are not paired will be disconnected.")) //nolint:revive // a msgid must be a single literal
			})
		menu.AddAction(i18n.T("Turn on: Public"),
			i18n.T("For an unattended device: no unlock on the device, only from a paired administrator app"),
			func() {
				enable(kiosk.PresetPublic,
					i18n.T("Lock this device for public use?\n\nIt can only be unlocked from an app paired as administrator. Apps that are not paired will be disconnected.")) //nolint:revive // a msgid must be a single literal
			})
	} else {
		waysAround := func() string {
			if state.Seal.Sealed {
				return i18n.T("None")
			}
			return strconv.Itoa(len(state.Seal.Unsealed))
		}
		menu.AddValueAction(i18n.T("Ways around the lock"),
			i18n.T("What people can still do on this device while it is locked"), waysAround, func() {
				ShowInfoModal(pages, app, i18n.T("Ways around the lock"), kioskWaysAroundText(&state.Seal), func() {
					app.SetFocus(menu.List)
				})
			})
		menu.AddAction(i18n.T("Lock now"), i18n.T("End the temporary unlock and lock this device again"), func() {
			lockCtx, lockCancel := tuiContext()
			_, lockErr := svc.LockKiosk(lockCtx)
			lockCancel()
			if lockErr != nil {
				ShowErrorModal(pages, app, i18n.T("Failed to lock"), rebuild)
				return
			}
			toMain()
		})
		menu.AddAction(i18n.T("Turn off"), i18n.T("Turn kiosk mode off and remove the lock"), func() {
			ShowConfirmModal(pages, app, i18n.T("Turn kiosk mode off?"), func() {
				offCtx, offCancel := tuiContext()
				_, offErr := svc.DisableKiosk(offCtx)
				offCancel()
				if offErr != nil {
					ShowErrorModal(pages, app, i18n.T("Failed to turn kiosk mode off"), rebuild)
					return
				}
				rebuild()
			}, rebuild)
		})
	}
	menu.AddNavAction(i18n.T("Allowed content"), i18n.T("Choose what each profile may launch while locked"), func() {
		buildKioskContentMenu(svc, pages, app, rebuild)
	})

	frame.SetContent(menu.List)
	menu.TriggerInitialHelp()
	frame.SetupContentToButtonNavigation()
	pages.AddAndSwitchToPage(PageSettingsKiosk, frame, true)
}

func kioskEnableError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, kiosk.ErrNoAdminProfile.Error()):
		return i18n.T("Create an administrator profile first. Its PIN is what unlocks this device.")
	case strings.Contains(msg, kiosk.ErrNoAdminClient.Error()):
		return i18n.T("Pair an app as administrator first. Without one, nothing could unlock this device.")
	default:
		return i18n.T("Failed to turn kiosk mode on")
	}
}

// buildKioskContentMenu lists the profiles a locked device can be left on.
func buildKioskContentMenu(svc SettingsService, pages *tview.Pages, app *tview.Application, goBack func()) {
	ctx, cancel := tuiContext()
	profiles, err := svc.GetProfiles(ctx)
	cancel()
	if err != nil {
		ShowErrorModal(pages, app, i18n.T("Failed to load profiles"), goBack)
		return
	}

	frame := NewPageFrame(app).SetTitle(i18n.T("Settings"), i18n.T("Kiosk mode"), i18n.T("Allowed content"))
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	menu := NewSettingsList(pages, PageSettingsKiosk)
	menu.SetRebuildPrevious(goBack)
	menu.SetDynamicHelpMode(true).
		SetHelpCallback(func(help string) {
			frame.SetHelpText(help)
		})
	rebuild := func() { buildKioskContentMenu(svc, pages, app, goBack) }

	menu.AddNavAction(i18n.T("Shared profile"), i18n.T("What launches when no profile is active"), func() {
		buildKioskProfileContent(svc, pages, app, "", i18n.T("Shared profile"), rebuild)
	})
	for i := range profiles.Profiles {
		profile := profiles.Profiles[i]
		if profile.Role == "admin" {
			// A locked device is never left on an administrator profile.
			continue
		}
		menu.AddNavAction(profile.Name, i18n.Tf("What %s may launch", profile.Name), func() {
			buildKioskProfileContent(svc, pages, app, profile.ProfileID, profile.Name, rebuild)
		})
	}

	frame.SetContent(menu.List)
	menu.TriggerInitialHelp()
	frame.SetupContentToButtonNavigation()
	pages.AddAndSwitchToPage(PageSettingsKioskContent, frame, true)
}

func kioskModeOptions() []string {
	return []string{i18n.T("Device default"), i18n.T("Everything except denied"), i18n.T("Only what is allowed")}
}

func kioskModeIndex(mode string) int {
	switch mode {
	case database.ContentModeAll:
		return 1
	case database.ContentModeAllowed:
		return 2
	default:
		return 0
	}
}

func kioskModeValue(index int) string {
	switch index {
	case 1:
		return database.ContentModeAll
	case 2:
		return database.ContentModeAllowed
	default:
		return ""
	}
}

// allowedSystemIDs returns the systems a rule's allow entries name.
func allowedSystemIDs(entries []models.ContentRuleEntry) []string {
	ids := []string{}
	for i := range entries {
		if entries[i].Effect == database.ContentEffectAllow && entries[i].Kind == database.ContentKindSystem {
			ids = append(ids, entries[i].SystemID)
		}
	}
	return ids
}

// withAllowedSystems replaces a rule's system allow entries and keeps every
// other entry, so entries this page does not edit survive a save.
func withAllowedSystems(entries []models.ContentRuleEntry, systemIDs []string) []models.ContentRuleEntry {
	out := make([]models.ContentRuleEntry, 0, len(entries))
	for i := range entries {
		if entries[i].Effect == database.ContentEffectAllow && entries[i].Kind == database.ContentKindSystem {
			continue
		}
		out = append(out, entries[i])
	}
	for _, id := range systemIDs {
		out = append(out, models.ContentRuleEntry{
			Effect: database.ContentEffectAllow, Kind: database.ContentKindSystem, SystemID: id,
		})
	}
	return out
}

// saveKioskContent applies one edit to a profile's content rule as it is
// stored now, not as it was when the page was drawn. A save replaces the
// whole rule, so editing a copy read earlier would drop any entry another
// client added in the meantime, a deny entry included.
func saveKioskContent(
	svc SettingsService, profileID string, edit func(*models.ProfilesContentResponse),
) (*models.ProfilesContentResponse, error) {
	ctx, cancel := tuiContext()
	defer cancel()
	current, err := svc.GetProfileContent(ctx, profileID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the current rule: %w", err)
	}
	edit(current)
	err = svc.UpdateProfileContent(ctx, &models.ProfilesContentUpdateParams{
		ProfileID: profileID, Mode: current.Mode, Entries: current.Entries,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to save the rule: %w", err)
	}
	return current, nil
}

// buildKioskProfileContent edits one profile's content mode and the systems
// it allows. Deck, single-game and tag entries are kept as they are; they
// are set through the API.
func buildKioskProfileContent(
	svc SettingsService, pages *tview.Pages, app *tview.Application,
	profileID, profileName string, goBack func(),
) {
	ctx, cancel := tuiContext()
	content, err := svc.GetProfileContent(ctx, profileID)
	cancel()
	if err != nil {
		ShowErrorModal(pages, app, i18n.T("Failed to load allowed content"), goBack)
		return
	}

	frame := NewPageFrame(app).SetTitle(i18n.T("Kiosk mode"), i18n.T("Allowed content"), profileName)
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	menu := NewSettingsList(pages, PageSettingsKioskContent)
	menu.SetRebuildPrevious(goBack)
	menu.SetDynamicHelpMode(true).
		SetHelpCallback(func(help string) {
			frame.SetHelpText(help)
		})
	rebuild := func() { buildKioskProfileContent(svc, pages, app, profileID, profileName, goBack) }

	modeIndex := kioskModeIndex(content.Mode)
	menu.AddCycle(i18n.T("Mode"), i18n.T("Whether this profile launches everything or only what is allowed"),
		kioskModeOptions(), &modeIndex, func(_ string, index int) {
			saved, saveErr := saveKioskContent(svc, profileID, func(current *models.ProfilesContentResponse) {
				current.Mode = kioskModeValue(index)
			})
			if saveErr != nil {
				ShowErrorModal(pages, app, i18n.T("Failed to save mode"), rebuild)
				return
			}
			*content = *saved
		})
	menu.AddValueAction(i18n.T("Allowed systems"), i18n.T("Systems this profile may launch from"), func() string {
		count := len(allowedSystemIDs(content.Entries))
		if count == 0 {
			return i18n.T("None")
		}
		return i18n.Tn("%d selected", "%d selected", count, count)
	}, func() {
		buildKioskSystemsPage(svc, pages, app, profileID, profileName, content, rebuild)
	})
	if other := len(content.Entries) - len(allowedSystemIDs(content.Entries)); other > 0 {
		menu.AddValueAction(i18n.T("Other entries"), i18n.T("Deck, single-game and deny entries set through the API"),
			func() string { return strconv.Itoa(other) }, func() {})
	}

	frame.SetContent(menu.List)
	menu.TriggerInitialHelp()
	frame.SetupContentToButtonNavigation()
	pages.AddAndSwitchToPage(PageSettingsKioskProfile, frame, true)
}

func buildKioskSystemsPage(
	svc SettingsService, pages *tview.Pages, app *tview.Application,
	profileID, profileName string, content *models.ProfilesContentResponse, goBack func(),
) {
	ctx, cancel := tuiContext()
	systems, err := svc.GetSystems(ctx)
	cancel()
	if err != nil {
		ShowErrorModal(pages, app, i18n.T("Failed to load systems list"), goBack)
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

	frame := NewPageFrame(app).
		SetTitle(i18n.T("Allowed content"), profileName, i18n.T("Systems")).
		SetHelpText(i18n.T("Select the systems this profile may launch from"))
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app)

	selector := NewSystemSelector(&SystemSelectorConfig{
		Mode:     SystemSelectorMulti,
		Systems:  items,
		Selected: allowedSystemIDs(content.Entries),
	})
	save := func() {
		selected := selector.GetSelected()
		_, saveErr := saveKioskContent(svc, profileID, func(current *models.ProfilesContentResponse) {
			current.Entries = withAllowedSystems(current.Entries, selected)
		})
		if saveErr != nil {
			log.Warn().Err(saveErr).Msg("error saving allowed systems")
			ShowErrorModal(pages, app, i18n.T("Failed to save allowed systems"), func() {
				app.SetFocus(selector)
			})
			return
		}
		goBack()
	}
	buttonBar.AddButtonWithHelp(i18n.T("Done"), i18n.T("Save allowed systems and return"), save).
		AddButtonWithHelp(i18n.T("Back"), i18n.T("Discard changes and return"), goBack).
		SetupNavigation(goBack)
	buttonBar.SetHelpCallback(func(help string) {
		frame.SetHelpText(help)
	})
	frame.SetButtonBar(buttonBar)

	selector.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyTab:
			frame.FocusButtonBar()
			return nil
		case tcell.KeyDown:
			if selector.GetCurrentItem() == selector.GetItemCount()-1 {
				frame.FocusButtonBar()
				return nil
			}
		case tcell.KeyUp:
			if selector.GetCurrentItem() == 0 {
				frame.FocusButtonBar()
				return nil
			}
		default:
		}
		return event
	})
	buttonBar.SetOnUp(func() {
		selector.SetCurrentItem(selector.GetItemCount() - 1)
		app.SetFocus(selector)
	})
	buttonBar.SetOnDown(func() {
		selector.SetCurrentItem(0)
		app.SetFocus(selector)
	})

	frame.SetContent(selector)
	pages.AddAndSwitchToPage(PageSettingsKioskSystems, frame, true)
}
