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

package ble

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	cbTestWait  = 5 * time.Second
	cbTestID    = "6F1C2A3B-4D5E-4F60-8A7B-9C0D1E2F3A4B"
	cbTestSvc   = "6e400001-b5a3-f393-e0a9-e50e24dcca9e"
	cbTestTX    = "6e400003-b5a3-f393-e0a9-e50e24dcca9e"
	cbTestRX    = "6e400002-b5a3-f393-e0a9-e50e24dcca9e"
	cbTestBattS = "0000180f-0000-1000-8000-00805f9b34fb"
)

// fakeCBHost stands in for a CBCentralManager. It answers every operation
// at once, on the caller's goroutine, unless a hook replaces it.
type fakeCBHost struct {
	connectHook func(id string)
	// cancelHook, when set, replaces the disconnect a cancel reports.
	cancelHook func(id string)
	// canSendHook runs at the start of every check for write room.
	canSendHook func()
	notifyHook  func(id, service, char string, on bool)
	sink        cbSink
	connectErr  error
	servicesErr error
	notifyErr   error
	readErr     error
	writeErr    error
	known       map[string]bool
	connected   map[string]bool
	services    map[string]map[string][]string
	scanStarts  chan []string
	readValue   []byte
	writes      [][]byte
	cancelled   []string
	forgotten   []string
	notifies    []bool
	stops       int
	maxWrite    int
	mu          syncutil.Mutex
	canSend     bool
	// fillOnWrite has a write without response take the queue's last
	// room.
	fillOnWrite bool
	closed      bool
	scanning    bool
}

func newFakeCBHost() *fakeCBHost {
	return &fakeCBHost{
		known:      make(map[string]bool),
		connected:  make(map[string]bool),
		services:   make(map[string]map[string][]string),
		scanStarts: make(chan []string, 16),
		canSend:    true,
	}
}

func (f *fakeCBHost) startScan(filter []string) {
	f.mu.Lock()
	f.scanning = true
	f.mu.Unlock()
	f.scanStarts <- slices.Clone(filter)
}

func (f *fakeCBHost) stopScan() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scanning = false
	f.stops++
}

func (f *fakeCBHost) retrieve(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.known[id]
}

func (f *fakeCBHost) forget(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgotten = append(f.forgotten, id)
}

func (f *fakeCBHost) connect(id string) {
	f.mu.Lock()
	hook, err := f.connectHook, f.connectErr
	if hook == nil && err == nil {
		f.connected[id] = true
	}
	f.mu.Unlock()
	switch {
	case hook != nil:
		hook(id)
	case err != nil:
		f.sink.onConnectFail(id, err)
	default:
		f.sink.onConnect(id)
	}
}

func (f *fakeCBHost) cancelConnection(id string) {
	f.mu.Lock()
	f.cancelled = append(f.cancelled, id)
	wasConnected := f.connected[id]
	delete(f.connected, id)
	hook := f.cancelHook
	f.mu.Unlock()
	if hook != nil {
		hook(id)
		return
	}
	if wasConnected {
		f.sink.onDisconnect(id, nil)
	}
}

func (f *fakeCBHost) discoverServices(id string) {
	f.mu.Lock()
	uuids := slices.Sorted(maps.Keys(f.services[id]))
	err := f.servicesErr
	f.mu.Unlock()
	f.sink.onServices(id, uuids, err)
}

func (f *fakeCBHost) discoverCharacteristics(id, service string) {
	f.mu.Lock()
	chars := slices.Clone(f.services[id][service])
	f.mu.Unlock()
	f.sink.onCharacteristics(id, service, chars, nil)
}

func (f *fakeCBHost) setNotify(id, service, char string, on bool) {
	f.mu.Lock()
	f.notifies = append(f.notifies, on)
	hook, err := f.notifyHook, f.notifyErr
	f.mu.Unlock()
	if hook != nil {
		hook(id, service, char, on)
		return
	}
	f.sink.onNotifyState(id, service, char, err)
}

func (f *fakeCBHost) read(id, service, char string) {
	f.mu.Lock()
	value, err := f.readValue, f.readErr
	f.mu.Unlock()
	f.sink.onValue(id, service, char, value, err)
}

func (f *fakeCBHost) write(id, service, char string, value []byte, withResponse bool) {
	f.mu.Lock()
	f.writes = append(f.writes, slices.Clone(value))
	if !withResponse && f.fillOnWrite {
		f.canSend = false
	}
	err := f.writeErr
	f.mu.Unlock()
	if withResponse {
		f.sink.onWrite(id, service, char, err)
	}
}

