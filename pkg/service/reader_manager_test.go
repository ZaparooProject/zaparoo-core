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
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	tokenTimeout = 2 * time.Second
	noTokenWait  = 100 * time.Millisecond
)

type readerManagerEnv struct {
	st            *state.State
	scanQueue     chan readers.Scan
	itq           chan *tokens.Token
	confirmQueue  chan chan error
	softwareQueue chan softwareTokenUpdate
	ui            *uievents.Service
	notifCh       <-chan models.Notification
	clock         clockwork.Clock
}

type countingUIRenderer struct {
	presented atomic.Int32
}

func (r *countingUIRenderer) PresentUI(
	_ context.Context,
	_ *models.UIEvent,
) (func() error, error) {
	r.presented.Add(1)
	return func() error { return nil }, nil
}

func setupReaderManager(t *testing.T, opts ...func(*config.Instance)) *readerManagerEnv {
	return setupReaderManagerWithClock(t, nil, opts...)
}

func setupReaderManagerWithClock(t *testing.T, clk clockwork.Clock, opts ...func(*config.Instance)) *readerManagerEnv {
	return setupReaderManagerWithRenderer(t, clk, nil, opts...)
}

func setupReaderManagerWithRenderer(
	t *testing.T,
	clk clockwork.Clock,
	renderer uievents.Renderer,
	opts ...func(*config.Instance),
) *readerManagerEnv {
	t.Helper()
	return setupReaderManagerBeforeStart(t, clk, renderer, nil, opts...)
}

// setupReaderManagerBeforeStart runs beforeStart on the state before the
// reader manager goroutine starts, for tests that need readers in place from
// its first pass.
func setupReaderManagerBeforeStart(
	t *testing.T,
	clk clockwork.Clock,
	renderer uievents.Renderer,
	beforeStart func(*state.State),
	opts ...func(*config.Instance),
) *readerManagerEnv {
	t.Helper()

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	for _, opt := range opts {
		opt(cfg)
	}

	mockPlayer := mocks.NewMockPlayer()
	mockPlayer.SetupNoOpMock()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()
	mockPlatform.On("LookupMapping", mock.Anything).Return("", false)

	st, notifCh := state.NewState(mockPlatform, "test-boot-uuid")
	uiClock := clk
	if uiClock == nil {
		uiClock = clockwork.NewRealClock()
	}
	ui := uievents.New(uiClock, renderer, func(payload models.UIStateResponse) {
		notifications.UIChanged(func(notification models.Notification) {
			st.Notifications <- notification
		}, payload)
	})
	st.SetUIEvents(ui)

	mockUserDB := testhelpers.NewMockUserDBI()
	mockUserDB.On("GetEnabledMappings").Return([]database.Mapping{}, nil)
	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: testhelpers.NewMockMediaDBI(),
	}

	scanQueue := make(chan readers.Scan)
	itq := make(chan *tokens.Token, 10)
	lsq := make(chan softwareTokenUpdate)
	plq := make(chan *playlists.Playlist, 10)
	cfq := make(chan chan error, 10)
	lgcq := make(chan struct{}, 1)

	svc := &ServiceContext{
		Platform:            mockPlatform,
		Config:              cfg,
		State:               st,
		DB:                  db,
		LaunchSoftwareQueue: lsq,
		PlaylistQueue:       plq,
		ConfirmQueue:        cfq,
		LaunchGuardCancel:   lgcq,
		UI:                  ui,
	}
	st.SetOnMediaStopHook(func() {
		select {
		case lgcq <- struct{}{}:
		default:
		}
	})

	if beforeStart != nil {
		beforeStart(st)
	}
	go readerManager(svc, itq, scanQueue, mockPlayer, clk)

	t.Cleanup(func() {
		st.StopService()
		for {
			select {
			case <-notifCh:
			default:
				return
			}
		}
	})

	return &readerManagerEnv{
		st:            st,
		scanQueue:     scanQueue,
		itq:           itq,
		confirmQueue:  cfq,
		softwareQueue: lsq,
		ui:            ui,
		notifCh:       notifCh,
		clock:         clk,
	}
}

func (env *readerManagerEnv) expectToken(t *testing.T) tokens.Token {
	t.Helper()
	select {
	case tok := <-env.itq:
		require.NotNil(t, tok)
		return *tok
	case <-time.After(tokenTimeout):
		t.Fatal("timed out waiting for token on itq")
		return tokens.Token{}
	}
}

func (env *readerManagerEnv) expectNoToken(t *testing.T) {
	t.Helper()
	select {
	case tok := <-env.itq:
		t.Fatalf("unexpected token on itq: %+v", tok)
	case <-time.After(noTokenWait):
	}
}

//nolint:gocritic // Value helper keeps scan fixtures concise.
func (env *readerManagerEnv) sendScan(scan readers.Scan) {
	env.scanQueue <- scan
}

func (env *readerManagerEnv) expectNotification(t *testing.T, method string) {
	t.Helper()
	timeout := time.After(tokenTimeout)
	for {
		select {
		case notif := <-env.notifCh:
			if notif.Method == method {
				return
			}
		case <-timeout:
			t.Fatalf("timed out waiting for %s notification", method)
		}
	}
}

// waitForUI polls the UI service until its state matches, or fails with desc.
//
// expectNoToken is not a synchronisation point: it proves only that nothing was
// launched within noTokenWait, not that the reader manager has staged the scan
// and published its UI event. Reading env.ui.State() straight after it raced the
// manager, and `go test -race ./pkg/...` caught it — the launch-guard tests
// failed on an empty event list while passing on their own. Polling costs a
// passing test nothing: it returns as soon as the state matches.
func (env *readerManagerEnv) waitForUI(
	t *testing.T,
	desc string,
	matches func(models.UIStateResponse) bool,
) models.UIStateResponse {
	t.Helper()
	deadline := time.Now().Add(tokenTimeout)
	var snapshot models.UIStateResponse
	for {
		snapshot = env.ui.State()
		if matches(snapshot) {
			return snapshot
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; last UI state: %+v", desc, snapshot)
			return snapshot
		}
		time.Sleep(time.Millisecond)
	}
}

// waitForUIEvents waits for the UI to be holding exactly want events.
func (env *readerManagerEnv) waitForUIEvents(t *testing.T, want int) models.UIStateResponse {
	t.Helper()
	return env.waitForUI(t, fmt.Sprintf("%d UI event(s)", want), func(snapshot models.UIStateResponse) bool {
		return len(snapshot.Events) == want
	})
}

func (env *readerManagerEnv) expectUIState(
	t *testing.T,
	matches func(models.UIStateResponse) bool,
) models.UIStateResponse {
	t.Helper()
	timeout := time.After(tokenTimeout)
	for {
		select {
		case notif := <-env.notifCh:
			if notif.Method != models.NotificationUIChanged {
				continue
			}
			var uiState models.UIStateResponse
			require.NoError(t, json.Unmarshal(notif.Params, &uiState))
			if matches(uiState) {
				return uiState
			}
		case <-timeout:
			t.Fatal("timed out waiting for matching ui.changed notification")
			return models.UIStateResponse{}
		}
	}
}

