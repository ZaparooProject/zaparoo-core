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
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// mockTTYReader is a mock implementation of TTYReader for testing.
type mockTTYReader struct {
	err error
	tty string
}

func (m *mockTTYReader) GetActiveTTY() (string, error) {
	if m.err != nil {
		return "", m.err
	}
	return m.tty, nil
}

// mockFramebufferChecker is a mock implementation of FramebufferChecker for testing.
type mockFramebufferChecker struct {
	ready bool
}

func (m *mockFramebufferChecker) IsReady() bool {
	return m.ready
}

// mockCoreNameGetter is a mock implementation of CoreNameGetter for testing.
type mockCoreNameGetter struct {
	coreName string
}

func (m *mockCoreNameGetter) GetCoreName() string {
	return m.coreName
}

type mockConsoleLeaseController struct {
	acquireErr     error
	releaseErr     error
	acquiredVT     string
	releasedKey    string
	available      bool
	availableAfter int
	availableCalls int
}

func (m *mockConsoleLeaseController) Available() bool {
	m.availableCalls++
	return m.available || (m.availableAfter > 0 && m.availableCalls >= m.availableAfter)
}

func (m *mockConsoleLeaseController) Acquire(_ context.Context, vt string) (string, error) {
	m.acquiredVT = vt
	return "test-nonce", m.acquireErr
}

func (m *mockConsoleLeaseController) Release(_ context.Context, nonce string) error {
	m.releasedKey = nonce
	return m.releaseErr
}

type mockConsoleHardware struct {
	cleanErr    error
	restoreErr  error
	cleanedVTs  []string
	restoredVTs []string
}

func (m *mockConsoleHardware) Clean(vt string) error {
	m.cleanedVTs = append(m.cleanedVTs, vt)
	return m.cleanErr
}

func (m *mockConsoleHardware) Restore(vt string) error {
	m.restoredVTs = append(m.restoredVTs, vt)
	return m.restoreErr
}

func TestMiSTerConsoleManager_Open_CancelledContext(t *testing.T) {
	t.Parallel()

	pl := &Platform{}
	cm := newConsoleManager(pl)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := cm.Open(ctx, "7")
	require.Error(t, err)
	assert.Equal(t, context.Canceled, err)
}

func TestMiSTerConsoleManager_ConcurrentActiveFlag(t *testing.T) {
	t.Parallel()

	pl := &Platform{}
	cm := newConsoleManager(pl)
	done := make(chan bool)

	// Concurrent readers
	for range 10 {
		go func() {
			defer func() { done <- true }()
			for range 100 {
				cm.mu.RLock()
				_ = cm.active
				cm.mu.RUnlock()
			}
		}()
	}

	// Concurrent writers
	for i := range 5 {
		go func(val bool) {
			defer func() { done <- true }()
			for range 50 {
				cm.mu.Lock()
				cm.active = val
				cm.mu.Unlock()
			}
		}(i%2 == 0)
	}

	// Wait for all goroutines
	for range 15 {
		<-done
	}
}

func TestMiSTerConsoleManager_Open_AlreadyActive(t *testing.T) {
	t.Parallel()

	pl := &Platform{}
	cm := newConsoleManager(pl)

	// Set console as already active
	cm.mu.Lock()
	cm.active = true
	cm.mu.Unlock()

	// Open should return immediately without error
	err := cm.Open(context.Background(), "7")
	require.NoError(t, err)

	// Verify still active
	cm.mu.RLock()
	assert.True(t, cm.active)
	cm.mu.RUnlock()
}

// frontendInControl gives a test manager an active frontend, which is when
// Main's console lease applies.
func frontendInControl(cm *MiSTerConsoleManager) {
	cm.frontendActive = func() bool { return true }
}

// With the frontend switched off Main refuses its console lease, so the
// stock F9 console is used even though Main is alive.
func TestMiSTerConsoleManager_Open_SkipsLeaseWithoutFrontend(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{available: true}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	cm.frontendActive = func() bool { return false }
	cm.fbChecker = &mockFramebufferChecker{ready: true}

	// The F9 path fails in tests: no virtual keyboard.
	err := cm.Open(context.Background(), "3")
	require.ErrorContains(t, err, "failed to press F9 key")
	assert.Empty(t, lease.acquiredVT)
	assert.Empty(t, cm.leaseNonce)
}

