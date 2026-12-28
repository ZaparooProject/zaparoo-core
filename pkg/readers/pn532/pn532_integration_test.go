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

package pn532

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/go-pn532"
	"github.com/ZaparooProject/go-pn532/detection"
	"github.com/ZaparooProject/go-pn532/polling"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/testutils"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const writeConcurrencyTestDeadline = time.Second

type writeResult struct {
	token *tokens.Token
	err   error
}

// mockTransport is a mock implementation of pn532.Transport for testing.
type mockTransport struct{}

func (*mockTransport) Close() error {
	return nil
}

func (*mockTransport) IsConnected() bool {
	return true
}

func (*mockTransport) SendCommand(_ context.Context, _ byte, _ []byte) ([]byte, error) {
	return []byte{}, nil
}

func (*mockTransport) SetTimeout(_ time.Duration) error {
	return nil
}

func (*mockTransport) Type() pn532.TransportType {
	return pn532.TransportUART
}

// mockPN532Device is a mock implementation of PN532Device for testing.
type mockPN532Device struct {
	initErr       error
	setTimeoutErr error
	closeErr      error
	onClose       func()
	gainErr       error
	gains         []int
	timeoutSet    time.Duration
	initCalled    bool
	closeCalled   bool
}

func (m *mockPN532Device) Init(_ context.Context) error {
	m.initCalled = true
	return m.initErr
}

func (m *mockPN532Device) SetTimeout(timeout time.Duration) error {
	m.timeoutSet = timeout
	return m.setTimeoutErr
}

func (m *mockPN532Device) SetReceiverGain(_ context.Context, gain int) error {
	m.gains = append(m.gains, gain)
	return m.gainErr
}

func (m *mockPN532Device) Close() error {
	m.closeCalled = true
	if m.onClose != nil {
		m.onClose()
	}
	return m.closeErr
}

// mockTag is a mock implementation of pn532.Tag for testing.
type mockTag struct {
	writeNDEFFunc   func(context.Context, *pn532.NDEFMessage) error
	writeNDEFErr    error
	lastNDEFMessage *pn532.NDEFMessage
	uid             string
	tagType         pn532.TagType
	writeNDEFCalled bool
}

func (m *mockTag) UID() string {
	return m.uid
}

func (*mockTag) UIDBytes() []byte {
	return []byte{}
}

func (m *mockTag) Type() pn532.TagType {
	return m.tagType
}

func (*mockTag) ReadBlock(_ context.Context, _ uint8) ([]byte, error) {
	return nil, nil
}

func (*mockTag) WriteBlock(_ context.Context, _ uint8, _ []byte) error {
	return nil
}

func (*mockTag) ReadNDEF(_ context.Context) (*pn532.NDEFMessage, error) {
	return nil, assert.AnError
}

func (m *mockTag) WriteNDEF(ctx context.Context, message *pn532.NDEFMessage) error {
	m.writeNDEFCalled = true
	m.lastNDEFMessage = message
	if m.writeNDEFFunc != nil {
		return m.writeNDEFFunc(ctx, message)
	}
	return m.writeNDEFErr
}

func (*mockTag) ReadText(_ context.Context) (string, error) {
	return "", nil
}

func (*mockTag) WriteText(_ context.Context, _ string) error {
	return nil
}

func (*mockTag) DebugInfo(_ context.Context) string {
	return "mockTag"
}

func (*mockTag) Summary() string {
	return "mockTag summary"
}

// mockPollingSession is a mock implementation of PollingSession for testing.
type mockPollingSession struct {
	mockTag                     pn532.Tag
	writeToNextTagWithRetryErr  error // Error to return before invoking callback
	writeToNextTagWithRetryFunc func(context.Context, context.Context, func(context.Context, pn532.Tag) error) error
	startFunc                   func(ctx context.Context) error
	closeFunc                   func() error
	onCardDetected              func(context.Context, *pn532.DetectedTag) error
	onCardRemoved               func()
	onCardChanged               func(context.Context, *pn532.DetectedTag) error
	onFeliCaUnavailable         func(err error)
	closeCalled                 bool
	setCallbacksCalled          bool
}

func (m *mockPollingSession) Start(ctx context.Context) error {
	if m.startFunc != nil {
		return m.startFunc(ctx)
	}
	<-ctx.Done()
	return ctx.Err()
}

func (m *mockPollingSession) Close() error {
	m.closeCalled = true
	if m.closeFunc != nil {
		return m.closeFunc()
	}
	return nil
}

func (m *mockPollingSession) SetOnCardDetected(callback func(context.Context, *pn532.DetectedTag) error) {
	m.onCardDetected = callback
	m.setCallbacksCalled = true
}

func (m *mockPollingSession) SetOnCardRemoved(callback func()) {
	m.onCardRemoved = callback
}

func (m *mockPollingSession) SetOnCardChanged(callback func(context.Context, *pn532.DetectedTag) error) {
	m.onCardChanged = callback
}

func (m *mockPollingSession) SetOnFeliCaUnavailable(callback func(err error)) {
	m.onFeliCaUnavailable = callback
}

func (m *mockPollingSession) WriteToNextTag(
	_ context.Context,
	writeCtx context.Context,
	_ time.Duration,
	writeFunc func(context.Context, pn532.Tag) error,
) error {
	// If a mock tag is provided, invoke the callback
	if m.mockTag != nil {
		return writeFunc(writeCtx, m.mockTag)
	}
	return nil
}

