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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// launchBody is the decoded POST /api/launch payload.
type launchBody struct {
	Launcher string `json:"launcher"`
	Game     string `json:"game"`
}

// fakeGentleman is an in-memory Gentleman remote API. It answers the six
// endpoints the client speaks and records every request, so tests can assert
// what Core asked for without a real frontend.
type fakeGentleman struct {
	items map[string][]GameEntry
	srv   *httptest.Server
	// closeGate, when set, holds every close request until it is closed;
	// launchGate does the same for launch requests.
	closeGate     chan struct{}
	launchGate    chan struct{}
	statusApp     string
	sessionName   string
	closeBehavior string
	statusVersion string
	launchers     []LauncherInfo
	paths         []string
	uris          []string
	launchBodies  []launchBody
	session       Session
	launchStatus  int
	pidCounter    int
	closeDelay    time.Duration
	mu            syncutil.Mutex
	// sessionFail answers session polls with a server error. A dropped
	// connection would not do: the HTTP client retries a GET on a reused
	// connection, so one poll could reach the server twice.
	sessionFail bool
}

func newFakeGentleman(t *testing.T) *fakeGentleman {
	t.Helper()
	fg := &fakeGentleman{
		sessionName:   "Super Mario Bros.",
		closeBehavior: "exit",
		launchers:     []LauncherInfo{{Path: "NES.json", System: "NES"}},
		items: map[string][]GameEntry{
			"NES": {{Name: "Super Mario (USA).nes", Type: "game", Launcher: "NES.json", Path: "Super Mario (USA).nes"}},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", fg.handleStatus)
	mux.HandleFunc("GET /api/launchers", fg.handleLaunchers)
	mux.HandleFunc("GET /api/games-by-system", fg.handleGames)
	mux.HandleFunc("POST /api/launch", fg.handleLaunch)
	mux.HandleFunc("GET /api/session", fg.handleSession)
	mux.HandleFunc("POST /api/session/close", fg.handleClose)
	fg.srv = httptest.NewServer(mux)
	t.Cleanup(fg.srv.Close)
	return fg
}

func (fg *fakeGentleman) record(r *http.Request) {
	fg.mu.Lock()
	defer fg.mu.Unlock()
	fg.paths = append(fg.paths, r.URL.Path)
	fg.uris = append(fg.uris, r.URL.RequestURI())
}

// hitPath reports whether a request with exactly this path was made.
func (fg *fakeGentleman) hitPath(p string) bool {
	fg.mu.Lock()
	defer fg.mu.Unlock()
	for _, got := range fg.paths {
		if got == p {
			return true
		}
	}
	return false
}

// hitURI reports whether any request's full URI contains substr.
func (fg *fakeGentleman) hitURI(substr string) bool {
	fg.mu.Lock()
	defer fg.mu.Unlock()
	for _, got := range fg.uris {
		if strings.Contains(got, substr) {
			return true
		}
	}
	return false
}

// sessionRequests counts GET /api/session requests the watcher has made.
func (fg *fakeGentleman) sessionRequests() int {
	fg.mu.Lock()
	defer fg.mu.Unlock()
	n := 0
	for _, p := range fg.paths {
		if p == "/api/session" {
			n++
		}
	}
	return n
}

func (fg *fakeGentleman) launches() []launchBody {
	fg.mu.Lock()
	defer fg.mu.Unlock()
	return append([]launchBody(nil), fg.launchBodies...)
}

func (fg *fakeGentleman) handleStatus(w http.ResponseWriter, r *http.Request) {
	fg.record(r)
	fg.mu.Lock()
	defer fg.mu.Unlock()
	app := fg.statusApp
	if app == "" {
		app = appName
	}
	version := fg.statusVersion
	if version == "" {
		version = "0.1.0"
	}
	_ = json.NewEncoder(w).Encode(Status{App: app, API: apiName, Version: version})
}

func (fg *fakeGentleman) handleLaunchers(w http.ResponseWriter, r *http.Request) {
	fg.record(r)
	fg.mu.Lock()
	defer fg.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"launchers": fg.launchers})
}

