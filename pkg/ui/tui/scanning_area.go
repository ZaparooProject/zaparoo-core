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
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"
)

// ScanState represents the current state of the scanning area.
type ScanState int

const (
	ScanStateNoReader ScanState = iota
	ScanStateWaiting
	ScanStateScanned
)

// TokenInfo holds the details of a scanned token.
type TokenInfo struct {
	Time  string
	UID   string
	Value string
}

// ReaderInfo holds the details of connected readers.
type ReaderInfo struct {
	Driver string
	Count  int
}

// ScanningArea is a custom widget that displays NFC scanning status.
type ScanningArea struct {
	*tview.Box
	app        *tview.Application
	tokenInfo  *TokenInfo
	readerInfo ReaderInfo
	state      ScanState
	mu         syncutil.Mutex
}

// NewScanningArea creates a new scanning area widget.
func NewScanningArea(app *tview.Application) *ScanningArea {
	return &ScanningArea{
		Box:   tview.NewBox(),
		app:   app,
		state: ScanStateNoReader,
	}
}

// SetState changes the current state.
func (sa *ScanningArea) SetState(state ScanState) *ScanningArea {
	sa.mu.Lock()
	defer sa.mu.Unlock()
	sa.state = state
	return sa
}

// SetReaderInfo updates the reader info and adjusts state accordingly.
func (sa *ScanningArea) SetReaderInfo(count int, driver string) *ScanningArea {
	sa.mu.Lock()
	sa.readerInfo = ReaderInfo{Count: count, Driver: driver}
	currentState := sa.state
	sa.mu.Unlock()

	if count == 0 {
		sa.SetState(ScanStateNoReader)
	} else if currentState == ScanStateNoReader {
		sa.SetState(ScanStateWaiting)
	}

	return sa
}

// SetTokenInfo sets the scanned token details and changes to scanned state.
func (sa *ScanningArea) SetTokenInfo(scanTime, uid, value string) *ScanningArea {
	sa.mu.Lock()
	sa.tokenInfo = &TokenInfo{
		Time:  scanTime,
		UID:   uid,
		Value: value,
	}
	sa.mu.Unlock()

	sa.SetState(ScanStateScanned)
	return sa
}

// ClearToken clears token info and returns to waiting state if reader connected.
func (sa *ScanningArea) ClearToken() *ScanningArea {
	sa.mu.Lock()
	sa.tokenInfo = nil
	readerCount := sa.readerInfo.Count
	sa.mu.Unlock()

	if readerCount > 0 {
		sa.SetState(ScanStateWaiting)
	} else {
		sa.SetState(ScanStateNoReader)
	}
	return sa
}

// Draw renders the scanning area based on current state.
func (sa *ScanningArea) Draw(screen tcell.Screen) {
	sa.DrawForSubclass(screen, sa)

	x, y, width, height := sa.GetInnerRect()
	if width <= 0 || height <= 0 {
		return
	}

	sa.mu.Lock()
	state := sa.state
	tokenInfo := sa.tokenInfo
	readerInfo := sa.readerInfo
	sa.mu.Unlock()

	t := CurrentTheme()

	// Draw reader status at top
	readerY := y
	drawReaderStatus(screen, x, readerY, width, readerInfo, t)

	// Footer message at bottom, wrapped because translations can be wider
	// than the panel.
	footerLines := tview.WordWrap(i18n.T("Media won't launch when TUI is open"), width)
	if height >= 2 {
		footerLines = footerLines[:min(len(footerLines), height-1)]
		footerY := y + height - len(footerLines)
		footerStyle := tcell.StyleDefault.
			Foreground(t.SecondaryTextColor).
			Background(t.PrimitiveBackgroundColor)
		for i, line := range footerLines {
			drawCenteredText(screen, x, footerY+i, width, strings.TrimSpace(line), footerStyle)
		}
	} else {
		footerLines = nil
	}

	// Content area (between reader status and footer)
	contentY := y + 2                              // After reader status + blank line
	contentHeight := height - 3 - len(footerLines) // Remove reader status, blank, footer, blank

	switch state {
	case ScanStateNoReader:
		drawNoReader(screen, x, contentY, width, contentHeight, t)
	case ScanStateWaiting:
		drawWaiting(screen, x, contentY, width, contentHeight, t)
	case ScanStateScanned:
		drawScanned(screen, x, contentY, width, contentHeight, tokenInfo, t)
	}
}

