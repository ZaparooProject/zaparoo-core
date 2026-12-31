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
	"strings"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/mgls"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/mistermain"
	"github.com/rs/zerolog/log"
)

// coreLoadWindow is how long after a launch the core it asked for can still
// come up. Main takes several seconds to load a core, longer while the card
// is busy, and an arcade set's ROMs add to that.
const coreLoadWindow = 60 * time.Second

// coreLoadStops remembers a menu request made while a launched core was still
// loading. Main drops commands it receives during a core load, so that
// request never takes effect, and the core comes up running a game Core has
// already reported as stopped.
type coreLoadStops struct {
	menuAt        time.Time // a menu request a launch must wait out
	launchedAt    time.Time
	coreChangedAt time.Time
	stopUntil     time.Time
	settleUntil   time.Time // the next launch waits for the last one's core to settle
	mainStartsBy  time.Time // while set, a launch waits for Main's command interface
	launches      uint64
	stopped       uint64 // the launch coreChanged last found a stop for
	mu            syncutil.Mutex
	retries       sync.WaitGroup
}

// launchSettle is how long a launched core is left to settle before another
// launch is sent. The launch that started it returns at once; only the next
// one waits out what is left.
var launchSettle = 2 * time.Second

// settleAfterLaunch records that a launch finished at now, so the next one
// waits until its core has had launchSettle to settle.
func (c *coreLoadStops) settleAfterLaunch(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.settleUntil = now.Add(launchSettle)
}

// waitSettled waits out what is left of the last launch's settle time, or
// until ctx ends.
func (c *coreLoadStops) waitSettled(ctx context.Context) error {
	wait := c.settleRemaining(time.Now())
	if wait <= 0 {
		return nil
	}
	log.Debug().Dur("wait", wait).Msg("waiting for the last launched core to settle")
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for core to settle: %w", ctx.Err())
	}
}

// settleRemaining is how much of the last launch's settle time is left at
// now.
func (c *coreLoadStops) settleRemaining(now time.Time) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return max(c.settleUntil.Sub(now), 0)
}

// launched records that a launch has begun. It supersedes a stop still
// waiting for a core: the core about to load is the one now wanted.
func (c *coreLoadStops) launched(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.launchedAt = now
	c.launches++
	c.stopUntil = time.Time{}
}

// launchCount identifies the latest launch, so work done for a stop can tell
// that a launch has superseded it.
func (c *coreLoadStops) launchCount() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.launches
}

// stopWhenLoaded records a menu request. It is kept only while a launch's
// core has not come up yet; otherwise the request reached a running core. The
// function it returns takes the stop back if the request then fails, leaving an
// earlier stop, a newer launch and a stop already acted on as they are.
func (c *coreLoadStops) stopWhenLoaded(now time.Time) (undo func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.launchedAt.IsZero() || !c.coreChangedAt.Before(c.launchedAt) || !c.stopUntil.IsZero() {
		return func() {}
	}
	until := c.launchedAt.Add(coreLoadWindow)
	if !now.Before(until) {
		return func() {}
	}
	c.stopUntil = until
	launch := c.launches
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.launches == launch {
			c.stopUntil = time.Time{}
		}
	}
}

// commandsReadIn is how long until Main reads commands after the last core it
// reported. A menu request sent sooner is dropped.
func (c *coreLoadStops) commandsReadIn(now time.Time) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return max(c.coreChangedAt.Add(mainSettle).Sub(now), 0)
}

// loading reports whether a launch's core may still be coming up: Main has
// reported no core since the launch, and the load window is still open.
func (c *coreLoadStops) loading(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.launchedAt.IsZero() && c.coreChangedAt.Before(c.launchedAt) &&
		now.Before(c.launchedAt.Add(coreLoadWindow))
}

// coreChanged records the core Main reports and says whether it is a core
// that a stop was meant for. The first change after the stop settles it either
// way: the menu means the stop took effect.
func (c *coreLoadStops) coreChanged(core string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.coreChangedAt = now
	until := c.stopUntil
	c.stopUntil = time.Time{}
	if until.IsZero() || core == misterconfig.MenuCore {
		return false
	}
	if !now.Before(until) {
		return false
	}
	c.stopped = c.launches
	return true
}

// stoppedLaunch identifies the launch coreChanged last found a stop for, which
// a launch begun since does not change.
func (c *coreLoadStops) stoppedLaunch() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopped
}