func (fg *fakeGentleman) handleGames(w http.ResponseWriter, r *http.Request) {
	fg.record(r)
	system := r.URL.Query().Get("system")
	fg.mu.Lock()
	defer fg.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"items": fg.items[system]})
}

func (fg *fakeGentleman) handleLaunch(w http.ResponseWriter, r *http.Request) {
	fg.record(r)
	var body launchBody
	_ = json.NewDecoder(r.Body).Decode(&body)
	fg.mu.Lock()
	gate := fg.launchGate
	fg.mu.Unlock()
	if gate != nil {
		<-gate
	}
	fg.mu.Lock()
	defer fg.mu.Unlock()
	fg.launchBodies = append(fg.launchBodies, body)
	if fg.launchStatus != 0 && fg.launchStatus != http.StatusOK {
		w.WriteHeader(fg.launchStatus)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "boom"})
		return
	}
	fg.pidCounter++
	fg.session = Session{
		Name: fg.sessionName, Type: "game", Emulator: "mesen-s",
		PID: 100 + fg.pidCounter, Running: true,
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "session": fg.session})
}

func (fg *fakeGentleman) handleSession(w http.ResponseWriter, r *http.Request) {
	fg.mu.Lock()
	fail := fg.sessionFail
	data, err := json.Marshal(fg.session)
	fg.mu.Unlock()
	// The request is counted only once its answer is fixed, so a test that
	// sees the count rise knows which session state that poll reported.
	fg.record(r)
	if fail || err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(data)
}

func (fg *fakeGentleman) handleClose(w http.ResponseWriter, r *http.Request) {
	fg.record(r)
	fg.mu.Lock()
	delay := fg.closeDelay
	gate := fg.closeGate
	fg.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if gate != nil {
		<-gate
	}
	fg.mu.Lock()
	defer fg.mu.Unlock()
	switch fg.closeBehavior {
	case "none":
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "no_active_session"})
	case "error":
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "boom"})
	case "slow":
		// A normal close the process ignores: ok, still running.
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	default:
		fg.session.Running = false
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}
}

// deadServerURL returns the base URL of a server that has already closed, so
// requests to it fail with a transport error.
func deadServerURL(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.NewServeMux())
	u := s.URL
	s.Close()
	return u
}

// rewriteTransport sends every request to the target whatever host and port
// the integration addressed, so probes of the default Gentleman address reach
// the fake.
type rewriteTransport struct {
	base   http.RoundTripper
	target *url.URL
}

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	clone.Host = rt.target.Host
	return rt.base.RoundTrip(clone) //nolint:wrapcheck // Test transport passes the real error through.
}

// platformHooks records what the integration hands to the platform. The
// watcher runs on its own goroutine, so a nil set is also signalled on
// cleared to let a test wait for the exit to land before asserting.
type platformHooks struct {
	media   *models.ActiveMedia
	cleared chan struct{}
	sets    int
	nilSets int
	mu      syncutil.Mutex
}

func newPlatformHooks() *platformHooks {
	return &platformHooks{cleared: make(chan struct{}, 1)}
}

func (h *platformHooks) activeMedia() *models.ActiveMedia {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.media
}

func (h *platformHooks) setActiveMedia(m *models.ActiveMedia) {
	h.mu.Lock()
	h.media = m
	h.sets++
	wasCleared := false
	if m == nil {
		h.nilSets++
		wasCleared = true
	}
	h.mu.Unlock()
	if wasCleared {
		select {
		case h.cleared <- struct{}{}:
		default:
		}
	}
}

// countNilSets reports how many times the media was cleared.
func (h *platformHooks) countNilSets() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.nilSets
}

// waitCleared blocks until the media is cleared or 2s pass.
func (h *platformHooks) waitCleared(t *testing.T) {
	t.Helper()
	select {
	case <-h.cleared:
	case <-time.After(2 * time.Second):
		t.Fatal("expected the media to be cleared")
	}
}

// gharness is one integration under test with the Gentleman server faked, a
// fake clock, and recording media hooks.
type gharness struct {
	integ *Integration
	fake  *fakeGentleman
	hooks *platformHooks
	clock *clockwork.FakeClock
	cfg   *config.Instance
}