func (m *mockPollingSession) WriteToNextTagWithRetry(
	ctx context.Context,
	writeCtx context.Context,
	_ time.Duration,
	_ int,
	writeFunc func(context.Context, pn532.Tag) error,
) error {
	if m.writeToNextTagWithRetryFunc != nil {
		return m.writeToNextTagWithRetryFunc(ctx, writeCtx, writeFunc)
	}
	// Return session-level error if configured (before invoking callback)
	if m.writeToNextTagWithRetryErr != nil {
		return m.writeToNextTagWithRetryErr
	}
	// If a mock tag is provided, invoke the callback
	if m.mockTag != nil {
		return writeFunc(writeCtx, m.mockTag)
	}
	return nil
}

// TestOpen_SessionErrorWithActiveToken tests the fix for issue #326.
// When session.Start() returns an error (not context.Canceled) and there's an active token,
// ReaderError should be set to true to prevent triggering on_remove hooks.
func TestOpen_SessionErrorWithActiveToken(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)
	scanQueue := testutils.CreateTestScanChannel(t)

	mockDevice := &mockPN532Device{}
	mockSession := &mockPollingSession{}

	// Track whether we've detected a tag
	tagDetected := false

	// Session start function:
	// 1. Trigger onCardDetected callback to set active token
	// 2. Return error to simulate session failure
	mockSession.startFunc = func(ctx context.Context) error {
		if mockSession.onCardDetected != nil && !tagDetected {
			tagDetected = true
			// Simulate tag detection
			tag := &pn532.DetectedTag{
				Type:       pn532.TagTypeNTAG,
				UID:        "test-uid-session-error",
				TargetData: []byte{0x01, 0x02, 0x03},
			}
			_ = mockSession.onCardDetected(ctx, tag)
		}
		// Wait a bit then return error (not context.Canceled)
		time.Sleep(100 * time.Millisecond)
		return assert.AnError
	}

	// Transport factory returns mock transport
	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}

	// Device factory returns mock device
	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return mockDevice, nil
	}

	// Session factory returns mock session
	reader.sessionFactory = func(_ PN532Device, _ *polling.Config) PollingSession {
		return mockSession
	}

	device := config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	err := reader.Open(device, scanQueue, readers.OpenOpts{})
	require.NoError(t, err)
	defer func() {
		_ = reader.Close()
	}()

	// First scan: token detected
	scan1 := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
	assert.NotNil(t, scan1.Token)
	assert.Equal(t, "test-uid-session-error", scan1.Token.UID)
	assert.NotEmpty(t, scan1.Token.ReaderID, "ReaderID must be set on tokens from hardware readers")
	assert.False(t, scan1.ReaderError)

	// Second scan: session error with active token
	// This tests the fix for issue #326 - ReaderError should be true
	scan2 := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
	assert.Nil(t, scan2.Token, "token should be nil on reader error")
	assert.True(t, scan2.ReaderError, "ReaderError should be true to prevent on_remove execution")

	// Verify device and session were initialized correctly
	assert.True(t, mockDevice.initCalled, "device Init should be called")
	assert.Equal(t, deviceTimeout, mockDevice.timeoutSet)
	assert.True(t, mockSession.setCallbacksCalled, "session callbacks should be set")
}

// TestOpen_SessionErrorWithoutActiveToken verifies that ReaderError is sent
// even when there's no active token, to cancel any pending exit timers.
func TestOpen_SessionErrorWithoutActiveToken(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)
	scanQueue := testutils.CreateTestScanChannel(t)

	mockDevice := &mockPN532Device{}
	mockSession := &mockPollingSession{}

	// Session start function returns error immediately (no tag detected)
	mockSession.startFunc = func(_ context.Context) error {
		time.Sleep(100 * time.Millisecond)
		return assert.AnError
	}

	// Transport factory returns mock transport
	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}

	// Device factory returns mock device
	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return mockDevice, nil
	}

	// Session factory returns mock session
	reader.sessionFactory = func(_ PN532Device, _ *polling.Config) PollingSession {
		return mockSession
	}

	device := config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	err := reader.Open(device, scanQueue, readers.OpenOpts{})
	require.NoError(t, err)
	defer func() {
		_ = reader.Close()
	}()

	// ReaderError should still be sent to cancel any pending exit timers
	scan := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
	assert.Nil(t, scan.Token)
	assert.True(t, scan.ReaderError, "ReaderError should be sent even without active token")
}