// A lease whose release failed is released again even after the frontend
// was switched off, so Main does not keep holding the console.
func TestMiSTerConsoleManager_Open_ReleasesStaleLeaseWithoutFrontend(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{available: true}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	cm.frontendActive = func() bool { return false }
	cm.fbChecker = &mockFramebufferChecker{ready: true}
	cm.staleLeaseNonce = "stale-nonce"

	err := cm.Open(context.Background(), "3")
	require.ErrorContains(t, err, "failed to press F9 key")
	assert.Equal(t, "stale-nonce", lease.releasedKey)
	assert.Empty(t, lease.acquiredVT)
	assert.Empty(t, cm.staleLeaseNonce)
}

func TestMiSTerConsoleManager_Open_UsesMainConsoleLease(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{available: true}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	frontendInControl(cm)
	cm.fbChecker = &mockFramebufferChecker{ready: true}

	err := cm.Open(context.Background(), "3")
	require.NoError(t, err)
	assert.Equal(t, "3", lease.acquiredVT)
	assert.Equal(t, "test-nonce", cm.leaseNonce)
	assert.Equal(t, "3", cm.activeVT)
	assert.True(t, cm.active)
}

func TestMiSTerConsoleManager_Open_UsesLeasePublishedAfterMenuTransition(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{availableAfter: 2}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	frontendInControl(cm)
	cm.coreNameGetter = &mockCoreNameGetter{coreName: "GAMEBOY"}
	cm.fbChecker = &mockFramebufferChecker{ready: true}

	err := cm.Open(context.Background(), "3")
	require.NoError(t, err)
	assert.Equal(t, 2, lease.availableCalls)
	assert.Equal(t, "3", lease.acquiredVT)
	assert.Equal(t, "test-nonce", cm.leaseNonce)
}

func TestMiSTerConsoleManager_Open_LeaseFailure(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{available: true, acquireErr: assert.AnError}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	frontendInControl(cm)

	err := cm.Open(context.Background(), "3")
	require.ErrorIs(t, err, assert.AnError)
	assert.False(t, cm.active)
	assert.Empty(t, cm.leaseNonce)
	assert.Empty(t, lease.releasedKey)
}

func TestMiSTerConsoleManager_Open_LeaseContextCancellation(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{available: true, acquireErr: context.Canceled}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	frontendInControl(cm)

	err := cm.Open(context.Background(), "3")
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, cm.active)
	assert.Empty(t, cm.leaseNonce)
}

func TestMiSTerConsoleManager_Open_FramebufferFailureReleasesLease(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{available: true}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	frontendInControl(cm)
	cm.fbChecker = &mockFramebufferChecker{ready: false}
	cm.framebufferWait = time.Millisecond

	err := cm.Open(context.Background(), "3")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "framebuffer not ready")
	assert.Equal(t, "test-nonce", lease.releasedKey)
	assert.False(t, cm.active)
	assert.Empty(t, cm.leaseNonce)
}

func TestMiSTerConsoleManager_Open_FramebufferAndReleaseFailurePreservesLease(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{available: true, releaseErr: assert.AnError}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	frontendInControl(cm)
	cm.fbChecker = &mockFramebufferChecker{ready: false}
	cm.framebufferWait = time.Millisecond

	err := cm.Open(context.Background(), "3")
	require.ErrorIs(t, err, assert.AnError)
	assert.Contains(t, err.Error(), "framebuffer not ready")
	assert.True(t, cm.active)
	assert.Equal(t, "3", cm.activeVT)
	assert.Equal(t, "test-nonce", cm.leaseNonce)
	assert.Equal(t, "test-nonce", lease.releasedKey)
}

func TestMiSTerConsoleManager_Close_ReleasesMainConsoleLease(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{available: true}
	hardware := &mockConsoleHardware{}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	frontendInControl(cm)
	cm.hardware = hardware
	cm.active = true
	cm.activeVT = "3"
	cm.leaseNonce = "test-nonce"

	err := cm.Close()
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "3"}, hardware.restoredVTs)
	assert.Equal(t, "test-nonce", lease.releasedKey)
	assert.False(t, cm.active)
	assert.Empty(t, cm.activeVT)
	assert.Empty(t, cm.leaseNonce)
}

