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

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestTokenRunsLiftReachesOnlyThatCardsHeldRuns(t *testing.T) {
	t.Parallel()

	var runs tokenRuns
	clock := clockwork.NewFakeClock()
	card := tokens.Token{UID: "a", Text: "**launch:x"}
	other := tokens.Token{UID: "b", Text: "**launch:y"}
	ctxA, endA := runs.start(t.Context(), &card, true)
	ctxTap, endTap := runs.start(t.Context(), &card, false)
	defer endTap()
	ctxB, endB := runs.start(t.Context(), &other, true)
	defer endB()

	timer := clock.AfterFunc(time.Hour, func() {})
	runs.armLift(&card, timer)
	assert.Equal(t, 1, runs.fireLift(&card, timer, false))
	require.ErrorIs(t, ctxA.Err(), context.Canceled)
	require.NoError(t, ctxTap.Err(), "a run its card's lift does not stop is untouched")
	require.NoError(t, ctxB.Err(), "another card's run is untouched")

	endA()
	assert.Zero(t, runs.fireLift(&card, timer, false), "an ended run is not cancelled again")
}

// A lift timer whose callback was already under way when the card was put
// back and lifted again must not stop the run: only the newer lift's timer,
// after its own full delay, may.
func TestTokenRunsStaleLiftTimerStopsNothing(t *testing.T) {
	t.Parallel()

	var runs tokenRuns
	clock := clockwork.NewFakeClock()
	card := tokens.Token{UID: "a", Text: "**launch:x"}
	ctx, end := runs.start(t.Context(), &card, true)
	defer end()

	first := clock.AfterFunc(time.Hour, func() {})
	runs.armLift(&card, first)
	runs.stopLift(&card)
	second := clock.AfterFunc(time.Hour, func() {})
	runs.armLift(&card, second)

	assert.Zero(t, runs.fireLift(&card, first, false))
	require.NoError(t, ctx.Err(), "the replaced timer stopped the run")
	assert.Equal(t, 1, runs.fireLift(&card, second, false))
	require.ErrorIs(t, ctx.Err(), context.Canceled)
}

func TestTokenRunsEndCancelsContext(t *testing.T) {
	t.Parallel()

	var runs tokenRuns
	card := tokens.Token{UID: "a"}
	ctx, end := runs.start(t.Context(), &card, true)
	end()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
}

type liftEnv struct {
	svc   *ServiceContext
	clock *clockwork.FakeClock
	card  tokens.Token
}

func setupLiftEnv(t *testing.T, mode string, removable bool) *liftEnv {
	t.Helper()
	cfg, err := testhelpers.NewTestConfig(nil, t.TempDir())
	require.NoError(t, err)
	cfg.SetScanMode(mode)
	cfg.SetScanExitDelay(2)

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("ID").Return("mock-platform")
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(st.StopService)
	readerID := "pn532-lift"
	reader := mocks.NewMockReader()
	reader.On("ReaderID").Return(readerID)
	reader.On("Path").Return("test-reader")
	reader.On("Metadata").Return(readers.DriverMetadata{ID: "mock-reader"})
	reader.On("IDs").Return([]string{"mock-reader"}).Maybe()
	caps := []readers.Capability{}
	if removable {
		caps = append(caps, readers.CapabilityRemovable)
	}
	reader.On("Capabilities").Return(caps)
	reader.On("Connected").Return(true)
	reader.On("OnMediaChange", mock.Anything).Return(nil)
	st.SetReader(reader)

	return &liftEnv{
		svc:   &ServiceContext{Platform: mockPlatform, Config: cfg, State: st},
		clock: clockwork.NewFakeClock(),
		card: tokens.Token{
			UID: "game-card", Text: "**launch:https://example.com/Game.chd?system=PSX",
			Source: tokens.SourceReader, ReaderID: readerID, ScanTime: time.Now(),
		},
	}
}

// startRun registers a run of the env's card, held or not as its scan mode
// says.
func (e *liftEnv) startRun(t *testing.T) (ctx context.Context, end func()) {
	t.Helper()
	return e.svc.runs.start(t.Context(), &e.card, liftStopsRun(e.svc, &e.card))
}

func TestStopLiftedCardRunAfterExitDelay(t *testing.T) {
	t.Parallel()

	env := setupLiftEnv(t, config.ScanModeHold, true)
	ctx, end := env.startRun(t)
	defer end()

	stopLiftedCardRun(env.svc, env.clock, &env.card)
	require.NoError(t, env.clock.BlockUntilContext(t.Context(), 1))
	env.clock.Advance(time.Second)
	require.NoError(t, ctx.Err(), "the card may still be put back")
	env.clock.Advance(time.Second)
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("lifting the card did not stop its download")
	}
}