// TestOpen_SessionErrorAfterRemoval is a regression test for the race condition
// where unplugging the reader causes: 1) card removal callback, 2) session error.
// ReaderError must be sent to cancel the exit timer started by the removal.
func TestOpen_SessionErrorAfterRemoval(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)
	scanQueue := testutils.CreateTestScanChannel(t)

	mockDevice := &mockPN532Device{}
	mockSession := &mockPollingSession{}

	// Simulate the race condition:
	// 1. Tag detected
	// 2. Tag removal callback fires (clears lastToken)
	// 3. Session error occurs
	mockSession.startFunc = func(ctx context.Context) error {
		if mockSession.onCardDetected != nil {
			tag := &pn532.DetectedTag{
				Type:       pn532.TagTypeNTAG,
				UID:        "race-condition-uid",
				TargetData: []byte{0x01},
			}
			_ = mockSession.onCardDetected(ctx, tag)
		}

		time.Sleep(50 * time.Millisecond)

		// Card removal fires first (simulates go-pn532 interpreting disconnect as removal)
		if mockSession.onCardRemoved != nil {
			mockSession.onCardRemoved()
		}

		time.Sleep(50 * time.Millisecond)

		// Then session error occurs
		return assert.AnError
	}

	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}
	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return mockDevice, nil
	}
	reader.sessionFactory = func(_ PN532Device, _ *polling.Config) PollingSession {
		return mockSession
	}

	device := config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	err := reader.Open(device, scanQueue, readers.OpenOpts{})
	require.NoError(t, err)
	defer func() {
		_ = reader.Close()
	}()

	// 1. Token detected
	scan1 := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
	assert.NotNil(t, scan1.Token)
	assert.Equal(t, "race-condition-uid", scan1.Token.UID)

	// 2. Normal removal (would start exit timer in hold mode)
	scan2 := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
	assert.Nil(t, scan2.Token)
	assert.False(t, scan2.ReaderError)

	// 3. Session error sends ReaderError to cancel exit timer
	scan3 := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
	assert.Nil(t, scan3.Token)
	assert.True(t, scan3.ReaderError, "ReaderError must be sent to cancel pending exit timer")
}

// TestOpen_SessionContextCanceled verifies that context.Canceled errors
// do NOT trigger ReaderError (normal shutdown).
func TestOpen_SessionContextCanceled(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)
	scanQueue := testutils.CreateTestScanChannel(t)

	mockDevice := &mockPN532Device{}
	mockSession := &mockPollingSession{}

	// Session respects context cancellation
	mockSession.startFunc = func(ctx context.Context) error {
		<-ctx.Done()
		return context.Canceled
	}

	// Transport factory returns mock transport
	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}

	// Device factory returns mock device
	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return mockDevice, nil
	}

	// Session factory returns mock session
	reader.sessionFactory = func(_ PN532Device, _ *polling.Config) PollingSession {
		return mockSession
	}

	device := config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	err := reader.Open(device, scanQueue, readers.OpenOpts{})
	require.NoError(t, err)

	// Close reader (triggers context cancellation)
	err = reader.Close()
	require.NoError(t, err)

	// No ReaderError scan should be sent (context.Canceled is expected)
	testutils.AssertNoScan(t, scanQueue, 500*time.Millisecond)

	// Verify session was closed
	assert.True(t, mockSession.closeCalled, "session Close should be called")
}

// TestOpen_TagDetectionAndRemoval tests normal tag detection and removal flow.
func TestOpen_TagDetectionAndRemoval(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)
	scanQueue := testutils.CreateTestScanChannel(t)

	mockDevice := &mockPN532Device{}
	mockSession := &mockPollingSession{}

	// Session start function simulates: tag detected → tag removed → context canceled
	mockSession.startFunc = func(ctx context.Context) error {
		if mockSession.onCardDetected != nil {
			// Simulate tag detection
			tag := &pn532.DetectedTag{
				Type:       pn532.TagTypeNTAG,
				UID:        "ntag-uid-123",
				TargetData: []byte{0x01, 0x02, 0x03},
			}
			_ = mockSession.onCardDetected(ctx, tag)

			// Wait a bit then simulate tag removal
			time.Sleep(100 * time.Millisecond)
			if mockSession.onCardRemoved != nil {
				mockSession.onCardRemoved()
			}
		}

		// Wait for context cancellation
		<-ctx.Done()
		return ctx.Err()
	}

	// Transport factory returns mock transport
	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}

	// Device factory returns mock device
	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return mockDevice, nil
	}

	// Session factory returns mock session
	reader.sessionFactory = func(_ PN532Device, _ *polling.Config) PollingSession {
		return mockSession
	}

	device := config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	err := reader.Open(device, scanQueue, readers.OpenOpts{})
	require.NoError(t, err)
	defer func() {
		_ = reader.Close()
	}()

	// First scan: token detected
	scan1 := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
	assert.NotNil(t, scan1.Token)
	assert.Equal(t, "ntag-uid-123", scan1.Token.UID)
	assert.Equal(t, tokens.TypeNTAG, scan1.Token.Type)
	assert.NotEmpty(t, scan1.Token.ReaderID, "ReaderID must be set on tokens from hardware readers")
	assert.False(t, scan1.ReaderError)

	// Second scan: token removed
	scan2 := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
	assert.Nil(t, scan2.Token, "token should be nil on removal")
	assert.False(t, scan2.ReaderError, "ReaderError should be false for normal removal")
}

