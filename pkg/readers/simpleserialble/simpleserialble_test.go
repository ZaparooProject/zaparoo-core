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

package simpleserialble

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/bluetooth/ble"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testAddress = "AA:BB:CC:DD:EE:01"
	testTimeout = 5 * time.Second
)

type testRig struct {
	reader  *Reader
	adapter *mocks.FakeAdapter
	device  *mocks.FakeDevice
	tx      *mocks.FakeCharacteristic
	clock   *clockwork.FakeClock
	scans   chan readers.Scan
}

// newTestRig builds a reader over a fake adapter. The device is only
// findable once addDevice is called.
func newTestRig(t *testing.T, roles ...ble.Role) *testRig {
	t.Helper()
	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)

	if len(roles) == 0 {
		roles = []ble.Role{ble.RoleCentral}
	}
	adapter := mocks.NewFakeAdapter(roles...)
	clock := clockwork.NewFakeClock()
	reader := newReaderWith(cfg, func(context.Context) (ble.Adapter, error) {
		return adapter, nil
	}, clock)

	rig := &testRig{
		reader:  reader,
		adapter: adapter,
		clock:   clock,
		scans:   make(chan readers.Scan, 16),
	}
	t.Cleanup(func() { _ = reader.Close() })
	return rig
}

// addDevice makes a fresh device with the test address findable.
func (r *testRig) addDevice() {
	r.device = mocks.NewFakeDevice(testAddress)
	r.tx = mocks.NewFakeCharacteristic()
	r.device.AddCharacteristic(nusServiceUUID, nusTXUUID, r.tx)
	r.adapter.Cent.AddDevice(r.device)
}

func (r *testRig) open(t *testing.T) {
	t.Helper()
	require.NoError(t, r.reader.Open(
		config.ReadersConnect{Driver: DriverID, Path: testAddress}, r.scans, readers.OpenOpts{},
	))
	require.True(t, r.reader.Connected())
}

// waitLinked drives the fake clock past retry pauses until the current
// device is connected.
func (r *testRig) waitLinked(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		r.clock.Advance(time.Second)
		return r.device.Connected() && strings.Contains(r.reader.Info(), "connected")
	}, testTimeout, 10*time.Millisecond)
}

func (r *testRig) scan(t *testing.T) readers.Scan {
	t.Helper()
	select {
	case s := <-r.scans:
		return s
	case <-time.After(testTimeout):
		t.Fatal("no scan emitted")
		return readers.Scan{}
	}
}

func (r *testRig) noScan(t *testing.T) {
	t.Helper()
	select {
	case s := <-r.scans:
		t.Fatalf("unexpected scan: %+v", s)
	case <-time.After(100 * time.Millisecond):
	}
}

// tick advances the fake clock past one removal poll once the read loop is
// waiting on its ticker.
func (r *testRig) tick(t *testing.T, d time.Duration) {
	t.Helper()
	require.NoError(t, r.clock.BlockUntilContext(t.Context(), 1))
	r.clock.Advance(d)
}

func TestMetadata(t *testing.T) {
	t.Parallel()

	r := NewReader(nil)
	assert.Equal(t, DriverID, r.Metadata().ID)
	assert.False(t, r.Metadata().DefaultAutoDetect)
	assert.True(t, r.Metadata().DefaultEnabled)
	assert.Equal(t, []string{DriverID}, r.IDs())
	assert.Empty(t, r.Detect(nil))
	assert.False(t, r.Connected())
	_, err := r.Write("x")
	require.Error(t, err)
}

func TestOpen_RejectsBadDriverAndAddress(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	err := rig.reader.Open(config.ReadersConnect{Driver: "pn532", Path: testAddress}, rig.scans, readers.OpenOpts{})
	require.Error(t, err)
	err = rig.reader.Open(config.ReadersConnect{Driver: DriverID, Path: "/dev/ttyUSB0"}, rig.scans, readers.OpenOpts{})
	require.Error(t, err)
	assert.False(t, rig.reader.Connected())
	assert.Empty(t, rig.adapter.Cent.Finds(), "nothing is scanned for an invalid address")
}

