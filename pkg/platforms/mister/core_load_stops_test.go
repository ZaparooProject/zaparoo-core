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

package mister

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCoreLoadStops(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 10, 26, 8, 15, 40, 0, time.UTC)
	at := start.Add

	tests := []struct {
		run  func(c *coreLoadStops) bool
		name string
		want bool
	}{
		{
			// Hardware, 2026-10-26 08:15: a stop 3 s into an NES launch was
			// dropped by Main and NES came up 9 s later.
			name: "core that comes up after a stop made during its load is stopped",
			run: func(c *coreLoadStops) bool {
				c.launched(at(0))
				c.stopWhenLoaded(at(3 * time.Second))
				return c.coreChanged("NES", at(9*time.Second))
			},
			want: true,
		},
		{
			name: "menu arriving first means the stop took effect",
			run: func(c *coreLoadStops) bool {
				c.launched(at(0))
				c.stopWhenLoaded(at(3 * time.Second))
				c.coreChanged(misterconfig.MenuCore, at(4*time.Second))
				return c.coreChanged("NES", at(20*time.Second))
			},
			want: false,
		},
		{
			name: "stop of a core that had already loaded is not held",
			run: func(c *coreLoadStops) bool {
				c.launched(at(0))
				c.coreChanged("NES", at(5*time.Second))
				c.stopWhenLoaded(at(10 * time.Second))
				return c.coreChanged("SNES", at(30*time.Second))
			},
			want: false,
		},
		{
			name: "a new launch supersedes the stop",
			run: func(c *coreLoadStops) bool {
				c.launched(at(0))
				c.stopWhenLoaded(at(3 * time.Second))
				c.launched(at(4 * time.Second))
				return c.coreChanged("NES", at(9*time.Second))
			},
			want: false,
		},
		{
			name: "core arriving after the window is the user's",
			run: func(c *coreLoadStops) bool {
				c.launched(at(0))
				c.stopWhenLoaded(at(3 * time.Second))
				return c.coreChanged("NES", at(coreLoadWindow+time.Second))
			},
			want: false,
		},
		{
			name: "stop with no launch is not held",
			run: func(c *coreLoadStops) bool {
				c.stopWhenLoaded(at(0))
				return c.coreChanged("NES", at(time.Second))
			},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var c coreLoadStops
			assert.Equal(t, tt.want, tt.run(&c))
		})
	}
}

// fakeMain stands in for Main's core name and command interface: it ignores
// the first ignored menu requests, as Main does while it finishes loading a
// core, then shows the menu.
type fakeMain struct {
	core    string
	ignored int
	sends   int
	mu      syncutil.Mutex
}

func (m *fakeMain) coreName() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.core
}

func (m *fakeMain) sendMenu() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sends++
	if m.sends > m.ignored {
		m.core = misterconfig.MenuCore
	}
	return nil
}

func withFakeMain(t *testing.T, m *fakeMain) {
	t.Helper()
	attempts, interval := coreLoadMenuAttempts, coreLoadMenuInterval
	name, send := coreLoadCoreName, coreLoadSendMenu
	coreLoadMenuInterval = time.Millisecond
	coreLoadCoreName, coreLoadSendMenu = m.coreName, m.sendMenu
	t.Cleanup(func() {
		coreLoadMenuAttempts, coreLoadMenuInterval = attempts, interval
		coreLoadCoreName, coreLoadSendMenu = name, send
	})
}

// Hardware, 2026-10-26 08:36: a menu request sent as NES came up was ignored
// and NES kept running.
func TestMenuUntilShownRetriesWhileMainIgnoresIt(t *testing.T) {
	m := &fakeMain{core: "NES", ignored: 2}
	withFakeMain(t, m)

	var c coreLoadStops
	c.menuUntilShown("NES", c.launchCount())

	assert.Equal(t, misterconfig.MenuCore, m.coreName())
	assert.Equal(t, 3, m.sends)
}

