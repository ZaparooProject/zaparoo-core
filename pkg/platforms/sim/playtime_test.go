//go:build linux && !android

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

package sim_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	simreader "github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/sim"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/harness"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// playtimeRig drives one sim instance through playtime scenarios: cards are
// tapped on the first reader and outcomes read from API notifications.
type playtimeRig struct {
	t      *testing.T
	ctx    context.Context
	in     *harness.Instance
	dev    *simreader.Device
	cursor int
}

func newPlaytimeRig(t *testing.T) *playtimeRig {
	t.Helper()
	in := harness.New(t, &harness.Options{Readers: []string{"sim0"}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	dev, err := in.Reader("")
	require.NoError(t, err)
	return &playtimeRig{t: t, ctx: ctx, in: in, dev: dev}
}

func (r *playtimeRig) call(method string, params any) {
	r.t.Helper()
	_, err := r.in.API.Call(r.ctx, method, params)
	require.NoError(r.t, err, method)
}

func (r *playtimeRig) rom(rel string) string {
	r.t.Helper()
	path := filepath.Join(r.in.Layout.ROMs, rel)
	require.NoError(r.t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(r.t, os.WriteFile(path, nil, 0o600))
	return path
}

// tap scans a card and leaves it on the reader. The notification cursor is
// moved to the tap so waits see only what it caused.
func (r *playtimeRig) tap(uid, text string) {
	r.t.Helper()
	r.cursor = r.in.Events.Len()
	_, err := r.dev.Tap(&simreader.Tag{UID: uid, Text: text}, 0)
	require.NoError(r.t, err)
}

func (r *playtimeRig) remove() {
	r.t.Helper()
	require.NoError(r.t, r.dev.RemoveTag())
}

func (r *playtimeRig) wait(method string, matches ...string) {
	r.t.Helper()
	_, _, err := r.in.Events.Wait(r.ctx, r.cursor, method, matches...)
	if err != nil {
		for _, n := range r.in.Events.All(r.cursor) {
			r.t.Logf("seen: %s %s", n.Method, n.Params)
		}
	}
	require.NoError(r.t, err)
}

// played waits until play history's newest row is path. A launch is
// counted from play history, which is written after media.started, so a
// launch check that follows has to wait for it.
func (r *playtimeRig) played(path string) {
	r.t.Helper()
	for {
		var history models.MediaHistoryResponse
		err := r.in.API.CallInto(r.ctx, models.MethodMediaHistory, map[string]any{"limit": 1}, &history)
		if err == nil && len(history.Entries) > 0 && history.Entries[0].MediaPath == path {
			return
		}
		select {
		case <-r.ctx.Done():
			r.t.Fatalf("play history never showed %s (last error: %v)", path, err)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// launch taps a game, waits for it to start and reach play history, then
// stops it.
func (r *playtimeRig) launch(uid, path string) {
	r.t.Helper()
	r.tap(uid, path)
	r.wait(models.NotificationStarted)
	r.played(path)
	r.remove()
	r.call(models.MethodStop, nil)
	require.NoError(r.t, r.in.WaitLaunchIdle(r.ctx))
}

// refused taps a game and waits for the limit to turn it away.
func (r *playtimeRig) refused(uid, path, reason string) {
	r.t.Helper()
	r.tap(uid, path)
	r.wait(models.NotificationPlaytimeLimitReached, "reason="+reason)
	r.wait(models.NotificationRunFailed, "category="+models.ErrorCategoryPlaytimeLimit)
	r.remove()
}

func (r *playtimeRig) cardText() string {
	r.t.Helper()
	present := r.dev.Status().Present
	require.NotNil(r.t, present)
	return present.Text
}

// The issue this work came from: a daily limit used as a bank, filled by
// extension cards that pay with a credit. The extension has to raise the
// daily limit, the card has to pay once, and a refused extension must not
// cost a credit.
func TestPlaytime_PaidExtensionCards(t *testing.T) {
	r := newPlaytimeRig(t)
	var parent models.ProfileResponse
	require.NoError(t, r.in.API.CallInto(r.ctx, models.MethodProfilesNew,
		map[string]any{"name": "Parent", "pin": "1234"}, &parent))
	require.NotEmpty(t, parent.SwitchID)
	game := r.rom("snes/Alpha.sfc")

	r.call(models.MethodPlaytimeLimitsUpdate, map[string]any{"enabled": true, "daily": "1s"})
	r.refused("01", game, models.PlaytimeLimitReasonDaily)

	card := "**playtime.extend:15m?profile=" + parent.SwitchID + "&credits||$credits="
	r.tap("04aa", card+"2")
	r.wait(models.NotificationPlaytimeExtended, "dailyExtension=15m0s")
	assert.Contains(t, r.cardText(), "$credits=1", "the card pays one credit")
	r.remove()

	// A second paid tap straight after is a second grant, not a repeat of
	// the first: it paid for one.
	r.tap("04aa", card+"1")
	r.wait(models.NotificationPlaytimeExtended, "dailyExtension=30m0s")
	assert.Contains(t, r.cardText(), "$credits=0")
	r.remove()

	r.launch("01", game)

	// A bank capped below what the card adds refuses the whole extension.
	r.call(models.MethodPlaytimeLimitsUpdate, map[string]any{"bank": true, "bankMax": "10m"})
	r.tap("04bb", card+"2")
	r.wait(models.NotificationRunFailed)
	assert.Contains(t, r.cardText(), "$credits=2", "a refused extension keeps its credit")
	r.remove()
}

func TestPlaytime_LaunchLimit(t *testing.T) {
	r := newPlaytimeRig(t)
	var parent models.ProfileResponse
	require.NoError(t, r.in.API.CallInto(r.ctx, models.MethodProfilesNew,
		map[string]any{"name": "Parent", "pin": "1234"}, &parent))
	alpha := r.rom("snes/Alpha.sfc")
	beta := r.rom("snes/Beta.sfc")

	r.call(models.MethodPlaytimeLimitsUpdate, map[string]any{"enabled": true, "launches": 1})
	r.launch("01", alpha)
	r.refused("02", beta, models.PlaytimeLimitReasonLaunches)

	r.tap("04ab", "**playtime.extend?launches=1&profile="+parent.SwitchID)
	r.wait(models.NotificationPlaytimeExtended, "launches=1")
	r.remove()

	r.launch("02", beta)
	r.refused("01", alpha, models.PlaytimeLimitReasonLaunches)

	var status models.PlaytimeStatusResponse
	require.NoError(t, r.in.API.CallInto(r.ctx, models.MethodPlaytime, nil, &status))
	require.NotNil(t, status.LaunchesToday)
	assert.Equal(t, 2, *status.LaunchesToday)
	require.NotNil(t, status.LaunchesRemaining)
	assert.Equal(t, 0, *status.LaunchesRemaining)
}

func TestPlaytime_TimeBank(t *testing.T) {
	r := newPlaytimeRig(t)
	var parent models.ProfileResponse
	require.NoError(t, r.in.API.CallInto(r.ctx, models.MethodProfilesNew,
		map[string]any{"name": "Parent", "pin": "1234"}, &parent))
	game := r.rom("snes/Alpha.sfc")

	r.call(models.MethodPlaytimeLimitsUpdate, map[string]any{"enabled": true, "bank": true})
	r.call(models.MethodPlaytimeBankSet, map[string]any{"balance": "0s"})
	r.refused("01", game, models.PlaytimeLimitReasonBank)

	r.tap("04ac", "**playtime.extend:15m?profile="+parent.SwitchID)
	r.wait(models.NotificationPlaytimeExtended, "bankBalance=15m0s")
	r.remove()

	var status models.PlaytimeStatusResponse
	require.NoError(t, r.in.API.CallInto(r.ctx, models.MethodPlaytime, nil, &status))
	require.NotNil(t, status.BankBalance)
	assert.Equal(t, "15m0s", *status.BankBalance)

	r.launch("01", game)
}

// A playlist item is not a scanned token, so it used to start without the
// launch check a scan gets. Moving to the next item past the launch limit is
// refused before the item starts.
func TestPlaytime_LaunchLimitCoversPlaylists(t *testing.T) {
	r := newPlaytimeRig(t)
	r.rom("snes/Alpha.sfc")
	r.rom("snes/Beta.sfc")

	r.call(models.MethodPlaytimeLimitsUpdate, map[string]any{"enabled": true, "launches": 1})
	r.tap("04bb", "**playlist.play:"+filepath.Join(r.in.Layout.ROMs, "snes"))
	r.wait(models.NotificationStarted, "mediaName=Alpha")
	r.played(filepath.Join(r.in.Layout.ROMs, "snes", "Alpha.sfc"))
	r.remove()
	require.NoError(t, r.in.WaitLaunchIdle(r.ctx))

	r.cursor = r.in.Events.Len()
	r.call(models.MethodRun, map[string]any{"text": "**playlist.next"})
	r.wait(models.NotificationPlaytimeLimitReached, "reason="+models.PlaytimeLimitReasonLaunches)
	for _, n := range r.in.Events.All(r.cursor) {
		assert.NotEqual(t, models.NotificationStarted, n.Method, "the next item must not start: %s", n.Params)
	}
}