func (f *fakeCBHost) canSendWriteWithoutResponse(string) bool {
	f.mu.Lock()
	hook := f.canSendHook
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.canSend
}

func (f *fakeCBHost) maxWriteLength(string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxWrite
}

func (f *fakeCBHost) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
}

func (f *fakeCBHost) set(fn func(f *fakeCBHost)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// newCBTestAdapter returns an adapter over host that reports state as soon
// as its central manager is created.
func newCBTestAdapter(t *testing.T, host *fakeCBHost, state cbState, timeout time.Duration) *cbAdapter {
	t.Helper()
	a := newCBAdapter(func(sink cbSink) (cbHost, error) {
		host.sink = sink
		if state != cbStateUnknown {
			sink.onState(state)
		}
		return host, nil
	}, timeout)
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func newCBTestCentral(t *testing.T, host *fakeCBHost) (*cbAdapter, *cbCentral) {
	t.Helper()
	a := newCBTestAdapter(t, host, cbStatePoweredOn, cbTestWait)
	c, err := a.Central()
	require.NoError(t, err)
	central, ok := c.(*cbCentral)
	require.True(t, ok)
	return a, central
}

// connectedCBDevice returns a connected device offering the UART service.
func connectedCBDevice(t *testing.T, host *fakeCBHost) (*cbAdapter, *cbDevice) {
	t.Helper()
	host.set(func(f *fakeCBHost) {
		f.known[cbTestID] = true
		f.services[cbTestID] = map[string][]string{cbTestSvc: {cbTestRX, cbTestTX}}
	})
	a, c := newCBTestCentral(t, host)
	dev, err := c.Find(context.Background(), cbTestID)
	require.NoError(t, err)
	require.NoError(t, dev.Connect(context.Background()))
	d, ok := dev.(*cbDevice)
	require.True(t, ok)
	return a, d
}

func cbRecv[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(cbTestWait):
		require.FailNow(t, "timed out waiting for a value")
		var zero T
		return zero
	}
}

func cbRequireClosed[T any](t *testing.T, ch <-chan T) {
	t.Helper()
	timeout := time.After(cbTestWait)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-timeout:
			require.FailNow(t, "channel not closed")
		}
	}
}

func cbRequireOpen[T any](t *testing.T, ch <-chan T) {
	t.Helper()
	select {
	case _, ok := <-ch:
		require.True(t, ok, "channel closed")
	default:
	}
}

func TestCBAdapterIsCentralOnly(t *testing.T) {
	t.Parallel()
	a := newCBTestAdapter(t, newFakeCBHost(), cbStatePoweredOn, cbTestWait)
	assert.Equal(t, []Role{RoleCentral}, a.Roles())
	assert.Empty(t, a.Address())
	p, err := a.Peripheral()
	assert.Nil(t, p)
	require.ErrorIs(t, err, ErrUnsupported)
	assert.False(t, SupportsRole(a.Roles(), RolePeripheral))
}

func TestCBAdapterOpenTouchesNothing(t *testing.T) {
	t.Parallel()
	created := false
	a := newCBAdapter(func(cbSink) (cbHost, error) {
		created = true
		return newFakeCBHost(), nil
	}, cbTestWait)
	_, err := a.Peripheral()
	require.ErrorIs(t, err, ErrUnsupported)
	require.NoError(t, a.Close())
	assert.False(t, created, "the central manager is what asks the user for access")
}

func TestCBCentralReportsUnusableStates(t *testing.T) {
	t.Parallel()
	tests := []struct {
		want  error
		name  string
		state cbState
	}{
		{name: "powered off", state: cbStatePoweredOff, want: ErrPoweredOff},
		{name: "unauthorized", state: cbStateUnauthorized, want: ErrUnavailable},
		{name: "unsupported", state: cbStateUnsupported, want: ErrNoAdapter},
		{name: "never decided", state: cbStateUnknown, want: ErrUnavailable},
		{name: "resetting", state: cbStateResetting, want: ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			host := newFakeCBHost()
			a := newCBTestAdapter(t, host, tt.state, 10*time.Millisecond)
			c, err := a.Central()
			assert.Nil(t, c)
			require.ErrorIs(t, err, tt.want)
			host.set(func(f *fakeCBHost) {
				assert.False(t, f.scanning)
				assert.Empty(t, f.cancelled)
			})
		})
	}
}