// coreReloaded is coreChanged for a core whose name Main wrote again, which is
// all that shows when a launch loads the core already running. A name written
// before the launch is the outgoing core's, and the menu settles nothing: a
// launch from it may still be loading.
func (c *coreLoadStops) coreReloaded(core string, written, now time.Time) bool {
	c.mu.Lock()
	came := !c.launchedAt.IsZero() && c.coreChangedAt.Before(c.launchedAt) && !written.Before(c.launchedAt)
	c.mu.Unlock()
	if !came || core == misterconfig.MenuCore {
		return false
	}
	return c.coreChanged(core, now)
}

// requestMenu sends a menu request and records it, so the next launch waits
// for the menu to come up before sending its own load.
// A failed send leaves an earlier request that may still be loading recorded.
func (c *coreLoadStops) requestMenu(send func() error) error {
	at := time.Now()
	c.mu.Lock()
	previous := c.menuAt
	c.menuAt = at
	c.mu.Unlock()
	if err := send(); err != nil {
		c.mu.Lock()
		if c.menuAt.Equal(at) {
			c.menuAt = previous
		}
		c.mu.Unlock()
		return err
	}
	return nil
}

// Main starts a new process for every core it loads, the menu included, and
// only reads its command interface again once that process is up. A load
// sent before then is dropped: a card put straight back after a lift loses
// its game, and a second card tapped while the first one's core loads never
// launches. Main writes CORENAME once the new core is up, even when reloading
// the menu over itself, and a load sent the instant it does is still dropped:
// hardware, 2026-11-28, lost 6 of 6, while 0.1s to 1.2s later all landed.
// The menu is up in about 2.5s on an idle card, but SD load stretches that:
// 12s while a backup ran, over 40s under heavy reads. Any load sent before
// then is lost, so the wait is as long as a core load is allowed to take.
var (
	mainUpTimeout    = coreLoadWindow
	mainSettle       = 300 * time.Millisecond
	mainPollInterval = 50 * time.Millisecond
	mainCoreState    = coreNameWritten
	lastLoadSent     = mgls.LastLoadSent
	mainInterface    = commandInterfaceCreated
)

// noteMainStarting records at service start that Main is not taking commands
// yet, so launches wait for it. Core comes up before Main has finished
// starting on a power-on, and a card already on the reader is scanned in
// between. Main leaves its command interface in place from then on, so a
// Core started later has nothing to wait for.
func (c *coreLoadStops) noteMainStarting(now time.Time) {
	if _, err := mainInterface(); !errors.Is(err, os.ErrNotExist) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mainStartsBy = now.Add(mainUpTimeout)
}

