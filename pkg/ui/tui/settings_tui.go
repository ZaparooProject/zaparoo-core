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
	"os"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/consolefont"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/rivo/tview"
	"github.com/rs/zerolog/log"
)

// buildTUISettingsMenu creates the TUI settings menu with theme, language and
// input settings.
func buildTUISettingsMenu(
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
	rebuildPrevious func(),
) {
	currentThemeName := CurrentTheme().Name
	themeIndex := 0
	for i, name := range ThemeNames {
		if name == currentThemeName {
			themeIndex = i
			break
		}
	}

	// Create page frame
	frame := NewPageFrame(app).
		SetTitle(i18n.T("Settings"), i18n.T("TUI"))

	goBack := func() {
		if rebuildPrevious != nil {
			rebuildPrevious()
		} else {
			pages.SwitchToPage(PageSettingsMain)
		}
	}
	frame.SetOnEscape(goBack)

	// Create button bar
	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	// Create settings list (without AddBack since we have ButtonBar)
	menu := NewSettingsList(pages, PageSettingsMain)
	if rebuildPrevious != nil {
		menu.SetRebuildPrevious(rebuildPrevious)
	}

	// Enable dynamic help mode
	menu.SetDynamicHelpMode(true).
		SetHelpCallback(func(desc string) {
			frame.SetHelpText(desc)
		})

	themeIdx := menu.GetItemCount()

	applyTheme := func() {
		applyAndSaveTheme(ThemeNames[themeIndex], pages, app, pl, rebuildPrevious)
	}

	menu.AddCycle(i18n.T("Theme"), i18n.T("Visual theme for the TUI"), themeDisplayNames(), &themeIndex,
		func(_ string, _ int) {
			applyTheme()
		})

	languageIdx := menu.GetItemCount()
	languages := i18n.DrawableOptions(screenGlyphs())
	languageIndex := languageOptionIndex(languages, i18n.Language())
	applyLanguage := func() {
		applyAndSaveLanguage(languages[languageIndex].Tag, pages, app, pl, rebuildPrevious)
	}
	menu.AddCycle(languageLabel(), i18n.T("Language of the TUI"), languageDisplayNames(languages), &languageIndex,
		func(_ string, _ int) {
			applyLanguage()
		})

	mouseEnabled := config.GetTUIConfig().Mouse
	menu.AddToggle(i18n.T("Mouse support"), i18n.T("Enable mouse input in TUI"), &mouseEnabled, func(value bool) {
		app.EnableMouse(value)
		tuiCfg := config.GetTUIConfig()
		tuiCfg.Mouse = value
		config.SetTUIConfig(tuiCfg)
		go func() {
			if err := config.SaveTUIConfig(helpers.ConfigDir(pl)); err != nil {
				log.Error().Err(err).Msg("failed to save TUI config")
			}
		}()
	})

	crtModeEnabled := config.GetTUIConfig().CRTMode
	crtModeDesc := i18n.T("Fixed 75x15 window (restart required)")
	menu.AddToggle(i18n.T("CRT mode"), crtModeDesc, &crtModeEnabled, func(value bool) {
		tuiCfg := config.GetTUIConfig()
		tuiCfg.CRTMode = value
		config.SetTUIConfig(tuiCfg)
		go func() {
			if err := config.SaveTUIConfig(helpers.ConfigDir(pl)); err != nil {
				log.Error().Err(err).Msg("failed to save TUI config")
			}
		}()
	})

	oskEnabled := config.GetTUIConfig().OnScreenKeyboard
	oskDesc := i18n.T("Show virtual keyboard on Enter (for controllers)")
	menu.AddToggle(i18n.T("On-screen keyboard"), oskDesc, &oskEnabled, func(value bool) {
		tuiCfg := config.GetTUIConfig()
		tuiCfg.OnScreenKeyboard = value
		config.SetTUIConfig(tuiCfg)
		go func() {
			if err := config.SaveTUIConfig(helpers.ConfigDir(pl)); err != nil {
				log.Error().Err(err).Msg("failed to save TUI config")
			}
		}()
	})

	writeFormatIdx := menu.GetItemCount()
	writeFormatOptions := []string{"ZapScript", i18n.T("File path")}
	writeFormatValues := []string{"zapscript", "path"}
	writeFormatIndex := 0
	currentWriteFormat := config.GetTUIConfig().WriteFormat
	for i, v := range writeFormatValues {
		if v == currentWriteFormat {
			writeFormatIndex = i
			break
		}
	}
	menu.AddCycle(
		i18n.T("Write format"), i18n.T("Format for token writes from search"),
		writeFormatOptions, &writeFormatIndex, func(_ string, _ int) {
			tuiCfg := config.GetTUIConfig()
			tuiCfg.WriteFormat = writeFormatValues[writeFormatIndex]
			config.SetTUIConfig(tuiCfg)
			go func() {
				if err := config.SaveTUIConfig(helpers.ConfigDir(pl)); err != nil {
					log.Error().Err(err).Msg("failed to save TUI config")
				}
			}()
		})

	cycleIndices := map[int]func(delta int){
		themeIdx: func(delta int) {
			themeIndex = (themeIndex + delta + len(ThemeNames)) % len(ThemeNames)
			applyTheme()
		},
		languageIdx: func(delta int) {
			languageIndex = (languageIndex + delta + len(languages)) % len(languages)
			applyLanguage()
		},
		writeFormatIdx: func(delta int) {
			writeFormatIndex = (writeFormatIndex + delta + len(writeFormatValues)) % len(writeFormatValues)
			tuiCfg := config.GetTUIConfig()
			tuiCfg.WriteFormat = writeFormatValues[writeFormatIndex]
			config.SetTUIConfig(tuiCfg)
			go func() {
				if err := config.SaveTUIConfig(helpers.ConfigDir(pl)); err != nil {
					log.Error().Err(err).Msg("failed to save TUI config")
				}
			}()
			menu.refreshAllItems(menu.GetCurrentItem())
		},
	}

	menu.SetupCycleKeys(cycleIndices)

	// Set content and trigger initial help
	frame.SetContent(menu.List)
	menu.TriggerInitialHelp()
	frame.SetupContentToButtonNavigation()

	pages.AddAndSwitchToPage(PageSettingsTUI, frame, true)
}

