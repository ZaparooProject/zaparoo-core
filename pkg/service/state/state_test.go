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

package state

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	backupcoordinator "github.com/ZaparooProject/zaparoo-core/v2/pkg/service/backup/coordinator"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRestartRequested_DefaultFalse(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	assert.False(t, state.RestartRequested())
}

func TestRestartService_SetsRestartRequested(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	state.RestartService()

	assert.True(t, state.RestartRequested())

	select {
	case <-state.GetContext().Done():
		// expected
	default:
		require.Fail(t, "context should be cancelled after RestartService")
	}
}

func TestStopService_DoesNotSetRestartRequested(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	state.StopService()

	assert.False(t, state.RestartRequested())
}

func TestSetActiveCard_DuplicateTokenRefreshesLastScanned(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	firstScan := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	secondScan := firstScan.Add(time.Minute)

	state.SetActiveCard(tokens.Token{
		UID:      "id",
		Text:     "same-token",
		ScanTime: firstScan,
	})
	state.SetActiveCard(tokens.Token{
		UID:      "id",
		Text:     "same-token",
		ScanTime: secondScan,
	})

	lastScanned := state.GetLastScanned()
	require.NotNil(t, lastScanned)
	activeToken := state.GetActiveCard()
	assert.Equal(t, secondScan, lastScanned.ScanTime)
	assert.Equal(t, secondScan, activeToken.ScanTime)
}