func TestStopLiftedCardRunKeepsRunWhenCardPutBack(t *testing.T) {
	t.Parallel()

	env := setupLiftEnv(t, config.ScanModeHold, true)
	ctx, end := env.startRun(t)
	defer end()

	stopLiftedCardRun(env.svc, env.clock, &env.card)
	require.NoError(t, env.clock.BlockUntilContext(t.Context(), 1))
	env.svc.State.SetActiveCard(env.card)
	env.clock.Advance(2 * time.Second)
	// The timer callback runs on its own goroutine; once it has, nothing
	// waits on the clock.
	require.NoError(t, env.clock.BlockUntilContext(t.Context(), 0))
	require.NoError(t, ctx.Err())
}

func TestStopLiftedCardRunIgnoresTapModeAndFixedReaders(t *testing.T) {
	t.Parallel()

	for name, env := range map[string]*liftEnv{
		"tap mode":     setupLiftEnv(t, config.ScanModeTap, true),
		"fixed reader": setupLiftEnv(t, config.ScanModeHold, false),
	} {
		ctx, end := env.startRun(t)
		t.Cleanup(end)
		stopLiftedCardRun(env.svc, env.clock, &env.card)
		env.clock.Advance(time.Minute)
		require.NoError(t, ctx.Err(), name)
	}
}

// halfServer sends the first half of a file and then holds the connection
// until the client goes away.
type halfServer struct {
	sent    chan struct{}
	content []byte
	once    sync.Once
}