func TestMenuUntilShownLeavesAnotherCoreAlone(t *testing.T) {
	m := &fakeMain{core: "SNES"}
	withFakeMain(t, m)

	var c coreLoadStops
	c.menuUntilShown("NES", c.launchCount())

	assert.Zero(t, m.sends, "a different core is something the user started")
}

func TestMenuUntilShownStopsForANewLaunch(t *testing.T) {
	m := &fakeMain{core: "NES", ignored: 100}
	withFakeMain(t, m)

	var c coreLoadStops
	launches := c.launchCount()
	c.launched(time.Now())
	c.menuUntilShown("NES", launches)

	assert.Zero(t, m.sends, "the launch supersedes the stop")
}

func TestCoreLoadStopsLoading(t *testing.T) {
	t.Parallel()

	now := time.Now()
	var c coreLoadStops
	assert.False(t, c.loading(now), "nothing launched")
	c.launched(now)
	assert.True(t, c.loading(now.Add(time.Second)))
	assert.False(t, c.loading(now.Add(coreLoadWindow)), "the window closed")
	c.coreChanged("NES", now.Add(2*time.Second))
	assert.False(t, c.loading(now.Add(3*time.Second)), "the core came up")
}

// Loading the core already running changes no core name, so the stop waits for
// the name to be written again.
func TestCoreLoadStopsSameCoreReloaded(t *testing.T) {
	t.Parallel()

	launch := time.Now()
	stop := launch.Add(time.Second)
	up := launch.Add(3 * time.Second)
	tests := []struct {
		written time.Time
		name    string
		core    string
		stopped bool
		want    bool
		loading bool
	}{
		{name: "stopped while loading", core: "SNES", written: up, stopped: true, want: true},
		{name: "not stopped", core: "SNES", written: up},
		{
			name: "written before the launch", core: "SNES", written: launch.Add(-time.Second),
			stopped: true, loading: true,
		},
		{name: "menu", core: misterconfig.MenuCore, written: up, stopped: true, loading: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var c coreLoadStops
			c.coreChanged("SNES", launch.Add(-time.Minute))
			c.launched(launch)
			if tt.stopped {
				c.stopWhenLoaded(stop)
			}
			assert.Equal(t, tt.want, c.coreReloaded(tt.core, tt.written, up))
			assert.Equal(t, tt.loading, c.loading(up))
			if tt.want {
				assert.False(t, c.coreReloaded(tt.core, tt.written, up), "one stop, one return to the menu")
			}
		})
	}
}

// Main drops what it is sent in the moment after it reports a new core, and by
// then the stop is no longer kept for a loading core.
func TestCoreLoadStopsCommandsReadIn(t *testing.T) {
	t.Parallel()

	now := time.Now()
	var c coreLoadStops
	assert.Zero(t, c.commandsReadIn(now), "no core has come up")
	c.coreChanged("SNES", now)
	assert.Equal(t, mainSettle-100*time.Millisecond, c.commandsReadIn(now.Add(100*time.Millisecond)))
	assert.Zero(t, c.commandsReadIn(now.Add(mainSettle)))
}

// A menu request that fails takes back only the stop it recorded.
func TestCoreLoadStopsUndoStop(t *testing.T) {
	t.Parallel()

	now := time.Now()
	later := now.Add(time.Second)
	tests := []struct {
		between func(c *coreLoadStops, undo func())
		name    string
		want    bool
	}{
		{
			name:    "failed stop",
			between: func(_ *coreLoadStops, undo func()) { undo() },
		},
		{
			name: "earlier stop stays",
			between: func(c *coreLoadStops, _ func()) {
				c.stopWhenLoaded(now)()
			},
			want: true,
		},
		{
			name: "stop of a newer launch stays",
			between: func(c *coreLoadStops, undo func()) {
				c.launched(now)
				c.stopWhenLoaded(now)
				undo()
			},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var c coreLoadStops
			c.launched(now)
			tt.between(&c, c.stopWhenLoaded(now))
			assert.Equal(t, tt.want, c.coreChanged("SNES", later))
		})
	}
}