// themeDisplayNames returns display names for all available themes.
func themeDisplayNames() []string {
	names := make([]string, len(ThemeNames))
	for i, name := range ThemeNames {
		names[i] = AvailableThemes[name].LocalizedName()
	}
	return names
}

// languageLabel names the language setting in the current language and, when
// that is not English, in English too, so it stays findable by someone who
// picked a language they cannot read.
func languageLabel() string {
	label := i18n.T("Language")
	if i18n.Language() != i18n.English {
		label += " (Language)"
	}
	return label
}

// screenGlyphs says which characters the TUI's screen can draw. It is nil,
// meaning unknown, unless the TUI runs on a Linux text console, as it does on
// MiSTer, whose font has no glyphs for Chinese, Japanese or Korean.
var screenGlyphs = sync.OnceValue(func() i18n.CanDraw {
	canDraw, ok := consolefont.Glyphs(os.Stdin)
	if !ok {
		return nil
	}
	return canDraw
})

// languageDisplayNames returns each language's own name.
func languageDisplayNames(options []i18n.Option) []string {
	names := make([]string, len(options))
	for i, option := range options {
		names[i] = option.Name
	}
	return names
}

// languageOptionIndex returns the index in options of the language tag, or
// English's index when the tag is not in options.
func languageOptionIndex(options []i18n.Option, tag string) int {
	for i, option := range options {
		if option.Tag == tag {
			return i
		}
	}
	return 0
}

// languageConfigValue returns the TUI config value stored for a language
// tag. English is the default and is stored empty.
func languageConfigValue(tag string) string {
	if tag == i18n.English {
		return ""
	}
	return tag
}

// pagesToClearOnThemeChange lists pages to remove when theme changes.
// Add new Page... constants here to ensure they rebuild with new theme colors.
var pagesToClearOnThemeChange = []string{
	PageMain,
	PageSettingsMain,
	PageSettingsBasic,
	PageSettingsAdvanced,
	PageSettingsBackup,
	PageSettingsBackupList,
	PageSettingsReaderList,
	PageSettingsReaderEdit,
	PageSettingsIgnoreSystems,
	PageSettingsTagsWrite,
	PageSettingsAudio,
	PageSettingsReaders,
	PageSettingsScanMode,
	PageSettingsAudioMenu,
	PageSettingsReadersMenu,
	PageSettingsTUI,
	PageSettingsAbout,
	PageSettingsCredits,
	PageSettingsCreditsViewer,
	PageSearchMedia,
	PageGenerateDB,
}

func clearPagesForThemeChange(pages *tview.Pages, exceptPage string) {
	for _, pageName := range pagesToClearOnThemeChange {
		if pageName != exceptPage && pages.HasPage(pageName) {
			pages.RemovePage(pageName)
		}
	}
}

func applyAndSaveTheme(
	themeName string,
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
	rebuildPrevious func(),
) {
	tuiCfg := config.GetTUIConfig()
	tuiCfg.Theme = themeName
	config.SetTUIConfig(tuiCfg)
	SetCurrentTheme(themeName)

	rebuildPagesAndSaveTUIConfig(pages, app, pl, rebuildPrevious)
}

func applyAndSaveLanguage(
	tag string,
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
	rebuildPrevious func(),
) {
	tuiCfg := config.GetTUIConfig()
	tuiCfg.Language = languageConfigValue(tag)
	config.SetTUIConfig(tuiCfg)
	i18n.SetLanguage(tag)

	rebuildPagesAndSaveTUIConfig(pages, app, pl, rebuildPrevious)
}

// rebuildPagesAndSaveTUIConfig drops every cached page so each one is drawn
// again with the new theme or language, reopens the TUI settings page, and
// saves the TUI config.
func rebuildPagesAndSaveTUIConfig(
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
	rebuildPrevious func(),
) {
	clearPagesForThemeChange(pages, "")
	buildTUISettingsMenu(pages, app, pl, rebuildPrevious)

	go func() {
		if err := config.SaveTUIConfig(helpers.ConfigDir(pl)); err != nil {
			log.Error().Err(err).Msg("failed to save TUI config")
		}
	}()
}