// newGHarness wires an integration against a live fakeGentleman. When
// useDefaultURL is set, no server_url is configured and a rewrite transport
// redirects the default address to the fake; otherwise server_url is set
// directly.
func newGHarness(t *testing.T, useDefaultURL bool) *gharness {
	t.Helper()
	fake := newFakeGentleman(t)
	cfg := &config.Instance{}

	var httpDoer HTTPDoer
	if useDefaultURL {
		target, err := url.Parse(fake.srv.URL)
		require.NoError(t, err)
		base := fake.srv.Client()
		httpDoer = &http.Client{Transport: rewriteTransport{base: base.Transport, target: target}}
	} else {
		cfg.SetLauncherServerURL(LauncherID, fake.srv.URL)
		httpDoer = &http.Client{}
	}

	hooks := newPlatformHooks()
	clock := clockwork.NewFakeClock()
	integ := NewIntegration(&Deps{
		ActiveMedia:    hooks.activeMedia,
		SetActiveMedia: hooks.setActiveMedia,
		Clock:          clock,
		HTTP:           httpDoer,
		PollInterval:   2 * time.Second,
		ClosePoll:      250 * time.Millisecond,
		CloseTimeout:   10 * time.Second,
	})
	t.Cleanup(integ.Stop)
	return &gharness{integ: integ, fake: fake, hooks: hooks, clock: clock, cfg: cfg}
}

// tick lets a parked goroutine see one poll interval pass.
func (h *gharness) tick(t *testing.T, waiters int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, h.clock.BlockUntilContext(ctx, waiters))
	h.clock.Advance(2 * time.Second)
}

// settlePoll lets the watcher poll twice and returns once the second poll has
// reached the server. The watcher polls one at a time, so by then it has
// finished handling the first poll's answer.
func (h *gharness) settlePoll(t *testing.T) {
	t.Helper()
	start := h.fake.sessionRequests()
	for want := start + 1; want <= start+2; want++ {
		h.tick(t, 1)
		require.Eventually(t, func() bool { return h.fake.sessionRequests() >= want },
			2*time.Second, time.Millisecond)
	}
}

// driveUntil advances the fake clock one ClosePoll at a time, whenever the
// expected waiters are parked on it, until the operation reports back.
func (h *gharness) driveUntil(t *testing.T, done <-chan error, waiters int) error {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case err := <-done:
			return err
		case <-deadline:
			t.Fatal("operation did not finish")
			return nil
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		blockErr := h.clock.BlockUntilContext(ctx, waiters)
		cancel()
		if blockErr == nil {
			h.clock.Advance(250 * time.Millisecond)
		}
	}
}

func TestIntegrationAvailable(t *testing.T) {
	t.Parallel()

	t.Run("success", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		assert.NoError(t, h.integ.Available(h.cfg))
	})

	t.Run("wrong app", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		h.fake.mu.Lock()
		h.fake.statusApp = "Other"
		h.fake.mu.Unlock()
		assert.ErrorIs(t, h.integ.Available(h.cfg), ErrNotGentleman)
	})

	t.Run("wrong major version", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		h.fake.mu.Lock()
		h.fake.statusVersion = "2.0.0"
		h.fake.mu.Unlock()
		assert.ErrorIs(t, h.integ.Available(h.cfg), ErrUnsupportedAPI)
	})
}