func TestOpen_RequiresCentralRole(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t, ble.RolePeripheral)
	err := rig.reader.Open(config.ReadersConnect{Driver: DriverID, Path: testAddress}, rig.scans, readers.OpenOpts{})
	require.ErrorIs(t, err, ble.ErrRoleUnsupported)
	assert.True(t, rig.adapter.Closed(), "a failed open releases the adapter")
	assert.False(t, rig.reader.Connected())
}

func TestOpen_ReturnsAtOnceAndPicksTheDeviceUpWhenItAppears(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	started := time.Now()
	rig.open(t)
	assert.Less(t, time.Since(started), time.Second, "Open must not wait for the device")
	assert.Contains(t, rig.reader.Info(), "searching")

	// However long the device stays away there is one scan, left open:
	// no attempts to pace and so no pause to wait out when it turns up.
	require.Eventually(t, func() bool { return len(rig.adapter.Cent.Finds()) == 1 },
		testTimeout, 10*time.Millisecond)
	rig.clock.Advance(10 * time.Minute)
	rig.noScan(t)
	finds := rig.adapter.Cent.Finds()
	require.Len(t, finds, 1)
	assert.Equal(t, testAddress, finds[0].Address)

	// The device shows up and is connected with no time passing at all.
	rig.addDevice()
	require.Eventually(t, func() bool {
		return rig.device.Connected() && strings.Contains(rig.reader.Info(), "connected")
	}, testTimeout, 10*time.Millisecond)
	assert.Equal(t, testAddress, rig.reader.Path())
	assert.Equal(t, readers.GenerateReaderID(DriverID, testAddress), rig.reader.ReaderID())
}

// A device that is found but refuses the connection is retried at a flat
// interval, never a growing one.
func TestFailedConnectRetriesAtAFlatInterval(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.addDevice()
	rig.device.ConnectErr = errors.New("connection refused")
	rig.open(t)

	for attempt := 1; attempt <= 8; attempt++ {
		require.Eventually(t, func() bool { return len(rig.adapter.Cent.Finds()) == attempt },
			testTimeout, 5*time.Millisecond, "attempt %d", attempt)
		require.NoError(t, rig.clock.BlockUntilContext(t.Context(), 1))
		rig.clock.Advance(retryPause)
	}
}

// Each attempt finds the device afresh, so one that refused the connection
// is released rather than left holding what the adapter keeps for it.
func TestFailedConnectReleasesTheDevice(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.addDevice()
	rig.device.ConnectErr = errors.New("connection refused")
	rig.open(t)

	require.Eventually(t, func() bool { return rig.device.Disconnects() == 1 },
		testTimeout, 5*time.Millisecond)
}

// The reader manager stops receiving scans before it closes its readers, so
// Close must not wait on a scan nobody will take.
func TestCloseWhileAScanIsUndelivered(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.scans = make(chan readers.Scan)
	rig.addDevice()
	rig.open(t)
	rig.waitLinked(t)
	rig.tx.Push([]byte("SCAN\tuid=abc123\n"))

	closed := make(chan error, 1)
	go func() {
		// Give the read loop time to block on the send.
		time.Sleep(50 * time.Millisecond)
		closed <- rig.reader.Close()
	}()
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(testTimeout):
		t.Fatal("Close hung on an undelivered scan")
	}
}