// The core name is unchanged when the launch loads the core already running, so
// the platform goes by when Main wrote it.
func TestStopCoreReloadedAfterStop(t *testing.T) {
	m := &fakeMain{core: "SNES"}
	withFakeMain(t, m)
	name := &fakeCoreName{core: "SNES", written: time.Now().Add(-time.Minute)}
	withFakeCoreName(t, name, time.Second)

	p := NewPlatform()
	p.coreLoads.launched(time.Now())
	p.coreLoads.stopWhenLoaded(time.Now())
	assert.False(t, p.StopCoreReloadedAfterStop("SNES"), "the name is still the outgoing core's")

	name.mu.Lock()
	name.written = time.Now()
	name.mu.Unlock()
	assert.False(t, p.StopCoreReloadedAfterStop("NES"), "the core has changed since")
	require.True(t, p.StopCoreReloadedAfterStop("SNES"))
	p.coreLoads.retries.Wait()
	assert.Equal(t, misterconfig.MenuCore, m.coreName())
}

// A launch that begins as the stopped core comes up must not be taken for the
// one the stop was meant for.
func TestStoppedLaunchIsTheOneTheStopWasFor(t *testing.T) {
	m := &fakeMain{core: "SNES", ignored: 100}
	withFakeMain(t, m)

	now := time.Now()
	var c coreLoadStops
	c.launched(now)
	c.stopWhenLoaded(now)
	require.True(t, c.coreChanged("SNES", now.Add(time.Second)))
	c.launched(now.Add(2 * time.Second))
	c.menuUntilShown("SNES", c.stoppedLaunch())

	assert.Zero(t, m.sends)
}

// fakeCoreName stands in for CORENAME: it reports the old core until it has
// been read upTo times, then the menu written at that moment.
type fakeCoreName struct {
	written time.Time
	core    string
	reads   int
	upTo    int
	mu      syncutil.Mutex
}

func (f *fakeCoreName) state() (string, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.upTo > 0 && f.reads >= f.upTo && f.core != misterconfig.MenuCore {
		f.core = misterconfig.MenuCore
		f.written = time.Now()
	}
	return f.core, f.written, nil
}

func (f *fakeCoreName) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// withFakeCoreName swaps in f for CORENAME and loadAt for the last load
// Core sent. Tests using it must not run in parallel.
func withFakeCoreName(t *testing.T, f *fakeCoreName, timeout time.Duration, loadAt ...time.Time) {
	t.Helper()
	core, show, settle, poll, loads := mainCoreState, mainUpTimeout, mainSettle, mainPollInterval, lastLoadSent
	mainCoreState = f.state
	mainUpTimeout, mainSettle, mainPollInterval = timeout, 20*time.Millisecond, time.Millisecond
	var load time.Time
	if len(loadAt) > 0 {
		load = loadAt[0]
	}
	lastLoadSent = func() time.Time { return load }
	t.Cleanup(func() {
		mainCoreState, mainUpTimeout, mainSettle, mainPollInterval, lastLoadSent = core, show, settle, poll, loads
	})
}

// Hardware, 2026-11-28 11:44: a card lifted and put straight back sent its
// game while Main was bringing up the menu the lift asked for. Main dropped
// it and stayed on the menu.
func TestWaitForMainHoldsALaunchUntilTheMenuIsUp(t *testing.T) {
	f := &fakeCoreName{core: "SNES", written: time.Now().Add(-time.Minute), upTo: 5}
	withFakeCoreName(t, f, 5*time.Second)

	var c coreLoadStops
	require.NoError(t, c.requestMenu(func() error { return nil }))
	c.waitForMain()

	assert.GreaterOrEqual(t, f.readCount(), 5, "launched before the menu was up")
	f.mu.Lock()
	shown := f.written
	f.mu.Unlock()
	assert.GreaterOrEqual(t, time.Since(shown), mainSettle, "launched the instant the menu came up")

	reads := f.readCount()
	c.waitForMain()
	assert.Equal(t, reads, f.readCount(), "a later launch waited again for the same request")
}