func TestIntegrationScan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("default unreachable contributes nothing", func(t *testing.T) {
		t.Parallel()
		cfg := &config.Instance{} // no server_url; the default address is redirected to a dead port
		target, err := url.Parse(deadServerURL(t))
		require.NoError(t, err)
		hooks := newPlatformHooks()
		integ := NewIntegration(&Deps{
			ActiveMedia:    hooks.activeMedia,
			SetActiveMedia: hooks.setActiveMedia,
			Clock:          clockwork.NewFakeClock(),
			HTTP:           &http.Client{Transport: rewriteTransport{base: http.DefaultTransport, target: target}},
		})
		t.Cleanup(integ.Stop)
		results, err := integ.Scan(ctx, cfg, "NES")
		require.NoError(t, err)
		assert.Nil(t, results)
	})

	t.Run("configured unreachable reports an unreachable source", func(t *testing.T) {
		t.Parallel()
		cfg := &config.Instance{}
		cfg.SetLauncherServerURL(LauncherID, deadServerURL(t))
		hooks := newPlatformHooks()
		integ := NewIntegration(&Deps{
			ActiveMedia:    hooks.activeMedia,
			SetActiveMedia: hooks.setActiveMedia,
			Clock:          clockwork.NewFakeClock(),
			HTTP:           &http.Client{},
		})
		t.Cleanup(integ.Stop)
		_, err := integ.Scan(ctx, cfg, "NES")
		assert.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
	})

	t.Run("happy path lists games by the gentleman system string", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		results, err := h.integ.Scan(ctx, h.cfg, "NES")
		require.NoError(t, err)
		require.Len(t, results, 1)
		expected, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		assert.Equal(t, expected, results[0].Path)
		assert.Equal(t, "Super Mario (USA)", results[0].Name)
		assert.True(t, h.fake.hitURI("system=NES"), "games-by-system must be queried with the Gentleman system string")
	})
}

func TestIntegrationLauncherScanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("appends games to prior results", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		launcher := NewLauncher(h.integ)
		existing := []platforms.ScanResult{{Path: "existing", Name: "Existing"}}
		results, err := launcher.Scanner(ctx, h.cfg, "NES", existing)
		require.NoError(t, err)
		require.Len(t, results, 2)
		assert.Equal(t, "existing", results[0].Path)
		assert.NotEmpty(t, results[1].Path)
		assert.True(t, strings.HasPrefix(results[1].Path, "gentleman://"))
	})

	t.Run("configured unreachable returns prior results and an error", func(t *testing.T) {
		t.Parallel()
		cfg := &config.Instance{}
		cfg.SetLauncherServerURL(LauncherID, deadServerURL(t))
		hooks := newPlatformHooks()
		integ := NewIntegration(&Deps{
			ActiveMedia:    hooks.activeMedia,
			SetActiveMedia: hooks.setActiveMedia,
			Clock:          clockwork.NewFakeClock(),
			HTTP:           &http.Client{},
		})
		t.Cleanup(integ.Stop)
		launcher := NewLauncher(integ)
		prior := []platforms.ScanResult{{Path: "existing", Name: "Existing"}}
		results, err := launcher.Scanner(ctx, cfg, "NES", prior)
		require.ErrorIs(t, err, platforms.ErrScannerSourceUnreachable)
		assert.Equal(t, prior, results)
	})
}

func TestIntegrationLaunch(t *testing.T) {
	t.Parallel()

	t.Run("publishes active media and posts the exact game", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Launch(h.cfg, path))

		media := h.hooks.activeMedia()
		require.NotNil(t, media)
		assert.Equal(t, "NES", media.SystemID)
		assert.Equal(t, LauncherID, media.LauncherID)
		assert.Equal(t, path, media.Path)
		assert.Equal(t, "Super Mario Bros.", media.Name)

		require.True(t, h.fake.hitPath("/api/launch"), "launch must reach /api/launch")
		launches := h.fake.launches()
		require.Len(t, launches, 1)
		assert.Equal(t, "NES.json", launches[0].Launcher)
		assert.Equal(t, "Super Mario (USA).nes", launches[0].Game)
		assert.True(t, h.integ.GameRunning())
	})

	t.Run("refused launch sets no media", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		h.fake.mu.Lock()
		h.fake.launchStatus = http.StatusInternalServerError
		h.fake.mu.Unlock()
		path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		require.ErrorIs(t, h.integ.Launch(h.cfg, path), ErrLaunchRejected)
		assert.Nil(t, h.hooks.activeMedia())
		assert.False(t, h.integ.GameRunning())
		// The launch request was sent and refused; that is how Core learns of it.
		assert.True(t, h.fake.hitPath("/api/launch"))
	})

	t.Run("unknown launcher is rejected before launch", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		h.fake.mu.Lock()
		h.fake.launchers = []LauncherInfo{{Path: "SNES.json", System: "SNES"}}
		h.fake.items = map[string][]GameEntry{}
		h.fake.mu.Unlock()
		path, err := GamePath("NES.json", []string{"Game.nes"})
		require.NoError(t, err)
		require.ErrorIs(t, h.integ.Launch(h.cfg, path), ErrUnknownLauncher)
		assert.False(t, h.fake.hitPath("/api/launch"))
		assert.Nil(t, h.hooks.activeMedia())
	})
}