func TestSetActiveCard_DuplicateEmptyRemovalDoesNotNotify(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, notifications := NewState(mockPlatform, "test-boot-uuid")

	seedToken := tokens.Token{
		UID:      "id",
		Text:     "seed-token",
		ScanTime: time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC),
	}
	state.SetActiveCard(seedToken)
	select {
	case notification := <-notifications:
		assert.Equal(t, models.NotificationTokensAdded, notification.Method)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for tokens added notification")
	}

	state.SetActiveCard(tokens.Token{})
	select {
	case notification := <-notifications:
		assert.Equal(t, models.NotificationTokensRemoved, notification.Method)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for tokens removed notification")
	}
	state.SetActiveCard(tokens.Token{})

	assert.Equal(t, tokens.Token{}, state.GetActiveCard())
	assert.Equal(t, &seedToken, state.GetLastScanned())

	select {
	case notification := <-notifications:
		require.Failf(t, "unexpected notification", "method: %s", notification.Method)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestClearActiveCardFrom_KeepsACardOnAnotherReader(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, notifications := NewState(mockPlatform, "test-boot-uuid")

	onB := tokens.Token{
		UID: "card-b", Text: "game", ReaderID: "reader-b",
		ScanTime: time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC),
	}
	state.SetActiveCard(onB)
	<-notifications

	state.ClearActiveCardFrom("reader-a")
	assert.Equal(t, onB, state.GetActiveCard(), "a lift from reader-a cleared reader-b's card")
	select {
	case notification := <-notifications:
		require.Failf(t, "unexpected notification", "method: %s", notification.Method)
	case <-time.After(50 * time.Millisecond):
	}

	state.ClearActiveCardFrom("reader-b")
	assert.Equal(t, tokens.Token{}, state.GetActiveCard())
	select {
	case notification := <-notifications:
		assert.Equal(t, models.NotificationTokensRemoved, notification.Method)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for tokens removed notification")
	}

	state.ClearActiveCardFrom("reader-b")
	select {
	case notification := <-notifications:
		require.Failf(t, "unexpected notification", "method: %s", notification.Method)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestClearActiveCardFrom_ClearsACardWithNoReader(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, notifications := NewState(mockPlatform, "test-boot-uuid")

	state.SetActiveCard(tokens.Token{UID: "api", Text: "run", ScanTime: time.Now()})
	<-notifications
	state.ClearActiveCardFrom("reader-a")
	assert.Equal(t, tokens.Token{}, state.GetActiveCard())
}

func TestReaderWriteActiveTracksOverlappingWrites(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	state.SetReaderWriteActive(true, "reader-1")
	state.SetReaderWriteActive(true, "reader-1")
	assert.True(t, state.ReaderWriteActive("reader-1"))

	state.SetReaderWriteActive(false, "reader-1")
	assert.True(t, state.ReaderWriteActive("reader-1"))
	state.SetReaderWriteActive(false, "reader-1")
	assert.False(t, state.ReaderWriteActive("reader-1"))

	state.SetReaderWriteActive(false, "reader-1")
	assert.False(t, state.ReaderWriteActive("reader-1"))
}

// The updater asks whether the device is mid-write at all, and writes are
// recorded against the reader doing them, so an answer that only covers one
// reader ID is no answer.
func TestAnyReaderWriteActiveCoversEveryReader(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	assert.False(t, state.AnyReaderWriteActive())

	state.SetReaderWriteActive(true, "reader-1")
	assert.True(t, state.AnyReaderWriteActive())
	// The empty ID is the bucket no production writer records under.
	assert.False(t, state.ReaderWriteActive())

	state.SetReaderWriteActive(true, "reader-2")
	state.SetReaderWriteActive(false, "reader-1")
	assert.True(t, state.AnyReaderWriteActive())

	state.SetReaderWriteActive(false, "reader-2")
	assert.False(t, state.AnyReaderWriteActive())
}

func TestWrittenTagRemovalDuringWriteClearsCompletedToken(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")
	written := &tokens.Token{UID: "written", ReaderID: "reader-1"}

	state.SetReaderWriteActive(true, "reader-1")
	state.MarkWrittenTagRemoved("reader-1")
	state.SetWroteToken(written)
	assert.Equal(t, written, state.GetWroteToken("reader-1"))

	state.SetReaderWriteActive(false, "reader-1")
	assert.Nil(t, state.GetWroteToken("reader-1"))
}

func TestWrittenTagRemovalAfterWriteClearsReaderToken(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")
	written := &tokens.Token{UID: "written", ReaderID: "reader-1"}

	state.SetReaderWriteActive(true, "reader-1")
	state.SetWroteToken(written)
	state.SetReaderWriteActive(false, "reader-1")
	assert.Equal(t, written, state.GetWroteToken("reader-1"))

	state.MarkWrittenTagRemoved("reader-1")
	assert.Nil(t, state.GetWroteToken("reader-1"))
}

func TestWrittenTagRemovalDoesNotClearAnotherReader(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")
	readerA := &tokens.Token{UID: "written-a", ReaderID: "reader-a"}
	readerB := &tokens.Token{UID: "written-b", ReaderID: "reader-b"}

	state.SetReaderWriteActive(true, "reader-a")
	state.SetReaderWriteActive(true, "reader-b")
	state.MarkWrittenTagRemoved("reader-a")
	state.SetWroteToken(readerA)
	state.SetWroteToken(readerB)
	state.SetReaderWriteActive(false, "reader-a")
	state.SetReaderWriteActive(false, "reader-b")

	assert.Nil(t, state.GetWroteToken("reader-a"))
	assert.Equal(t, readerB, state.GetWroteToken("reader-b"))
}

func TestWroteTokenDefaultReaderCompatibility(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")
	written := &tokens.Token{UID: "written"}

	state.SetReaderWriteActive(true)
	state.SetWroteToken(written)
	assert.True(t, state.ReaderWriteActive())
	assert.Equal(t, written, state.GetWroteToken())
	state.MarkWrittenTagRemoved()
	state.SetReaderWriteActive(false)

	assert.False(t, state.ReaderWriteActive())
	assert.Nil(t, state.GetWroteToken())
}

func TestClearWroteTokensPreservesActiveWriteState(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")
	active := &tokens.Token{UID: "active", ReaderID: "reader-active"}
	inactive := &tokens.Token{UID: "inactive", ReaderID: "reader-inactive"}

	state.SetReaderWriteActive(true, active.ReaderID)
	state.SetWroteToken(active)
	state.SetWroteToken(inactive)
	state.SetWroteToken(nil)

	assert.True(t, state.ReaderWriteActive(active.ReaderID))
	assert.Nil(t, state.GetWroteToken(active.ReaderID))
	assert.Nil(t, state.GetWroteToken(inactive.ReaderID))
	state.SetReaderWriteActive(false, active.ReaderID)
	assert.False(t, state.ReaderWriteActive(active.ReaderID))
}

func TestConsumePendingWrite(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	pending := &PendingWrite{
		Payload: "payload",
		Source:  tokens.Token{UID: "source"},
	}
	state.SetPendingWrite(pending)

	consumed := state.ConsumePendingWrite()

	assert.Same(t, pending, consumed)
	assert.Nil(t, state.GetPendingWrite())
	assert.Nil(t, state.ConsumePendingWrite())
}

func TestSetOnMediaStartHook(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	// Test hook gets called when media starts from nil
	var hookCalled bool
	var hookMedia *models.ActiveMedia
	var wg sync.WaitGroup
	wg.Add(1)

	state.SetOnMediaStartHook(func(media *models.ActiveMedia, _ uint64) {
		hookCalled = true
		hookMedia = media
		wg.Done()
	})

	// Set active media (from nil to something)
	testMedia := &models.ActiveMedia{
		LauncherID: "test-launcher",
		SystemID:   "test-system",
		SystemName: "Test System",
		Name:       "Test Game",
		Path:       "/test/path",
	}

	state.SetActiveMedia(testMedia)

	// Wait for async hook execution
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(1 * time.Second):
		t.Fatal("Hook was not called within timeout")
	}

	if !hookCalled {
		t.Error("OnMediaStart hook was not called")
	}

	if hookMedia != testMedia {
		t.Error("Hook was not called with the correct media")
	}
}

func TestSetOnMediaStartHookMediaChange(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	// Set initial media
	initialMedia := &models.ActiveMedia{
		LauncherID: "initial-launcher",
		SystemID:   "initial-system",
		Name:       "Initial Game",
	}
	state.SetActiveMedia(initialMedia)

	// Test hook gets called when media changes
	var hookCalled bool
	var wg sync.WaitGroup
	wg.Add(1)

	state.SetOnMediaStartHook(func(_ *models.ActiveMedia, _ uint64) {
		hookCalled = true
		wg.Done()
	})

	// Change to different media
	newMedia := &models.ActiveMedia{
		LauncherID: "new-launcher",
		SystemID:   "new-system",
		Name:       "New Game",
	}

	state.SetActiveMedia(newMedia)

	// Wait for async hook execution
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(1 * time.Second):
		t.Fatal("Hook was not called within timeout")
	}

	if !hookCalled {
		t.Error("OnMediaStart hook was not called when media changed")
	}
}