func TestScansAndRemoval(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.addDevice()
	rig.open(t)
	rig.waitLinked(t)

	// Lines may arrive split across notifications.
	rig.tx.Push([]byte("SCAN\tuid=abc123\ttext=**launch"))
	rig.tx.Push([]byte(".system:nes\n"))
	scan := rig.scan(t)
	require.NotNil(t, scan.Token)
	assert.Equal(t, "abc123", scan.Token.UID)
	assert.Equal(t, "**launch.system:nes", scan.Token.Text)
	assert.Equal(t, rig.reader.ReaderID(), scan.ReaderID)
	assert.False(t, scan.ReaderError)

	// The reader repeats the token while it is present: no duplicate scan.
	rig.tx.Push([]byte("SCAN\tuid=abc123\ttext=**launch.system:nes\n"))
	rig.noScan(t)

	// A different token is a new scan.
	rig.tx.Push([]byte("SCAN\tuid=def456\n"))
	scan = rig.scan(t)
	require.NotNil(t, scan.Token)
	assert.Equal(t, "def456", scan.Token.UID)

	// Silence for longer than the removal timeout reports it gone.
	rig.tick(t, removalPoll)
	rig.noScan(t)
	rig.tick(t, removalTimeout)
	scan = rig.scan(t)
	assert.Nil(t, scan.Token)
	assert.False(t, scan.ReaderError)
	assert.True(t, rig.reader.Connected())
}

func TestRemovableFlag(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.addDevice()
	rig.open(t)
	rig.waitLinked(t)
	assert.True(t, readers.HasCapability(rig.reader, readers.CapabilityRemovable))

	rig.tx.Push([]byte("SCAN\tuid=1\tremovable=no\n"))
	rig.scan(t)
	assert.False(t, readers.HasCapability(rig.reader, readers.CapabilityRemovable))

	rig.tx.Push([]byte("SCAN\tuid=2\tremovable=yes\n"))
	rig.scan(t)
	assert.True(t, readers.HasCapability(rig.reader, readers.CapabilityRemovable))
}

func TestLinkLossReportsReaderErrorAndReconnects(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.addDevice()
	rig.open(t)
	rig.waitLinked(t)

	rig.tx.Push([]byte("SCAN\tuid=abc123\n"))
	require.NotNil(t, rig.scan(t).Token)

	rig.device.Drop()
	scan := rig.scan(t)
	assert.Nil(t, scan.Token)
	assert.True(t, scan.ReaderError, "a lost link must not look like a removal")
	assert.True(t, rig.reader.Connected(), "the reader stays attached and reconnects itself")
	require.Eventually(t, func() bool { return strings.Contains(rig.reader.Info(), "searching") },
		testTimeout, 10*time.Millisecond)

	// The device comes back: scans resume on the new link.
	rig.addDevice()
	rig.waitLinked(t)
	rig.tx.Push([]byte("SCAN\tuid=abc123\n"))
	scan = rig.scan(t)
	require.NotNil(t, scan.Token)
	assert.Equal(t, "abc123", scan.Token.UID)
}

func TestLinkLossWithoutTokenIsQuiet(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.addDevice()
	rig.open(t)
	rig.waitLinked(t)

	rig.device.Drop()
	require.Eventually(t, func() bool { return strings.Contains(rig.reader.Info(), "searching") },
		testTimeout, 10*time.Millisecond)
	rig.noScan(t)
}

// A link that dropped on its own is released like one the reader closed.
func TestLinkLossReleasesTheDevice(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.addDevice()
	rig.open(t)
	rig.waitLinked(t)
	require.Zero(t, rig.device.Disconnects())

	rig.device.Drop()
	require.Eventually(t, func() bool { return rig.device.Disconnects() > 0 },
		testTimeout, 5*time.Millisecond)
}

func TestCloseReleasesEverything(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.addDevice()
	rig.open(t)
	rig.waitLinked(t)

	require.NoError(t, rig.reader.Close())
	assert.False(t, rig.reader.Connected())
	assert.False(t, rig.device.Connected())
	assert.True(t, rig.adapter.Closed())
	require.NoError(t, rig.reader.Close(), "closing twice is harmless")
}