// TestOpen_TagChanged tests the OnCardChanged callback flow.
func TestOpen_TagChanged(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)
	scanQueue := testutils.CreateTestScanChannel(t)

	mockDevice := &mockPN532Device{}
	mockSession := &mockPollingSession{}

	// Session start function simulates: tag1 detected → tag1 changed to tag2
	mockSession.startFunc = func(ctx context.Context) error {
		if mockSession.onCardDetected != nil {
			// Simulate first tag detection
			tag1 := &pn532.DetectedTag{
				Type:       pn532.TagTypeNTAG,
				UID:        "ntag-uid-first",
				TargetData: []byte{0x01, 0x02, 0x03},
			}
			_ = mockSession.onCardDetected(ctx, tag1)

			// Wait a bit then simulate tag change
			time.Sleep(100 * time.Millisecond)
			if mockSession.onCardChanged != nil {
				tag2 := &pn532.DetectedTag{
					Type:       pn532.TagTypeMIFARE,
					UID:        "mifare-uid-second",
					TargetData: []byte{0x04, 0x05, 0x06},
				}
				_ = mockSession.onCardChanged(ctx, tag2)
			}
		}

		// Wait for context cancellation
		<-ctx.Done()
		return ctx.Err()
	}

	// Transport factory returns mock transport
	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}

	// Device factory returns mock device
	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return mockDevice, nil
	}

	// Session factory returns mock session
	reader.sessionFactory = func(_ PN532Device, _ *polling.Config) PollingSession {
		return mockSession
	}

	device := config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	err := reader.Open(device, scanQueue, readers.OpenOpts{})
	require.NoError(t, err)
	defer func() {
		_ = reader.Close()
	}()

	// First scan: first tag detected
	scan1 := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
	assert.NotNil(t, scan1.Token)
	assert.Equal(t, "ntag-uid-first", scan1.Token.UID)
	assert.Equal(t, tokens.TypeNTAG, scan1.Token.Type)

	// Second scan: tag changed
	scan2 := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
	assert.NotNil(t, scan2.Token)
	assert.Equal(t, "mifare-uid-second", scan2.Token.UID)
	assert.Equal(t, tokens.TypeMifare, scan2.Token.Type)
}

// TestClose tests that Close() properly cancels context and closes session.
func TestClose(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)
	scanQueue := testutils.CreateTestScanChannel(t)

	mockDevice := &mockPN532Device{}
	mockSession := &mockPollingSession{}

	// Session waits for context cancellation
	mockSession.startFunc = func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}

	// Transport factory returns mock transport
	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}

	// Device factory returns mock device
	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return mockDevice, nil
	}

	// Session factory returns mock session
	reader.sessionFactory = func(_ PN532Device, _ *polling.Config) PollingSession {
		return mockSession
	}

	device := config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	err := reader.Open(device, scanQueue, readers.OpenOpts{})
	require.NoError(t, err)

	// Verify reader is connected
	assert.True(t, reader.Connected())

	// Close the reader
	err = reader.Close()
	require.NoError(t, err)

	// Verify session was closed
	assert.True(t, mockSession.closeCalled, "session Close should be called")

	// Verify reader is disconnected
	assert.False(t, reader.Connected())
}

// TestOpen_DeviceInitError verifies that device initialization errors are handled correctly.
func TestOpen_DeviceInitError(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)
	scanQueue := testutils.CreateTestScanChannel(t)

	mockDevice := &mockPN532Device{
		initErr: assert.AnError,
	}

	// Transport factory returns mock transport
	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}

	// Device factory returns mock device with init error
	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return mockDevice, nil
	}

	device := config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	err := reader.Open(device, scanQueue, readers.OpenOpts{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to initialize PN532 device")
	assert.True(t, mockDevice.initCalled)
	assert.True(t, mockDevice.closeCalled, "device should be closed on init error")
}

// TestOpen_DeviceInitError_Probing verifies that device initialization errors during
// auto-detection probing still return errors correctly.
func TestOpen_DeviceInitError_Probing(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)
	scanQueue := testutils.CreateTestScanChannel(t)

	mockDevice := &mockPN532Device{
		initErr: assert.AnError,
	}

	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}

	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return mockDevice, nil
	}

	device := config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	err := reader.Open(device, scanQueue, readers.OpenOpts{Probing: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to initialize PN532 device")
	assert.True(t, mockDevice.initCalled)
	assert.True(t, mockDevice.closeCalled, "device should be closed on init error")
}

// TestWriteWithContext_Success tests successful write operation that creates result token
// with UID and Type from the tag.
func TestWriteWithContext_Success(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)

	// Create mock tag with specific UID and type
	mockNTAGTag := &mockTag{
		uid:     "test-uid-123",
		tagType: pn532.TagTypeNTAG,
	}

	// Create mock session that will invoke the write callback
	mockSession := &mockPollingSession{
		mockTag: mockNTAGTag,
	}

	// Set up reader with mock session
	reader.session = mockSession
	reader.deviceInfo = config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	// Perform write operation
	ctx := context.Background()
	text := "test-text-content"
	token, err := reader.WriteWithContext(ctx, text)

	// Verify write succeeded
	require.NoError(t, err)
	require.NotNil(t, token)

	// Verify token has UID from tag
	assert.Equal(t, "test-uid-123", token.UID, "token should have UID from tag.UID()")

	// Verify token has Type from convertTagType
	assert.Equal(t, tokens.TypeNTAG, token.Type, "token should have Type from convertTagType()")

	// Verify token has correct text
	assert.Equal(t, text, token.Text, "token should have the written text")

	// Verify token has correct source
	assert.Equal(t, tokens.SourceReader, token.Source, "token should have correct source")

	// Verify NDEF was written to tag
	assert.True(t, mockNTAGTag.writeNDEFCalled, "WriteNDEFWithContext should be called")
	require.NotNil(t, mockNTAGTag.lastNDEFMessage, "NDEF message should be written")
	require.Len(t, mockNTAGTag.lastNDEFMessage.Records, 1, "should have one NDEF record")
	assert.Equal(t, pn532.NDEFTypeText, mockNTAGTag.lastNDEFMessage.Records[0].Type)
	assert.Equal(t, text, mockNTAGTag.lastNDEFMessage.Records[0].Text)

	// A card-changed callback can race the API's wroteToken update. The reader
	// must suppress it until removal so old or partially rewritten NDEF never runs.
	scanQueue := make(chan readers.Scan, 1)
	detected := &pn532.DetectedTag{Type: pn532.TagTypeNTAG, UID: mockNTAGTag.uid}
	require.NoError(t, reader.handleTagDetected(ctx, detected, sendTo(scanQueue)))
	select {
	case scan := <-scanQueue:
		t.Fatalf("unexpected scan during post-write suppression: %+v", scan)
	default:
	}

	reader.handleTagRemoved(sendTo(scanQueue))
	removal := <-scanQueue
	assert.Nil(t, removal.Token)
	assert.Equal(t, reader.ReaderID(), removal.ReaderID)
	assert.True(t, removal.WrittenTagRemoved)
	assert.False(t, reader.suppressingTagScans())
}

