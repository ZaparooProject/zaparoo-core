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

package zapdisplay

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const recentFeatures = "scenes,quiet,settings,assets-raw,stats,recent"

func playedGames(names ...string) []readers.MediaRef {
	games := make([]readers.MediaRef, 0, len(names))
	for _, name := range names {
		games = append(games, readers.MediaRef{SystemID: "SNES", Path: testMedia("SNES", name).Path})
	}
	return games
}

func recentIDs(art []byte, games []readers.MediaRef) []string {
	ids := make([]string, 0, len(games))
	for _, game := range games {
		ids = append(ids, coverAssetID(game.SystemID, game.Path, art))
	}
	return ids
}

func TestPlayingSendsPlayStats(t *testing.T) {
	t.Parallel()

	today := 90 * time.Minute
	source := &stubArtwork{
		err:   readers.ErrNoArtwork,
		stats: &readers.PlayStats{Player: "Ren\u00e9 " + strings.Repeat("x", 40), PlayCount: 37, Today: &today},
	}
	r := NewReader(&config.Instance{})
	r.clock = clockwork.NewFakeClock()
	r.SetArtworkSource(source)

	dev := newFakeDevice()
	media := testMedia("SNES", "Super Metroid")
	require.NoError(t, r.renderPlaying(t.Context(), newRenderSession(dev, "stats"), media, r.clock.Now()))
	commands := dev.commandLog()
	assert.Contains(t, commands, ("PLAYER Rene " + strings.Repeat("x", 40))[:len("PLAYER ")+maxPlayerLen])
	assert.Contains(t, commands, "PLAYED 37")
	assert.Contains(t, commands, "TODAY 5400")

	// Nothing is made up for a player without a profile or a trusted clock.
	source.stats = &readers.PlayStats{PlayCount: 1}
	unknown := newFakeDevice()
	require.NoError(t, r.renderPlaying(t.Context(), newRenderSession(unknown, "stats"), media, r.clock.Now()))
	assert.Equal(t, 1, unknown.countCommands("PLAYED 1"))
	assert.Zero(t, unknown.countCommands("PLAYER "))
	assert.Zero(t, unknown.countCommands("TODAY"))

	older := newFakeDevice()
	require.NoError(t, r.renderPlaying(t.Context(), newRenderSession(older, "meta"), media, r.clock.Now()))
	assert.Zero(t, older.countCommands("PLAYED"), "firmware without the feature is not sent it")
}

func TestPlayingSurvivesMissingPlayStats(t *testing.T) {
	t.Parallel()

	r := NewReader(&config.Instance{})
	r.clock = clockwork.NewFakeClock()
	r.SetArtworkSource(&stubArtwork{err: readers.ErrNoArtwork})
	dev := newFakeDevice()
	media := testMedia("SNES", "Super Metroid")
	require.NoError(t, r.renderPlaying(t.Context(), newRenderSession(dev, "stats"), media, r.clock.Now()))
	assert.Equal(t, 1, dev.countCommands("SHOW"))
}

func TestRecentCoversAreSentOnceOnConnect(t *testing.T) {
	t.Parallel()

	art := solidPNG(t, 300, 200, colorRed())
	games := playedGames("A", "B", "C", "D", "E", "F", "G", "H")
	source := &stubArtwork{contentType: "image/png", data: art, recent: games}
	dev := newFakeDeviceWithFeatures(recentFeatures)
	r, _ := newTestReader(t, dev)
	openTestReader(t, r)
	r.SetArtworkSource(source)

	require.Eventually(t, func() bool { return dev.countCommands("SHOW") == 2 }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, recentIDs(art, games[:maxRecentCovers]), dev.recentCovers(), "newest first, as many as fit")
	assert.Zero(t, dev.committedSize(), "the playing scene's cover is left alone")

	media := testMedia("SNES", "A")
	require.NoError(t, r.OnMediaChange(media))
	waitForSettledScene(t, dev, func(s fakeScene) bool { return s.scene == "playing" })
	require.NoError(t, r.OnMediaChange(nil))
	waitForSettledScene(t, dev, func(s fakeScene) bool { return s.scene == "idle" })
	require.NoError(t, r.Close())
	assert.Equal(t, int32(1), source.recentCalls.Load())
	assert.Equal(t, 1, dev.countCommands("ASSET_USE cover "+dev.recentCovers()[0]),
		"the full cover of a recent game has the same ID")
}