// TestReaderManager_FirstPassRunsWithoutWaitingForTick covers startup time:
// the first connection pass used to wait for the first 1 s tick. A reader that
// has dropped is pruned by that pass, so seeing it gone well inside the first
// second shows the pass ran straight away.
func TestReaderManager_FirstPassRunsWithoutWaitingForTick(t *testing.T) {
	t.Parallel()
	const readerID = "dropped-reader"
	dropped := mocks.NewMockReader()
	dropped.On("ReaderID").Return(readerID)
	dropped.On("Connected").Return(false)
	dropped.On("Path").Return("/dev/dropped")
	dropped.On("Info").Return("Dropped Reader")
	dropped.On("Metadata").Return(readers.DriverMetadata{ID: "mock-reader"}).Maybe()
	dropped.On("IDs").Return([]string{"mock-reader"}).Maybe()
	dropped.On("Capabilities").Return([]readers.Capability{}).Maybe()

	started := time.Now()
	env := setupReaderManagerBeforeStart(t, nil, nil, func(st *state.State) {
		st.SetReader(dropped)
	})

	require.Eventually(t, func() bool {
		_, ok := env.st.GetReader(readerID)
		return !ok
	}, 5*time.Second, 5*time.Millisecond)
	assert.Less(t, time.Since(started), 900*time.Millisecond,
		"the first pass must not wait for the 1 s ticker")
}

func TestReaderManager_NormalScanFlow(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "abc123",
			Text:     "**launch.system:nes",
			ScanTime: time.Now(),
		},
	})

	tok := env.expectToken(t)
	assert.Equal(t, "abc123", tok.UID)
	assert.Equal(t, "**launch.system:nes", tok.Text)
}

func TestReaderManager_DuplicateScanSuppression(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)

	scan := readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "abc123",
			Text:     "**launch.system:nes",
			ScanTime: time.Now(),
		},
	}

	env.sendScan(scan)
	env.expectToken(t)

	// Same token again should be suppressed as duplicate
	env.sendScan(scan)
	env.expectNoToken(t)
}

func TestReaderManager_DifferentTokens(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "token-a",
			Text:     "game-a",
			ScanTime: time.Now(),
		},
	})
	tokA := env.expectToken(t)
	assert.Equal(t, "token-a", tokA.UID)

	// Remove token (nil)
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "token-b",
			Text:     "game-b",
			ScanTime: time.Now(),
		},
	})
	tokB := env.expectToken(t)
	assert.Equal(t, "token-b", tokB.UID)
}

// TestReaderManager_ReaderErrorPreservesToken is the #497 regression test:
// card scanned -> reader error (USB hotplug) -> reader reconnects -> same card
// detected. The re-detection must be caught as duplicate because prevToken was
// preserved through the reader error.
func TestReaderManager_ReaderErrorPreservesToken(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)

	tokenA := &tokens.Token{
		UID:      "nfc-tag-001",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}

	env.sendScan(readers.Scan{Source: "test-reader", Token: tokenA})
	env.expectToken(t)

	// Reader error (USB hotplug) — nil token with ReaderError=true
	env.sendScan(readers.Scan{
		Source:      "test-reader",
		Token:       nil,
		ReaderError: true,
	})
	env.expectNoToken(t)

	// Reader reconnects, same card detected — must be duplicate
	env.sendScan(readers.Scan{Source: "test-reader", Token: tokenA})
	env.expectNoToken(t)
}

func TestReaderManager_ReaderErrorThenDifferentToken(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "token-a",
			Text:     "game-a",
			ScanTime: time.Now(),
		},
	})
	env.expectToken(t)

	env.sendScan(readers.Scan{
		Source:      "test-reader",
		Token:       nil,
		ReaderError: true,
	})
	env.expectNoToken(t)

	// Different token should pass through
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "token-b",
			Text:     "game-b",
			ScanTime: time.Now(),
		},
	})
	tok := env.expectToken(t)
	assert.Equal(t, "token-b", tok.UID)
}

func TestReaderManager_NormalRemovalClearsPrevToken(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)

	tokenA := &tokens.Token{
		UID:      "nfc-tag-001",
		Text:     "**launch.system:nes",
		ScanTime: time.Now(),
	}

	env.sendScan(readers.Scan{Source: "test-reader", Token: tokenA})
	env.expectToken(t)

	// Normal removal clears prevToken
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	// Same token again should pass through (prevToken was cleared by removal)
	env.sendScan(readers.Scan{Source: "test-reader", Token: tokenA})
	tok := env.expectToken(t)
	assert.Equal(t, "nfc-tag-001", tok.UID)
}

func TestReaderManager_ScanError(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Error:  errors.New("read failed"),
	})

	env.expectNoToken(t)
}

func TestReaderManager_WroteTokenSuppression(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)

	tokenA := &tokens.Token{
		UID:      "nfc-write-001",
		Text:     "**launch.system:gb",
		ScanTime: time.Now(),
	}

	// Simulate a write operation
	env.st.SetWroteToken(tokenA)

	// Scan the just-written token — should be suppressed
	env.sendScan(readers.Scan{Source: "test-reader", Token: tokenA})
	env.expectNoToken(t)

	// A different token should pass through (wroteToken was cleared)
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "nfc-other-002",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
		},
	})
	tok := env.expectToken(t)
	assert.Equal(t, "nfc-other-002", tok.UID)
}

func withIgnoreOnConnect(cfg *config.Instance) {
	cfg.SetScanIgnoreOnConnect(true)
}

func TestReaderManager_WrittenTagRemovalAllowsImmediateLaunch(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)
	written := &tokens.Token{
		UID:      "just-written",
		Text:     "steam://1145360/Hades",
		ScanTime: time.Now(),
	}
	env.st.SetWroteToken(written)

	// PN532 suppresses write-time callbacks, then explicitly reports physical removal.
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil, WrittenTagRemoved: true})
	env.expectNoToken(t)
	assert.Nil(t, env.st.GetWroteToken())

	// First scan after removal should launch; no redundant second scan required.
	env.sendScan(readers.Scan{Source: "test-reader", Token: written})
	tok := env.expectToken(t)
	assert.Equal(t, "just-written", tok.UID)
}

// A tag that is scanned, rewritten with the text it already held, lifted and
// presented again has the same UID and text as the scan before the write. The
// written tag's removal has to clear that scan, or the tap is dropped as a
// duplicate.
func TestReaderManager_WrittenTagRemovalForgetsEarlierScanOfSameTag(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)
	tag := &tokens.Token{
		UID: "same-tag", Text: "**echo:same text", ScanTime: time.Now(), ReaderID: "reader-1",
	}

	env.sendScan(readers.Scan{ReaderID: "reader-1", Token: tag})
	assert.Equal(t, "same-tag", env.expectToken(t).UID)

	env.st.SetReaderWriteActive(true, "reader-1")
	env.st.SetWroteToken(tag)
	env.st.SetReaderWriteActive(false, "reader-1")
	env.sendScan(readers.Scan{ReaderID: "reader-1", Token: nil, WrittenTagRemoved: true})
	env.expectNoToken(t)

	env.sendScan(readers.Scan{ReaderID: "reader-1", Token: tag})
	assert.Equal(t, "same-tag", env.expectToken(t).UID)
}

func TestReaderManager_WrittenTagRemovalDuringWriteClearsCompletedToken(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)
	written := &tokens.Token{
		UID:      "just-written",
		Text:     "steam://1145360/Hades",
		ScanTime: time.Now(),
	}
	env.st.SetReaderWriteActive(true)

	// Physical removal can race ahead of the API recording its successful write.
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil, WrittenTagRemoved: true})
	env.expectNoToken(t)
	env.st.SetWroteToken(written)
	env.st.SetReaderWriteActive(false)
	assert.Nil(t, env.st.GetWroteToken())

	env.sendScan(readers.Scan{Source: "test-reader", Token: written})
	tok := env.expectToken(t)
	assert.Equal(t, "just-written", tok.UID)
}