func TestWriteWithContext_RemovalBeforeCompletionDoesNotSuppressNextTag(t *testing.T) {
	t.Parallel()

	writeStarted := make(chan struct{})
	finishWrite := make(chan struct{})
	tag := &mockTag{
		uid: "written-tag", tagType: pn532.TagTypeNTAG,
		writeNDEFFunc: func(_ context.Context, _ *pn532.NDEFMessage) error {
			close(writeStarted)
			<-finishWrite
			return nil
		},
	}
	reader := NewReader(&config.Instance{})
	reader.session = &mockPollingSession{mockTag: tag}
	reader.deviceInfo = config.ReadersConnect{Driver: "pn532", Path: "/dev/test"}
	scanQueue := make(chan readers.Scan, 2)

	writeDone := make(chan writeResult, 1)
	go func() {
		token, err := reader.WriteWithContext(t.Context(), "new text")
		writeDone <- writeResult{token: token, err: err}
	}()
	<-writeStarted

	removalDone := make(chan struct{})
	go func() {
		reader.handleTagRemoved(sendTo(scanQueue))
		close(removalDone)
	}()
	var removal readers.Scan
	removalBeforeCompletion := false
	select {
	case removal = <-scanQueue:
		removalBeforeCompletion = true
	case <-time.After(writeConcurrencyTestDeadline):
	}

	close(finishWrite)
	result := <-writeDone
	require.NoError(t, result.err)
	require.NotNil(t, result.token)
	if !removalBeforeCompletion {
		select {
		case removal = <-scanQueue:
		case <-time.After(writeConcurrencyTestDeadline):
			t.Fatal("tag removal did not complete after write")
		}
	}
	select {
	case <-removalDone:
	case <-time.After(writeConcurrencyTestDeadline):
		t.Fatal("tag removal callback did not return")
	}

	assert.True(t, removalBeforeCompletion, "removal must not wait for write completion")
	assert.False(t, removal.WrittenTagRemoved)
	assert.False(t, reader.writingTag)
	assert.False(t, reader.tagRemovedDuringWrite)
	assert.False(t, reader.suppressingTagScans())

	nextTag := &pn532.DetectedTag{
		Type: pn532.TagTypeNTAG, UID: "next-tag", TargetData: []byte("next"),
	}
	require.NoError(t, reader.handleTagDetected(t.Context(), nextTag, sendTo(scanQueue)))
	select {
	case scan := <-scanQueue:
		require.NotNil(t, scan.Token)
		assert.Equal(t, "next-tag", scan.Token.UID)
	case <-time.After(writeConcurrencyTestDeadline):
		t.Fatal("subsequent tag remained suppressed after pre-completion removal")
	}
}

func TestWriteWithContext_RemovalWhileWaitingForTargetPreservesSuppression(t *testing.T) {
	t.Parallel()

	writeStarted := make(chan struct{})
	finishWrite := make(chan struct{})
	tag := &mockTag{uid: "written-tag", tagType: pn532.TagTypeNTAG}
	reader := NewReader(&config.Instance{})
	reader.session = &mockPollingSession{
		writeToNextTagWithRetryFunc: func(
			_ context.Context,
			writeCtx context.Context,
			writeFunc func(context.Context, pn532.Tag) error,
		) error {
			close(writeStarted)
			<-finishWrite
			return writeFunc(writeCtx, tag)
		},
	}
	reader.deviceInfo = config.ReadersConnect{Driver: "pn532", Path: "/dev/test"}
	scanQueue := make(chan readers.Scan, 1)

	writeDone := make(chan writeResult, 1)
	go func() {
		token, err := reader.WriteWithContext(t.Context(), "new text")
		writeDone <- writeResult{token: token, err: err}
	}()
	<-writeStarted

	removalDone := make(chan struct{})
	go func() {
		reader.handleTagRemoved(sendTo(scanQueue))
		close(removalDone)
	}()
	removalBeforeCompletion := false
	select {
	case removal := <-scanQueue:
		assert.False(t, removal.WrittenTagRemoved)
		removalBeforeCompletion = true
	case <-time.After(writeConcurrencyTestDeadline):
	}

	close(finishWrite)
	result := <-writeDone
	require.NoError(t, result.err)
	require.NotNil(t, result.token)
	if !removalBeforeCompletion {
		select {
		case <-scanQueue:
		case <-time.After(writeConcurrencyTestDeadline):
			t.Fatal("tag removal did not complete after write")
		}
	}
	select {
	case <-removalDone:
	case <-time.After(writeConcurrencyTestDeadline):
		t.Fatal("tag removal callback did not return")
	}
	assert.True(t, removalBeforeCompletion, "active write must not hold the reader lifecycle lock")
	assert.True(t, reader.suppressingTagScans())

	detected := &pn532.DetectedTag{Type: pn532.TagTypeNTAG, UID: tag.uid}
	require.NoError(t, reader.handleTagDetected(t.Context(), detected, sendTo(scanQueue)))
	select {
	case scan := <-scanQueue:
		t.Fatalf("unexpected scan after successful write: %+v", scan)
	case <-time.After(writeConcurrencyTestDeadline):
	}

	reader.handleTagRemoved(sendTo(scanQueue))
	assert.True(t, (<-scanQueue).WrittenTagRemoved)
}