func TestSetOnMediaStartHookNotCalledOnStop(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	// Set initial media
	initialMedia := &models.ActiveMedia{
		LauncherID: "initial-launcher",
		SystemID:   "initial-system",
		Name:       "Initial Game",
	}
	state.SetActiveMedia(initialMedia)

	// Set up hook
	var hookCalled bool
	state.SetOnMediaStartHook(func(_ *models.ActiveMedia, _ uint64) {
		hookCalled = true
	})

	// Stop media (set to nil)
	state.SetActiveMedia(nil)

	// Give some time for any potential async execution
	time.Sleep(100 * time.Millisecond)

	if hookCalled {
		t.Error("OnMediaStart hook should not be called when media stops")
	}
}

func TestBackupCoordinatorReleasePublishesFinishedNotification(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, ns := NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(state.StopService)

	lease, err := state.BackupCoordinator().Begin(
		context.Background(), backupcoordinator.OperationRemoteUpload, backupcoordinator.OperationWrite,
	)
	require.NoError(t, err)
	lease.Release()

	select {
	case notif := <-ns:
		assert.Equal(t, models.NotificationBackupState, notif.Method)
		var payload models.BackupStateNotification
		require.NoError(t, json.Unmarshal(notif.Params, &payload))
		assert.Equal(t, string(backupcoordinator.OperationRemoteUpload), payload.Operation)
		assert.True(t, payload.Finished)
		assert.False(t, payload.Paused)
		assert.False(t, payload.Throttled)
	case <-time.After(time.Second):
		t.Fatal("expected backup.state finished notification")
	}
}

// TestLockOrder_RestoreThenLaunchThenPublish walks every path that takes more
// than one of the three media gates. Built with -tags=deadlock, go-deadlock
// records the order each path takes them in and panics on the first path that
// disagrees, so exercising them once each is enough to catch an inversion.
func TestLockOrder_RestoreThenLaunchThenPublish(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, ns := NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(state.StopService)
	// Publishing media notifies, and nothing here reads those.
	t.Cleanup(func() {
		for {
			select {
			case <-ns:
			default:
				return
			}
		}
	})

	// A launch takes restore access and then the launch gate, and its
	// publication capability takes the publish gate under those holds.
	launchAccess, err := state.AcquireMediaLaunch()
	require.NoError(t, err)
	launchAccess.SetActiveMedia(&models.ActiveMedia{SystemID: "test", Name: "launch"})
	launchAccess.Release()
	state.SetActiveMedia(nil)

	// A publication from outside a launch takes restore access and then the
	// publish gate.
	state.SetActiveMedia(&models.ActiveMedia{SystemID: "test", Name: "test"})
	state.SetActiveMedia(nil)

	// The updater takes the launch gate and then the publish gate, under the
	// restore access its caller is already holding.
	releaseRestore, err := state.TryAcquireRestoreAccess()
	require.NoError(t, err)
	releaseGate, err := state.AcquireUpdateMediaGate(t.Context())
	require.NoError(t, err)
	releaseGate()
	releaseRestore()
}