// Main rewrites CORENAME when it reloads the menu over itself, so a menu that
// was already showing before the request does not count.
func TestWaitForMainIgnoresAMenuShownBeforeTheRequest(t *testing.T) {
	f := &fakeCoreName{core: misterconfig.MenuCore, written: time.Now().Add(-time.Minute)}
	withFakeCoreName(t, f, 30*time.Millisecond)

	var c coreLoadStops
	require.NoError(t, c.requestMenu(func() error { return nil }))
	start := time.Now()
	c.waitForMain()

	assert.GreaterOrEqual(t, time.Since(start), 25*time.Millisecond, "a stale menu was taken as the new one")
}

func TestWaitForMainWithoutARequestDoesNotWait(t *testing.T) {
	f := &fakeCoreName{core: "SNES"}
	withFakeCoreName(t, f, 5*time.Second)

	var c coreLoadStops
	c.waitForMain()

	assert.Zero(t, f.readCount())
}

func TestWaitForMainAfterAFailedRequestDoesNotWait(t *testing.T) {
	f := &fakeCoreName{core: "SNES"}
	withFakeCoreName(t, f, 5*time.Second)

	var c coreLoadStops
	require.Error(t, c.requestMenu(func() error { return errors.New("no command interface") }))
	c.waitForMain()

	assert.Zero(t, f.readCount())
}

// Hardware, 2026-11-28 16:20: a second card tapped 3s after the first sent
// its game while Main was still loading the first one's core. Main dropped
// it and ran the first game while Core reported the second.
func TestWaitForMainHoldsALaunchUntilTheLastLoadIsUp(t *testing.T) {
	f := &fakeCoreName{core: "SNES", written: time.Now().Add(-time.Minute), upTo: 5}
	withFakeCoreName(t, f, 5*time.Second, time.Now())

	var c coreLoadStops
	c.waitForMain()

	assert.GreaterOrEqual(t, f.readCount(), 5, "launched before the last load was up")
	f.mu.Lock()
	shown := f.written
	f.mu.Unlock()
	assert.GreaterOrEqual(t, time.Since(shown), mainSettle, "launched the instant the core came up")
}

func TestWaitForMainDoesNotWaitForALoadAlreadyUp(t *testing.T) {
	loaded := time.Now().Add(-time.Second)
	f := &fakeCoreName{core: "SNES", written: loaded.Add(500 * time.Millisecond)}
	withFakeCoreName(t, f, 5*time.Second, loaded)

	var c coreLoadStops
	start := time.Now()
	c.waitForMain()

	assert.Equal(t, 1, f.readCount())
	assert.Less(t, time.Since(start), time.Second)
}

// A load that never brought a core up, such as one Main dropped, holds later
// launches only until its load window closes.
func TestWaitForMainGivesUpOnALoadThatNeverCameUp(t *testing.T) {
	f := &fakeCoreName{core: "SNES", written: time.Now().Add(-time.Minute)}
	withFakeCoreName(t, f, 30*time.Millisecond, time.Now().Add(-time.Second))

	var c coreLoadStops
	start := time.Now()
	c.waitForMain()

	assert.Less(t, time.Since(start), time.Second)
	assert.Equal(t, 1, f.readCount())
}

func TestWaitForMainKeepsAnEarlierRequestWhenALaterSendFails(t *testing.T) {
	f := &fakeCoreName{core: "SNES", written: time.Now().Add(-time.Minute), upTo: 3}
	withFakeCoreName(t, f, 5*time.Second)

	var c coreLoadStops
	require.NoError(t, c.requestMenu(func() error { return nil }))
	require.Error(t, c.requestMenu(func() error { return errors.New("no command interface") }))
	c.waitForMain()

	assert.GreaterOrEqual(t, f.readCount(), 3, "launched while the earlier menu request was loading")
}