func TestCBCentralWaitsForStateToSettle(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	a := newCBTestAdapter(t, host, cbStateUnknown, cbTestWait)
	done := make(chan error, 1)
	go func() {
		_, err := a.Central()
		done <- err
	}()
	// The manager is created on the first Central call; wait for it.
	require.Eventually(t, func() bool { return a.currentHost() != nil }, cbTestWait, time.Millisecond)
	host.sink.onState(cbStateResetting)
	host.sink.onState(cbStatePoweredOn)
	require.NoError(t, cbRecv(t, done))
}

func TestCBCentralHostCreationError(t *testing.T) {
	t.Parallel()
	denied := errors.New("denied")
	a := newCBAdapter(func(cbSink) (cbHost, error) { return nil, denied }, cbTestWait)
	_, err := a.Central()
	require.ErrorIs(t, err, denied)
}

func TestCBAdapterGoneWhenRadioLost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		want  error
		name  string
		state cbState
	}{
		{name: "powered off", state: cbStatePoweredOff, want: ErrPoweredOff},
		{name: "unauthorized", state: cbStateUnauthorized, want: ErrUnavailable},
		{name: "resetting", state: cbStateResetting, want: ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			host := newFakeCBHost()
			a, d := connectedCBDevice(t, host)
			cbRequireOpen(t, a.Gone())
			require.NoError(t, a.GoneCause())

			host.sink.onState(tt.state)
			cbRequireClosed(t, a.Gone())
			require.ErrorIs(t, a.GoneCause(), tt.want)
			cbRequireClosed(t, d.Disconnected())

			_, err := (&cbCentral{a: a}).Scan(context.Background(), ScanFilter{})
			require.ErrorIs(t, err, tt.want)
		})
	}
}

func TestCBAdapterCloseIsNotGoneCause(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	a, _ := newCBTestCentral(t, host)
	require.NoError(t, a.Close())
	cbRequireClosed(t, a.Gone())
	require.NoError(t, a.GoneCause())
	host.set(func(f *fakeCBHost) { assert.True(t, f.closed) })
	_, err := a.Central()
	require.ErrorIs(t, err, ErrUnavailable)
}

func TestCBCentralRefusedAfterRadioCameBack(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	a, _ := newCBTestCentral(t, host)
	host.sink.onState(cbStatePoweredOff)
	cbRequireClosed(t, a.Gone())
	host.sink.onState(cbStatePoweredOn)
	c, err := a.Central()
	assert.Nil(t, c)
	require.ErrorIs(t, err, ErrPoweredOff, "a gone adapter stays gone; the manager opens a new one")
}

func TestCBScanRejectsMalformedUUIDs(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, c := newCBTestCentral(t, host)
	for _, bad := range []string{"not-a-uuid", "180G", "", "6e400001b5a3f393e0a9e50e24dcca9e", "6e400001-b5a3"} {
		_, err := c.Scan(context.Background(), ScanFilter{ServiceUUIDs: []string{"180F", bad}})
		require.Error(t, err, "%q", bad)
	}
	select {
	case f := <-host.scanStarts:
		require.FailNow(t, "a scan started with a malformed filter", "%v", f)
	default:
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := c.Scan(ctx, ScanFilter{ServiceUUIDs: []string{"180f", "0000180F", cbTestSvc}})
	require.NoError(t, err)
	assert.Equal(t, []string{cbTestBattS, cbTestSvc}, cbRecv(t, host.scanStarts))
}

func TestCBScanFilterUnion(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, c := newCBTestCentral(t, host)

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	_, err := c.Scan(ctxA, ScanFilter{ServiceUUIDs: []string{cbTestSvc}})
	require.NoError(t, err)
	assert.Equal(t, []string{cbTestSvc}, cbRecv(t, host.scanStarts))

	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	_, err = c.Scan(ctxB, ScanFilter{ServiceUUIDs: []string{"180F", cbTestSvc}})
	require.NoError(t, err)
	assert.Equal(t, []string{cbTestBattS, cbTestSvc}, cbRecv(t, host.scanStarts))

	ctxAll, cancelAll := context.WithCancel(context.Background())
	all, err := c.Scan(ctxAll, ScanFilter{})
	require.NoError(t, err)
	assert.Nil(t, cbRecv(t, host.scanStarts), "an unfiltered consumer widens the scan to everything")

	cancelAll()
	cbRequireClosed(t, all)
	assert.Equal(t, []string{cbTestBattS, cbTestSvc}, cbRecv(t, host.scanStarts))

	cancelB()
	assert.Equal(t, []string{cbTestSvc}, cbRecv(t, host.scanStarts))

	cancelA()
	require.Eventually(t, func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return !host.scanning && host.stops == 1
	}, cbTestWait, time.Millisecond)
}

