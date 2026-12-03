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
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	testingmocks "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/rivo/tview"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestThemeDisplayNames(t *testing.T) {
	t.Parallel()

	names := themeDisplayNames()

	require.NotEmpty(t, names)
	assert.Len(t, names, len(ThemeNames), "Should have same length as ThemeNames")

	// Verify each name is non-empty
	for i, name := range names {
		assert.NotEmpty(t, name, "Display name at index %d should not be empty", i)
	}

	// Verify display names match the themes
	for i, themeName := range ThemeNames {
		theme, ok := AvailableThemes[themeName]
		require.True(t, ok, "Theme %s should exist", themeName)
		assert.Equal(t, theme.DisplayName, names[i], "Display name should match theme")
	}
}

func TestClearPagesForThemeChange(t *testing.T) {
	t.Parallel()

	pages := tview.NewPages()

	// Add various pages
	pages.AddPage(PageMain, tview.NewTextView(), true, false)
	pages.AddPage(PageSettingsMain, tview.NewTextView(), true, false)
	pages.AddPage(PageSettingsTUI, tview.NewTextView(), true, false)
	pages.AddPage("custom_page", tview.NewTextView(), true, false)

	// Clear pages except PageSettingsTUI
	clearPagesForThemeChange(pages, PageSettingsTUI)

	// PageSettingsTUI should still exist
	assert.True(t, pages.HasPage(PageSettingsTUI), "Excepted page should still exist")

	// Other theme-change pages should be removed
	assert.False(t, pages.HasPage(PageMain), "PageMain should be removed")
	assert.False(t, pages.HasPage(PageSettingsMain), "PageSettingsMain should be removed")

	// Custom page should still exist (not in pagesToClearOnThemeChange)
	assert.True(t, pages.HasPage("custom_page"), "Custom page should still exist")
}

func TestClearPagesForThemeChange_NoExcept(t *testing.T) {
	t.Parallel()

	pages := tview.NewPages()

	// Add pages that should be cleared
	pages.AddPage(PageMain, tview.NewTextView(), true, false)
	pages.AddPage(PageSettingsMain, tview.NewTextView(), true, false)
	pages.AddPage(PageSearchMedia, tview.NewTextView(), true, false)

	// Clear all pages (empty except)
	clearPagesForThemeChange(pages, "")

	// All pages in the list should be removed
	assert.False(t, pages.HasPage(PageMain))
	assert.False(t, pages.HasPage(PageSettingsMain))
	assert.False(t, pages.HasPage(PageSearchMedia))
}

func TestClearPagesForThemeChange_NonExistentPages(t *testing.T) {
	t.Parallel()

	pages := tview.NewPages()

	// Only add one page
	pages.AddPage(PageMain, tview.NewTextView(), true, false)

	// This should not panic when trying to clear pages that don't exist
	clearPagesForThemeChange(pages, "")

	assert.False(t, pages.HasPage(PageMain))
}

func TestPagesToClearOnThemeChange(t *testing.T) {
	t.Parallel()

	// Verify the list contains expected pages
	expectedPages := []string{
		PageMain,
		PageSettingsMain,
		PageSettingsTUI,
		PageSearchMedia,
		PageGenerateDB,
	}

	for _, page := range expectedPages {
		found := false
		for _, p := range pagesToClearOnThemeChange {
			if p == page {
				found = true
				break
			}
		}
		assert.True(t, found, "pagesToClearOnThemeChange should contain %s", page)
	}
}

func TestLanguageDisplayNames(t *testing.T) {
	t.Parallel()

	names := languageDisplayNames(i18n.Options)

	require.Len(t, names, len(i18n.Options))
	assert.Equal(t, "English", names[0])
	for i, option := range i18n.Options {
		assert.Equal(t, option.Name, names[i])
	}
}

func TestLanguageOptionIndex(t *testing.T) {
	t.Parallel()

	for i, option := range i18n.Options {
		assert.Equal(t, i, languageOptionIndex(i18n.Options, option.Tag), "tag %s", option.Tag)
	}
	assert.Equal(t, 0, languageOptionIndex(i18n.Options, "xx-unknown"))
	assert.Equal(t, 0, languageOptionIndex(i18n.Options, ""))

	// A language the screen cannot draw is not offered, so a saved one
	// shows as English.
	latin := i18n.DrawableOptions(func(r rune) bool { return r <= 0xff })
	assert.Equal(t, 0, languageOptionIndex(latin, "ja"))
	assert.NotContains(t, languageDisplayNames(latin), "日本語") //nolint:gosmopolitan // a language's own name
}