func TestClearActiveMediaIf_ClearsWhenConditionHolds(t *testing.T) {
	t.Parallel()
	st, notifications := NewState(mocks.NewMockPlatform(), "test-boot-uuid")
	defer st.StopService()

	st.SetActiveMedia(models.NewActiveMedia("Audio", "Audio", "track.mp3", "Track", "native-audio"))
	<-notifications // started

	var seen *models.ActiveMedia
	cleared := st.ClearActiveMediaIf(func(media *models.ActiveMedia) bool {
		seen = media
		return media != nil && media.LauncherID == "native-audio"
	})

	assert.True(t, cleared)
	assert.Nil(t, st.ActiveMedia())
	require.NotNil(t, seen, "the condition must see the media it is deciding about")
	assert.Equal(t, "Track", seen.Name)
	select {
	case n := <-notifications:
		assert.Equal(t, models.NotificationStopped, n.Method)
	default:
		t.Fatal("clearing active media must announce the stop")
	}
}

func TestClearActiveMediaIf_KeepsMediaWhenConditionFails(t *testing.T) {
	t.Parallel()
	st, notifications := NewState(mocks.NewMockPlatform(), "test-boot-uuid")
	defer st.StopService()

	st.SetActiveMedia(models.NewActiveMedia("SNES", "SNES", "game.sfc", "Game", "emulator"))
	<-notifications // started
	gen, _ := st.ActiveMediaReadyGeneration()

	cleared := st.ClearActiveMediaIf(func(media *models.ActiveMedia) bool {
		return media != nil && media.LauncherID == "native-audio"
	})

	assert.False(t, cleared)
	require.NotNil(t, st.ActiveMedia())
	assert.Equal(t, "Game", st.ActiveMedia().Name)
	current, _ := st.ActiveMediaReadyGeneration()
	assert.Equal(t, gen, current, "a vetoed clear must not move the media generation")
	select {
	case n := <-notifications:
		t.Fatalf("a vetoed clear must not notify, got %s", n.Method)
	default:
	}
}

func TestClearActiveMediaIf_NoMediaIsNoOp(t *testing.T) {
	t.Parallel()
	st, notifications := NewState(mocks.NewMockPlatform(), "test-boot-uuid")
	defer st.StopService()

	calls := 0
	cleared := st.ClearActiveMediaIf(func(media *models.ActiveMedia) bool {
		calls++
		assert.Nil(t, media)
		return true
	})

	assert.False(t, cleared)
	assert.Equal(t, 1, calls)
	select {
	case n := <-notifications:
		t.Fatalf("nothing to clear must not notify, got %s", n.Method)
	default:
	}
}

// TestClearActiveMediaIf_ConditionSeesConcurrentPublication is the race the
// conditional clear exists for: a publication that lands after a caller decided
// to clear must be judged on its own, not wiped by a decision about its
// predecessor.
func TestClearActiveMediaIf_ConditionSeesConcurrentPublication(t *testing.T) {
	t.Parallel()
	st, _ := NewState(mocks.NewMockPlatform(), "test-boot-uuid")
	defer st.StopService()

	st.SetActiveMedia(models.NewActiveMedia("Audio", "Audio", "track.mp3", "Track", "native-audio"))
	// Simulate the stale read-then-clear: the decision was made against the
	// audio track, then a game took over before the clear ran.
	st.SetActiveMedia(models.NewActiveMedia("SNES", "SNES", "game.sfc", "Game", "emulator"))

	cleared := st.ClearActiveMediaIf(func(media *models.ActiveMedia) bool {
		return media != nil && media.LauncherID == "native-audio"
	})

	assert.False(t, cleared)
	require.NotNil(t, st.ActiveMedia())
	assert.Equal(t, "Game", st.ActiveMedia().Name)
}