// drawReaderStatus renders the reader status at the top with status indicator.
func drawReaderStatus(
	screen tcell.Screen,
	x, y, width int,
	info ReaderInfo,
	t *Theme,
) {
	// Status indicator dot - green when connected, dim when none
	var dotColor tcell.Color
	var status string
	switch info.Count {
	case 0:
		dotColor = t.SecondaryTextColor
		status = i18n.T("No readers")
	case 1:
		dotColor = t.SuccessColor
		status = i18n.Tf("1 reader (%s)", info.Driver)
	default:
		dotColor = t.SuccessColor
		status = i18n.Tn("%d reader", "%d readers", info.Count, info.Count)
	}

	// Truncate if too long (accounting for dot + space)
	status = truncateToWidth(status, width-3)

	dotStyle := tcell.StyleDefault.
		Foreground(dotColor).
		Background(t.PrimitiveBackgroundColor)
	textStyle := tcell.StyleDefault.
		Foreground(t.PrimaryTextColor).
		Background(t.PrimitiveBackgroundColor)

	screen.SetContent(x, y, '*', nil, dotStyle)
	screen.SetContent(x+1, y, ' ', nil, textStyle)

	// Draw status text
	drawRunes(screen, x+2, y, x+width, status, textStyle)
}

// drawNoReader renders the "no reader connected" state.
func drawNoReader(
	screen tcell.Screen,
	x, y, width, height int,
	t *Theme,
) {
	if height < 1 {
		return
	}

	msg := i18n.T("No reader connected")
	centerY := y + height/2
	style := tcell.StyleDefault.
		Foreground(t.SecondaryTextColor).
		Background(t.PrimitiveBackgroundColor)
	drawCenteredText(screen, x, centerY, width, msg, style)
}

// drawWaiting renders the waiting state with a static indicator.
func drawWaiting(
	screen tcell.Screen,
	x, y, width, height int,
	t *Theme,
) {
	if height < 2 {
		return
	}

	// Calculate vertical center for indicator + text
	centerY := y + height/2 - 1

	// Draw static indicator
	drawWaitingIndicator(screen, x, centerY, width, t)

	// Draw instruction text below
	textStyle := tcell.StyleDefault.
		Foreground(t.PrimaryTextColor).
		Background(t.PrimitiveBackgroundColor)
	drawCenteredText(screen, x, centerY+2, width, i18n.T("Place token on reader"), textStyle)
}

// drawWaitingIndicator draws a static wave pattern with diamond center.
func drawWaitingIndicator(screen tcell.Screen, x, y, width int, t *Theme) {
	centerStyle := tcell.StyleDefault.
		Foreground(t.BorderColor).
		Background(t.PrimitiveBackgroundColor).
		Bold(true)
	innerStyle := tcell.StyleDefault.
		Foreground(t.PrimaryTextColor).
		Background(t.PrimitiveBackgroundColor)
	outerStyle := tcell.StyleDefault.
		Foreground(t.SecondaryTextColor).
		Background(t.PrimitiveBackgroundColor)

	type waveChar struct {
		style tcell.Style
		char  rune
	}

	wave := []waveChar{
		{outerStyle, ')'},
		{outerStyle, ')'},
		{innerStyle, ')'},
		{centerStyle, '*'},
		{innerStyle, '('},
		{outerStyle, '('},
		{outerStyle, '('},
	}

	startX := x + (width-len(wave))/2
	if startX < x {
		startX = x
	}

	for i, wc := range wave {
		if startX+i < x+width {
			screen.SetContent(startX+i, y, wc.char, nil, wc.style)
		}
	}
}

// drawScanned renders the scanned token details with minimal accent style.
func drawScanned(
	screen tcell.Screen,
	x, y, width, height int,
	info *TokenInfo,
	t *Theme,
) {
	if info == nil || height < 3 {
		return
	}

	// Labels use LabelColor + bold, values use accent color
	labelStyle := tcell.StyleDefault.
		Foreground(t.LabelColor).
		Background(t.PrimitiveBackgroundColor).
		Bold(true)
	valueStyle := tcell.StyleDefault.
		Foreground(t.BorderColor).
		Background(t.PrimitiveBackgroundColor)

	timeLabel, uidLabel, valueLabel := i18n.T("Time"), i18n.T("UID"), i18n.T("Value")
	// Labels are padded to the widest one plus ": ", which is 7 columns in
	// English ("Value: ").
	labelWidth := 0
	for _, label := range []string{timeLabel, uidLabel, valueLabel} {
		labelWidth = max(labelWidth, textWidth(label)+2)
	}
	// A label wider than a narrow panel is cut at its edge.
	labelWidth = min(labelWidth, width)
	maxValueWidth := width - labelWidth

	// Draw Time
	currentY := y
	drawTokenLine(screen, x, currentY, timeLabel, info.Time, labelWidth, maxValueWidth, labelStyle, valueStyle)
	currentY++

	// Draw UID
	if currentY < y+height {
		drawTokenLine(screen, x, currentY, uidLabel, info.UID, labelWidth, maxValueWidth, labelStyle, valueStyle)
		currentY++
	}

	// Draw Value with word wrapping
	if currentY < y+height {
		drawLabel(screen, x, currentY, valueLabel, labelWidth, labelStyle)
		// Wrap the value text
		wrapped := wrapText(info.Value, maxValueWidth)
		for i, line := range wrapped {
			if currentY+i >= y+height {
				break
			}
			drawValue(screen, x+labelWidth, currentY+i, line, maxValueWidth, valueStyle)
		}
	}
}