// waitForMainStart holds a launch made while the system is still starting
// until Main has created its command interface, then settled. It gives up
// mainUpTimeout after Core started and leaves the launch to report the
// missing interface. A launch stopped by ctx leaves the wait to the next one.
func (c *coreLoadStops) waitForMainStart(ctx context.Context) error {
	c.mu.Lock()
	deadline := c.mainStartsBy
	c.mu.Unlock()
	if deadline.IsZero() {
		return nil
	}

	start := time.Now()
	for {
		created, err := mainInterface()
		if err == nil {
			// The clock can be set during startup, so the file's time
			// never holds a launch for longer than the settle itself.
			settle := min(time.Until(created.Add(mainSettle)), mainSettle)
			if stopped := sleepUnlessDone(ctx, settle); stopped != nil {
				return stopped
			}
			log.Debug().Dur("waited", time.Since(start)).Msg("Main is taking commands, launching")
			break
		}
		if !time.Now().Before(deadline) {
			log.Warn().Err(err).Msg("Main did not start taking commands, launching anyway")
			break
		}
		if stopped := sleepUnlessDone(ctx, mainPollInterval); stopped != nil {
			return stopped
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.mainStartsBy = time.Time{}
	return nil
}

// sleepUnlessDone waits for d, or returns an error when ctx ends first.
func sleepUnlessDone(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for Main to start: %w", ctx.Err())
	}
}

// commandInterfaceCreated reports when Main's command interface was created
// or last written to.
func commandInterfaceCreated() (time.Time, error) {
	info, err := os.Stat(misterconfig.CmdInterface)
	if err != nil {
		return time.Time{}, fmt.Errorf("stat command interface: %w", err)
	}
	return info.ModTime(), nil
}

// waitForMain holds a launch until Main has started, the last launched core
// has settled and Main has come up after the last menu request or core load Core sent it,
// then settled. It gives up mainUpTimeout after that request. A request sent while it waits, such as
// a retried stop, is waited for too, until mainUpTimeout after the first.
func (c *coreLoadStops) waitForMain() {
	_ = c.waitForMainStart(context.Background())
	_ = c.waitSettled(context.Background())
	var covered, coveredMenu, bound time.Time
	for {
		c.mu.Lock()
		menu := c.menuAt
		c.mu.Unlock()
		requested := menu
		if load := lastLoadSent(); load.After(requested) {
			requested = load
		}
		if requested.IsZero() || !requested.After(covered) {
			break
		}
		if bound.IsZero() {
			bound = requested.Add(mainUpTimeout)
		} else if !time.Now().Before(bound) {
			break
		}
		c.waitForMainSince(requested)
		covered, coveredMenu = requested, menu
	}
	c.mu.Lock()
	if !coveredMenu.IsZero() && c.menuAt.Equal(coveredMenu) {
		c.menuAt = time.Time{}
	}
	c.mu.Unlock()
}

func (*coreLoadStops) waitForMainSince(requested time.Time) {
	deadline := requested.Add(mainUpTimeout)
	waited := false
	for {
		core, written, err := mainCoreState()
		// Any core written since the request means a Main is reading
		// commands again, usually the core asked for but possibly one Main
		// was already loading when it dropped the request.
		if err == nil && core != "" && !written.Before(requested) {
			if wait := time.Until(written.Add(mainSettle)); wait > 0 {
				time.Sleep(wait)
				waited = true
			}
			if waited {
				log.Debug().Str("core", core).Dur("since_request", time.Since(requested)).
					Msg("Main is up after the last request, launching")
			}
			return
		}
		if !time.Now().Before(deadline) {
			if waited {
				log.Warn().Msg("Main did not come up after the last request, launching anyway")
			}
			return
		}
		time.Sleep(mainPollInterval)
		waited = true
	}
}

// coreNameWritten reads the core Main reports and when it last wrote it.
func coreNameWritten() (string, time.Time, error) {
	data, err := os.ReadFile(misterconfig.CoreNameFile)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("read core name: %w", err)
	}
	info, err := os.Stat(misterconfig.CoreNameFile)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("stat core name: %w", err)
	}
	return strings.TrimSpace(string(data)), info.ModTime(), nil
}

// Main ignores commands until it has finished loading a core, and it reports
// the new core name before then, so the menu is asked for until Main shows it.
var (
	coreLoadMenuAttempts = 8
	coreLoadMenuInterval = 1500 * time.Millisecond
	coreLoadCoreName     = mistermain.GetActiveCoreName
	coreLoadSendMenu     = mistermain.LaunchMenu
	// stopCoreName is the core a stop checks for the menu.
	stopCoreName = mistermain.GetActiveCoreName
)

// StopCoreLoadedAfterStop is told by the tracker of each core change. When the
// core is one a stop was meant for, it returns to the menu and reports true, so
// the tracker leaves the game unpublished.
func (p *Platform) StopCoreLoadedAfterStop(core string) bool {
	return p.stopLoadedCore(core, p.coreLoads.coreChanged(core, time.Now()))
}

// StopCoreReloadedAfterStop is StopCoreLoadedAfterStop for a core name written
// again without changing.
func (p *Platform) StopCoreReloadedAfterStop(core string) bool {
	current, written, err := mainCoreState()
	if err != nil || current != core {
		return false
	}
	return p.stopLoadedCore(core, p.coreLoads.coreReloaded(core, written, time.Now()))
}

func (p *Platform) stopLoadedCore(core string, stopped bool) bool {
	if !stopped {
		return false
	}
	log.Info().Str("core", core).Msg("core came up after a stop meant for it, returning to menu")
	launch := p.coreLoads.stoppedLaunch()
	p.coreLoads.retries.Go(func() { p.coreLoads.menuUntilShown(core, launch) })
	return true
}

// menuUntilShown asks Main for the menu until it is showing, giving up when
// another core or a new launch takes over: that is something the user wants.
func (c *coreLoadStops) menuUntilShown(core string, launches uint64) {
	for range coreLoadMenuAttempts {
		time.Sleep(coreLoadMenuInterval)
		if c.launchCount() != launches {
			return
		}
		current := coreLoadCoreName()
		if current == misterconfig.MenuCore || (current != "" && current != core) {
			return
		}
		if err := c.requestMenu(coreLoadSendMenu); err != nil {
			log.Warn().Err(err).Msg("failed to return to menu after a stop")
		}
	}
	log.Warn().Str("core", core).Msg("core a stop was meant for is still running")
}
