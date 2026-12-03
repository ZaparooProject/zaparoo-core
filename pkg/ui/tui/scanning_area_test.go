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
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWrapText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		text     string
		expected []string
		maxWidth int
	}{
		{
			name:     "short text fits in one line",
			text:     "hello",
			maxWidth: 10,
			expected: []string{"hello"},
		},
		{
			name:     "exact width",
			text:     "hello",
			maxWidth: 5,
			expected: []string{"hello"},
		},
		{
			name:     "wrap at space",
			text:     "hello world",
			maxWidth: 6,
			expected: []string{"hello", "world"},
		},
		{
			name:     "wrap long text",
			text:     "this is a longer text",
			maxWidth: 10,
			expected: []string{"this is a", "longer", "text"},
		},
		{
			name:     "no spaces - hard break",
			text:     "abcdefghij",
			maxWidth: 5,
			expected: []string{"abcde", "fghij"},
		},
		{
			name:     "empty text",
			text:     "",
			maxWidth: 10,
			expected: []string{""},
		},
		{
			name:     "zero width returns nil",
			text:     "hello",
			maxWidth: 0,
			expected: nil,
		},
		{
			name:     "negative width returns nil",
			text:     "hello",
			maxWidth: -5,
			expected: nil,
		},
		{
			name:     "multiple spaces",
			text:     "hello  world",
			maxWidth: 10,
			expected: []string{"hello ", "world"},
		},
		{
			name:     "wide characters never split",
			text:     "日本語", //nolint:gosmopolitan // wide-character test
			maxWidth: 5,
			expected: []string{"日本", "語"}, //nolint:gosmopolitan // wide-character test
		},
		{
			name:     "wide characters wrap at space",
			text:     "日本 語", //nolint:gosmopolitan // wide-character test
			maxWidth: 4,
			expected: []string{"日本", "語"}, //nolint:gosmopolitan // wide-character test
		},
		{
			name:     "wide character wider than the line",
			text:     "日本", //nolint:gosmopolitan // wide-character test
			maxWidth: 1,
			expected: []string{"日", "本"}, //nolint:gosmopolitan // wide-character test
		},
		{
			name:     "combining mark stays with its letter",
			text:     "Cafe\u0301 au lait",
			maxWidth: 5,
			expected: []string{"Cafe\u0301", "au", "lait"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := wrapText(tt.text, tt.maxWidth)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestTruncateToWidth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		text     string
		expected string
		maxWidth int
	}{
		{name: "fits", text: "hello", maxWidth: 5, expected: "hello"},
		{name: "cut with ellipsis", text: "hello world", maxWidth: 8, expected: "hello..."},
		{name: "too narrow for the ellipsis", text: "hello", maxWidth: 3, expected: "hello"},
		{
			name:     "wide characters counted as two",
			text:     "日本語テキスト", //nolint:gosmopolitan // wide-character test
			maxWidth: 8,
			expected: "日本...", //nolint:gosmopolitan // wide-character test
		},
		{name: "combining mark counted as none", text: "Cafe\u0301", maxWidth: 4, expected: "Cafe\u0301"},
		{name: "combining mark kept when cut", text: "Cafe\u0301 au lait", maxWidth: 7, expected: "Cafe\u0301..."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expected, truncateToWidth(tt.text, tt.maxWidth))
		})
	}
}

func TestDrawRunesKeepsCombiningMarks(t *testing.T) {
	t.Parallel()

	screen := NewTestScreen(t, 10, 1)
	drawRunes(screen, 0, 0, 10, "Cafe\u0301!", tcell.StyleDefault)

	str, _, _ := screen.Get(3, 0)
	assert.Equal(t, "e\u0301", str)
	str, _, _ = screen.Get(4, 0)
	assert.Equal(t, "!", str)
}

func TestDrawRunesStopsBeforeSplittingWideCharacter(t *testing.T) {
	t.Parallel()

	screen := NewTestScreen(t, 10, 1)
	drawRunes(screen, 0, 0, 3, "日本", tcell.StyleDefault) //nolint:gosmopolitan // wide-character test

	str, _, width := screen.Get(0, 0)
	assert.Equal(t, "日", str) //nolint:gosmopolitan // wide-character test
	assert.Equal(t, 2, width)
	str, _, _ = screen.Get(2, 0)
	assert.Equal(t, " ", str)
}