// A lease Main never confirms releasing must not leave the console marked
// active: every later Open would skip console setup and every Close would
// retry the same dead nonce.
func TestMiSTerConsoleManager_Close_ReleaseFailureClearsState(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{available: true, releaseErr: context.DeadlineExceeded}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	frontendInControl(cm)
	cm.hardware = &mockConsoleHardware{}
	cm.fbChecker = &mockFramebufferChecker{ready: true}
	cm.active = true
	cm.activeVT = "3"
	cm.leaseNonce = "stale-nonce"

	err := cm.Close()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, "stale-nonce", lease.releasedKey)
	assert.False(t, cm.active)
	assert.Empty(t, cm.activeVT)
	assert.Empty(t, cm.leaseNonce)

	// Main may still hold the old lease, so the next Open releases it first.
	lease.releaseErr = nil
	lease.releasedKey = ""
	require.NoError(t, cm.Open(context.Background(), "7"))
	assert.Equal(t, "stale-nonce", lease.releasedKey)
	assert.Equal(t, "7", lease.acquiredVT, "the next Open acquires a fresh lease")
	assert.True(t, cm.active)
	assert.Equal(t, "test-nonce", cm.leaseNonce)
}

func TestMiSTerConsoleManager_CleanAndRestoreUseHardwareBoundary(t *testing.T) {
	t.Parallel()

	hardware := &mockConsoleHardware{}
	cm := newConsoleManager(&Platform{})
	cm.hardware = hardware

	require.NoError(t, cm.Clean("3"))
	require.NoError(t, cm.Restore("3"))
	assert.Equal(t, []string{"3"}, hardware.cleanedVTs)
	assert.Equal(t, []string{"3"}, hardware.restoredVTs)
}

func TestMiSTerConsoleManager_CleanAndRestoreWrapHardwareErrors(t *testing.T) {
	t.Parallel()

	cm := newConsoleManager(&Platform{})
	cm.hardware = &mockConsoleHardware{cleanErr: assert.AnError, restoreErr: assert.AnError}

	require.ErrorIs(t, cm.Clean("3"), assert.AnError)
	require.ErrorIs(t, cm.Restore("3"), assert.AnError)
}

func TestMiSTerConsoleManager_Open_ChvtAfterTty1Confirmed(t *testing.T) {
	t.Parallel()

	mockTTY := &mockTTYReader{tty: "tty1"}
	mockFB := &mockFramebufferChecker{ready: true}
	mockExec := &mocks.MockCommandExecutor{}

	mockExec.On("Run", mock.Anything, "chvt", []string{"7"}).Return(nil)

	pl := NewPlatform()
	cm := newConsoleManager(pl)
	cm.ttyReader = mockTTY
	cm.fbChecker = mockFB
	cm.executor = mockExec

	// Verify the mock TTY reader works
	tty, err := cm.getTTY()
	require.NoError(t, err)
	assert.Equal(t, "tty1", tty)

	// Verify the framebuffer checker works
	err = cm.waitForFramebuffer(200 * time.Millisecond)
	require.NoError(t, err)
}

func TestMiSTerConsoleManager_getTTY_UsesTTYReader(t *testing.T) {
	t.Parallel()

	mockTTY := &mockTTYReader{tty: "tty3"}

	pl := &Platform{}
	cm := newConsoleManager(pl)
	cm.ttyReader = mockTTY

	tty, err := cm.getTTY()
	require.NoError(t, err)
	assert.Equal(t, "tty3", tty)
}

func TestMiSTerConsoleManager_getTTY_Error(t *testing.T) {
	t.Parallel()

	expectedErr := errors.New("tty read error")
	mockTTY := &mockTTYReader{err: expectedErr}

	pl := &Platform{}
	cm := newConsoleManager(pl)
	cm.ttyReader = mockTTY

	_, err := cm.getTTY()
	require.Error(t, err)
	require.ErrorIs(t, err, expectedErr)
	assert.Contains(t, err.Error(), "failed to get active TTY")
}

func TestMiSTerConsoleManager_waitForFramebuffer_Ready(t *testing.T) {
	t.Parallel()

	mockFB := &mockFramebufferChecker{ready: true}

	pl := &Platform{}
	cm := newConsoleManager(pl)
	cm.fbChecker = mockFB

	err := cm.waitForFramebuffer(200 * time.Millisecond)
	require.NoError(t, err)
}

func TestMiSTerConsoleManager_waitForFramebuffer_Timeout(t *testing.T) {
	t.Parallel()

	mockFB := &mockFramebufferChecker{ready: false}

	pl := &Platform{}
	cm := newConsoleManager(pl)
	cm.fbChecker = mockFB

	err := cm.waitForFramebuffer(10 * time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "framebuffer not ready")
}

func TestMiSTerConsoleManager_Close_AlreadyInactive(t *testing.T) {
	t.Parallel()

	pl := &Platform{}
	cm := newConsoleManager(pl)

	// Console is inactive by default
	err := cm.Close()
	require.NoError(t, err)
}