func TestCBScanFiltersAndDedups(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, c := newCBTestCentral(t, host)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results, err := c.Scan(ctx, ScanFilter{ServiceUUIDs: []string{"6E400001-B5A3-F393-E0A9-E50E24DCCA9E"}})
	require.NoError(t, err)
	cbRecv(t, host.scanStarts)

	reader := cbScanResult(cbTestID, "Zap", "6E400001-B5A3-F393-E0A9-E50E24DCCA9E", nil, "", -60)
	other := cbScanResult("11111111-2222-3333-4444-555555555555", "Other", "180F", nil, "", -50)

	host.sink.onDiscover(other)
	host.sink.onDiscover(reader)
	got := cbRecv(t, results)
	assert.Equal(t, cbTestID, got.Address)
	assert.Equal(t, "Zap", got.Name)
	assert.Equal(t, []string{cbTestSvc}, got.ServiceUUIDs)

	// The same advertisement at another strength is not news.
	host.sink.onDiscover(cbScanResult(cbTestID, "Zap", "6E400001-B5A3-F393-E0A9-E50E24DCCA9E", nil, "", -70))
	host.sink.onDiscover(cbScanResult(cbTestID, "Zap Pad", "", nil, "", -70))
	got = cbRecv(t, results)
	assert.Equal(t, "Zap Pad", got.Name)
	assert.Equal(t, []string{cbTestSvc}, got.ServiceUUIDs, "what was heard before is kept")
	select {
	case r := <-results:
		require.FailNow(t, "unexpected scan result", "%+v", r)
	default:
	}

	cancel()
	cbRequireClosed(t, results)
}

// A device advertising nothing but its presence, with no signal reading,
// is still reported once.
func TestCBScanReportsBareFirstSighting(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, c := newCBTestCentral(t, host)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results, err := c.Scan(ctx, ScanFilter{})
	require.NoError(t, err)
	cbRecv(t, host.scanStarts)

	host.sink.onDiscover(cbScanResult(cbTestID, "", "", nil, "", 127))
	got := cbRecv(t, results)
	assert.Equal(t, cbTestID, got.Address)
	assert.False(t, got.HasRSSI)
	host.sink.onDiscover(cbScanResult(cbTestID, "", "", nil, "", 127))
	host.sink.onDiscover(cbScanResult(cbTestID, "", "", []byte{0x34, 0x12}, "", 127))
	got = cbRecv(t, results)
	assert.Contains(t, got.ManufacturerData, uint16(0x1234), "an empty payload is still recorded")
	select {
	case r := <-results:
		require.FailNow(t, "unexpected scan result", "%+v", r)
	default:
	}
}

func TestCBFindKnownDevice(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	host.known[cbTestID] = true
	_, c := newCBTestCentral(t, host)

	dev, err := c.Find(context.Background(), " 6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b ")
	require.NoError(t, err)
	assert.Equal(t, cbTestID, dev.Address())
	select {
	case f := <-host.scanStarts:
		require.FailNow(t, "a known device needs no scan", "%v", f)
	default:
	}
}

func TestCBFindScansForUnknownDevice(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, c := newCBTestCentral(t, host)

	type found struct {
		dev Device
		err error
	}
	done := make(chan found, 1)
	go func() {
		dev, err := c.Find(context.Background(), cbTestID)
		done <- found{dev: dev, err: err}
	}()
	assert.Nil(t, cbRecv(t, host.scanStarts), "the scan is unfiltered")

	host.sink.onDiscover(cbScanResult("11111111-2222-3333-4444-555555555555", "Other", "", nil, "", -40))
	host.set(func(f *fakeCBHost) { f.known[cbTestID] = true })
	host.sink.onDiscover(cbScanResult(cbTestID, "Zap", "", nil, "", -40))

	got := cbRecv(t, done)
	require.NoError(t, got.err)
	assert.Equal(t, cbTestID, got.dev.Address())
	require.Eventually(t, func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return !host.scanning
	}, cbTestWait, time.Millisecond, "the scan stops once the device is found")
}

func TestCBFindHeardButNotRetrievable(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, c := newCBTestCentral(t, host)
	done := make(chan error, 1)
	go func() {
		_, err := c.Find(context.Background(), cbTestID)
		done <- err
	}()
	cbRecv(t, host.scanStarts)
	host.sink.onDiscover(cbScanResult(cbTestID, "Zap", "", nil, "", -40))
	require.ErrorIs(t, cbRecv(t, done), ErrNotFound)
}