// A stop retried while a launch waits sends a newer menu request, and the
// launch's load would be dropped while Main brings that menu up.
func TestWaitForMainWaitsForARequestSentDuringTheWait(t *testing.T) {
	f := &fakeCoreName{core: "SNES", written: time.Now().Add(-time.Minute), upTo: 3}
	withFakeCoreName(t, f, 5*time.Second)

	var c coreLoadStops
	retried := false
	mainCoreState = func() (string, time.Time, error) {
		core, written, err := f.state()
		if !retried && core == misterconfig.MenuCore {
			retried = true
			time.Sleep(time.Millisecond)
			require.NoError(t, c.requestMenu(func() error { return nil }))
			f.mu.Lock()
			f.core, f.upTo = "SNES", f.reads+5
			f.mu.Unlock()
		}
		return core, written, err
	}
	require.NoError(t, c.requestMenu(func() error { return nil }))
	c.waitForMain()

	assert.GreaterOrEqual(t, f.readCount(), 8, "launched while the retried menu request was loading")
	c.mu.Lock()
	defer c.mu.Unlock()
	assert.True(t, c.menuAt.IsZero(), "the covered request is still recorded")
}

// A launch returns without waiting for its core to settle; the settle time is
// left for the next launch to wait out.
func TestSettleAfterLaunchLeavesTheRemainderToTheNextLaunch(t *testing.T) {
	t.Parallel()
	var c coreLoadStops
	now := time.Now()

	assert.Zero(t, c.settleRemaining(now), "nothing to wait for before any launch")

	c.settleAfterLaunch(now)
	assert.Equal(t, launchSettle, c.settleRemaining(now))
	assert.Equal(t, launchSettle-500*time.Millisecond, c.settleRemaining(now.Add(500*time.Millisecond)))
	assert.Zero(t, c.settleRemaining(now.Add(launchSettle)))
	assert.Zero(t, c.settleRemaining(now.Add(launchSettle+time.Second)))
}

// The next launch waits out what is left of the last launch's settle time
// before it is sent, and one after that time does not wait at all.
func TestWaitForMainWaitsForTheLastLaunchToSettle(t *testing.T) {
	f := &fakeCoreName{core: "SNES"}
	withFakeCoreName(t, f, 5*time.Second)
	settle := launchSettle
	launchSettle = 150 * time.Millisecond
	t.Cleanup(func() { launchSettle = settle })

	var c coreLoadStops
	c.settleAfterLaunch(time.Now())
	start := time.Now()
	c.waitForMain()
	assert.GreaterOrEqual(t, time.Since(start), 140*time.Millisecond, "launched before the last core settled")

	start = time.Now()
	c.waitForMain()
	assert.Less(t, time.Since(start), 100*time.Millisecond, "waited again once the core had settled")
}

// A launch returns as soon as its load is sent rather than holding the
// caller while the core settles; the next launch is the one that waits.
func TestLaunchMediaReturnsWithoutWaitingForTheCoreToSettle(t *testing.T) {
	withFakeCoreName(t, &fakeCoreName{core: "SNES"}, 5*time.Second)
	game := filepath.Join(t.TempDir(), "Game.sfc")
	require.NoError(t, os.WriteFile(game, nil, 0o600))
	launched := 0
	launcher := &platforms.Launcher{
		ID: "TestLauncher",
		Launch: func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
			launched++
			return nil, nil //nolint:nilnil // a launch with no process to track
		},
	}
	p := &Platform{}

	start := time.Now()
	require.NoError(t, p.LaunchMedia(&config.Instance{}, game, launcher, nil, nil))
	assert.Less(t, time.Since(start), launchSettle/2, "the launch waited for its own core to settle")
	assert.Equal(t, 1, launched)
	assert.Positive(t, p.coreLoads.settleRemaining(time.Now()), "the next launch has the settle time to wait out")
}