func TestReaderManager_WrittenTagRemovalAfterWriteClearsCompletedToken(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)
	written := &tokens.Token{
		UID: "just-written", Text: "steam://1145360/Hades", ScanTime: time.Now(), ReaderID: "reader-1",
	}
	env.st.SetReaderWriteActive(true, "reader-1")
	env.st.SetWroteToken(written)
	env.st.SetReaderWriteActive(false, "reader-1")
	assert.Equal(t, written, env.st.GetWroteToken("reader-1"))

	env.sendScan(readers.Scan{ReaderID: "reader-1", Token: nil, WrittenTagRemoved: true})
	env.expectNoToken(t)
	assert.Nil(t, env.st.GetWroteToken("reader-1"))

	env.sendScan(readers.Scan{ReaderID: "reader-1", Token: written})
	tok := env.expectToken(t)
	assert.Equal(t, "just-written", tok.UID)
}

// A card scanned before a write and then lifted is reported only as a
// written tag removal, which must end it like any other lift.
func TestReaderManager_WrittenTagRemovalEndsTheLiftedCard(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)
	r := mocks.NewMockReader()
	r.On("ReaderID").Return("reader-1").Maybe()
	r.On("Capabilities").Return([]readers.Capability{readers.CapabilityRemovable}).Maybe()
	r.On("Metadata").Return(readers.DriverMetadata{ID: "mock"}).Maybe()
	r.On("Path").Return("/dev/reader-1").Maybe()
	r.On("Connected").Return(true).Maybe()
	r.On("Close").Return(nil).Maybe()
	env.st.SetReader(r)
	tag := &tokens.Token{UID: "tag", Text: "**echo:before", ScanTime: time.Now(), ReaderID: "reader-1"}

	env.sendScan(readers.Scan{ReaderID: "reader-1", Token: tag})
	assert.Equal(t, "tag", env.expectToken(t).UID)
	require.Len(t, env.st.ReaderTokens(), 1)

	env.st.SetReaderWriteActive(true, "reader-1")
	env.st.SetWroteToken(&tokens.Token{UID: "tag", Text: "**echo:after", ReaderID: "reader-1"})
	env.st.SetReaderWriteActive(false, "reader-1")
	env.sendScan(readers.Scan{ReaderID: "reader-1", Token: nil, WrittenTagRemoved: true})
	env.expectNoToken(t)

	assert.Eventually(t, func() bool {
		return env.st.GetActiveCard().ScanTime.IsZero() && len(env.st.ReaderTokens()) == 0
	}, time.Second, 5*time.Millisecond)
}

func TestReaderManager_WrittenTagRemovalIsReaderScoped(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)
	readerA := &tokens.Token{UID: "written-a", Text: "reader-a", ScanTime: time.Now(), ReaderID: "reader-a"}
	readerB := &tokens.Token{UID: "written-b", Text: "reader-b", ScanTime: time.Now(), ReaderID: "reader-b"}
	env.st.SetReaderWriteActive(true, "reader-a")
	env.st.SetReaderWriteActive(true, "reader-b")

	env.sendScan(readers.Scan{ReaderID: "reader-a", Token: nil, WrittenTagRemoved: true})
	env.expectNoToken(t)
	env.st.SetWroteToken(readerA)
	env.st.SetWroteToken(readerB)
	env.st.SetReaderWriteActive(false, "reader-a")
	env.st.SetReaderWriteActive(false, "reader-b")

	assert.Nil(t, env.st.GetWroteToken("reader-a"))
	assert.Equal(t, readerB, env.st.GetWroteToken("reader-b"))
	env.sendScan(readers.Scan{ReaderID: "reader-b", Token: readerB})
	env.expectNoToken(t)
	assert.Nil(t, env.st.GetWroteToken("reader-b"))
}

func TestReaderManager_SuppressesScanDuringReaderWrite(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)
	env.st.SetReaderWriteActive(true)

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "tag-being-written",
			Text:     "old or partial content",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)
	assert.True(t, env.st.GetActiveCard().ScanTime.IsZero())

	env.st.SetReaderWriteActive(false)
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "next-tag",
			Text:     "new content",
			ScanTime: time.Now(),
		},
	})
	tok := env.expectToken(t)
	assert.Equal(t, "next-tag", tok.UID)
}

func TestReaderManager_WriteCallbacksDoNotChangeAnotherReadersHoldState(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)
	active := &tokens.Token{
		UID: "active-a", Text: "game-a", ScanTime: time.Now(), ReaderID: "reader-a",
	}
	env.sendScan(readers.Scan{ReaderID: "reader-a", Source: "test-reader", Token: active})
	env.expectToken(t)
	env.st.SetSoftwareToken(active)

	env.st.SetReaderWriteActive(true, "reader-b")
	env.sendScan(readers.Scan{
		ReaderID: "reader-b",
		Source:   "test-reader",
		Token: &tokens.Token{
			UID: "write-b", Text: "partial", ScanTime: time.Now(), ReaderID: "reader-b",
		},
	})
	env.expectNoToken(t)
	assert.Equal(t, active.UID, env.st.GetActiveCard().UID)
	assert.Equal(t, active, env.st.GetSoftwareToken())

	env.sendScan(readers.Scan{
		ReaderID: "reader-b", Source: "test-reader", WrittenTagRemoved: true,
	})
	env.expectNoToken(t)
	assert.Equal(t, active.UID, env.st.GetActiveCard().UID)
	assert.Equal(t, active, env.st.GetSoftwareToken())
	env.st.SetReaderWriteActive(false, "reader-b")
}

// Hardware, 2026-11-28: lifting a modifier card off one reader cleared the
// active card resting on the other, so clients were told it was gone.
func TestReaderManager_LiftFromOneReaderKeepsAnotherReadersCard(t *testing.T) {
	t.Parallel()
	for _, readerError := range []bool{false, true} {
		t.Run(fmt.Sprintf("readerError=%v", readerError), func(t *testing.T) {
			t.Parallel()
			env := setupReaderManager(t)
			onA := &tokens.Token{
				UID: "card-a", Text: "**launch?action=details", ScanTime: time.Now(), ReaderID: "reader-a",
			}
			onB := &tokens.Token{UID: "card-b", Text: "game-b", ScanTime: time.Now(), ReaderID: "reader-b"}
			env.sendScan(readers.Scan{ReaderID: "reader-a", Source: "test-reader", Token: onA})
			env.expectToken(t)
			env.sendScan(readers.Scan{ReaderID: "reader-b", Source: "test-reader", Token: onB})
			env.expectToken(t)

			env.sendScan(readers.Scan{ReaderID: "reader-a", Source: "test-reader", ReaderError: readerError})
			env.expectNoToken(t)
			assert.Equal(t, onB.UID, env.st.GetActiveCard().UID)

			env.sendScan(readers.Scan{ReaderID: "reader-b", Source: "test-reader", ReaderError: readerError})
			assert.Eventually(t, func() bool {
				return env.st.GetActiveCard().ScanTime.IsZero()
			}, time.Second, 5*time.Millisecond)
		})
	}
}