func TestCBFindEndsWithContext(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, c := newCBTestCentral(t, host)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := c.Find(ctx, cbTestID)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestCBFindEndsWhenGone(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	a, c := newCBTestCentral(t, host)
	done := make(chan error, 1)
	go func() {
		_, err := c.Find(context.Background(), cbTestID)
		done <- err
	}()
	cbRecv(t, host.scanStarts)
	host.sink.onState(cbStatePoweredOff)
	require.ErrorIs(t, cbRecv(t, done), ErrPoweredOff)
	cbRequireClosed(t, a.Gone())
}

func TestCBFindAddressNeverMatches(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, c := newCBTestCentral(t, host)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := c.Find(ctx, "aa:bb:cc:dd:ee:ff")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	select {
	case f := <-host.scanStarts:
		require.FailNow(t, "an address cannot be found by scanning on macOS", "%v", f)
	default:
	}
}

func TestCBFindRejectsGarbage(t *testing.T) {
	t.Parallel()
	_, c := newCBTestCentral(t, newFakeCBHost())
	_, err := c.Find(context.Background(), "not-a-device")
	require.Error(t, err)
}

func TestCBConnectDiscovers(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, d := connectedCBDevice(t, host)

	_, err := d.Characteristic("6E400001-B5A3-F393-E0A9-E50E24DCCA9E", "6E400003-B5A3-F393-E0A9-E50E24DCCA9E")
	require.NoError(t, err)
	_, err = d.Characteristic(cbTestSvc, "6e400009-b5a3-f393-e0a9-e50e24dcca9e")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = d.Characteristic("180F", "2A19")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestCBConnectFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		setup func(f *fakeCBHost)
		want  error
		name  string
	}{
		{
			name:  "connect refused",
			setup: func(f *fakeCBHost) { f.connectErr = errors.New("peer refused") },
		},
		{
			name:  "service discovery failed",
			setup: func(f *fakeCBHost) { f.servicesErr = errors.New("gatt error") },
		},
		{
			name: "disconnected while connecting",
			setup: func(f *fakeCBHost) {
				f.connectHook = func(id string) { f.sink.onDisconnect(id, errors.New("link lost")) }
			},
			want: errDisconnected,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			host := newFakeCBHost()
			host.known[cbTestID] = true
			host.services[cbTestID] = map[string][]string{cbTestSvc: {cbTestTX}}
			host.set(tt.setup)
			a, c := newCBTestCentral(t, host)
			dev, err := c.Find(context.Background(), cbTestID)
			require.NoError(t, err)

			err = dev.Connect(context.Background())
			require.Error(t, err)
			if tt.want != nil {
				require.ErrorIs(t, err, tt.want)
			}
			cbRequireClosed(t, dev.Disconnected())
			host.set(func(f *fakeCBHost) {
				assert.Contains(t, f.cancelled, cbTestID, "a failed connect is cancelled")
				assert.Contains(t, f.forgotten, cbTestID)
			})
			assert.Nil(t, a.device(cbTestID))
		})
	}
}

func TestCBConnectCancelled(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	host.known[cbTestID] = true
	started := make(chan struct{})
	host.connectHook = func(string) { close(started) }
	_, c := newCBTestCentral(t, host)
	dev, err := c.Find(context.Background(), cbTestID)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- dev.Connect(ctx) }()
	cbRecv(t, started)
	cancel()
	require.ErrorIs(t, cbRecv(t, done), context.Canceled)
	host.set(func(f *fakeCBHost) { assert.Contains(t, f.cancelled, cbTestID) })
}

func TestCBDisconnectWaitsForLinkToGo(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	a, d := connectedCBDevice(t, host)
	cancelled := make(chan struct{})
	host.set(func(f *fakeCBHost) { f.cancelHook = func(string) { close(cancelled) } })
	done := make(chan error, 1)
	go func() { done <- d.Disconnect(context.Background()) }()
	cbRecv(t, cancelled)
	select {
	case <-done:
		require.FailNow(t, "Disconnect returned before the link went")
	case <-time.After(50 * time.Millisecond):
	}
	assert.Same(t, d, a.device(cbTestID), "the device keeps its events until the link goes")

	host.sink.onDisconnect(cbTestID, nil)
	require.NoError(t, cbRecv(t, done))
	cbRequireClosed(t, d.Disconnected())
	assert.Nil(t, a.device(cbTestID))
	// A second Disconnect does nothing.
	require.NoError(t, d.Disconnect(context.Background()))
	host.set(func(f *fakeCBHost) {
		assert.Equal(t, []string{cbTestID}, f.cancelled)
		assert.Equal(t, []string{cbTestID}, f.forgotten)
	})
}