// A command that follows a launch in the same script waits out the rest of
// the launched core's settle time before it runs.
func TestWaitForLaunchSettleAfterLaunchMediaWaitsOutTheSettleTime(t *testing.T) {
	withFakeCoreName(t, &fakeCoreName{core: "SNES"}, 5*time.Second)
	game := filepath.Join(t.TempDir(), "Game.sfc")
	require.NoError(t, os.WriteFile(game, nil, 0o600))
	launcher := &platforms.Launcher{
		ID: "TestLauncher",
		Launch: func(*config.Instance, string, *platforms.LaunchOptions) (*os.Process, error) {
			return nil, nil //nolint:nilnil // a launch with no process to track
		},
	}
	p := &Platform{}

	start := time.Now()
	require.NoError(t, p.LaunchMedia(&config.Instance{}, game, launcher, nil, nil))
	launched := time.Since(start)
	require.NoError(t, p.WaitForLaunchSettle(context.Background()))
	waited := time.Since(start)

	assert.Less(t, launched, launchSettle/2, "the launch itself waited")
	assert.GreaterOrEqual(t, waited, launchSettle-50*time.Millisecond, "the next command ran before the core settled")
	assert.Less(t, waited, launchSettle+time.Second)
}

// A second card tapped half a second after the first still waits for the
// first one's core to settle before its launch is sent.
func TestWaitForMainWaitsOutTheRestAfterHalfASecond(t *testing.T) {
	withFakeCoreName(t, &fakeCoreName{core: "SNES"}, 5*time.Second)
	var c coreLoadStops
	c.settleAfterLaunch(time.Now().Add(-500 * time.Millisecond))

	start := time.Now()
	c.waitForMain()
	waited := time.Since(start)

	assert.GreaterOrEqual(t, waited, launchSettle-500*time.Millisecond-50*time.Millisecond)
	assert.Less(t, waited, launchSettle)
}