func TestReaderManager_IgnoreOnConnect_SuppressesFirstScan(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withIgnoreOnConnect)

	// First scan from a reader should be suppressed
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "startup-card",
			Text:     "**launch.system:nes",
			ScanTime: time.Now(),
			ReaderID: "reader-1",
		},
	})
	env.expectNoToken(t)
}

func TestReaderManager_IgnoreOnConnect_SecondScanProceeds(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withIgnoreOnConnect)

	// First scan suppressed
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "startup-card",
			Text:     "**launch.system:nes",
			ScanTime: time.Now(),
			ReaderID: "reader-1",
		},
	})
	env.expectNoToken(t)

	// Remove the card
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	// Second scan from the same reader should proceed
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "real-card",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
			ReaderID: "reader-1",
		},
	})
	tok := env.expectToken(t)
	assert.Equal(t, "real-card", tok.UID)
}

func TestReaderManager_IgnoreOnConnect_Disabled(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t)

	// With ignore_on_connect disabled (default), first scan should proceed
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "first-card",
			Text:     "**launch.system:nes",
			ScanTime: time.Now(),
			ReaderID: "reader-1",
		},
	})
	tok := env.expectToken(t)
	assert.Equal(t, "first-card", tok.UID)
}

func TestReaderManager_IgnoreOnConnect_MultipleReaders(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withIgnoreOnConnect)

	// First scan from reader-1: suppressed
	env.sendScan(readers.Scan{
		Source: "test-reader-1",
		Token: &tokens.Token{
			UID:      "card-a",
			Text:     "**launch.system:nes",
			ScanTime: time.Now(),
			ReaderID: "reader-1",
		},
	})
	env.expectNoToken(t)

	// First scan from reader-2: also suppressed (independent tracking)
	env.sendScan(readers.Scan{
		Source: "test-reader-2",
		Token: &tokens.Token{
			UID:      "card-b",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
			ReaderID: "reader-2",
		},
	})
	env.expectNoToken(t)

	// Remove from reader-1
	env.sendScan(readers.Scan{Source: "test-reader-1", Token: nil})
	env.expectNoToken(t)

	// Second scan from reader-1: proceeds
	env.sendScan(readers.Scan{
		Source: "test-reader-1",
		Token: &tokens.Token{
			UID:      "card-c",
			Text:     "**launch.system:gb",
			ScanTime: time.Now(),
			ReaderID: "reader-1",
		},
	})
	tok := env.expectToken(t)
	assert.Equal(t, "card-c", tok.UID)

	// Remove from reader-2
	env.sendScan(readers.Scan{Source: "test-reader-2", Token: nil})
	env.expectNoToken(t)

	// Second scan from reader-2: also proceeds
	env.sendScan(readers.Scan{
		Source: "test-reader-2",
		Token: &tokens.Token{
			UID:      "card-d",
			Text:     "**launch.system:gba",
			ScanTime: time.Now(),
			ReaderID: "reader-2",
		},
	})
	tok2 := env.expectToken(t)
	assert.Equal(t, "card-d", tok2.UID)
}

func TestReaderManager_IgnoreOnConnect_ReaderReconnection(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withIgnoreOnConnect)

	// First scan from reader: suppressed
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-a",
			Text:     "**launch.system:nes",
			ScanTime: time.Now(),
			ReaderID: "reader-1",
		},
	})
	env.expectNoToken(t)

	// Reader error (USB disconnect) — clears acknowledged state
	env.sendScan(readers.Scan{
		Source:      "test-reader",
		Token:       nil,
		ReaderError: true,
	})
	env.expectNoToken(t)

	// Reader reconnects with a different card — first scan suppressed again
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-b",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
			ReaderID: "reader-1",
		},
	})
	env.expectNoToken(t)

	// Remove card
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	// Second scan after reconnection: proceeds
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-c",
			Text:     "**launch.system:gb",
			ScanTime: time.Now(),
			ReaderID: "reader-1",
		},
	})
	tok2 := env.expectToken(t)
	assert.Equal(t, "card-c", tok2.UID)
}

func withLaunchGuard(cfg *config.Instance) {
	cfg.SetLaunchGuard(true)
}

func withLaunchGuardRequireConfirm(cfg *config.Instance) {
	cfg.SetLaunchGuard(true)
	cfg.SetLaunchGuardRequireConfirm(true)
}

func TestReaderManager_LaunchGuard_NoMediaPlaying(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	// No media playing — token should pass through immediately
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-a",
			Text:     "**launch.system:nes",
			ScanTime: time.Now(),
		},
	})
	tok := env.expectToken(t)
	assert.Equal(t, "card-a", tok.UID)
}

func TestReaderManager_LaunchGuard_StagesWhenMediaPlaying(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	// Set active media to simulate a game running
	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Scan a new card — should be staged, not launched
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-b",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)
}

func TestReaderManager_LaunchGuard_DoubleTapConfirms(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	// Set active media
	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	cardB := &tokens.Token{
		UID:      "card-b",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}

	// First tap — staged
	env.sendScan(readers.Scan{Source: "test-reader", Token: cardB})
	env.expectNoToken(t)

	// Remove card (clears preprocessor prevToken via normal removal path)
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	// Second tap — should confirm and launch
	env.sendScan(readers.Scan{Source: "test-reader", Token: cardB})
	tok := env.expectToken(t)
	assert.Equal(t, "card-b", tok.UID)
}

func TestReaderManager_LaunchGuard_ClaimedRetapDoesNotConfirm(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	cardB := &tokens.Token{
		UID:      "card-b",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}

	env.sendScan(readers.Scan{Source: "test-reader", Token: cardB})
	env.expectNoToken(t)
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	claim, release := env.st.ClaimNextScan("client-1")
	defer release()

	// The re-tap would confirm the staged card, but a client is waiting for
	// a scan, so the client gets it and nothing runs.
	env.sendScan(readers.Scan{Source: "test-reader", Token: cardB})
	select {
	case claimed, ok := <-claim.Scans():
		require.True(t, ok, "the claim receives the token")
		assert.Equal(t, "card-b", claimed.UID)
	case <-time.After(time.Second):
		t.Fatal("the claim did not receive the scan")
	}
	env.expectNoToken(t)
}

func TestReaderManager_LaunchGuard_DifferentCardReplacesStaged(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Stage card B
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-b",
			Text:     "game-b",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)

	// Remove card
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	// Stage card C (replaces B) — verify by double-tapping C succeeds
	cardC := &tokens.Token{
		UID:      "card-c",
		Text:     "game-c",
		ScanTime: time.Now(),
	}
	env.sendScan(readers.Scan{Source: "test-reader", Token: cardC})
	env.expectNoToken(t)

	// Remove and re-tap card C to confirm
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	env.sendScan(readers.Scan{Source: "test-reader", Token: cardC})
	tok := env.expectToken(t)
	assert.Equal(t, "card-c", tok.UID)
}

func TestReaderManager_LaunchGuard_RequireConfirm_BlocksDoubleTap(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuardRequireConfirm)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	cardB := &tokens.Token{
		UID:      "card-b",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}

	// First tap — staged
	env.sendScan(readers.Scan{Source: "test-reader", Token: cardB})
	env.expectNoToken(t)

	// Remove
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	// Re-tap — should NOT confirm because require_confirm is true
	env.sendScan(readers.Scan{Source: "test-reader", Token: cardB})
	env.expectNoToken(t)
}