func TestCBSubscribeStreamsUntilDisconnect(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, d := connectedCBDevice(t, host)
	rc, err := d.Characteristic(cbTestSvc, cbTestTX)
	require.NoError(t, err)

	values, err := rc.Subscribe(context.Background())
	require.NoError(t, err)
	host.sink.onValue(cbTestID, cbTestSvc, cbTestTX, []byte("hello"), nil)
	host.sink.onValue(cbTestID, cbTestSvc, cbTestRX, []byte("other char"), nil)
	host.sink.onValue(cbTestID, cbTestSvc, cbTestTX, []byte("world"), nil)
	assert.Equal(t, []byte("hello"), cbRecv(t, values))
	assert.Equal(t, []byte("world"), cbRecv(t, values))

	host.sink.onDisconnect(cbTestID, errors.New("link lost"))
	cbRequireClosed(t, values)
	cbRequireClosed(t, d.Disconnected())
}

func TestCBSubscribeStopsNotifyOnCancel(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, d := connectedCBDevice(t, host)
	rc, err := d.Characteristic(cbTestSvc, cbTestTX)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	values, err := rc.Subscribe(ctx)
	require.NoError(t, err)
	cancel()
	cbRequireClosed(t, values)
	require.Eventually(t, func() bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return slices.Equal(host.notifies, []bool{true, false})
	}, cbTestWait, time.Millisecond)
}

// A caller that gives up on enabling notifications still has them turned
// off behind it, in case the peripheral accepts the enable afterwards.
func TestCBSubscribeCancelledWhileEnablingTurnsNotifyOff(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, d := connectedCBDevice(t, host)
	rc, err := d.Characteristic(cbTestSvc, cbTestTX)
	require.NoError(t, err)
	calls := make(chan bool, 4)
	host.set(func(f *fakeCBHost) { f.notifyHook = func(_, _, _ string, on bool) { calls <- on } })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, subErr := rc.Subscribe(ctx)
		done <- subErr
	}()
	assert.True(t, cbRecv(t, calls))
	cancel()
	require.ErrorIs(t, cbRecv(t, done), context.Canceled)
	assert.False(t, cbRecv(t, calls), "notifications are turned off again")
	host.sink.onNotifyState(cbTestID, cbTestSvc, cbTestTX, nil)
	host.sink.onNotifyState(cbTestID, cbTestSvc, cbTestTX, nil)
	d.mu.Lock()
	assert.Empty(t, d.subs)
	d.mu.Unlock()
}

// A subscriber arriving while the last one's disable is in flight waits
// for it, so its own enable is what the peripheral is left with.
func TestCBSubscribeWaitsForAnEarlierDisable(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, d := connectedCBDevice(t, host)
	rc, err := d.Characteristic(cbTestSvc, cbTestTX)
	require.NoError(t, err)

	ctxA, cancelA := context.WithCancel(context.Background())
	valuesA, err := rc.Subscribe(ctxA)
	require.NoError(t, err)

	calls := make(chan bool, 4)
	host.set(func(f *fakeCBHost) {
		f.notifyHook = func(id, service, char string, on bool) {
			calls <- on
			if on {
				f.sink.onNotifyState(id, service, char, nil)
			}
		}
	})
	cancelA()
	cbRequireClosed(t, valuesA)
	assert.False(t, cbRecv(t, calls))

	type subResult struct {
		values <-chan []byte
		err    error
	}
	done := make(chan subResult, 1)
	go func() {
		values, subErr := rc.Subscribe(context.Background())
		done <- subResult{values: values, err: subErr}
	}()
	select {
	case <-done:
		require.FailNow(t, "subscribed before the earlier disable was acknowledged")
	case <-calls:
		require.FailNow(t, "enabled before the earlier disable was acknowledged")
	case <-time.After(50 * time.Millisecond):
	}

	host.sink.onNotifyState(cbTestID, cbTestSvc, cbTestTX, nil)
	got := cbRecv(t, done)
	require.NoError(t, got.err)
	assert.True(t, cbRecv(t, calls))
	host.sink.onValue(cbTestID, cbTestSvc, cbTestTX, []byte("x"), nil)
	assert.Equal(t, []byte("x"), cbRecv(t, got.values))
}

