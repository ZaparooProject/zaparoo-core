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

package gentleman

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

const (
	DefaultPollInterval = 2 * time.Second
	DefaultClosePoll    = 250 * time.Millisecond
	DefaultCloseTimeout = 10 * time.Second
	availabilityTimeout = 3 * time.Second

	sessionPollTimeout = 5 * time.Second
)

var (
	// ErrNoActiveGame is returned by StopGame when Core is not tracking a
	// Gentleman launch.
	ErrNoActiveGame = errors.New("no active Gentleman game")
	// ErrGameRunning is returned when a game did not exit within the wait
	// after Gentleman was asked to close it.
	ErrGameRunning = errors.New("gentleman game did not close")
	// ErrUnknownLauncher is returned when the launch's launcher is not in
	// Gentleman's menu, or its system does not map to a Zaparoo system.
	ErrUnknownLauncher = errors.New("launcher not found in Gentleman")
)

// Deps are the hooks and external boundaries the integration uses. The media
// accessors are closures the platform hands over at call time, so the
// integration reads the current media even when it is built before the
// platform has started.
type Deps struct {
	HTTP                                  HTTPDoer
	Clock                                 clockwork.Clock
	ActiveMedia                           func() *models.ActiveMedia
	SetActiveMedia                        func(*models.ActiveMedia)
	PollInterval, ClosePoll, CloseTimeout time.Duration
}

// launchKey identifies one tracked Gentleman launch. gen guards against a new
// launch reusing an old PID, and pid against the session being replaced.
type launchKey struct {
	path string
	gen  int
	pid  int
}

// Integration launches games through Gentleman's remote API and follows the
// session Gentleman starts for them. It owns ActiveMedia for Gentleman
// launches, as the launcher has an external lifecycle.
type Integration struct {
	// activeClient is the client the active launch was started through, so
	// a stop reaches the server running the game even if server_url changed.
	activeClient *Client
	done         chan struct{}
	deps         Deps
	active       launchKey
	// stopExited is a launch the watcher saw exit while StopGame was
	// closing it, so a stop whose close then fails still reports the exit.
	stopExited launchKey
	wg         sync.WaitGroup
	gen        int
	stopOnce   sync.Once
	mu         syncutil.Mutex
	stopping   bool
	stopped    bool
}

// NewIntegration wires the integration; nil boundaries get real ones.
func NewIntegration(deps *Deps) *Integration {
	if deps.HTTP == nil {
		deps.HTTP = &http.Client{Timeout: launchTimeout, Transport: useragent.Transport(nil)}
	}
	if deps.Clock == nil {
		deps.Clock = clockwork.NewRealClock()
	}
	if deps.PollInterval == 0 {
		deps.PollInterval = DefaultPollInterval
	}
	if deps.ClosePoll == 0 {
		deps.ClosePoll = DefaultClosePoll
	}
	if deps.CloseTimeout == 0 {
		deps.CloseTimeout = DefaultCloseTimeout
	}
	return &Integration{
		deps: *deps,
		done: make(chan struct{}),
	}
}

// Stop ends every watcher. It does not close the game, which keeps running
// after Core stops. Launches after Stop are refused, and one already sending
// its request when Stop begins starts no watcher.
func (i *Integration) Stop() {
	i.mu.Lock()
	i.stopped = true
	i.mu.Unlock()
	i.stopOnce.Do(func() {
		close(i.done)
	})
	i.wg.Wait()
}

// configuredURL returns the configured server_url, or "" when none is set.
func configuredURL(cfg *config.Instance) string {
	if cfg == nil {
		return ""
	}
	return strings.TrimSpace(cfg.LookupLauncherDefaults(LauncherID, nil).ServerURL)
}

// connect returns a verified client for the configured (or default) server.
// The boolean reports whether a server_url was configured, so callers can tell
// an absent Gentleman (no URL, not running) from a configured one that is
// failing.
func (i *Integration) connect(ctx context.Context, cfg *config.Instance) (*Client, bool, error) {
	raw := configuredURL(cfg)
	configured := raw != ""
	if !configured {
		raw = DefaultServerURL
	}
	client, err := NewClient(raw, i.deps.HTTP)
	if err != nil {
		return nil, configured, err
	}
	status, err := client.Status(ctx)
	if err != nil {
		return nil, configured, err
	}
	if err := VerifyStatus(&status); err != nil {
		return nil, configured, err
	}
	return client, configured, nil
}