func TestZapScriptHold(t *testing.T) {
	t.Parallel()

	newState := func() *State {
		st, _ := NewState(mocks.NewMockPlatform(), "test-boot")
		return st
	}

	t.Run("hold disables until released", func(t *testing.T) {
		t.Parallel()
		st := newState()
		release := st.AcquireZapScriptHold()
		assert.False(t, st.RunZapScriptEnabled())
		release()
		assert.True(t, st.RunZapScriptEnabled())
	})

	t.Run("release twice does not release another hold", func(t *testing.T) {
		t.Parallel()
		st := newState()
		first := st.AcquireZapScriptHold()
		second := st.AcquireZapScriptHold()
		first()
		first()
		assert.False(t, st.RunZapScriptEnabled())
		second()
		assert.True(t, st.RunZapScriptEnabled())
	})

	t.Run("setting ignores holds", func(t *testing.T) {
		t.Parallel()
		st := newState()
		assert.True(t, st.RunZapScriptSetting())
		release := st.AcquireZapScriptHold()
		assert.True(t, st.RunZapScriptSetting(), "a hold does not change the user's setting")
		assert.False(t, st.RunZapScriptEnabled())
		st.SetRunZapScript(false)
		assert.False(t, st.RunZapScriptSetting())
		release()
		assert.False(t, st.RunZapScriptSetting())
	})

	t.Run("release keeps the user setting", func(t *testing.T) {
		t.Parallel()
		st := newState()
		st.SetRunZapScript(false)
		st.AcquireZapScriptHold()()
		assert.False(t, st.RunZapScriptEnabled())
		st.SetRunZapScript(true)
		assert.True(t, st.RunZapScriptEnabled())
	})
}

func TestReplacingForLaunch(t *testing.T) {
	t.Parallel()

	mockPlatform := mocks.NewMockPlatform()
	st, _ := NewState(mockPlatform, "test-boot-uuid")
	t.Cleanup(st.StopService)

	assert.False(t, st.ReplacingForLaunch(), "no launch in progress")

	st.SetActiveMedia(models.NewActiveMedia("NES", "NES", "a.nes", "A", "test-launcher"))
	end := st.BeginPrimaryLaunch()
	assert.True(t, st.ReplacingForLaunch(), "media stopped now is what the launch replaces")

	st.SetActiveMedia(nil)
	assert.True(t, st.ReplacingForLaunch())

	st.SetActiveMedia(models.NewActiveMedia("SNES", "SNES", "b.sfc", "B", "test-launcher"))
	assert.False(t, st.ReplacingForLaunch(), "once the launch's media starts, a stop ends that media")

	end()
	end()
	assert.False(t, st.ReplacingForLaunch())

	end = st.BeginPrimaryLaunch()
	assert.True(t, st.ReplacingForLaunch(), "a new launch starts replacing again")
	end()
	assert.False(t, st.ReplacingForLaunch())
}

func TestGetLastScanned_NilUntilScannedAndReturnsCopy(t *testing.T) {
	t.Parallel()
	mockPlatform := mocks.NewMockPlatform()
	state, _ := NewState(mockPlatform, "test-boot-uuid")

	assert.Nil(t, state.GetLastScanned())

	state.SetActiveCard(tokens.Token{})
	assert.Nil(t, state.GetLastScanned(), "a removal is not a scan")

	scanTime := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	state.SetActiveCard(tokens.Token{UID: "id", Text: "text", ScanTime: scanTime})

	first := state.GetLastScanned()
	require.NotNil(t, first)
	first.UID = "changed"
	first.Text = "changed"

	second := state.GetLastScanned()
	require.NotNil(t, second)
	assert.Equal(t, "id", second.UID)
	assert.Equal(t, "text", second.Text)
	assert.Equal(t, scanTime, second.ScanTime)
}

func TestNewStateWithNotifications_SendsToCallerQueue(t *testing.T) {
	t.Parallel()
	ns := make(chan models.Notification, NotificationQueueSize)
	state := NewStateWithNotifications(mocks.NewMockPlatform(), "test-boot-uuid", ns)
	t.Cleanup(state.StopService)

	state.SetActiveCard(tokens.Token{UID: "id", ScanTime: time.Now()})

	select {
	case notification := <-ns:
		assert.Equal(t, models.NotificationTokensAdded, notification.Method)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for tokens added notification")
	}
}