func TestLanguageConfigValue(t *testing.T) {
	t.Parallel()

	assert.Empty(t, languageConfigValue(i18n.English), "English is stored as the empty default")
	for _, option := range i18n.Options[1:] {
		assert.Equal(t, option.Tag, languageConfigValue(option.Tag))
	}
}

func TestBuildTUISettingsMenu_RebuildKeepsSelectedRow(t *testing.T) {
	t.Parallel()

	runner := NewTestAppRunner(t, 80, 25)
	defer runner.Stop()

	pages := tview.NewPages()
	runner.Start(pages)
	runner.Draw()

	// Changing the language rebuilds the menu on the language row, the
	// second one.
	runner.QueueUpdateDraw(func() {
		buildTUISettingsMenu(pages, runner.App(), testingmocks.NewMockPlatform(), nil, 1)
	})

	require.True(t, runner.WaitForText("Language of the TUI", uiSettleTimeout),
		"help should describe the selected language row")
	list, ok := runner.App().GetFocus().(*tview.List)
	require.True(t, ok, "the settings list should have focus")
	assert.Equal(t, 1, list.GetCurrentItem())
}

//nolint:paralleltest // changes the package language and the TUI config
func TestBuildTUISettingsMenu_ChangeLanguage(t *testing.T) {
	originalCfg := config.GetTUIConfig()
	t.Cleanup(func() {
		config.SetTUIConfig(originalCfg)
		i18n.SetLanguage(i18n.English)
	})
	config.SetTUIConfig(config.DefaultTUIConfig())
	i18n.SetLanguage(i18n.English)

	configDir := t.TempDir()
	mockPlatform := testingmocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{HostManagedPaths: true, ConfigDir: configDir})

	runner := NewTestAppRunner(t, 80, 25)
	defer runner.Stop()

	pages := tview.NewPages()
	runner.Start(pages)
	runner.Draw()
	runner.QueueUpdateDraw(func() {
		buildTUISettingsMenu(pages, runner.App(), mockPlatform, nil, 1)
	})
	require.True(t, runner.WaitForText("Language of the TUI", uiSettleTimeout))

	// English is first and German second, so the next language is German.
	runner.SimulateArrowRight()

	require.True(t, runner.WaitForText("Sprache der TUI", uiSettleTimeout),
		"the rebuilt page is in German with the language row still selected")
	assert.Equal(t, "de", i18n.Language())
	assert.Equal(t, "de", config.GetTUIConfig().Language)
	assert.Eventually(t, func() bool {
		return config.ReadTUILanguage(configDir) == "de"
	}, uiSettleTimeout, 10*time.Millisecond, "the language is saved to the TUI config file")
}

//nolint:paralleltest // changes the global theme and the TUI config
func TestBuildTUISettingsMenu_EnterCyclesTheme(t *testing.T) {
	originalCfg := config.GetTUIConfig()
	originalTheme := CurrentTheme().Name
	t.Cleanup(func() {
		config.SetTUIConfig(originalCfg)
		SetCurrentTheme(originalTheme)
	})
	config.SetTUIConfig(config.DefaultTUIConfig())
	require.True(t, SetCurrentTheme(ThemeNames[0]))
	next := ThemeNames[1%len(ThemeNames)]

	configDir := t.TempDir()
	mockPlatform := testingmocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{HostManagedPaths: true, ConfigDir: configDir})

	runner := NewTestAppRunner(t, 80, 25)
	defer runner.Stop()

	pages := tview.NewPages()
	runner.Start(pages)
	runner.Draw()
	runner.QueueUpdateDraw(func() {
		buildTUISettingsMenu(pages, runner.App(), mockPlatform, nil, 0)
	})
	require.True(t, runner.WaitForText("Visual theme for the TUI", uiSettleTimeout))

	runner.SimulateEnter()

	assert.Eventually(t, func() bool {
		return CurrentTheme().Name == next && config.GetTUIConfig().Theme == next
	}, uiSettleTimeout, 10*time.Millisecond, "Enter moves to the next theme")
	require.True(t, runner.WaitForText("Visual theme for the TUI", uiSettleTimeout),
		"the rebuilt page keeps the theme row selected")
	assert.Eventually(t, func() bool {
		data, err := os.ReadFile(filepath.Join(configDir, config.TUIFile)) //nolint:gosec // test temp dir
		return err == nil && strings.Contains(string(data), next)
	}, uiSettleTimeout, 10*time.Millisecond, "the theme is saved to the TUI config file")
}