// drawTokenLine draws a single label: value line.
func drawTokenLine(
	screen tcell.Screen, x, y int,
	label, value string,
	labelWidth, maxValueWidth int,
	labelStyle, valueStyle tcell.Style,
) {
	drawLabel(screen, x, y, label, labelWidth, labelStyle)
	drawValue(screen, x+labelWidth, y, value, maxValueWidth, valueStyle)
}

// drawLabel draws a right-padded label with colon.
func drawLabel(screen tcell.Screen, x, y int, label string, labelWidth int, style tcell.Style) {
	padded := i18n.Tf("%s:", label)
	for textWidth(padded) < labelWidth {
		padded += " "
	}
	drawRunes(screen, x, y, x+labelWidth, padded, style)
}

// drawValue draws a value, truncating if needed.
func drawValue(screen tcell.Screen, x, y int, value string, maxWidth int, style tcell.Style) {
	drawRunes(screen, x, y, x+maxWidth, truncateToWidth(value, maxWidth), style)
}

// textWidth is how many screen columns text takes: two for wide (CJK)
// characters, none for combining marks, so translated text lines up.
func textWidth(text string) int {
	return uniseg.StringWidth(text)
}

// nextCluster splits the first grapheme cluster (a character and any
// combining marks) off text, with the screen columns it takes. state carries
// the segmenter state between calls and starts at -1.
func nextCluster(text string, state *int) (cluster, rest string, width int) {
	cluster, rest, boundaries, newState := uniseg.StepString(text, *state)
	*state = newState
	return cluster, rest, boundaries >> uniseg.ShiftWidth
}

// truncateToWidth shortens text to fit maxWidth columns, ending it with
// "..." when it is cut. Text is left alone when maxWidth is too small to
// hold anything but the ellipsis.
func truncateToWidth(text string, maxWidth int) string {
	if textWidth(text) <= maxWidth || maxWidth <= 3 {
		return text
	}
	rest, width, state := text, 0, -1
	for rest != "" {
		next := state
		_, after, w := nextCluster(rest, &next)
		if width+w > maxWidth-3 {
			break
		}
		rest, width, state = after, width+w, next
	}
	return text[:len(text)-len(rest)] + "..."
}

// drawRunes draws text from column x, stopping before column maxX. Each
// grapheme cluster takes one cell, with its combining marks kept.
func drawRunes(screen tcell.Screen, x, y, maxX int, text string, style tcell.Style) {
	col, state := x, -1
	for text != "" {
		var cluster string
		var w int
		cluster, text, w = nextCluster(text, &state)
		if w == 0 {
			continue
		}
		if col+w > maxX {
			return
		}
		runes := []rune(cluster)
		screen.SetContent(col, y, runes[0], runes[1:], style)
		col += w
	}
}

// wrapText wraps text to fit within maxWidth columns, breaking on spaces
// when possible and never inside a character.
func wrapText(text string, maxWidth int) []string {
	if maxWidth <= 0 {
		return nil
	}
	if textWidth(text) <= maxWidth {
		return []string{text}
	}

	var lines []string
	for text != "" {
		if textWidth(text) <= maxWidth {
			lines = append(lines, text)
			break
		}

		// Take as many clusters as fit, remembering the last space among
		// them as the preferred break point.
		rest, width, state, lastSpace := text, 0, -1, 0
		for rest != "" {
			next := state
			cluster, after, w := nextCluster(rest, &next)
			if width+w > maxWidth {
				break
			}
			if cluster == " " && len(rest) < len(text) {
				lastSpace = len(text) - len(rest)
			}
			rest, width, state = after, width+w, next
		}
		breakAt := len(text) - len(rest)
		if lastSpace > 0 {
			breakAt = lastSpace
		}
		if breakAt == 0 {
			// One cluster wider than the line still has to go somewhere.
			state := -1
			_, after, _ := nextCluster(text, &state)
			breakAt = len(text) - len(after)
		}

		lines = append(lines, text[:breakAt])
		text = strings.TrimLeft(text[breakAt:], " ")
	}

	return lines
}

// drawCenteredText draws text centered horizontally within the given bounds.
func drawCenteredText(screen tcell.Screen, x, y, width int, text string, style tcell.Style) {
	startX := x + (width-textWidth(text))/2
	if startX < x {
		startX = x
	}
	drawRunes(screen, startX, y, x+width, text, style)
}