func TestReaderManager_LaunchGuard_APIConfirm(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuardRequireConfirm)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Stage a token
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-b",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)

	// Send confirm via channel
	result := make(chan error, 1)
	env.confirmQueue <- result
	err := <-result
	require.NoError(t, err)

	// Token should now be on itq and legacy confirm must close global UI.
	tok := env.expectToken(t)
	assert.Equal(t, "card-b", tok.UID)
	uiState := env.expectUIState(t, func(snapshot models.UIStateResponse) bool {
		return len(snapshot.Events) == 0 && len(snapshot.Resolved) == 1 &&
			snapshot.Resolved[0].Outcome == models.UIOutcomeConfirmed
	})
	assert.Empty(t, uiState.Events)
}

func TestReaderManager_LaunchGuard_APIConfirmNoStaged(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	// Confirm with nothing staged — should return error
	result := make(chan error, 1)
	env.confirmQueue <- result
	err := <-result
	assert.Error(t, err)
}

func withLaunchGuardNoTimeout(cfg *config.Instance) {
	cfg.SetLaunchGuard(true)
	cfg.SetLaunchGuardTimeout(-1) // negative = no timeout (0 returns default)
}

// Timeout expiry — staged token should be discarded after timeout fires
func TestReaderManager_LaunchGuard_TimeoutExpiry(t *testing.T) {
	t.Parallel()
	fakeClock := clockwork.NewFakeClock()
	env := setupReaderManagerWithClock(t, fakeClock, withLaunchGuard)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	cardB := &tokens.Token{
		UID:      "card-b",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}

	// Stage token
	env.sendScan(readers.Scan{Source: "test-reader", Token: cardB})
	// Barrier: goroutine must finish processing the stage (including
	// clock.After registration) before it can receive this removal.
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})

	// Safe to advance — timer is definitely registered
	fakeClock.Advance(16 * time.Second)

	// Two barriers: after Advance, both guardTimeout and scanQueue are ready
	// in the select. Go picks randomly, so the first barrier may consume
	// either one. The second barrier guarantees both have been processed.
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})

	// Re-tap — should stage again, not confirm (old staged was cleared by timeout)
	env.sendScan(readers.Scan{Source: "test-reader", Token: cardB})
	env.expectNoToken(t)
}

// Zero/negative timeout — staged token persists until re-tap or confirm
func TestReaderManager_LaunchGuard_NoTimeout(t *testing.T) {
	t.Parallel()
	fakeClock := clockwork.NewFakeClock()
	env := setupReaderManagerWithClock(t, fakeClock, withLaunchGuardNoTimeout)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	cardB := &tokens.Token{
		UID:      "card-b",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}

	// Stage token
	env.sendScan(readers.Scan{Source: "test-reader", Token: cardB})
	env.expectNoToken(t)

	// Advance time significantly — token should still be staged (no timeout)
	fakeClock.Advance(10 * time.Minute)

	// Remove and re-tap — should confirm since token is still staged
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	env.sendScan(readers.Scan{Source: "test-reader", Token: cardB})
	tok := env.expectToken(t)
	assert.Equal(t, "card-b", tok.UID)
}

// Barcode scanner double-tap — same card scanned twice with no removal
func TestReaderManager_LaunchGuard_BarcodeScannerDoubleTap(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	cardB := &tokens.Token{
		UID:      "card-b",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}

	// First scan — staged
	env.sendScan(readers.Scan{Source: "barcode-reader", Token: cardB})
	env.expectNoToken(t)

	// Second scan of same card WITHOUT removal in between
	// This is the barcode scanner case — no nil scan between reads
	env.sendScan(readers.Scan{Source: "barcode-reader", Token: cardB})
	tok := env.expectToken(t)
	assert.Equal(t, "card-b", tok.UID)
}

// API confirm after card replacement — should launch the latest staged card
func TestReaderManager_LaunchGuard_APIConfirmAfterReplacement(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuardRequireConfirm)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Stage card B
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-b",
			Text:     "game-b",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)

	// Remove
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	// Stage card C (replaces B)
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-c",
			Text:     "game-c",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)

	// API confirm — should launch C, not B
	result := make(chan error, 1)
	env.confirmQueue <- result
	require.NoError(t, <-result)

	tok := env.expectToken(t)
	assert.Equal(t, "card-c", tok.UID)
}

// Media stops while token is staged — next scan should launch directly
func TestReaderManager_LaunchGuard_MediaStopsClearsGuard(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Stage a token
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-b",
			Text:     "game-b",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)

	// Media stops
	env.st.SetActiveMedia(nil)

	// Remove old card
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.expectNoToken(t)

	// New scan — media is no longer playing, should launch directly
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-c",
			Text:     "game-c",
			ScanTime: time.Now(),
		},
	})
	tok := env.expectToken(t)
	assert.Equal(t, "card-c", tok.UID)
}

// tokens.staged notification emitted when staging
func TestReaderManager_LaunchGuard_EmitsStagedNotification(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-b",
			Text:     "game-b",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)

	// Drain notifications until we find tokens.staged
	found := false
	timeout := time.After(2 * time.Second)
	for !found {
		select {
		case notif := <-env.notifCh:
			if notif.Method == models.NotificationTokensStaged {
				found = true
			}
		case <-timeout:
			t.Fatal("expected tokens.staged notification")
		}
	}
}

func TestReaderManager_LaunchGuard_OpensGlobalConfirmEvent(t *testing.T) {
	t.Parallel()
	fakeClock := clockwork.NewFakeClock()
	env := setupReaderManagerWithClock(t, fakeClock, withLaunchGuard)
	env.st.SetActiveMedia(&models.ActiveMedia{LauncherID: "test", SystemID: "nes", Name: "Current Game"})

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-b",
			Text:     "**launch.system:snes",
			ScanTime: fakeClock.Now(),
		},
	})
	env.expectNoToken(t)

	uiState := env.waitForUIEvents(t, 1)
	event := uiState.Events[0]
	assert.Equal(t, models.UIEventKindConfirm, event.Kind)
	assert.Equal(t, "Change game?", event.Title)
	assert.Equal(t, "**launch.system:snes", event.Message)
	require.NotNil(t, event.ExpiresAt)
	assert.WithinDuration(t, fakeClock.Now().Add(15*time.Second), *event.ExpiresAt, time.Microsecond)
}

func TestReaderManager_LaunchGuard_UsesUIDWhenTokenTextIsEmpty(t *testing.T) {
	t.Parallel()

	env := setupReaderManager(t, withLaunchGuard)
	env.st.SetActiveMedia(&models.ActiveMedia{LauncherID: "test", SystemID: "nes"})
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token:  &tokens.Token{UID: "card-without-text", ScanTime: time.Now()},
	})
	env.expectNoToken(t)

	uiState := env.waitForUIEvents(t, 1)
	assert.Equal(t, "card-without-text", uiState.Events[0].Message)
}

func TestReaderManager_LaunchGuard_DoesNotRenderConfirmOnHost(t *testing.T) {
	t.Parallel()

	renderer := &countingUIRenderer{}
	env := setupReaderManagerWithRenderer(t, nil, renderer, withLaunchGuard)
	env.st.SetActiveMedia(&models.ActiveMedia{LauncherID: "test", SystemID: "nes", Name: "Current Game"})

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-b",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)

	env.waitForUIEvents(t, 1)
	assert.Equal(t, int32(0), renderer.presented.Load())
}