func TestCBSubscribeNotifyRefused(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	host.notifyErr = errors.New("not permitted")
	_, d := connectedCBDevice(t, host)
	rc, err := d.Characteristic(cbTestSvc, cbTestTX)
	require.NoError(t, err)
	_, err = rc.Subscribe(context.Background())
	require.Error(t, err)
	d.mu.Lock()
	assert.Empty(t, d.subs)
	d.mu.Unlock()
}

func TestCBSubscribeDisconnectWhileEnabling(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	host.notifyHook = func(id, _, _ string, _ bool) { host.sink.onDisconnect(id, nil) }
	_, d := connectedCBDevice(t, host)
	rc, err := d.Characteristic(cbTestSvc, cbTestTX)
	require.NoError(t, err)
	_, err = rc.Subscribe(context.Background())
	require.ErrorIs(t, err, errDisconnected)
}

func TestCBReadWrite(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, d := connectedCBDevice(t, host)
	rx, err := d.Characteristic(cbTestSvc, cbTestRX)
	require.NoError(t, err)

	host.set(func(f *fakeCBHost) { f.readValue = []byte{1, 2, 3} })
	got, err := rx.Read(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []byte{1, 2, 3}, got)

	host.set(func(f *fakeCBHost) { f.readErr = errors.New("read not permitted") })
	_, err = rx.Read(context.Background())
	require.Error(t, err)

	require.NoError(t, rx.Write(context.Background(), []byte("a"), true))
	host.set(func(f *fakeCBHost) { f.writeErr = errors.New("write not permitted") })
	require.Error(t, rx.Write(context.Background(), []byte("b"), true))
	require.NoError(t, rx.Write(context.Background(), []byte("c"), false))
	host.set(func(f *fakeCBHost) {
		assert.Equal(t, [][]byte{[]byte("a"), []byte("b"), []byte("c")}, f.writes)
	})
}

func TestCBWriteWithoutResponseWaitsForRoom(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, d := connectedCBDevice(t, host)
	rx, err := d.Characteristic(cbTestSvc, cbTestRX)
	require.NoError(t, err)

	host.set(func(f *fakeCBHost) { f.canSend = false })
	done := make(chan error, 1)
	go func() { done <- rx.Write(context.Background(), []byte("x"), false) }()
	require.Eventually(t, func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.readyWait) == 1
	}, cbTestWait, time.Millisecond)
	host.set(func(f *fakeCBHost) { assert.Empty(t, f.writes) })

	host.set(func(f *fakeCBHost) { f.canSend = true })
	host.sink.onReadyToWrite(cbTestID)
	require.NoError(t, cbRecv(t, done))
	host.set(func(f *fakeCBHost) { assert.Equal(t, [][]byte{[]byte("x")}, f.writes) })
	d.mu.Lock()
	assert.Empty(t, d.readyWait)
	d.mu.Unlock()
}

// Two writers cannot both take the queue's last room: the second checks
// only once the first's write is submitted.
func TestCBWriteWithoutResponseTakesRoomInTurn(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, d := connectedCBDevice(t, host)
	rx, err := d.Characteristic(cbTestSvc, cbTestRX)
	require.NoError(t, err)

	checks := make(chan struct{}, 8)
	gate := make(chan struct{})
	var first sync.Once
	host.set(func(f *fakeCBHost) {
		f.fillOnWrite = true
		f.canSendHook = func() {
			checks <- struct{}{}
			first.Do(func() { <-gate })
		}
	})

	doneA := make(chan error, 1)
	go func() { doneA <- rx.Write(context.Background(), []byte("a"), false) }()
	cbRecv(t, checks)
	doneB := make(chan error, 1)
	go func() { doneB <- rx.Write(context.Background(), []byte("b"), false) }()
	select {
	case <-checks:
		require.FailNow(t, "a second writer checked for room the first had not used yet")
	case <-doneB:
		require.FailNow(t, "a second writer finished while the first held the room")
	case <-time.After(50 * time.Millisecond):
	}

	close(gate)
	require.NoError(t, cbRecv(t, doneA))
	cbRecv(t, checks)
	host.set(func(f *fakeCBHost) {
		assert.Equal(t, [][]byte{[]byte("a")}, f.writes, "the queue is full after the first write")
		f.canSend = true
	})
	host.sink.onReadyToWrite(cbTestID)
	require.NoError(t, cbRecv(t, doneB))
	host.set(func(f *fakeCBHost) { assert.Equal(t, [][]byte{[]byte("a"), []byte("b")}, f.writes) })
}