func TestDrawScannedCapsLabelsAtPanelWidth(t *testing.T) {
	t.Parallel()

	screen := NewTestScreen(t, 10, 3)
	info := &TokenInfo{Time: "12:00", UID: "ABCD", Value: "Game"}
	drawScanned(screen, 0, 0, 4, 3, info, CurrentTheme())

	for y := range 3 {
		for x := 4; x < 10; x++ {
			str, _, _ := screen.Get(x, y)
			assert.Equal(t, " ", str, "cell %d,%d is past the panel", x, y)
		}
	}
}

func TestScanningArea_NewScanningArea(t *testing.T) {
	t.Parallel()

	app := tview.NewApplication()
	sa := NewScanningArea(app)

	require.NotNil(t, sa)
	assert.NotNil(t, sa.Box)
	assert.Equal(t, ScanStateNoReader, sa.state)
	assert.Nil(t, sa.tokenInfo)
	assert.Equal(t, 0, sa.readerInfo.Count)
}

func TestScanningArea_SetReaderInfo(t *testing.T) {
	t.Parallel()

	app := tview.NewApplication()
	sa := NewScanningArea(app)

	// Initially no reader
	assert.Equal(t, ScanStateNoReader, sa.state)

	// Set one reader - should transition to waiting
	sa.SetReaderInfo(1, "libnfc")
	assert.Equal(t, ScanStateWaiting, sa.state)
	assert.Equal(t, 1, sa.readerInfo.Count)
	assert.Equal(t, "libnfc", sa.readerInfo.Driver)

	// Set two readers - should stay in waiting
	sa.SetReaderInfo(2, "acr122")
	assert.Equal(t, ScanStateWaiting, sa.state)
	assert.Equal(t, 2, sa.readerInfo.Count)

	// Set zero readers - should transition to no reader
	sa.SetReaderInfo(0, "")
	assert.Equal(t, ScanStateNoReader, sa.state)
}

func TestScanningArea_SetTokenInfo(t *testing.T) {
	t.Parallel()

	app := tview.NewApplication()
	sa := NewScanningArea(app)

	// Start with reader connected
	sa.SetReaderInfo(1, "libnfc")
	assert.Equal(t, ScanStateWaiting, sa.state)

	// Set token - should transition to scanned
	sa.SetTokenInfo("2025-01-01 12:00:00", "ABCD1234", "Super Mario Bros")
	assert.Equal(t, ScanStateScanned, sa.state)
	require.NotNil(t, sa.tokenInfo)
	assert.Equal(t, "2025-01-01 12:00:00", sa.tokenInfo.Time)
	assert.Equal(t, "ABCD1234", sa.tokenInfo.UID)
	assert.Equal(t, "Super Mario Bros", sa.tokenInfo.Value)
}

func TestScanningArea_ClearToken(t *testing.T) {
	t.Parallel()

	app := tview.NewApplication()
	sa := NewScanningArea(app)

	// Setup: reader connected, token scanned
	sa.SetReaderInfo(1, "libnfc")
	sa.SetTokenInfo("2025-01-01 12:00:00", "ABCD1234", "Test Game")
	assert.Equal(t, ScanStateScanned, sa.state)

	// Clear token - should go back to waiting (reader still connected)
	sa.ClearToken()
	assert.Equal(t, ScanStateWaiting, sa.state)
	assert.Nil(t, sa.tokenInfo)

	// Now disconnect reader
	sa.SetReaderInfo(0, "")
	assert.Equal(t, ScanStateNoReader, sa.state)

	// Clear token with no reader - should stay in no reader state
	sa.SetTokenInfo("2025-01-01 12:00:00", "ABCD1234", "Test")
	sa.SetReaderInfo(0, "")
	sa.ClearToken()
	assert.Equal(t, ScanStateNoReader, sa.state)
}

func TestScanningArea_StateTransitions(t *testing.T) {
	t.Parallel()

	app := tview.NewApplication()
	sa := NewScanningArea(app)

	// Initial state
	assert.Equal(t, ScanStateNoReader, sa.state)

	// NoReader -> Waiting (when reader connects)
	sa.SetState(ScanStateWaiting)
	assert.Equal(t, ScanStateWaiting, sa.state)

	// Waiting -> Scanned
	sa.SetState(ScanStateScanned)
	assert.Equal(t, ScanStateScanned, sa.state)

	// Scanned -> Waiting
	sa.SetState(ScanStateWaiting)
	assert.Equal(t, ScanStateWaiting, sa.state)

	// Waiting -> NoReader
	sa.SetState(ScanStateNoReader)
	assert.Equal(t, ScanStateNoReader, sa.state)
}