func TestReaderManager_LaunchGuard_UIConfirmAndDismiss(t *testing.T) {
	t.Parallel()

	t.Run("confirm launches", func(t *testing.T) {
		env := setupReaderManager(t, withLaunchGuardRequireConfirm)
		env.st.SetActiveMedia(&models.ActiveMedia{LauncherID: "test", SystemID: "nes"})
		env.sendScan(readers.Scan{
			Source: "test-reader",
			Token:  &tokens.Token{UID: "card-a", Text: "**launch.system:snes", ScanTime: time.Now()},
		})
		env.expectNoToken(t)

		event := env.waitForUIEvents(t, 1).Events[0]
		require.NoError(t, env.ui.Respond(event.ID, models.UIResponseActionConfirm, ""))
		assert.Equal(t, "card-a", env.expectToken(t).UID)
	})

	t.Run("dismiss clears stage", func(t *testing.T) {
		env := setupReaderManager(t, withLaunchGuardRequireConfirm)
		env.st.SetActiveMedia(&models.ActiveMedia{LauncherID: "test", SystemID: "nes"})
		env.sendScan(readers.Scan{
			Source: "test-reader",
			Token:  &tokens.Token{UID: "card-a", Text: "**launch.system:snes", ScanTime: time.Now()},
		})
		env.expectNoToken(t)

		event := env.waitForUIEvents(t, 1).Events[0]
		require.NoError(t, env.ui.Respond(event.ID, models.UIResponseActionDismiss, ""))
		result := make(chan error, 1)
		env.confirmQueue <- result
		require.ErrorIs(t, <-result, ErrNoStagedToken)
		env.expectNoToken(t)
	})
}

func TestReaderManager_LaunchGuard_MediaStopCancelsGlobalEvent(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuardRequireConfirm)
	env.st.SetActiveMedia(&models.ActiveMedia{LauncherID: "test", SystemID: "nes"})
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token:  &tokens.Token{UID: "card-a", Text: "**launch.system:snes", ScanTime: time.Now()},
	})
	env.expectNoToken(t)
	env.waitForUIEvents(t, 1)

	env.st.SetActiveMedia(nil)
	uiState := env.expectUIState(t, func(snapshot models.UIStateResponse) bool {
		return len(snapshot.Events) == 0 && len(snapshot.Resolved) == 1 &&
			snapshot.Resolved[0].Outcome == models.UIOutcomeCancelled
	})
	assert.Empty(t, uiState.Events)

	result := make(chan error, 1)
	env.confirmQueue <- result
	require.ErrorIs(t, <-result, ErrNoStagedToken)
	env.expectNoToken(t)
}

func TestReaderManager_LaunchGuard_DelayResetUpdatesSameEvent(t *testing.T) {
	t.Parallel()
	fakeClock := clockwork.NewFakeClock()
	env := setupReaderManagerWithClock(t, fakeClock, withLaunchGuardDelay)
	env.st.SetActiveMedia(&models.ActiveMedia{LauncherID: "test", SystemID: "nes"})
	card := &tokens.Token{UID: "card-a", Text: "**launch.system:snes", ScanTime: fakeClock.Now()}

	env.sendScan(readers.Scan{Source: "test-reader", Token: card})
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	original := env.waitForUIEvents(t, 1)

	fakeClock.Advance(time.Second)
	env.sendScan(readers.Scan{Source: "test-reader", Token: card})
	env.expectNoToken(t)
	updated := env.waitForUI(t, "the staged event to be revised", func(snapshot models.UIStateResponse) bool {
		return len(snapshot.Events) == 1 && snapshot.Revision > original.Revision
	})
	assert.Equal(t, original.Events[0].ID, updated.Events[0].ID)
	require.NotNil(t, updated.Events[0].ExpiresAt)
	assert.WithinDuration(
		t, fakeClock.Now().Add(15*time.Second), *updated.Events[0].ExpiresAt, time.Microsecond,
	)
}

// Utility commands pass through launch guard without staging
func TestReaderManager_LaunchGuard_UtilityCommandPassesThrough(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Coin insert should pass through immediately
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "coin-card",
			Text:     "**coin.p1",
			ScanTime: time.Now(),
		},
	})
	tok := env.expectToken(t)
	assert.Equal(t, "coin-card", tok.UID)
}

// Stop command gets staged by launch guard
func TestReaderManager_LaunchGuard_StopCommandStaged(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "stop-card",
			Text:     "**stop",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)
}

// Playlist command gets staged by launch guard
func TestReaderManager_LaunchGuard_PlaylistCommandStaged(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "playlist-card",
			Text:     "**playlist.next",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)
}

// Mapping-resolved token gets staged when mapped script is disrupting
func TestReaderManager_LaunchGuard_MappedTokenStaged(t *testing.T) {
	t.Parallel()

	// Custom setup: platform maps this specific token to a launch command
	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)
	cfg.SetLaunchGuard(true)

	mockPlayer := mocks.NewMockPlayer()
	mockPlayer.SetupNoOpMock()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()
	// Default: no mapping
	// This specific token maps to a launch command; all others return no mapping
	mockPlatform.On("LookupMapping", mock.MatchedBy(func(t *tokens.Token) bool {
		return t.UID == "mapped-card"
	})).Return("**launch.system:snes", true)
	mockPlatform.On("LookupMapping", mock.Anything).Return("", false)

	st, notifCh := state.NewState(mockPlatform, "test-boot-uuid")

	mockUserDB := testhelpers.NewMockUserDBI()
	mockUserDB.On("GetEnabledMappings").Return([]database.Mapping{}, nil)
	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: testhelpers.NewMockMediaDBI(),
	}

	scanQueue := make(chan readers.Scan)
	itq := make(chan *tokens.Token, 10)
	lsq := make(chan softwareTokenUpdate, 10)
	plq := make(chan *playlists.Playlist, 10)
	cfq := make(chan chan error, 10)

	svc := &ServiceContext{
		Platform:            mockPlatform,
		Config:              cfg,
		State:               st,
		DB:                  db,
		LaunchSoftwareQueue: lsq,
		PlaylistQueue:       plq,
		ConfirmQueue:        cfq,
	}

	go readerManager(svc, itq, scanQueue, mockPlayer, nil)

	t.Cleanup(func() {
		st.StopService()
		for {
			select {
			case <-notifCh:
			default:
				return
			}
		}
	})

	env := &readerManagerEnv{
		st:           st,
		scanQueue:    scanQueue,
		itq:          itq,
		confirmQueue: cfq,
		notifCh:      notifCh,
	}

	st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Token text looks like a utility command, but mapping resolves to a launch
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "mapped-card",
			Text:     "**coin.p1",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t) // staged because mapping resolved to launch command
}

// Unparseable ZapScript gets staged conservatively
func TestReaderManager_LaunchGuard_UnparseableScriptStaged(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Plain path (no ** prefix) — not valid ZapScript but commonly used for game launches
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "plain-path-card",
			Text:     "/roms/snes/game.sfc",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)
}

func TestReaderManager_LaunchGuard_Disabled(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t) // no launch guard

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Even with media playing, token should pass through immediately
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-a",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
		},
	})
	tok := env.expectToken(t)
	assert.Equal(t, "card-a", tok.UID)
}

func withLaunchGuardDelay(cfg *config.Instance) {
	cfg.SetLaunchGuard(true)
	cfg.SetLaunchGuardTimeout(15)
	cfg.SetLaunchGuardDelay(5)
}