func TestIntegrationWatch(t *testing.T) {
	t.Parallel()

	t.Run("natural exit clears media", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Launch(h.cfg, path))
		require.NotNil(t, h.hooks.activeMedia())

		// A poll while the session is still running keeps the media.
		h.settlePoll(t)
		require.NotNil(t, h.hooks.activeMedia())
		require.True(t, h.integ.GameRunning())

		// The process exits on its own.
		h.fake.mu.Lock()
		h.fake.session.Running = false
		h.fake.mu.Unlock()
		h.tick(t, 1)
		h.hooks.waitCleared(t)
		assert.Nil(t, h.hooks.activeMedia())
		assert.False(t, h.integ.GameRunning())
	})

	t.Run("replaced session clears media", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Launch(h.cfg, path))
		// The session is replaced by another (different pid). The watcher has
		// not polled yet, so it will see the mismatch on its first poll.
		h.fake.mu.Lock()
		h.fake.session.PID = 99999
		h.fake.mu.Unlock()
		h.tick(t, 1)
		h.hooks.waitCleared(t)
		assert.Nil(t, h.hooks.activeMedia())
		assert.False(t, h.integ.GameRunning())
	})

	t.Run("superseded launch keeps only the newest watcher", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		pathA, err := GamePath("NES.json", []string{"Game A.nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Launch(h.cfg, pathA))
		pathB, err := GamePath("NES.json", []string{"Game B.nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Launch(h.cfg, pathB))

		media := h.hooks.activeMedia()
		require.NotNil(t, media)
		assert.Equal(t, pathB, media.Path)

		// Both watchers poll once; the older one is superseded, the newest keeps
		// polling. Wait for the newest watcher's poll to land before asserting.
		h.tick(t, 2)
		require.Eventually(t, func() bool { return h.fake.sessionRequests() >= 1 }, 2*time.Second, time.Millisecond)
		media = h.hooks.activeMedia()
		require.NotNil(t, media, "the newest launch must keep its media")
		assert.Equal(t, pathB, media.Path)
		assert.True(t, h.integ.GameRunning())
	})

	t.Run("failed poll keeps media", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Launch(h.cfg, path))
		require.NotNil(t, h.hooks.activeMedia())

		// Gentleman fails mid-game; the poll fails and the media is kept.
		h.fake.mu.Lock()
		h.fake.sessionFail = true
		h.fake.mu.Unlock()
		h.settlePoll(t)
		assert.NotNil(t, h.hooks.activeMedia())
		assert.True(t, h.integ.GameRunning())
	})
}