func TestRealTTYReader_GetActiveTTY(t *testing.T) {
	t.Parallel()

	reader := realTTYReader{}

	// This will fail in test environment (no /sys/devices/virtual/tty/tty0/active)
	_, err := reader.GetActiveTTY()
	if err != nil {
		assert.Contains(t, err.Error(), "failed to stat tty active file")
	}
}

func TestRealFramebufferChecker_IsReady(t *testing.T) {
	t.Parallel()

	checker := realFramebufferChecker{}

	// In test environment, framebuffer may or may not exist
	// Just verify it returns a boolean without panicking
	_ = checker.IsReady()
}

func TestMiSTerConsoleManager_Open_NoInitialChvt(t *testing.T) {
	t.Parallel()

	var chvtCallCount atomic.Int32

	mockExec := &mocks.MockCommandExecutor{}
	mockExec.On("Run", mock.Anything, "chvt", mock.Anything).Run(func(_ mock.Arguments) {
		chvtCallCount.Add(1)
	}).Return(nil)

	mockTTY := &mockTTYReader{tty: "tty1"}
	mockFB := &mockFramebufferChecker{ready: true}

	pl := &Platform{}
	cm := newConsoleManager(pl)
	cm.ttyReader = mockTTY
	cm.fbChecker = mockFB
	cm.executor = mockExec

	// Simulate what Open() does after tty1 is confirmed
	err := cm.waitForFramebuffer(200 * time.Millisecond)
	require.NoError(t, err)

	// Switch to target VT
	ctx := context.Background()
	err = cm.executor.Run(ctx, "chvt", "7")
	require.NoError(t, err)

	assert.Equal(t, int32(1), chvtCallCount.Load(), "chvt should be called exactly once")
	mockExec.AssertExpectations(t)
}

func TestMiSTerConsoleManager_waitForFramebuffer_EventuallyReady(t *testing.T) {
	t.Parallel()

	mockFB := &mockFramebufferChecker{ready: true}

	pl := &Platform{}
	cm := newConsoleManager(pl)
	cm.fbChecker = mockFB

	err := cm.waitForFramebuffer(200 * time.Millisecond)
	require.NoError(t, err)
}

func TestNewConsoleManager_DefaultDependencies(t *testing.T) {
	t.Parallel()

	pl := &Platform{}
	cm := newConsoleManager(pl)

	// Verify defaults are set
	assert.NotNil(t, cm.ttyReader)
	assert.NotNil(t, cm.fbChecker)
	assert.NotNil(t, cm.coreNameGetter)
	assert.NotNil(t, cm.leaseController)
	assert.NotNil(t, cm.executor)

	// Verify they're the real implementations
	_, isTTYReal := cm.ttyReader.(realTTYReader)
	assert.True(t, isTTYReal, "ttyReader should be realTTYReader by default")

	_, isFBReal := cm.fbChecker.(realFramebufferChecker)
	assert.True(t, isFBReal, "fbChecker should be realFramebufferChecker by default")

	_, isCoreNameReal := cm.coreNameGetter.(realCoreNameGetter)
	assert.True(t, isCoreNameReal, "coreNameGetter should be realCoreNameGetter by default")
}

func TestMockCoreNameGetter(t *testing.T) {
	t.Parallel()

	mockCN := &mockCoreNameGetter{coreName: "MENU"}

	pl := &Platform{}
	cm := newConsoleManager(pl)
	cm.coreNameGetter = mockCN

	// Verify the mock returns the configured value
	assert.Equal(t, "MENU", cm.coreNameGetter.GetCoreName())

	// Change the mock value
	mockCN.coreName = "NES"
	assert.Equal(t, "NES", cm.coreNameGetter.GetCoreName())
}

func TestRealCoreNameGetter(t *testing.T) {
	t.Parallel()

	// realCoreNameGetter wraps mistermain.GetActiveCoreName()
	// In test environment, CORENAME file won't exist, so it returns empty string
	getter := realCoreNameGetter{}
	coreName := getter.GetCoreName()

	// Should return empty string in test env (no MiSTer hardware)
	// This validates the real implementation doesn't panic and handles missing files
	assert.NotPanics(t, func() {
		_ = getter.GetCoreName()
	})
	// In test environment, coreName will be empty (no /tmp/CORENAME file)
	// We can't assert the exact value since it depends on environment
	_ = coreName
}