// Re-tap during delay resets both timers and does not confirm
func TestReaderManager_LaunchGuard_Delay_RetapDuringDelayResets(t *testing.T) {
	t.Parallel()
	fakeClock := clockwork.NewFakeClock()
	env := setupReaderManagerWithClock(t, fakeClock, withLaunchGuardDelay)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	card := &tokens.Token{
		UID:      "card-a",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}

	// Stage token
	env.sendScan(readers.Scan{Source: "test-reader", Token: card})
	// Barrier: ensure staging (including clock.After) completes
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})

	// Advance 3s (within 5s delay)
	fakeClock.Advance(3 * time.Second)
	// Barrier
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})

	// Re-tap during delay — should NOT confirm, should reset timers
	env.sendScan(readers.Scan{Source: "test-reader", Token: card})
	env.expectNoToken(t)

	// Remove and barrier
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})

	// Advance another 3s — delay was reset so still within new delay period
	fakeClock.Advance(3 * time.Second)
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})

	// Re-tap again — still in delay, should NOT confirm
	env.sendScan(readers.Scan{Source: "test-reader", Token: card})
	env.expectNoToken(t)
}

// Re-tap after delay expires should confirm and launch
func TestReaderManager_LaunchGuard_Delay_RetapAfterDelayConfirms(t *testing.T) {
	t.Parallel()
	fakeClock := clockwork.NewFakeClock()
	env := setupReaderManagerWithClock(t, fakeClock, withLaunchGuardDelay)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	card := &tokens.Token{
		UID:      "card-a",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}

	// Stage token
	env.sendScan(readers.Scan{Source: "test-reader", Token: card})
	// Barrier
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})

	// Advance past delay (5s) but within timeout (15s)
	fakeClock.Advance(6 * time.Second)
	// Wait for the delay timer to be consumed — the goroutine emits
	// tokens.staged.ready when delayExpired is set. Without this,
	// the re-tap may race with the timer in the select and be
	// misinterpreted as a re-tap during the delay period.
	env.expectNotification(t, models.NotificationTokensStagedReady)

	// Re-tap after delay — should confirm
	env.sendScan(readers.Scan{Source: "test-reader", Token: card})
	tok := env.expectToken(t)
	assert.Equal(t, "card-a", tok.UID)
}

// API confirm bypasses delay entirely
func TestReaderManager_LaunchGuard_Delay_APIConfirmBypassesDelay(t *testing.T) {
	t.Parallel()
	fakeClock := clockwork.NewFakeClock()
	env := setupReaderManagerWithClock(t, fakeClock, withLaunchGuardDelay)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Stage token
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-a",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)

	// API confirm immediately — should bypass delay
	result := make(chan error, 1)
	env.confirmQueue <- result
	err := <-result
	require.NoError(t, err)

	tok := env.expectToken(t)
	assert.Equal(t, "card-a", tok.UID)
}

// Delay=0 (default) — same behavior as before, re-tap confirms immediately
func TestReaderManager_LaunchGuard_Delay_ZeroDelayRetapConfirmsImmediately(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuard) // no delay set

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	card := &tokens.Token{
		UID:      "card-a",
		Text:     "**launch.system:snes",
		ScanTime: time.Now(),
	}

	// Stage token
	env.sendScan(readers.Scan{Source: "test-reader", Token: card})
	env.expectNoToken(t)

	// Remove and immediate re-tap — should confirm (no delay)
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})
	env.sendScan(readers.Scan{Source: "test-reader", Token: card})
	tok := env.expectToken(t)
	assert.Equal(t, "card-a", tok.UID)
}

// Delay emits tokens.staged.ready notification when delay expires
func TestReaderManager_LaunchGuard_Delay_EmitsReadyNotification(t *testing.T) {
	t.Parallel()
	fakeClock := clockwork.NewFakeClock()
	env := setupReaderManagerWithClock(t, fakeClock, withLaunchGuardDelay)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Stage token
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-a",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
		},
	})
	// Barrier
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})

	// Advance past delay
	fakeClock.Advance(6 * time.Second)

	// Verify tokens.staged.ready notification is emitted
	env.expectNotification(t, models.NotificationTokensStagedReady)
}

// API confirm returns error when media has stopped (stale staged token)
func TestReaderManager_LaunchGuard_APIConfirmAfterMediaStops(t *testing.T) {
	t.Parallel()
	env := setupReaderManager(t, withLaunchGuardRequireConfirm)

	env.st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	// Stage a token
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-a",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
		},
	})
	env.expectNoToken(t)

	// Media stops
	env.st.SetActiveMedia(nil)

	// Send a scan to trigger the stale-stage check
	env.sendScan(readers.Scan{Source: "test-reader", Token: nil})

	// API confirm — should fail because staged token was cleared
	result := make(chan error, 1)
	env.confirmQueue <- result
	err := <-result
	assert.Error(t, err)
}

// TestReaderManager_ContextCancellation_ItqSend verifies that readerManager
// exits cleanly when context is canceled while blocked on an itq send.
// This is a regression test for a deadlock where bare itq sends had no
// context cancellation support.
func TestReaderManager_ContextCancellation_ItqSend(t *testing.T) {
	t.Parallel()

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)

	mockPlayer := mocks.NewMockPlayer()
	mockPlayer.SetupNoOpMock()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()
	mockPlatform.On("LookupMapping", mock.Anything).Return("", false)

	st, notifCh := state.NewState(mockPlatform, "test-boot-uuid")

	mockUserDB := testhelpers.NewMockUserDBI()
	mockUserDB.On("GetEnabledMappings").Return([]database.Mapping{}, nil)
	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: testhelpers.NewMockMediaDBI(),
	}

	scanQueue := make(chan readers.Scan)
	itq := make(chan *tokens.Token) // unbuffered, no consumer
	lsq := make(chan softwareTokenUpdate, 10)
	plq := make(chan *playlists.Playlist, 10)
	cfq := make(chan chan error, 10)

	svc := &ServiceContext{
		Platform:            mockPlatform,
		Config:              cfg,
		State:               st,
		DB:                  db,
		LaunchSoftwareQueue: lsq,
		PlaylistQueue:       plq,
		ConfirmQueue:        cfq,
	}

	done := make(chan struct{})
	go func() {
		readerManager(svc, itq, scanQueue, mockPlayer, nil)
		close(done)
	}()

	t.Cleanup(func() {
		st.StopService()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("readerManager did not exit during cleanup")
		}
		for {
			select {
			case <-notifCh:
			default:
				return
			}
		}
	})

	// Send a scan — readerManager will block on itq <- because nothing reads itq.
	// scanQueue is unbuffered so this returns once readerManager reads it.
	scanQueue <- readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-1",
			Text:     "/rom/game.rom",
			ScanTime: time.Now(),
			Source:   tokens.SourceReader,
		},
	}

	// Wait for TokensAdded notification — SetActiveCard fires this immediately
	// before the itq send, so readerManager is at the blocked send when we
	// receive it.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case n := <-notifCh:
			if n.Method == models.NotificationTokensAdded {
				goto ready
			}
		case <-deadline:
			t.Fatal("timed out waiting for TokensAdded notification")
		}
	}
ready:

	// Cancel context — readerManager must exit despite blocked itq send
	st.StopService()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("readerManager did not exit after context cancellation (deadlock)")
	}
}