func TestIntegrationStopGame(t *testing.T) {
	t.Parallel()

	t.Run("normal close exits and leaves media to the platform", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Launch(h.cfg, path))

		done := make(chan error, 1)
		go func() { done <- h.integ.StopGame() }()
		require.NoError(t, h.driveUntil(t, done, 2))

		assert.True(t, h.fake.hitPath("/api/session/close"))
		assert.False(t, h.fake.hitPath("/api/session/force-close"), "Gentleman must never be force-closed")
		assert.Equal(t, 0, h.hooks.countNilSets(), "the watcher must not clear the media; the platform does")
		assert.NotNil(t, h.hooks.activeMedia(), "a stop leaves the media for the platform to clear")
	})

	t.Run("close ignored returns ErrGameRunning without force-close", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		h.fake.mu.Lock()
		h.fake.closeBehavior = "slow"
		h.fake.mu.Unlock()
		path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Launch(h.cfg, path))

		done := make(chan error, 1)
		go func() { done <- h.integ.StopGame() }()
		require.ErrorIs(t, h.driveUntil(t, done, 2), ErrGameRunning)

		assert.True(t, h.fake.hitPath("/api/session/close"))
		assert.False(t, h.fake.hitPath("/api/session/force-close"))
		assert.True(t, h.integ.GameRunning(), "a game that refused the close is still tracked as running")
	})

	t.Run("no active session in gentleman clears and returns nil", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		h.fake.mu.Lock()
		h.fake.closeBehavior = "none"
		h.fake.mu.Unlock()
		path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Launch(h.cfg, path))

		// Gentleman reports the session running, but the close says there is no
		// active session: a natural exit that raced the stop. This path does not
		// poll, so StopGame returns immediately.
		err = h.integ.StopGame()
		require.NoError(t, err)
		assert.False(t, h.integ.GameRunning())
		assert.False(t, h.fake.hitPath("/api/session/force-close"))
	})

	t.Run("exit seen by the watcher wins over a failed close", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		gate := make(chan struct{})
		h.fake.mu.Lock()
		h.fake.closeBehavior = "error"
		h.fake.closeGate = gate
		h.fake.mu.Unlock()
		path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Launch(h.cfg, path))

		done := make(chan error, 1)
		go func() { done <- h.integ.StopGame() }()
		require.Eventually(t, func() bool { return h.fake.hitPath("/api/session/close") },
			2*time.Second, time.Millisecond)

		// The game exits while the close is still pending, and the watcher
		// sees it.
		h.fake.mu.Lock()
		h.fake.session.Running = false
		h.fake.mu.Unlock()
		h.tick(t, 1)
		require.Eventually(t, func() bool { return !h.integ.GameRunning() }, 2*time.Second, time.Millisecond)

		close(gate)
		select {
		case stopErr := <-done:
			require.NoError(t, stopErr, "the game is gone, so the stop succeeded")
		case <-time.After(5 * time.Second):
			t.Fatal("StopGame did not return")
		}
		assert.Equal(t, 0, h.hooks.countNilSets(), "the platform clears the media after a stop")
		assert.NotNil(t, h.hooks.activeMedia())

		// The exit is not carried into the next stop.
		require.NoError(t, h.integ.Launch(h.cfg, path))
		h.fake.mu.Lock()
		h.fake.closeGate = nil
		h.fake.mu.Unlock()
		err = h.integ.StopGame()
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNoActiveGame)
	})

	t.Run("with no launch returns ErrNoActiveGame", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		assert.ErrorIs(t, h.integ.StopGame(), ErrNoActiveGame)
	})
}

func TestIntegrationLauncherShape(t *testing.T) {
	t.Parallel()
	h := newGHarness(t, false)
	launcher := NewLauncher(h.integ)
	assert.Equal(t, LauncherID, launcher.ID)
	assert.Equal(t, []string{shared.SchemeGentleman}, launcher.Schemes)
	assert.Equal(t, platforms.LifecycleExternal, launcher.Lifecycle)
	assert.NotNil(t, launcher.Availability)
	assert.NotNil(t, launcher.Test)
	assert.NotNil(t, launcher.Preflight)
	assert.NotNil(t, launcher.Scanner)
	assert.NotNil(t, launcher.Launch)
	assert.NotNil(t, launcher.Kill)
}

func TestIntegrationPreflight(t *testing.T) {
	t.Parallel()

	t.Run("accepts a launcher in the menu", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
		require.NoError(t, err)
		require.NoError(t, h.integ.Preflight(h.cfg, path))
		assert.False(t, h.fake.hitPath("/api/launch"))
	})

	t.Run("rejects a launcher missing from the menu", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		path, err := GamePath("Removed.json", []string{"Game.nes"})
		require.NoError(t, err)
		require.ErrorIs(t, h.integ.Preflight(h.cfg, path), ErrUnknownLauncher)
		assert.False(t, h.fake.hitPath("/api/launch"))
	})

	t.Run("rejects a launcher whose system does not map", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		h.fake.mu.Lock()
		h.fake.launchers = []LauncherInfo{{Path: "Odd.json", System: "NotASystem"}}
		h.fake.mu.Unlock()
		path, err := GamePath("Odd.json", []string{"Game.bin"})
		require.NoError(t, err)
		require.ErrorIs(t, h.integ.Preflight(h.cfg, path), ErrUnknownLauncher)
		assert.False(t, h.fake.hitPath("/api/launch"))
	})

	t.Run("an unreachable server is unavailable", func(t *testing.T) {
		t.Parallel()
		h := newGHarness(t, false)
		h.fake.srv.Close()
		path, err := GamePath("NES.json", []string{"Game.nes"})
		require.NoError(t, err)
		require.ErrorIs(t, h.integ.Preflight(h.cfg, path), platforms.ErrLauncherUnavailable)
	})
}