func TestCBWriteWithoutResponseEndsOnDisconnect(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	host.canSend = false
	_, d := connectedCBDevice(t, host)
	rx, err := d.Characteristic(cbTestSvc, cbTestRX)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- rx.Write(context.Background(), []byte("x"), false) }()
	require.Eventually(t, func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.readyWait) == 1
	}, cbTestWait, time.Millisecond)
	host.sink.onDisconnect(cbTestID, nil)
	require.ErrorIs(t, cbRecv(t, done), errDisconnected)
}

func TestCBMTU(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, d := connectedCBDevice(t, host)
	rx, err := d.Characteristic(cbTestSvc, cbTestRX)
	require.NoError(t, err)

	mtu, err := rx.MTU(context.Background())
	require.NoError(t, err)
	assert.Zero(t, mtu, "unknown until the link reports it")

	host.set(func(f *fakeCBHost) { f.maxWrite = 182 })
	mtu, err = rx.MTU(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 185, mtu)
}

func TestCBEventsForUnknownDevicesAreIgnored(t *testing.T) {
	t.Parallel()
	host := newFakeCBHost()
	_, _ = newCBTestCentral(t, host)
	const stranger = "11111111-2222-3333-4444-555555555555"
	host.sink.onConnect(stranger)
	host.sink.onConnectFail(stranger, nil)
	host.sink.onDisconnect(stranger, nil)
	host.sink.onServices(stranger, nil, nil)
	host.sink.onCharacteristics(stranger, cbTestSvc, nil, nil)
	host.sink.onNotifyState(stranger, cbTestSvc, cbTestTX, nil)
	host.sink.onValue(stranger, cbTestSvc, cbTestTX, []byte{1}, nil)
	host.sink.onWrite(stranger, cbTestSvc, cbTestTX, nil)
	host.sink.onReadyToWrite(stranger)
}

func TestCBUUIDForms(t *testing.T) {
	t.Parallel()
	assert.Equal(t, cbTestBattS, cbUUIDIn("180F"))
	assert.Equal(t, "12345678-0000-1000-8000-00805f9b34fb", cbUUIDIn("12345678"))
	assert.Equal(t, cbTestSvc, cbUUIDIn("6E400001-B5A3-F393-E0A9-E50E24DCCA9E"))
	assert.Equal(t, "180F", cbUUIDOut(cbTestBattS))
	assert.Equal(t, "180F", cbUUIDOut("180f"))
	assert.Equal(t, "12345678", cbUUIDOut("12345678-0000-1000-8000-00805F9B34FB"))
	assert.Equal(t, "6E400001-B5A3-F393-E0A9-E50E24DCCA9E", cbUUIDOut(cbTestSvc))
	assert.Equal(t, []string{cbTestBattS, cbTestSvc}, cbUUIDList("180F,6E400001-B5A3-F393-E0A9-E50E24DCCA9E,"))
	assert.Nil(t, cbUUIDList(""))
}

func TestCBScanResultFromAdvertisement(t *testing.T) {
	t.Parallel()
	r := cbScanResult("6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b", "Zap", "180F",
		[]byte{0x34, 0x12, 0xaa, 0xbb}, "180F=64,bad,FEAA=zz", -61)
	assert.Equal(t, cbTestID, r.Address)
	assert.Equal(t, "Zap", r.Name)
	assert.Equal(t, []string{cbTestBattS}, r.ServiceUUIDs)
	assert.Equal(t, map[uint16][]byte{0x1234: {0xaa, 0xbb}}, r.ManufacturerData)
	assert.Equal(t, map[string][]byte{cbTestBattS: {0x64}}, r.ServiceData)
	assert.True(t, r.HasRSSI)
	assert.Equal(t, int16(-61), r.RSSI)

	r = cbScanResult(cbTestID, "", "", []byte{0x01}, "", 127)
	assert.False(t, r.HasRSSI, "127 means CoreBluetooth has no reading")
	assert.Nil(t, r.ManufacturerData, "too short to hold a company identifier")
	assert.Nil(t, r.ServiceData)
}

func TestCBStateAndErrorConversions(t *testing.T) {
	t.Parallel()
	assert.Equal(t, cbStatePoweredOn, cbStateFrom(5))
	assert.Equal(t, cbStateUnknown, cbStateFrom(9))
	assert.Equal(t, cbStateUnknown, cbStateFrom(-1))
	require.NoError(t, cbError(""))
	require.ErrorIs(t, cbError(cbNotFound), ErrNotFound)
	require.EqualError(t, cbError("Peer removed pairing information"),
		"corebluetooth: Peer removed pairing information")
}