// TestWriteWithContext_DifferentTagTypes tests that different tag types are converted correctly
// via convertTagType() method.
func TestWriteWithContext_DifferentTagTypes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	tests := []struct {
		pn532TagType      pn532.TagType
		expectedTokenType string
		name              string
		description       string
	}{
		{
			name:              "NTAG tag type",
			pn532TagType:      pn532.TagTypeNTAG,
			expectedTokenType: tokens.TypeNTAG,
			description:       "NTAG should convert to TypeNTAG",
		},
		{
			name:              "MIFARE tag type",
			pn532TagType:      pn532.TagTypeMIFARE,
			expectedTokenType: tokens.TypeMifare,
			description:       "MIFARE should convert to TypeMifare",
		},
		{
			name:              "FeliCa tag type",
			pn532TagType:      pn532.TagTypeFeliCa,
			expectedTokenType: tokens.TypeFeliCa,
			description:       "FeliCa should convert to TypeFeliCa",
		},
		{
			name:              "Unknown tag type",
			pn532TagType:      pn532.TagTypeUnknown,
			expectedTokenType: tokens.TypeUnknown,
			description:       "Unknown should convert to TypeUnknown",
		},
		{
			name:              "Any tag type",
			pn532TagType:      pn532.TagTypeAny,
			expectedTokenType: tokens.TypeUnknown,
			description:       "Any should convert to TypeUnknown",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := &config.Instance{}
			reader := NewReader(cfg)

			// Create mock tag with specific type
			mockTestTag := &mockTag{
				uid:     "test-uid-" + string(tt.pn532TagType),
				tagType: tt.pn532TagType,
			}

			// Create mock session
			mockSession := &mockPollingSession{
				mockTag: mockTestTag,
			}

			// Set up reader
			reader.session = mockSession
			reader.deviceInfo = config.ReadersConnect{
				Driver: "pn532",
				Path:   "/dev/test",
			}

			// Perform write
			ctx := context.Background()
			token, err := reader.WriteWithContext(ctx, "test-text")

			// Verify
			require.NoError(t, err)
			require.NotNil(t, token)
			assert.Equal(t, tt.expectedTokenType, token.Type, tt.description)
		})
	}
}

// TestOpen_NilSessionFactory verifies that Open returns an error and cleans up
// the device when the session factory returns nil.
func TestOpen_NilSessionFactory(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)
	scanQueue := testutils.CreateTestScanChannel(t)

	mockDevice := &mockPN532Device{}

	// Transport factory returns mock transport
	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}

	// Device factory returns mock device
	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return mockDevice, nil
	}

	// Session factory returns nil to simulate failure
	reader.sessionFactory = func(_ PN532Device, _ *polling.Config) PollingSession {
		return nil
	}

	device := config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	// Open should fail with specific error
	err := reader.Open(device, scanQueue, readers.OpenOpts{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "session factory returned nil")

	// Verify device was cleaned up
	assert.True(t, mockDevice.closeCalled, "device should be closed when session factory returns nil")
}

// TestWriteWithContext_SessionError tests that session-level errors from WriteToNextTagWithRetry
// are properly handled and logged.
func TestWriteWithContext_SessionError(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)

	// Create mock session that returns a session-level error
	sessionErr := errors.New("tag detection failed: no ACK received")
	mockSession := &mockPollingSession{
		writeToNextTagWithRetryErr: sessionErr,
	}

	// Set up reader with mock session
	reader.session = mockSession
	reader.deviceInfo = config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	// Perform write operation
	ctx := context.Background()
	token, err := reader.WriteWithContext(ctx, "test-text")

	// Verify error is returned
	require.Error(t, err)
	assert.Nil(t, token)
	assert.Contains(t, err.Error(), "failed to write to tag")
}