func TestIntegrationLaunchSendsMenuCasing(t *testing.T) {
	t.Parallel()
	h := newGHarness(t, false)
	path, err := GamePath("nes.json", []string{"Super Mario (USA).nes"})
	require.NoError(t, err)
	require.NoError(t, h.integ.Launch(h.cfg, path))

	launches := h.fake.launches()
	require.Len(t, launches, 1)
	assert.Equal(t, "NES.json", launches[0].Launcher, "the launch must use Gentleman's own launcher path")
}

func TestIntegrationLaunchAfterStopIsRefused(t *testing.T) {
	t.Parallel()
	h := newGHarness(t, false)
	h.integ.Stop()

	path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
	require.NoError(t, err)
	require.ErrorIs(t, h.integ.Launch(h.cfg, path), context.Canceled)
	assert.False(t, h.fake.hitPath("/api/launch"), "no game may start once the integration has stopped")
	assert.False(t, h.integ.GameRunning())
	assert.Nil(t, h.hooks.activeMedia())
}

func TestIntegrationLaunchDuringStopStartsNoWatcher(t *testing.T) {
	t.Parallel()
	h := newGHarness(t, false)
	gate := make(chan struct{})
	h.fake.mu.Lock()
	h.fake.launchGate = gate
	h.fake.mu.Unlock()

	path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
	require.NoError(t, err)
	launched := make(chan error, 1)
	go func() { launched <- h.integ.Launch(h.cfg, path) }()
	require.Eventually(t, func() bool { return h.fake.hitPath("/api/launch") }, 2*time.Second, time.Millisecond)

	// Stop begins while Gentleman is still answering the launch.
	h.integ.Stop()
	close(gate)
	select {
	case err := <-launched:
		require.NoError(t, err, "the game Gentleman already started is still reported")
	case <-time.After(5 * time.Second):
		t.Fatal("Launch did not return")
	}
	assert.True(t, h.integ.GameRunning())

	// No watcher was added after Stop, so a second Stop returns at once.
	stopped := make(chan struct{})
	go func() {
		h.integ.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop waited on a watcher started after the integration stopped")
	}
}

func TestIntegrationStopGameSlowClose(t *testing.T) {
	t.Parallel()
	h := newGHarness(t, false)
	// A short close wait: the old shared request budget (wait + 2s) ran out
	// during a close slower than 2s, before the game could be seen exiting.
	h.integ.deps.CloseTimeout = 10 * time.Millisecond
	h.fake.mu.Lock()
	h.fake.closeDelay = 2100 * time.Millisecond
	h.fake.mu.Unlock()

	path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
	require.NoError(t, err)
	require.NoError(t, h.integ.Launch(h.cfg, path))

	done := make(chan error, 1)
	go func() { done <- h.integ.StopGame() }()
	require.NoError(t, h.driveUntil(t, done, 2))
	assert.False(t, h.integ.GameRunning())
}

func TestIntegrationStopGameUsesLaunchServer(t *testing.T) {
	t.Parallel()
	h := newGHarness(t, false)
	path, err := GamePath("NES.json", []string{"Super Mario (USA).nes"})
	require.NoError(t, err)
	require.NoError(t, h.integ.Launch(h.cfg, path))

	// server_url moves to another Gentleman after the launch, and Core talks
	// to it.
	other := newFakeGentleman(t)
	h.cfg.SetLauncherServerURL(LauncherID, other.srv.URL)
	require.NoError(t, h.integ.Available(h.cfg))

	done := make(chan error, 1)
	go func() { done <- h.integ.StopGame() }()
	require.NoError(t, h.driveUntil(t, done, 2))

	assert.True(t, h.fake.hitPath("/api/session/close"), "the stop must reach the server running the game")
	assert.False(t, other.hitPath("/api/session/close"))
}