// TestReaderManager_ContextCancellation_ConfirmItqSend verifies that when
// context is canceled while the confirm path is blocked sending to itq, the
// result channel receives a context error (not ErrNoStagedToken).
func TestReaderManager_ContextCancellation_ConfirmItqSend(t *testing.T) {
	t.Parallel()

	fs := testhelpers.NewMemoryFS()
	cfg, err := testhelpers.NewTestConfig(fs, t.TempDir())
	require.NoError(t, err)
	cfg.SetLaunchGuard(true)
	cfg.SetLaunchGuardRequireConfirm(true)

	mockPlayer := mocks.NewMockPlayer()
	mockPlayer.SetupNoOpMock()

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()
	mockPlatform.On("LookupMapping", mock.Anything).Return("", false)

	st, notifCh := state.NewState(mockPlatform, "test-boot-uuid")

	mockUserDB := testhelpers.NewMockUserDBI()
	mockUserDB.On("GetEnabledMappings").Return([]database.Mapping{}, nil)
	db := &database.Database{
		UserDB:  mockUserDB,
		MediaDB: testhelpers.NewMockMediaDBI(),
	}

	scanQueue := make(chan readers.Scan)
	itq := make(chan *tokens.Token) // unbuffered, no consumer
	lsq := make(chan softwareTokenUpdate, 10)
	plq := make(chan *playlists.Playlist, 10)
	cfq := make(chan chan error, 10)

	svc := &ServiceContext{
		Platform:            mockPlatform,
		Config:              cfg,
		State:               st,
		DB:                  db,
		LaunchSoftwareQueue: lsq,
		PlaylistQueue:       plq,
		ConfirmQueue:        cfq,
	}

	// Set active media so launch guard stages instead of sending directly
	st.SetActiveMedia(&models.ActiveMedia{
		LauncherID: "test",
		SystemID:   "nes",
		Name:       "Current Game",
	})

	done := make(chan struct{})
	go func() {
		readerManager(svc, itq, scanQueue, mockPlayer, nil)
		close(done)
	}()

	t.Cleanup(func() {
		st.StopService()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("readerManager did not exit during cleanup")
		}
		for {
			select {
			case <-notifCh:
			default:
				return
			}
		}
	})

	// Send a media-launching scan — gets staged, not sent to itq
	scanQueue <- readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID:      "card-1",
			Text:     "**launch.system:snes",
			ScanTime: time.Now(),
			Source:   tokens.SourceReader,
		},
	}

	// Wait for the staged notification
	timeout := time.After(2 * time.Second)
	for {
		select {
		case n := <-notifCh:
			if n.Method == models.NotificationTokensStaged {
				goto staged
			}
		case <-timeout:
			t.Fatal("timed out waiting for staged notification")
		}
	}
staged:

	// Send a removal to clear the active card. This doesn't clear the staged
	// token (media is still active). scanQueue is unbuffered so this returns
	// once readerManager has processed it and is back at its select.
	scanQueue <- readers.Scan{Source: "test-reader", Token: nil}

	// Send confirm — readerManager reads from cfq, calls SetActiveCard
	// (fires TokensAdded since we cleared the card above), then blocks on
	// itq <- confirmed.
	resultCh := make(chan error, 1)
	cfq <- resultCh

	deadline := time.After(2 * time.Second)
	for {
		select {
		case n := <-notifCh:
			if n.Method == models.NotificationTokensAdded {
				goto confirmed
			}
		case <-deadline:
			t.Fatal("timed out waiting for TokensAdded notification from confirm path")
		}
	}
confirmed:

	// Cancel context — confirm path should return context error, not ErrNoStagedToken
	st.StopService()

	select {
	case err := <-resultCh:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("confirm result never received (deadlock)")
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("readerManager did not exit after context cancellation (deadlock)")
	}
}

// TestReaderManager_IgnoreOnConnect_EnabledLaterKeepsConnectedReaders covers
// ignore_on_connect turned on while a reader is connected: that reader is
// past its connect scan, so its next scan is a person's and must launch.
func TestReaderManager_IgnoreOnConnect_EnabledLaterKeepsConnectedReaders(t *testing.T) {
	t.Parallel()

	connected := mocks.NewMockReader()
	connected.On("ReaderID").Return("reader-1")
	connected.On("Connected").Return(true).Maybe()
	connected.On("Path").Return("/dev/reader-1").Maybe()
	connected.On("Info").Return("Reader 1").Maybe()
	connected.On("Metadata").Return(readers.DriverMetadata{ID: "mock-reader", DefaultEnabled: true}).Maybe()
	connected.On("IDs").Return([]string{"mock-reader"}).Maybe()
	connected.On("Capabilities").Return([]readers.Capability{}).Maybe()

	var cfg *config.Instance
	env := setupReaderManagerBeforeStart(t, nil, nil, func(st *state.State) {
		st.SetReader(connected)
	}, func(c *config.Instance) { cfg = c })

	// A launch shows the manager is running, and so listening for the change.
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID: "before", Text: "**launch.system:nes", ScanTime: time.Now(), ReaderID: "reader-1",
		},
	})
	assert.Equal(t, "before", env.expectToken(t).UID)
	env.sendScan(readers.Scan{Source: "test-reader", ReaderID: "reader-1"})
	env.expectNoToken(t)

	cfg.SetScanIgnoreOnConnect(true)
	cfg.NotifyChanged(config.ChangeIgnoreOnConnect)
	// Connected after the change, so its connect scan is still ignored even
	// if the manager handles the change only now.
	env.st.SetReader(lateReader(t, "reader-3"))

	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID: "real-card", Text: "**launch.system:snes", ScanTime: time.Now(), ReaderID: "reader-1",
		},
	})
	assert.Equal(t, "real-card", env.expectToken(t).UID)

	// A reader that connects after the change still has its first scan
	// ignored.
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID: "startup-card", Text: "**launch.system:nes", ScanTime: time.Now(), ReaderID: "reader-2",
		},
	})
	env.expectNoToken(t)
	env.sendScan(readers.Scan{
		Source: "test-reader",
		Token: &tokens.Token{
			UID: "late-card", Text: "**launch.system:nes", ScanTime: time.Now(), ReaderID: "reader-3",
		},
	})
	env.expectNoToken(t)
}

func lateReader(t *testing.T, id string) *mocks.MockReader {
	t.Helper()
	reader := mocks.NewMockReader()
	reader.On("ReaderID").Return(id)
	reader.On("Connected").Return(true).Maybe()
	reader.On("Path").Return("/dev/" + id).Maybe()
	reader.On("Info").Return(id).Maybe()
	reader.On("Metadata").Return(readers.DriverMetadata{ID: "mock-reader", DefaultEnabled: true}).Maybe()
	reader.On("IDs").Return([]string{"mock-reader"}).Maybe()
	reader.On("Capabilities").Return([]readers.Capability{}).Maybe()
	return reader
}

// TestReaderSnapshots_MergesUntilTaken covers ignore_on_connect changes that
// arrive before the manager handles the first: the readers connected at each
// change are all kept, under one signal, and a reader connecting later is in
// none of them.
func TestReaderSnapshots_MergesUntilTaken(t *testing.T) {
	t.Parallel()

	snapshots := newReaderSnapshots()
	snapshots.add([]string{"reader-1"})
	snapshots.add([]string{"reader-2", "reader-1"})

	select {
	case <-snapshots.ready:
	default:
		t.Fatal("no signal after a snapshot")
	}
	select {
	case <-snapshots.ready:
		t.Fatal("merged snapshots signal once")
	default:
	}
	assert.ElementsMatch(t, []string{"reader-1", "reader-2"}, snapshots.take())
	assert.Empty(t, snapshots.take(), "a take clears what it returned")
}