func TestCloseWhileSearching(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.open(t)
	require.NoError(t, rig.reader.Close())
	assert.False(t, rig.reader.Connected())
	assert.True(t, rig.adapter.Closed())
}

// The reader detaches when its adapter goes away, so the reader manager
// opens it again over a fresh one instead of it retrying a dead adapter.
func TestAdapterGoneWhileSearchingDetaches(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.open(t)
	require.Eventually(t, func() bool { return len(rig.adapter.Cent.Finds()) == 1 },
		testTimeout, 10*time.Millisecond)

	rig.adapter.MarkGone()
	require.Eventually(t, func() bool { return !rig.reader.Connected() }, testTimeout, 10*time.Millisecond)
	assert.Len(t, rig.adapter.Cent.Finds(), 1, "a gone adapter is not searched again")
	require.NoError(t, rig.reader.Close())
	assert.True(t, rig.adapter.Closed())
}

func TestAdapterGoneWhileLinkedDetaches(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	rig.addDevice()
	rig.open(t)
	rig.waitLinked(t)
	rig.tx.Push([]byte("SCAN\tuid=abc123\n"))
	require.NotNil(t, rig.scan(t).Token)

	rig.adapter.MarkGone()
	scan := rig.scan(t)
	assert.Nil(t, scan.Token)
	assert.True(t, scan.ReaderError, "losing the adapter must not look like a removal")
	require.Eventually(t, func() bool { return !rig.reader.Connected() }, testTimeout, 10*time.Millisecond)
	assert.Positive(t, rig.device.Disconnects())
}

func TestDeviceUUIDPath(t *testing.T) {
	t.Parallel()

	rig := newTestRig(t)
	err := rig.reader.Open(config.ReadersConnect{
		Driver: DriverID,
		Path:   "6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b",
	}, rig.scans, readers.OpenOpts{})
	if !ble.UUIDDeviceIDs {
		require.Error(t, err, "only macOS identifies devices by UUID")
		assert.False(t, rig.reader.Connected())
		return
	}
	require.NoError(t, err)
	assert.Equal(t, "6F1C2A3B-4D5E-4F60-8A7B-9C0D1E2F3A4B", rig.reader.Path())
	require.Eventually(t, func() bool { return len(rig.adapter.Cent.Finds()) == 1 },
		testTimeout, 10*time.Millisecond)
	assert.Equal(t, "6F1C2A3B-4D5E-4F60-8A7B-9C0D1E2F3A4B", rig.adapter.Cent.Finds()[0].Address)
}

// lockedBuffer is a log sink the reader's goroutines write while the test
// reads.
type lockedBuffer struct {
	buf bytes.Buffer
	mu  syncutil.Mutex
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p) //nolint:wrapcheck // test sink
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// While the configured reader is looked for, the others nearby are logged
// with their ids so the right one can be configured.
func TestSearchReportsNearbyReaders(t *testing.T) {
	var out lockedBuffer
	original := log.Logger
	log.Logger = zerolog.New(&out).Level(zerolog.InfoLevel)
	t.Cleanup(func() { log.Logger = original })

	rig := newTestRig(t)
	rig.reader.reportNearby = true
	const nearby = "11111111-2222-3333-4444-555555555555"
	other := mocks.NewFakeDevice(nearby)
	other.Name = "Zap Pad"
	rig.adapter.Cent.AddDevice(other)
	// The configured device is in range from the start, so the scan hears
	// it too and has to leave it out.
	rig.addDevice()
	rig.open(t)

	require.Eventually(t, func() bool { return strings.Contains(out.String(), nearby) },
		testTimeout, 10*time.Millisecond)
	assert.Contains(t, out.String(), "Zap Pad")

	rig.waitLinked(t)
	assert.Equal(t, 1, strings.Count(out.String(), nearby), "each device is logged once")
	assert.NotContains(t, out.String(), `"id":"`+testAddress+`"`)
}