func TestScanningArea_Concurrent(t *testing.T) {
	t.Parallel()

	app := tview.NewApplication()
	sa := NewScanningArea(app)

	// Run concurrent state updates to verify mutex protection
	done := make(chan struct{})

	go func() {
		defer close(done)
		for range 100 {
			sa.SetReaderInfo(1, "libnfc")
			sa.SetTokenInfo("2025-01-01", "ABCD", "Test")
			sa.ClearToken()
			sa.SetReaderInfo(0, "")
		}
	}()

	// No assertions needed - if there's a race, the -race detector will catch it
	<-done
}

func TestScanningArea_MethodChaining(t *testing.T) {
	t.Parallel()

	app := tview.NewApplication()
	sa := NewScanningArea(app)

	// Verify all methods return *ScanningArea for chaining
	result := sa.SetState(ScanStateWaiting)
	assert.Equal(t, sa, result)

	result = sa.SetReaderInfo(1, "libnfc")
	assert.Equal(t, sa, result)

	result = sa.SetTokenInfo("2025-01-01", "UID", "Value")
	assert.Equal(t, sa, result)

	result = sa.ClearToken()
	assert.Equal(t, sa, result)
}

func TestScanningArea_Draw_Integration(t *testing.T) {
	t.Parallel()

	runner := NewTestAppRunner(t, 80, 25)
	defer runner.Stop()

	app := runner.App()
	sa := NewScanningArea(app)
	sa.SetReaderInfo(1, "libnfc")

	runner.Start(sa)
	runner.Draw()

	// Should show waiting state with reader info
	assert.True(t, runner.ContainsText("1 reader"), "Should show reader count")
	assert.True(t, runner.ContainsText("Place token on reader"), "Should show waiting message")
}

func TestScanningArea_Draw_NoReader_Integration(t *testing.T) {
	t.Parallel()

	runner := NewTestAppRunner(t, 80, 25)
	defer runner.Stop()

	app := runner.App()
	sa := NewScanningArea(app)

	runner.Start(sa)
	runner.Draw()

	// Should show no reader message
	assert.True(t, runner.ContainsText("No readers"), "Should show no readers")
	assert.True(t, runner.ContainsText("No reader connected"), "Should show no reader message")
}

func TestScanningArea_Draw_Scanned_Integration(t *testing.T) {
	t.Parallel()

	runner := NewTestAppRunner(t, 80, 25)
	defer runner.Stop()

	app := runner.App()
	sa := NewScanningArea(app)
	sa.SetReaderInfo(1, "libnfc")
	sa.SetTokenInfo("2025-01-22 10:30:45", "ABCD1234", "Super Mario Bros")

	runner.Start(sa)
	runner.Draw()

	// Should show scanned token info
	assert.True(t, runner.ContainsText("Time"), "Should show Time label")
	assert.True(t, runner.ContainsText("UID"), "Should show UID label")
	assert.True(t, runner.ContainsText("Value"), "Should show Value label")
	assert.True(t, runner.ContainsText("ABCD1234"), "Should show UID value")
	assert.True(t, runner.ContainsText("Super Mario Bros"), "Should show Value content")
}

func TestScanningArea_Draw_MultipleReaders_Integration(t *testing.T) {
	t.Parallel()

	runner := NewTestAppRunner(t, 80, 25)
	defer runner.Stop()

	app := runner.App()
	sa := NewScanningArea(app)
	sa.SetReaderInfo(3, "acr122")

	runner.Start(sa)
	runner.Draw()

	// Should show multiple readers message
	assert.True(t, runner.ContainsText("3 readers"), "Should show plural readers")
}

func TestScanningArea_Draw_WrapsFooter(t *testing.T) {
	t.Parallel()

	runner := NewTestAppRunner(t, 20, 12)
	defer runner.Stop()

	sa := NewScanningArea(runner.App())
	sa.SetReaderInfo(1, "libnfc")

	runner.Start(sa)
	runner.Draw()

	assert.True(t, runner.ContainsText("Media won't launch"), "footer's first line should show")
	assert.True(t, runner.ContainsText("when TUI is open"), "footer should wrap instead of being cut off")
}