// TestWriteWithContext_WriteNDEFError tests that errors from WriteNDEF are properly handled.
func TestWriteWithContext_WriteNDEFError(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	t.Parallel()

	cfg := &config.Instance{}
	reader := NewReader(cfg)

	// Create mock tag that returns error on WriteNDEF
	writeErr := errors.New("write verification failed")
	mockTestTag := &mockTag{
		uid:          "test-uid",
		tagType:      pn532.TagTypeNTAG,
		writeNDEFErr: writeErr,
	}

	mockSession := &mockPollingSession{
		mockTag: mockTestTag,
	}

	// Set up reader with mock session
	reader.session = mockSession
	reader.deviceInfo = config.ReadersConnect{
		Driver: "pn532",
		Path:   "/dev/test",
	}

	// Perform write operation
	ctx := context.Background()
	token, err := reader.WriteWithContext(ctx, "test-text")

	// Verify error is returned
	require.Error(t, err)
	assert.Nil(t, token)
	assert.Contains(t, err.Error(), "failed to write NDEF to tag")

	// Verify WriteNDEF was called and phase state was cleared on failure.
	assert.True(t, mockTestTag.writeNDEFCalled)
	assert.False(t, reader.writingTag)
	assert.False(t, reader.tagRemovedDuringWrite)
}

// openWithMocks opens reader at path on mock hardware with session as its
// polling session.
func openWithMocks(
	t *testing.T,
	reader *Reader,
	path string,
	device *mockPN532Device,
	session *mockPollingSession,
	scanQueue chan readers.Scan,
) {
	t.Helper()
	reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
		return &mockTransport{}, nil
	}
	reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
		return device, nil
	}
	reader.sessionFactory = func(_ PN532Device, _ *polling.Config) PollingSession {
		return session
	}
	err := reader.Open(config.ReadersConnect{Driver: "pn532", Path: path}, scanQueue, readers.OpenOpts{})
	require.NoError(t, err)
}

func countLogEntries(entries []debugLogEntry, level, message string) int {
	count := 0
	for _, entry := range entries {
		if entry.Level == level && entry.Message == message {
			count++
		}
	}
	return count
}

// A reader that answers Init but stops answering the session's commands is
// reopened by the connect loop every tick and fails the same way each time.
// Only the first failure is an error.
func TestOpen_RepeatedSessionFailureIsReportedOnce(t *testing.T) {
	// Not parallel: captures the global logger.
	const path = "/dev/test-session-failure"
	state := newProbeState()
	buf := captureDebugLog(t)

	for range 3 {
		reader := NewReader(&config.Instance{})
		reader.probes = state
		scanQueue := testutils.CreateTestScanChannel(t)
		session := &mockPollingSession{
			startFunc: func(context.Context) error {
				return fmt.Errorf("failed to start polling session: %w", pn532.ErrNoACK)
			},
		}
		openWithMocks(t, reader, path, &mockPN532Device{}, session, scanQueue)

		scan := testutils.AssertScanReceived(t, scanQueue, 2*time.Second)
		require.True(t, scan.ReaderError)
		require.NoError(t, reader.Close())
	}

	entries := decodeLogEntries(t, buf)
	assert.Equal(t, 1, countLogEntries(entries, "error", "PN532 error"))
	assert.Equal(t, 2, countLogEntries(entries, "warn", "PN532 error"))

	// A tag read at the path shows the reader works again, so its next
	// failure is reported.
	reader := &Reader{
		probes:                    state,
		deviceInfo:                config.ReadersConnect{Path: path},
		suppressScansUntilRemoval: true,
	}
	require.NoError(t, reader.handleTagDetected(context.Background(), &pn532.DetectedTag{UID: "01"}, nil))
	assert.True(t, state.recordSessionFailure(path))
}

func TestClose_CancelsInFlightWrite(t *testing.T) {
	t.Parallel()

	var sessionWriteReturned, closedDuringWrite atomic.Bool
	writeStarted := make(chan struct{})
	device := &mockPN532Device{onClose: func() {
		if !sessionWriteReturned.Load() {
			closedDuringWrite.Store(true)
		}
	}}
	session := &mockPollingSession{
		writeToNextTagWithRetryFunc: func(
			_ context.Context, writeCtx context.Context, _ func(context.Context, pn532.Tag) error,
		) error {
			close(writeStarted)
			<-writeCtx.Done()
			sessionWriteReturned.Store(true)
			return writeCtx.Err()
		},
	}
	reader := NewReader(&config.Instance{})
	openWithMocks(t, reader, "/dev/test-close-write", device, session, testutils.CreateTestScanChannel(t))

	results := make(chan writeResult, 1)
	go func() {
		token, err := reader.Write("hello")
		results <- writeResult{token: token, err: err}
	}()
	select {
	case <-writeStarted:
	case <-time.After(writeConcurrencyTestDeadline):
		t.Fatal("write did not start")
	}

	require.NoError(t, reader.Close())
	assert.False(t, closedDuringWrite.Load(), "the device was closed under a running write")

	select {
	case res := <-results:
		require.ErrorIs(t, res.err, context.Canceled)
		assert.Nil(t, res.token)
	case <-time.After(writeConcurrencyTestDeadline):
		reader.CancelWrite()
		<-results
		t.Fatal("Close did not stop the write")
	}

	_, err := reader.Write("again")
	require.Error(t, err, "a closed reader does not start a write")
}