func TestRecentCoversGiveWayToAGame(t *testing.T) {
	t.Parallel()

	art := solidPNG(t, 200, 300, colorRed())
	games := playedGames("A", "B", "C")
	dev := newFakeDeviceWithFeatures(recentFeatures)
	r, _ := newTestReader(t, dev)
	source := &stubArtwork{contentType: "image/png", data: art, recent: games}
	started := false
	source.onArtwork = func(path string) {
		if !started && path == games[1].Path {
			started = true
			assert.NoError(t, r.OnMediaChange(testMedia("SNES", "Z")))
		}
	}
	openTestReader(t, r)
	r.SetArtworkSource(source)

	waitForSettledScene(t, dev, func(s fakeScene) bool { return s.scene == "playing" && s.title == "Z" })
	assert.Empty(t, dev.recentCovers(), "the game is shown first")

	require.NoError(t, r.OnMediaChange(nil))
	require.Eventually(t, func() bool { return len(dev.recentCovers()) == 3 }, 5*time.Second, 5*time.Millisecond)
}

func TestRecentCoversAreNotSentToOlderFirmware(t *testing.T) {
	t.Parallel()

	source := &stubArtwork{
		contentType: "image/png", data: solidPNG(t, 200, 300, colorRed()), recent: playedGames("A"),
	}
	dev := newFakeDeviceWithFeatures("scenes,quiet,settings,assets-raw")
	r, _ := newTestReader(t, dev)
	openTestReader(t, r)
	r.SetArtworkSource(source)
	require.NoError(t, r.OnMediaChange(testMedia("SNES", "A")))
	waitForSettledScene(t, dev, func(s fakeScene) bool { return s.scene == "playing" })
	require.NoError(t, r.Close())
	assert.Zero(t, source.recentCalls.Load())
	assert.Zero(t, dev.countCommands("ASSET_USE recent"))
}

func TestRecentCoversSkipGamesWithoutArtwork(t *testing.T) {
	t.Parallel()

	source := &stubArtwork{err: readers.ErrNoArtwork, recent: playedGames("A", "B")}
	dev := newFakeDeviceWithFeatures(recentFeatures)
	r, _ := newTestReader(t, dev)
	openTestReader(t, r)
	r.SetArtworkSource(source)
	require.Eventually(t, func() bool { return source.calls.Load() == 2 }, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, r.Close())
	assert.Zero(t, dev.countCommands("ASSET_BEGIN"))
	assert.Equal(t, 1, dev.countCommands("SHOW"), "nothing changed, so nothing is redrawn")
}

func TestEncodeRecentCoverFillsTheSlot(t *testing.T) {
	t.Parallel()

	for _, size := range [][2]int{{200, 300}, {400, 300}, {900, 100}, {100, 900}, {10, 10}} {
		cover, err := encodeRecentCover(solidPNG(t, size[0], size[1], colorRed()), "image/png", false)
		require.NoError(t, err, size)
		assert.Len(t, cover.data, recentWidth*recentHeight*2, size)
	}

	_, err := encodeRecentCover([]byte("not an image"), "image/png", false)
	require.Error(t, err)
	_, err = encodeRecentCover(solidPNG(t, 1000, 1, color.White), "image/png", false)
	require.Error(t, err, "a sliver has nothing to crop")

	crop := centerCrop(image.Rect(10, 20, 410, 320), recentWidth, recentHeight)
	assert.Equal(t, image.Rect(87, 20, 333, 320), crop)
}