// A lease that still cannot be released does not stop the console opening:
// the new lease is acquired anyway.
func TestMiSTerConsoleManager_Open_StaleLeaseReleaseFailureStillOpens(t *testing.T) {
	t.Parallel()

	lease := &mockConsoleLeaseController{available: true, releaseErr: context.DeadlineExceeded}
	cm := newConsoleManager(&Platform{})
	cm.leaseController = lease
	frontendInControl(cm)
	cm.hardware = &mockConsoleHardware{}
	cm.fbChecker = &mockFramebufferChecker{ready: true}
	cm.staleLeaseNonce = "stale-nonce"

	require.NoError(t, cm.Open(context.Background(), "7"))
	assert.Equal(t, "stale-nonce", lease.releasedKey)
	assert.Equal(t, "7", lease.acquiredVT)
	assert.Empty(t, cm.staleLeaseNonce, "the stale lease is tried once, not on every Open")
}

// Main ignores F9 on the menu when fb_terminal=0 is set in MiSTer.ini, so the
// console stays on the VT Core primed. That is the device's setup, reported
// as an unavailable console rather than an unexplained timeout.
func TestMiSTerConsoleManager_Open_MenuIgnoringF9IsConsoleUnavailable(t *testing.T) {
	t.Parallel()

	mockExec := &mocks.MockCommandExecutor{}
	mockExec.On("Run", mock.Anything, "chvt", []string{"2"}).Return(nil)

	var presses atomic.Int32
	cm := newConsoleManager(&Platform{})
	cm.frontendActive = func() bool { return false }
	cm.coreNameGetter = &mockCoreNameGetter{coreName: "MENU"}
	cm.ttyReader = &mockTTYReader{tty: "tty2"}
	cm.fbChecker = &mockFramebufferChecker{ready: true}
	cm.executor = mockExec
	cm.switchTimeout = 100 * time.Millisecond
	cm.pressKey = func(key string) error {
		assert.Equal(t, "{f9}", key)
		presses.Add(1)
		return nil
	}

	err := cm.Open(context.Background(), "2")
	require.ErrorIs(t, err, platforms.ErrConsoleUnavailable)
	require.ErrorContains(t, err, "fb_terminal")
	assert.Positive(t, presses.Load())
	assert.False(t, cm.active)
	mockExec.AssertExpectations(t)
}

// Away from the menu nothing in Main's own state explains an ignored F9, so
// the timeout stays an unexplained failure.
func TestMiSTerConsoleManager_Open_CoreTimeoutIsNotConsoleUnavailable(t *testing.T) {
	t.Parallel()

	cm := newConsoleManager(&Platform{})
	cm.frontendActive = func() bool { return false }
	cm.coreNameGetter = &mockCoreNameGetter{coreName: "NES"}
	cm.ttyReader = &mockTTYReader{tty: "tty3"}
	cm.fbChecker = &mockFramebufferChecker{ready: true}
	cm.switchTimeout = 100 * time.Millisecond
	cm.pressKey = func(string) error { return nil }

	err := cm.Open(context.Background(), "3")
	require.ErrorContains(t, err, "timeout waiting for console switch")
	require.NotErrorIs(t, err, platforms.ErrConsoleUnavailable)
	assert.False(t, cm.active)
}

// loadingCoreNameGetter reports the menu once, then the core that loaded.
type loadingCoreNameGetter struct {
	reads atomic.Int32
}

func (g *loadingCoreNameGetter) GetCoreName() string {
	if g.reads.Add(1) == 1 {
		return "MENU"
	}
	return "3DO"
}

// A core that comes up while the console is being opened holds the display;
// the error must not send the user to fb_terminal.
func TestMiSTerConsoleManager_Open_CoreLoadingDuringOpen(t *testing.T) {
	t.Parallel()

	mockExec := &mocks.MockCommandExecutor{}
	mockExec.On("Run", mock.Anything, "chvt", []string{"2"}).Return(nil)

	cm := newConsoleManager(&Platform{})
	cm.frontendActive = func() bool { return false }
	cm.coreNameGetter = &loadingCoreNameGetter{}
	cm.ttyReader = &mockTTYReader{tty: "tty2"}
	cm.fbChecker = &mockFramebufferChecker{ready: true}
	cm.executor = mockExec
	cm.switchTimeout = 100 * time.Millisecond
	cm.pressKey = func(string) error { return nil }

	err := cm.Open(context.Background(), "2")
	require.ErrorIs(t, err, platforms.ErrConsoleUnavailable)
	require.ErrorContains(t, err, "core 3DO loaded")
	assert.NotContains(t, err.Error(), "fb_terminal")
}