// resolveLauncher finds the launcher a target names in Gentleman's menu and
// the Zaparoo system it maps to. A launcher that is missing, or whose system
// does not map, is ErrUnknownLauncher.
func resolveLauncher(ctx context.Context, client *Client, target *Target) (LauncherInfo, string, error) {
	launchers, err := client.Launchers(ctx)
	if err != nil {
		return LauncherInfo{}, "", fmt.Errorf("%w: list Gentleman launchers: %w", platforms.ErrLauncherUnavailable, err)
	}
	for _, l := range launchers {
		if !strings.EqualFold(l.Path, target.Launcher) {
			continue
		}
		systemID, ok := MapSystem(l.System)
		if !ok {
			return LauncherInfo{}, "", ErrUnknownLauncher
		}
		return l, systemID, nil
	}
	return LauncherInfo{}, "", ErrUnknownLauncher
}

// Available reports whether a Gentleman server answers at the configured
// address (or the default).
func (i *Integration) Available(cfg *config.Instance) error {
	ctx, cancel := context.WithTimeout(context.Background(), availabilityTimeout)
	defer cancel()
	if _, _, err := i.connect(ctx, cfg); err != nil {
		return fmt.Errorf("gentleman: %w", err)
	}
	return nil
}

// Scan returns the indexable Gentleman media that belong to systemID. An
// unconfigured or absent Gentleman contributes nothing; a configured one that
// fails mid-scan is reported as an unreachable source so the media already
// indexed are kept.
func (i *Integration) Scan(ctx context.Context, cfg *config.Instance, systemID string) ([]platforms.ScanResult, error) {
	client, configured, err := i.connect(ctx, cfg)
	if err != nil {
		if !configured {
			log.Debug().Err(err).Msg("Gentleman not configured or reachable; skipping scan")
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %w", platforms.ErrScannerSourceUnreachable, err)
	}
	launchers, err := client.Launchers(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", platforms.ErrScannerSourceUnreachable, err)
	}
	results, err := ScanResults(systemID, launchers, func(system string) ([]GameEntry, error) {
		return client.GamesBySystem(ctx, system)
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", platforms.ErrScannerSourceUnreachable, err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("scan Gentleman games: %w", ctxErr)
	}
	return results, nil
}

// Preflight rejects a launch that cannot start, before Core stops the media
// that is running: a malformed path, an unreachable server, or a launcher that
// is not in Gentleman's menu or has no Zaparoo system.
func (i *Integration) Preflight(cfg *config.Instance, mediaPath string) error {
	target, err := ParseGamePath(mediaPath)
	if err != nil {
		return fmt.Errorf("%w: %w", platforms.ErrLauncherUnavailable, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), availabilityTimeout)
	defer cancel()
	client, _, err := i.connect(ctx, cfg)
	if err != nil {
		return fmt.Errorf("%w: %w", platforms.ErrLauncherUnavailable, err)
	}
	if _, _, err := resolveLauncher(ctx, client, &target); err != nil {
		return err
	}
	return nil
}

// Launch asks Gentleman to start the game and publishes ActiveMedia for the
// session it starts.
func (i *Integration) Launch(cfg *config.Instance, mediaPath string) error {
	// A game started after Stop would run with nothing tracking it.
	select {
	case <-i.done:
		return context.Canceled
	default:
	}
	target, err := ParseGamePath(mediaPath)
	if err != nil {
		return fmt.Errorf("%w: %w", platforms.ErrLauncherUnavailable, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), launchTimeout)
	defer cancel()
	client, _, err := i.connect(ctx, cfg)
	if err != nil {
		return fmt.Errorf("%w: %w", platforms.ErrLauncherUnavailable, err)
	}

	launcher, systemID, err := resolveLauncher(ctx, client, &target)
	if err != nil {
		return err
	}

	// Send Gentleman's own spelling of the launcher path; the card's may
	// differ in case.
	res, err := client.Launch(ctx, launcher.Path, target.Game)
	if err != nil {
		return err
	}

	name := res.Session.Name
	if name == "" || virtualpath.ContainsControlChar(name) || len(name) > 256 {
		name = target.Segments[len(target.Segments)-1]
		if launcher.LauncherType != "application" && launcher.LauncherType != "shortcut" {
			name = strings.TrimSuffix(name, path.Ext(name))
		}
	}

	systemName := systemID
	if meta, metaErr := assets.GetSystemMetadata(systemID); metaErr == nil {
		systemName = meta.Name
	}

	i.mu.Lock()
	i.gen++
	key := launchKey{path: mediaPath, gen: i.gen, pid: res.Session.PID}
	i.active = key
	i.activeClient = client
	i.stopping = false
	if i.deps.SetActiveMedia != nil {
		i.deps.SetActiveMedia(models.NewActiveMedia(systemID, systemName, mediaPath, name, LauncherID))
	}
	// Once Stop has begun waiting, a new watcher must not be added.
	startWatch := !i.stopped
	if startWatch {
		i.wg.Add(1)
	}
	i.mu.Unlock()

	if startWatch {
		go i.watch(client, key)
	}

	log.Info().Str("launcher", launcher.Path).Str("game", target.Game).
		Int("pid", res.Session.PID).Msg("Gentleman game started")
	return nil
}

// watch follows the session until the game exits on its own, Gentleman's
// session is replaced, or the integration stops.
func (i *Integration) watch(client *Client, key launchKey) {
	defer i.wg.Done()
	ticker := i.deps.Clock.NewTicker(i.deps.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-i.done:
			return
		case <-ticker.Chan():
			if !i.isActive(key) {
				return
			}
			session, err := pollSession(client)
			if err != nil {
				log.Debug().Err(err).Msg("Gentleman session poll failed; keeping media")
				continue
			}
			if !session.Running || (key.pid != 0 && session.PID != key.pid) {
				i.onExit(key)
				return
			}
		}
	}
}

// onExit clears the ActiveMedia for a launch that ended on its own or whose
// session Gentleman replaced, but only for the run that recorded it. A stop leaves the media to the platform, so
// the media is cleared as "stopped" rather than "exited".
func (i *Integration) onExit(key launchKey) {
	i.mu.Lock()
	defer i.mu.Unlock()

	if i.active != key {
		return
	}
	i.active = launchKey{}
	i.activeClient = nil
	if i.stopping {
		i.stopExited = key
		return
	}
	if i.deps.ActiveMedia != nil && i.deps.SetActiveMedia != nil {
		current := i.deps.ActiveMedia()
		if current != nil && current.Path == key.path {
			i.deps.SetActiveMedia(nil)
		}
	}
	log.Info().Str("path", key.path).Msg("Gentleman game exited")
}

// StopGame closes the running game with a normal close (never a force-close)
// and waits for Gentleman's session to end. It is the Kill for both hold mode
// and stop. A stop whose close fails or times out still succeeds when the
// watcher saw the game exit meanwhile, so the platform clears the media.
func (i *Integration) StopGame() (err error) {
	i.mu.Lock()
	key := i.active
	client := i.activeClient
	if key == (launchKey{}) || client == nil {
		i.mu.Unlock()
		return ErrNoActiveGame
	}
	i.stopping = true
	i.mu.Unlock()

	defer func() {
		i.mu.Lock()
		i.stopping = false
		exited := i.stopExited == key
		i.stopExited = launchKey{}
		i.mu.Unlock()
		if err != nil && exited {
			log.Debug().Err(err).Msg("Gentleman game exited while it was being stopped")
			err = nil
		}
	}()

	// Each request gets its own budget, so slow early requests cannot use up
	// the time the polls after the close need. Only the deadline below bounds
	// the wait for the game to exit.
	session, err := pollSession(client)
	if err == nil && (!session.Running || (key.pid != 0 && session.PID != key.pid)) {
		// A natural exit that raced the stop is already over.
		i.clearActive(key)
		return nil
	}

	closeCtx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	closed, err := client.CloseSession(closeCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("close Gentleman session: %w", err)
	}
	if !closed {
		i.clearActive(key)
		return nil
	}

	// close returns before the process exits, so poll until it has.
	deadline := i.deps.Clock.Now().Add(i.deps.CloseTimeout)
	for {
		if i.deps.Clock.Now().After(deadline) {
			return ErrGameRunning
		}
		select {
		case <-i.deps.Clock.After(i.deps.ClosePoll):
		case <-i.done:
			return ErrGameRunning
		}
		session, err := pollSession(client)
		if err != nil {
			log.Debug().Err(err).Msg("Gentleman session poll failed during stop")
			continue
		}
		if !session.Running || (key.pid != 0 && session.PID != key.pid) {
			i.clearActive(key)
			return nil
		}
	}
}

// pollSession fetches Gentleman's session with its own request budget.
func pollSession(client *Client) (Session, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sessionPollTimeout)
	defer cancel()
	return client.Session(ctx)
}

// clearActive forgets the launch if it is still the active one. It does not
// touch ActiveMedia; the platform clears that once the stop is confirmed.
func (i *Integration) clearActive(key launchKey) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.active == key {
		i.active = launchKey{}
		i.activeClient = nil
	}
}

// GameRunning reports whether the integration is tracking a launch.
func (i *Integration) GameRunning() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.active != (launchKey{})
}

func (i *Integration) isActive(key launchKey) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.active == key
}