func (s *halfServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("ETag", `"v1"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(s.content)))
	_, _ = w.Write(s.content[:len(s.content)/2])
	w.(http.Flusher).Flush()
	s.once.Do(func() { close(s.sent) })
	<-r.Context().Done()
}

// downloadEnv is a queue whose NES launches go to a recorded mock
// launcher, with its own data folder for downloads to land in.
type downloadEnv struct {
	*runFailedEnv
	launched chan string
	dataDir  string
}

func setupDownloadEnv(t *testing.T) *downloadEnv {
	t.Helper()
	dataDir := t.TempDir()
	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.On("Settings").Return(platforms.Settings{DataDir: dataDir, TempDir: t.TempDir()})
	mockPlatform.On("RootDirs", mock.Anything).Return([]string{})
	mockPlatform.On("Launchers", mock.Anything).Return([]platforms.Launcher{{
		ID: "nes", SystemID: "NES", Extensions: []string{".nes"},
	}})
	launched := make(chan string, 4)
	mockPlatform.On("LaunchMedia", mock.Anything, mock.Anything, mock.Anything, mock.Anything,
		mock.Anything).Run(func(args mock.Arguments) {
		launched <- args.String(1)
	}).Return(nil).Maybe()
	mockPlatform.On("StopActiveLauncher", mock.Anything).Return(nil).Maybe()
	mockPlatform.SetupBasicMock()
	mockPlatform.On("ScanHook", mock.Anything).Return(nil).Maybe()
	mockPlatform.On("ReturnToMenu").Return(nil).Maybe()
	mockPlatform.On("LookupMapping", mock.Anything).Return("", false).Maybe()

	cfg := &config.Instance{}
	cfg.SetAudioFeedback(true)
	st, ns := state.NewState(mockPlatform, "test-boot-uuid")
	st.SetRunZapScript(true)
	t.Cleanup(st.StopService)
	userDB := testhelpers.NewMockUserDBI()
	userDB.On("GetEnabledMappings").Return([]database.Mapping{}, nil).Maybe()
	userDB.On("GetSupportedZapLinkHosts").Return([]string{}, nil).Maybe()
	userDB.On("AddHistory", mock.Anything).Return(nil).Maybe()
	// The host is already known not to serve ZapScript.
	userDB.On("GetZapLinkHost", mock.Anything).Return(false, true, nil).Maybe()
	player := mocks.NewMockPlayer()
	player.On("PlayBytes", mock.Anything).Return(nil).Maybe()
	env := &runFailedEnv{
		svc: &ServiceContext{
			Platform:            mockPlatform,
			Config:              cfg,
			State:               st,
			DB:                  &database.Database{UserDB: userDB},
			LaunchSoftwareQueue: make(chan softwareTokenUpdate, 10),
			PlaylistQueue:       make(chan *playlists.Playlist, 10),
			BackgroundWG:        &sync.WaitGroup{},
		},
		userDB: userDB,
		player: player,
		ns:     ns,
	}

	return &downloadEnv{runFailedEnv: env, launched: launched, dataDir: dataDir}
}

func TestHandleQueuedToken_NewerScanStopsDownloadQuietly(t *testing.T) {
	t.Parallel()

	denv := setupDownloadEnv(t)
	env, dataDir := denv.runFailedEnv, denv.dataDir

	srv := &halfServer{content: make([]byte, 64*1024), sent: make(chan struct{})}
	server := httptest.NewServer(srv)
	defer server.Close()

	part := filepath.Join(dataDir, config.MediaDir, "NES", "Game.nes.part")
	first := env.queue(t, tokens.SourceReader, "**launch:"+server.URL+"/Game.nes?system=NES")
	select {
	case <-srv.sent:
	case err := <-first.Done():
		t.Fatalf("run ended before downloading: %v", err)
	case <-time.After(runFailedTimeout):
		t.Fatal("download never started")
	}
	// The sidecar is written once the server has answered, which is the
	// point from which the download can be resumed.
	require.Eventually(t, func() bool {
		_, err := os.Stat(part + ".json")
		return err == nil
	}, runFailedTimeout, 10*time.Millisecond)
	env.queue(t, tokens.SourceReader, "**playlist.stop")

	require.NoError(t, waitRunCompletion(t, first), "a download a newer scan replaced is not a failure")
	env.expectNoRunFailed(t)
	_, err := os.Stat(part)
	require.NoError(t, err, "the partial is kept for the next tap")
	assert.FileExists(t, part+".json")
}

// Lift, put back, lift again: only the second lift's full delay stops the
// run, not the first lift's timer still counting down.
func TestStopLiftedCardRunRestartsDelayOnSecondLift(t *testing.T) {
	t.Parallel()

	env := setupLiftEnv(t, config.ScanModeHold, true)
	ctx, end := env.startRun(t)
	defer end()

	stopLiftedCardRun(env.svc, env.clock, &env.card)
	env.clock.Advance(1500 * time.Millisecond)
	assert.True(t, env.svc.runs.stopLift(&env.card), "putting the card back ends the pending stop")
	stopLiftedCardRun(env.svc, env.clock, &env.card)
	env.clock.Advance(time.Second)
	require.NoError(t, env.clock.BlockUntilContext(t.Context(), 1))
	require.NoError(t, ctx.Err(), "the first lift's timer must not cut the second short")

	env.clock.Advance(time.Second)
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the second lift did not stop the run")
	}
}

func TestStopLiftedCardRunReplacesEarlierTimer(t *testing.T) {
	t.Parallel()

	env := setupLiftEnv(t, config.ScanModeHold, true)
	ctx, end := env.startRun(t)
	defer end()

	stopLiftedCardRun(env.svc, env.clock, &env.card)
	env.clock.Advance(1500 * time.Millisecond)
	stopLiftedCardRun(env.svc, env.clock, &env.card)
	require.NoError(t, env.clock.BlockUntilContext(t.Context(), 1), "one timer per card")
	env.clock.Advance(time.Second)
	require.NoError(t, ctx.Err())
}

// A tap that supersedes a run still downloading wins: the download stops
// with its partial kept and the new card's launch goes ahead, rather than
// being refused because the old run still held the launch lock.
func TestHandleQueuedToken_SupersedingLaunchWaitsForStoppedDownload(t *testing.T) {
	t.Parallel()

	env := setupDownloadEnv(t)
	srv := &halfServer{content: make([]byte, 64*1024), sent: make(chan struct{})}
	server := httptest.NewServer(srv)
	defer server.Close()

	part := filepath.Join(env.dataDir, config.MediaDir, "NES", "Game.nes.part")
	// Runs from the API take the launch lock for the whole command, the
	// download included, as the hardware run that found this did.
	first := env.queue(t, tokens.SourceAPI, "**launch:"+server.URL+"/Game.nes?system=NES")
	select {
	case <-srv.sent:
	case err := <-first.Done():
		t.Fatalf("run ended before downloading: %v", err)
	case <-time.After(runFailedTimeout):
		t.Fatal("download never started")
	}
	require.Eventually(t, func() bool {
		_, err := os.Stat(part + ".json")
		return err == nil
	}, runFailedTimeout, 10*time.Millisecond)
	require.True(t, env.svc.State.LauncherManager().LockHeld(), "the download holds the launch lock")

	game := filepath.Join(t.TempDir(), "Other.nes")
	require.NoError(t, os.WriteFile(game, []byte("rom"), 0o600))
	second := env.queue(t, tokens.SourceAPI, "**launch:"+game+"?system=NES")

	require.NoError(t, waitRunCompletion(t, second), "the new tap's launch is not refused as busy")
	select {
	case got := <-env.launched:
		assert.Equal(t, game, got)
	default:
		t.Fatal("the new card's game was not launched")
	}
	require.NoError(t, waitRunCompletion(t, first), "the superseded download is not a failure")
	env.expectNoRunFailed(t)
	_, err := os.Stat(part)
	require.NoError(t, err, "the partial is kept for the next tap")
}

// A card lifted before its queued run has registered still stops that run's
// download once the exit delay passes, whether the run registers during the
// delay or after it.
func TestStopLiftedCardRunReachesRunRegisteredAfterLift(t *testing.T) {
	t.Parallel()

	wait, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	during := setupLiftEnv(t, config.ScanModeHold, true)
	stopLiftedCardRun(during.svc, during.clock, &during.card)
	require.NoError(t, during.clock.BlockUntilContext(wait, 1), "the lift armed no stop")
	during.clock.Advance(time.Second)
	ctx, end := during.startRun(t)
	defer end()
	require.NoError(t, ctx.Err(), "the card may still be put back")
	during.clock.Advance(time.Second)
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a run registered during the delay was not stopped")
	}

	after := setupLiftEnv(t, config.ScanModeHold, true)
	stopLiftedCardRun(after.svc, after.clock, &after.card)
	require.NoError(t, after.clock.BlockUntilContext(wait, 1), "the lift armed no stop")
	after.clock.Advance(2 * time.Second)
	require.NoError(t, after.clock.BlockUntilContext(wait, 0))
	ctx, end = after.startRun(t)
	defer end()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a run registered after the delay was not stopped")
	}
}

// A card put back before its run registered keeps the run going.
func TestStopLiftedCardRunPutBackBeforeRunRegisters(t *testing.T) {
	t.Parallel()

	env := setupLiftEnv(t, config.ScanModeHold, true)
	stopLiftedCardRun(env.svc, env.clock, &env.card)
	env.svc.runs.stopLift(&env.card)
	ctx, end := env.startRun(t)
	defer end()
	env.clock.Advance(time.Minute)
	require.NoError(t, ctx.Err())
}

// A script's own #hold trait decides that lifting its card stops the
// download, even on a reader in tap mode, although the card the reader
// reports lifted carries no traits.
func TestHandleQueuedToken_HoldTraitLiftStopsDownload(t *testing.T) {
	t.Parallel()

	env := setupDownloadEnv(t)
	addRemovableReader(t, env.svc.State, "reader-1")
	env.svc.Config.SetScanMode(config.ScanModeTap)
	srv := &halfServer{content: make([]byte, 64*1024), sent: make(chan struct{})}
	server := httptest.NewServer(srv)
	defer server.Close()

	text := "#hold||**launch:" + server.URL + "/Game.nes?system=NES"
	run := env.queue(t, tokens.SourceReader, text)
	select {
	case <-srv.sent:
	case err := <-run.Done():
		t.Fatalf("run ended before downloading: %v", err)
	case <-time.After(runFailedTimeout):
		t.Fatal("download never started")
	}

	clock := clockwork.NewFakeClock()
	lifted := tokens.Token{Text: text, Source: tokens.SourceReader, ReaderID: "reader-1", ScanTime: time.Now()}
	stopLiftedCardRun(env.svc, clock, &lifted)
	clock.Advance(time.Second)
	require.NoError(t, waitRunCompletion(t, run), "a download its card's lift stopped is not a failure")
	env.expectNoRunFailed(t)
}

func addRemovableReader(t *testing.T, st *state.State, readerID string) {
	t.Helper()
	reader := mocks.NewMockReader()
	reader.On("ReaderID").Return(readerID)
	reader.On("Path").Return("test-reader")
	reader.On("Metadata").Return(readers.DriverMetadata{ID: "mock-reader"})
	reader.On("IDs").Return([]string{"mock-reader"}).Maybe()
	reader.On("Capabilities").Return([]readers.Capability{readers.CapabilityRemovable})
	reader.On("Connected").Return(true)
	reader.On("OnMediaChange", mock.Anything).Return(nil)
	st.SetReader(reader)
}

// Whether lifting stops a run follows the run's own resolved traits first,
// then the reader's mode, and only ever for a card from a reader.
func TestLiftStopsRunUsesResolvedTraits(t *testing.T) {
	t.Parallel()

	hold := tokens.ResolveTraits(map[string]any{tokens.TraitHold: true})
	tap := tokens.ResolveTraits(map[string]any{tokens.TraitTap: true})
	for _, tc := range []struct {
		traits tokens.Traits
		name   string
		mode   string
		source string
		want   bool
	}{
		{
			name: "#hold on a tap reader", mode: config.ScanModeTap, traits: hold,
			source: tokens.SourceReader, want: true,
		},
		{name: "#tap on a hold reader", mode: config.ScanModeHold, traits: tap, source: tokens.SourceReader},
		{name: "no trait on a hold reader", mode: config.ScanModeHold, source: tokens.SourceReader, want: true},
		{name: "not from a reader", mode: config.ScanModeHold, traits: hold, source: tokens.SourceAPI},
	} {
		env := setupLiftEnv(t, tc.mode, true)
		run := env.card
		run.Source = tc.source
		run.Traits = tc.traits
		assert.Equal(t, tc.want, liftStopsRun(env.svc, &run), tc.name)
	}
}