// go-pn532 returns this plain error when the wait for a tag ends between
// two polls. It means no tag was presented, which is not a fault.
func TestWriteWithContext_TagWaitTimeoutIsNotAnError(t *testing.T) {
	// Not parallel: captures the global logger.
	buf := captureDebugLog(t)
	reader := NewReader(&config.Instance{})
	reader.session = &mockPollingSession{
		writeToNextTagWithRetryErr: errors.New("timeout waiting for tag"),
	}

	_, err := reader.WriteWithContext(context.Background(), "hello")

	require.ErrorIs(t, err, readers.ErrTagNotDetected)
	entries := decodeLogEntries(t, buf)
	assert.Zero(t, countLogEntries(entries, "error", "PN532 error"))
	assert.Equal(t, 1, countLogEntries(entries, "warn", "PN532 error"))
}

// The session retries the write callback, so a failed write is logged once
// by the caller rather than once per attempt.
func TestWriteWithContext_WriteNDEFErrorIsLoggedOnce(t *testing.T) {
	// Not parallel: captures the global logger.
	buf := captureDebugLog(t)
	tag := &mockTag{uid: "test-uid", tagType: pn532.TagTypeNTAG, writeNDEFErr: errors.New("write verification failed")}
	reader := NewReader(&config.Instance{})
	reader.session = &mockPollingSession{mockTag: tag}

	_, err := reader.WriteWithContext(context.Background(), "hello")

	require.Error(t, err)
	assert.Equal(t, 1, countLogEntries(decodeLogEntries(t, buf), "error", "PN532 error"))
}

// A write cancelled while waiting to retry returns the cancellation, which
// says nothing of the tag failure that is returned to the caller. That
// failure must still be logged, at its own level.
func TestWriteWithContext_LogsCallbackFailureHiddenByCancellation(t *testing.T) {
	// Not parallel: captures the global logger.
	buf := captureDebugLog(t)
	writeFailure := errors.New("write verification failed")
	tag := &mockTag{uid: "test-uid", tagType: pn532.TagTypeNTAG, writeNDEFErr: writeFailure}
	reader := NewReader(&config.Instance{})
	reader.session = &mockPollingSession{
		writeToNextTagWithRetryFunc: func(
			_, writeCtx context.Context, writeFunc func(context.Context, pn532.Tag) error,
		) error {
			_ = writeFunc(writeCtx, tag)
			return context.Canceled
		},
	}

	_, err := reader.WriteWithContext(context.Background(), "hello")

	require.ErrorIs(t, err, writeFailure)
	entries := decodeLogEntries(t, buf)
	assert.Equal(t, 1, countLogEntries(entries, "debug", "PN532 error"), "the cancellation itself")
	assert.Equal(t, 1, countLogEntries(entries, "error", "PN532 error"), "the write failure it hid")
}

// The felica feature reaches the polling session only for the reader it is
// enabled on, and the session's give-up callback is only set when it is on.
func TestOpen_FeliCaFeature(t *testing.T) {
	t.Parallel()

	tests := []struct {
		features *[]string
		name     string
		want     bool
	}{
		{name: "not configured", features: nil, want: false},
		{name: "enabled", features: &[]string{"felica"}, want: true},
		{name: "empty list", features: &[]string{}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			device := config.ReadersConnect{Driver: "pn532", Path: "/dev/test", Features: tt.features}
			cfg := &config.Instance{}
			cfg.SetReaderConnections([]config.ReadersConnect{device})
			reader := NewReader(cfg)
			mockSession := &mockPollingSession{}
			var got *polling.Config
			reader.transportFactory = func(_ detection.DeviceInfo) (pn532.Transport, error) {
				return &mockTransport{}, nil
			}
			reader.deviceFactory = func(_ pn532.Transport) (PN532Device, error) {
				return &mockPN532Device{}, nil
			}
			reader.sessionFactory = func(_ PN532Device, sessionConfig *polling.Config) PollingSession {
				got = sessionConfig
				return mockSession
			}

			require.NoError(t, reader.Open(device, testutils.CreateTestScanChannel(t), readers.OpenOpts{}))
			defer func() { _ = reader.Close() }()

			require.NotNil(t, got)
			assert.Equal(t, tt.want, got.FeliCa)
			assert.Equal(t, tt.want, mockSession.onFeliCaUnavailable != nil)
			if tt.want {
				mockSession.onFeliCaUnavailable(pn532.ErrCommandNotSupported)
			}
		})
	}
}

// sendTo hands scans straight to queue, standing in for the forwarder Open
// creates.
func sendTo(queue chan<- readers.Scan) func(readers.Scan) {
	return func(scan readers.Scan) { queue <- scan }
}

func TestOpen_AppliesReceiverGain(t *testing.T) {
	t.Parallel()

	tests := []struct {
		gainErr error
		name    string
		toml    string
		want    []int
	}{
		{name: "left alone when unset", toml: ""},
		{name: "driver value", toml: "[readers.drivers.pn532]\nreceiver_gain = 33\n", want: []int{33}},
		{
			name: "a failure does not stop the reader", toml: "[readers.drivers.pn532]\nreceiver_gain = 30\n",
			want: []int{30}, gainErr: errors.New("invalid parameter"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &config.Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			reader := NewReader(cfg)
			device := &mockPN532Device{gainErr: tt.gainErr}

			openWithMocks(t, reader, "/dev/test-gain", device, &mockPollingSession{}, make(chan readers.Scan, 1))
			t.Cleanup(func() { _ = reader.Close() })

			assert.Equal(t, tt.want, device.gains)
			assert.True(t, reader.Connected())
		})
	}
}
