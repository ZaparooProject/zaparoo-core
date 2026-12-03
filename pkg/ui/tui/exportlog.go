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
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/rivo/tview"
	"github.com/rs/zerolog/log"
)

// BuildExportLogModal builds the log page. goBack is supplied by the caller
// because this page is reachable from two places: the settings menu during
// normal operation, and the main menu directly when the service is not
// running — where the settings page has never been registered, so a hardcoded
// switch to it would strand the user on a page with no way out.
func BuildExportLogModal(
	pages *tview.Pages,
	app *tview.Application,
	pl platforms.Platform,
	logDestPath string,
	logDestName string,
	goBack func(),
) {
	frame := NewPageFrame(app).
		SetTitle(i18n.T("Export Logs")).
		SetHelpText(i18n.T("View, upload, or copy log files"))

	frame.SetOnEscape(goBack)

	exportPages := tview.NewPages()

	logViewer := tview.NewTextView().
		SetDynamicColors(true).
		SetScrollable(true).
		SetWrap(true).
		SetWordWrap(true)

	loadLogContent := func() {
		logPath := path.Join(pl.Settings().LogDir, config.LogFile)
		content, err := readLastLines(logPath, 50)
		if err != nil {
			logViewer.SetText(i18n.Tf("Error reading log file: %v", err))
		} else {
			formatted := formatLogContent(content)
			logViewer.SetText(formatted)
			logViewer.ScrollToBeginning()
		}
	}
	loadLogContent()

	helpTexts := []string{
		i18n.T("Reload log contents from disk"),
		i18n.T("Upload log file and display URL"),
	}
	if logDestPath != "" {
		helpTexts = append(helpTexts, i18n.Tf("Copy log file to %s", logDestName))
	}
	helpTexts = append(helpTexts, i18n.T("Return to main screen"))

	buttonBar := NewButtonBar(app)

	buttonBar.AddButtonWithHelp(i18n.T("Refresh"), helpTexts[0], func() {
		loadLogContent()
		frame.SetHelpText(i18n.T("Log refreshed"))
	})

	buttonBar.AddButtonWithHelp(i18n.T("Upload"), helpTexts[1], func() {
		outcome := uploadLog(pl, exportPages, app)
		ShowInfoModal(exportPages, app, i18n.T("Upload Log File"), outcome, frame.FocusButtonBar)
	})

	helpIdx := 2
	if logDestPath != "" {
		buttonBar.AddButtonWithHelp(i18n.T("Copy"), helpTexts[helpIdx], func() {
			outcome := copyLogToSd(pl, logDestPath, logDestName)
			ShowInfoModal(exportPages, app, i18n.T("Copy Log File"), outcome, frame.FocusButtonBar)
		})
		helpIdx++
	}

	buttonBar.AddButtonWithHelp(i18n.T("Back"), helpTexts[helpIdx], goBack)
	buttonBar.SetupNavigation(goBack)
	buttonBar.SetHelpCallback(func(help string) {
		frame.SetHelpText(help)
	})

	frame.SetButtonBar(buttonBar)

	// Log viewer is scroll-only, not focusable
	buttonBar.SetOnUp(nil)
	buttonBar.SetOnDown(nil)

	contentFlex := tview.NewFlex().SetDirection(tview.FlexRow)
	contentFlex.AddItem(logViewer, 0, 1, false)

	exportPages.AddPage("main", contentFlex, true, true)
	frame.SetContent(exportPages)

	pages.AddAndSwitchToPage(PageExportLog, frame, true)
	frame.FocusButtonBar()
}

func copyLogToSd(pl platforms.Platform, logDestPath, logDestName string) string {
	// Writes the bundle rather than copying the file, so a crash captured in
	// the stderr file travels with the log the user hands over.
	// No limit: this writes to storage, not the upload service.
	data, err := helpers.ReadLogBundle(pl, 0)
	if err != nil {
		log.Error().Err(err).Msg("error reading log file")
		return i18n.Tf("Unable to copy log file to %s.", logDestName)
	}
	if err := os.WriteFile(logDestPath, data, 0o600); err != nil {
		log.Error().Err(err).Msgf("error copying log file")
		return i18n.Tf("Unable to copy log file to %s.", logDestName)
	}
	return i18n.Tf("Copied %s to %s.", config.LogFile, logDestName)
}

func uploadLog(pl platforms.Platform, pages *tview.Pages, app *tview.Application) string {
	loadingDialog := NewDialog().
		SetText(i18n.T("Uploading log file...")).
		SetTitle(i18n.T("Log upload"))
	pages.AddPage("temp_upload", loadingDialog, true, true)
	app.SetFocus(loadingDialog)
	app.ForceDraw()

	url, err := helpers.UploadLog(pl)
	pages.RemovePage("temp_upload")
	if err != nil {
		log.Error().Err(err).Msg("log upload failed")
		return helpers.DescribeUploadFailure(err)
	}

	return i18n.Tf("Log file URL:\n\n%s", url)
}

// readLastLines reads the last n lines from a file
func readLastLines(filePath string, n int) (string, error) {
	//nolint:gosec // Safe: filePath is from internal platform settings
	content, err := os.ReadFile(filePath)
	if err != nil {
		return "", fmt.Errorf("failed to read log file: %w", err)
	}

	lines := strings.Split(string(content), "\n")

	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	start := 0
	if len(lines) > n {
		start = len(lines) - n
	}

	return strings.Join(lines[start:], "\n"), nil
}

// LogEntry represents a parsed JSON log line
type LogEntry struct {
	Level   string `json:"level"`
	Time    string `json:"time"`
	Message string `json:"message"`
}

// formatLogEntry formats a log entry with colors and shortened timestamp
func formatLogEntry(line string) string {
	var entry LogEntry
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		// Not valid JSON, return raw line
		return line
	}

	t := CurrentTheme()
	levelColors := map[string]string{
		"error": t.ErrorColorName,
		"warn":  t.WarningColorName,
		"info":  t.SuccessColorName,
		"debug": t.SecondaryColor,
	}

	color, exists := levelColors[entry.Level]
	if !exists {
		color = t.TextColorName
	}

	timestamp := entry.Time
	if t, err := time.Parse(time.RFC3339, entry.Time); err == nil {
		timestamp = t.Format("15:04:05")
	}

	levelUpper := strings.ToUpper(entry.Level)
	return fmt.Sprintf("[%s::b]%5s[-:-:-] %s %s",
		color, levelUpper, timestamp, entry.Message)
}

// formatLogContent parses and formats log content, newest first
func formatLogContent(content string) string {
	lines := strings.Split(content, "\n")

	var nonEmpty []string
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			nonEmpty = append(nonEmpty, line)
		}
	}

	for i, j := 0, len(nonEmpty)-1; i < j; i, j = i+1, j-1 {
		nonEmpty[i], nonEmpty[j] = nonEmpty[j], nonEmpty[i]
	}

	formatted := make([]string, 0, len(nonEmpty))
	for _, line := range nonEmpty {
		formatted = append(formatted, formatLogEntry(line))
	}

	return strings.Join(formatted, "\n")
}