// Waiting for a core to settle ends with the run that is waiting.
func TestWaitSettledEndsWithItsContext(t *testing.T) {
	t.Parallel()
	var c coreLoadStops
	c.settleAfterLaunch(time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	require.ErrorIs(t, c.waitSettled(ctx), context.Canceled)
	assert.Less(t, time.Since(start), launchSettle/2)
}

// fakeMainInterface stands in for Main's command interface, which is missing
// until it has been looked for upTo times. Zero means it never appears.
type fakeMainInterface struct {
	created time.Time
	looks   int
	upTo    int
}

func (f *fakeMainInterface) stat() (time.Time, error) {
	f.looks++
	if f.upTo == 0 || f.looks < f.upTo {
		return time.Time{}, fmt.Errorf("stat command interface: %w", os.ErrNotExist)
	}
	if f.created.IsZero() {
		f.created = time.Now()
	}
	return f.created, nil
}

// withFakeMainInterface swaps in f for Main's command interface. Tests using
// it must not run in parallel.
func withFakeMainInterface(t *testing.T, f *fakeMainInterface, timeout time.Duration) {
	t.Helper()
	withFakeCoreName(t, &fakeCoreName{core: misterconfig.MenuCore}, timeout)
	stat := mainInterface
	mainInterface = f.stat
	t.Cleanup(func() { mainInterface = stat })
}

// Hardware, 2026-12-31: a card left on the reader through a power-on was
// scanned before Main had created its command interface, so its launch failed
// and was never tried again.
func TestWaitForMainHoldsALaunchUntilMainHasStarted(t *testing.T) {
	f := &fakeMainInterface{upTo: 5}
	withFakeMainInterface(t, f, 5*time.Second)

	var c coreLoadStops
	c.noteMainStarting(time.Now())
	c.waitForMain()

	assert.Equal(t, 5, f.looks, "launched before Main had started")
	assert.GreaterOrEqual(t, time.Since(f.created), mainSettle, "launched the instant Main started")

	c.waitForMain()
	assert.Equal(t, 5, f.looks, "a later launch waited for Main to start again")
}

func TestWaitForMainStartGivesUp(t *testing.T) {
	f := &fakeMainInterface{}
	withFakeMainInterface(t, f, 30*time.Millisecond)

	var c coreLoadStops
	start := time.Now()
	c.noteMainStarting(start)
	c.waitForMain()
	assert.GreaterOrEqual(t, time.Since(start), 30*time.Millisecond)

	looks := f.looks
	c.waitForMain()
	assert.Equal(t, looks, f.looks, "a later launch waited for a Main that never started")
}

func TestWaitForMainStartDoesNotWaitWhenMainWasAlreadyUp(t *testing.T) {
	f := &fakeMainInterface{upTo: 1}
	withFakeMainInterface(t, f, 5*time.Second)

	var c coreLoadStops
	c.noteMainStarting(time.Now())
	c.waitForMain()

	assert.Equal(t, 1, f.looks, "only the check at startup looks for the interface")
}

// The clock is often set during startup, which can leave the interface dated
// in the future.
func TestWaitForMainStartIgnoresAFutureCreationTime(t *testing.T) {
	f := &fakeMainInterface{upTo: 2, created: time.Now().Add(time.Hour)}
	withFakeMainInterface(t, f, 5*time.Second)

	var c coreLoadStops
	start := time.Now()
	c.noteMainStarting(start)
	c.waitForMain()

	assert.Less(t, time.Since(start), 2*time.Second)
}

// A launch replaced while Main starts stops waiting at once and leaves the
// wait to the launch that replaced it.
func TestWaitForMainStartStopsWithItsLaunch(t *testing.T) {
	f := &fakeMainInterface{}
	withFakeMainInterface(t, f, 5*time.Second)

	p := &Platform{}
	p.coreLoads.noteMainStarting(time.Now())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	require.ErrorIs(t, p.WaitForLaunchReady(ctx), context.Canceled)
	assert.Less(t, time.Since(start), time.Second)

	f.upTo = f.looks + 3
	require.NoError(t, p.WaitForLaunchReady(t.Context()))
	assert.Equal(t, f.upTo, f.looks, "the next launch did not wait for Main")
}

// A card's own MiSTer commands stop waiting as its launches do.
func TestMisterLaunchCommandsReplacedWhileMainStarts(t *testing.T) {
	withFakeMainInterface(t, &fakeMainInterface{}, 5*time.Second)
	commands := map[string]func(platforms.Platform, *platforms.CmdEnv) (platforms.CmdResult, error){
		"mister.core": CmdLaunchCore,
		"mister.mgl":  CmdMisterMgl,
	}
	for name, run := range commands {
		t.Run(name, func(t *testing.T) {
			p := &Platform{}
			p.coreLoads.noteMainStarting(time.Now())
			scan, supersede := context.WithCancel(t.Context())
			supersede()

			result, err := run(p, &platforms.CmdEnv{
				Cmd:     gozapscript.Command{Name: name, Args: []string{"_Console/SNES"}},
				ScanCtx: scan,
			})

			require.ErrorIs(t, err, state.ErrLaunchSuperseded)
			assert.False(t, result.MediaChanged)
		})
	}
}

// Main has just created its interface when the launch is replaced.
func TestWaitForMainStartStopsWhileMainSettles(t *testing.T) {
	f := &fakeMainInterface{upTo: 2}
	withFakeMainInterface(t, f, 5*time.Second)
	mainSettle = time.Minute

	var c coreLoadStops
	c.noteMainStarting(time.Now())
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	require.ErrorIs(t, c.waitForMainStart(ctx), context.DeadlineExceeded)
}
