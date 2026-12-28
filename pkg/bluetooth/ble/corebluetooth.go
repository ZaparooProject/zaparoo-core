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

// The macOS backend. CoreBluetooth is reached only through cbHost, which
// corebluetooth_darwin.go implements over a CBCentralManager; tests use a
// fake, so this logic builds and runs on every platform.

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
)

// cbState mirrors CBManagerState.
type cbState int

const (
	cbStateUnknown cbState = iota
	cbStateResetting
	cbStateUnsupported
	cbStateUnauthorized
	cbStatePoweredOff
	cbStatePoweredOn
)

// decided reports whether the state is one CoreBluetooth settles in, as
// opposed to one it passes through.
func (s cbState) decided() bool {
	return s != cbStateUnknown && s != cbStateResetting
}

// err turns a state into one of this package's errors, or nil when the
// radio is usable.
func (s cbState) err() error {
	switch s {
	case cbStatePoweredOn:
		return nil
	case cbStatePoweredOff:
		return ErrPoweredOff
	case cbStateUnauthorized:
		return fmt.Errorf("%w: Core is not allowed to use Bluetooth; "+
			"allow it in System Settings, Privacy & Security, Bluetooth", ErrUnavailable)
	case cbStateUnsupported:
		return fmt.Errorf("%w: this Mac does not support Bluetooth LE", ErrNoAdapter)
	case cbStateResetting:
		return fmt.Errorf("%w: bluetooth is resetting", ErrUnavailable)
	default:
		return fmt.Errorf("%w: bluetooth state not known yet; "+
			"if macOS is asking whether Core may use Bluetooth, allow it", ErrUnavailable)
	}
}

// cbNotFound is the error text the bridge reports for a peripheral,
// service or characteristic it no longer has.
const cbNotFound = "not found"

// cbError turns an error text from CoreBluetooth into an error, or nil
// when there is none.
func cbError(msg string) error {
	switch msg {
	case "":
		return nil
	case cbNotFound:
		return ErrNotFound
	default:
		return errors.New("corebluetooth: " + msg)
	}
}

// cbHost is one CBCentralManager. Peripherals, services and
// characteristics are named by their identifiers and UUIDs in the form
// cbUUIDOut gives. Every operation but the queries returns at once and
// reports its outcome to the cbSink the host was created with. None may be
// called while holding a lock a cbSink callback takes: the queries wait for
// the manager's queue, which may be running a callback.
type cbHost interface {
	// startScan scans for devices advertising one of serviceUUIDs, or for
	// every device when there are none, replacing any running scan.
	startScan(serviceUUIDs []string)
	stopScan()
	// retrieve looks up a peripheral the system knows by identifier and
	// keeps it for the other calls. It reports whether there is one.
	retrieve(id string) bool
	// forget lets go of a retrieved peripheral.
	forget(id string)
	connect(id string)
	// cancelConnection ends a connection or a pending connect.
	cancelConnection(id string)
	discoverServices(id string)
	discoverCharacteristics(id, service string)
	setNotify(id, service, char string, on bool)
	read(id, service, char string)
	write(id, service, char string, value []byte, withResponse bool)
	// canSendWriteWithoutResponse reports whether the peripheral's queue
	// of writes without response has room.
	canSendWriteWithoutResponse(id string) bool
	// maxWriteLength is the longest write without response the link
	// takes, or 0 when unknown.
	maxWriteLength(id string) int
	// close stops scanning, drops every connection and stops callbacks.
	// It must not be called from a callback.
	close()
}

// cbSink receives a cbHost's callbacks, on the manager's queue. None may
// block.
type cbSink interface {
	onState(state cbState)
	onDiscover(r *ScanResult)
	onConnect(id string)
	onConnectFail(id string, err error)
	onDisconnect(id string, err error)
	onServices(id string, uuids []string, err error)
	onCharacteristics(id, service string, uuids []string, err error)
	onNotifyState(id, service, char string, err error)
	onValue(id, service, char string, value []byte, err error)
	onWrite(id, service, char string, err error)
	onReadyToWrite(id string)
}

// cbAdapter is the macOS Adapter. Opening it touches nothing: the
// CBCentralManager, which is what makes macOS ask the user whether Core may
// use Bluetooth, is created the first time the central is asked for. macOS
// has no API to act as a GATT server for Core's app transport, so the
// adapter is central only.
type cbAdapter struct {
	newHost func(cbSink) (cbHost, error)
	host    cbHost
	// stateChanged is closed and replaced on every state change.
	stateChanged chan struct{}
	gone         chan struct{}
	// goneCause is why gone was closed. It is written once, before gone is
	// closed, and only read after.
	goneCause error
	scans     map[*cbScan]struct{}
	devices   map[string]*cbDevice
	// scanFilter is the filter the running scan was started with; nil with
	// scanning set means every device.
	scanFilter  []string
	callTimeout time.Duration
	state       cbState
	mu          syncutil.Mutex
	// hostMu serialises creating the host.
	hostMu syncutil.Mutex
	// scanMu serialises working out the scan filter with applying it, so
	// two scans starting and stopping at once cannot apply a stale one.
	scanMu   syncutil.Mutex
	goneOnce sync.Once
	// poweredOn is set once the radio has been usable, after which losing
	// it ends the adapter.
	poweredOn bool
	scanning  bool
	closed    bool
}

func newCBAdapter(newHost func(cbSink) (cbHost, error), callTimeout time.Duration) *cbAdapter {
	return &cbAdapter{
		newHost:      newHost,
		callTimeout:  callTimeout,
		stateChanged: make(chan struct{}),
		gone:         make(chan struct{}),
		scans:        make(map[*cbScan]struct{}),
		devices:      make(map[string]*cbDevice),
	}
}

// Address is empty: macOS does not tell apps the controller's address.
func (*cbAdapter) Address() string { return "" }

func (*cbAdapter) Roles() []Role { return []Role{RoleCentral} }

func (a *cbAdapter) Gone() <-chan struct{} { return a.gone }

// Peripheral reports ErrUnsupported: CoreBluetooth's peripheral manager
// cannot host the app transport.
func (*cbAdapter) Peripheral() (Peripheral, error) {
	return nil, fmt.Errorf("%w: macOS cannot run the bluetooth app transport", ErrUnsupported)
}

// Central creates the CBCentralManager and waits for it to say whether the
// radio is usable. It never asks the user to switch Bluetooth on.
func (a *cbAdapter) Central() (Central, error) {
	if _, err := a.ensureHost(); err != nil {
		return nil, err
	}
	if err := a.waitUsable(); err != nil {
		return nil, err
	}
	return &cbCentral{a: a}, nil
}

// GoneCause implements GoneCauser.
func (a *cbAdapter) GoneCause() error {
	select {
	case <-a.gone:
		return a.goneCause
	default:
		return nil
	}
}

func (a *cbAdapter) Close() error {
	a.markGone(nil)
	a.mu.Lock()
	a.closed = true
	host := a.host
	a.host = nil
	a.mu.Unlock()
	if host != nil {
		host.close()
	}
	return nil
}

// markGone gives the adapter up and drops every device. Only the first
// call's cause is kept.
func (a *cbAdapter) markGone(cause error) {
	a.goneOnce.Do(func() {
		a.goneCause = cause
		close(a.gone)
	})
	a.mu.Lock()
	devices := make([]*cbDevice, 0, len(a.devices))
	for _, d := range a.devices {
		devices = append(devices, d)
	}
	a.mu.Unlock()
	for _, d := range devices {
		d.drop()
	}
}

// goneErr is the error for an adapter that is gone.
func (a *cbAdapter) goneErr() error {
	if cause := a.GoneCause(); cause != nil {
		return cause
	}
	return fmt.Errorf("%w: bluetooth adapter closed", ErrUnavailable)
}

func (a *cbAdapter) ensureHost() (cbHost, error) {
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	a.mu.Lock()
	host, closed := a.host, a.closed
	a.mu.Unlock()
	if closed {
		return nil, a.goneErr()
	}
	if host != nil {
		return host, nil
	}
	host, err := a.newHost(a)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		host.close()
		return nil, a.goneErr()
	}
	a.host = host
	a.mu.Unlock()
	return host, nil
}

func (a *cbAdapter) currentHost() cbHost {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.host
}

// waitUsable waits up to the call timeout for the manager to settle on a
// state, and reports why the radio cannot be used if it is not on.
func (a *cbAdapter) waitUsable() error {
	timer := time.NewTimer(a.callTimeout)
	defer timer.Stop()
	for {
		// A radio that came back after the adapter gave up is no use to
		// it: its devices and scans are gone for good.
		select {
		case <-a.gone:
			return a.goneErr()
		default:
		}
		a.mu.Lock()
		state, changed := a.state, a.stateChanged
		a.mu.Unlock()
		if state.decided() {
			return state.err()
		}
		select {
		case <-changed:
		case <-a.gone:
			return a.goneErr()
		case <-timer.C:
			return state.err()
		}
	}
}

func (a *cbAdapter) onState(state cbState) {
	a.mu.Lock()
	a.state = state
	close(a.stateChanged)
	a.stateChanged = make(chan struct{})
	lost := a.poweredOn && state != cbStatePoweredOn
	if state == cbStatePoweredOn {
		a.poweredOn = true
	}
	a.mu.Unlock()
	if lost {
		cause := state.err()
		log.Debug().Err(cause).Msg("bluetooth went away")
		a.markGone(cause)
	}
}

func (a *cbAdapter) device(id string) *cbDevice {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.devices[id]
}

// cbScan is one consumer of the shared CoreBluetooth scan.
type cbScan struct {
	deliver func(*ScanResult)
	// filter is the service UUIDs the consumer wants; empty for every
	// device.
	filter []string
}

// addScan joins a scan. CoreBluetooth runs one scan per manager, so it is
// restarted with a filter covering every consumer. Restarting also has it
// report again the devices it already reported, which the new consumer has
// not seen.
func (a *cbAdapter) addScan(s *cbScan) error {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	a.mu.Lock()
	select {
	case <-a.gone:
		a.mu.Unlock()
		return a.goneErr()
	default:
	}
	host := a.host
	if host == nil {
		a.mu.Unlock()
		return fmt.Errorf("%w: bluetooth central not started", ErrUnavailable)
	}
	a.scans[s] = struct{}{}
	filter := a.scanFilterLocked()
	a.scanFilter, a.scanning = filter, true
	a.mu.Unlock()
	host.startScan(filter)
	return nil
}

// removeScan leaves a scan, narrowing or stopping it.
func (a *cbAdapter) removeScan(s *cbScan) {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	a.mu.Lock()
	delete(a.scans, s)
	host := a.host
	if host == nil || !a.scanning {
		a.mu.Unlock()
		return
	}
	if len(a.scans) == 0 {
		a.scanFilter, a.scanning = nil, false
		a.mu.Unlock()
		host.stopScan()
		return
	}
	filter := a.scanFilterLocked()
	if slices.Equal(filter, a.scanFilter) {
		a.mu.Unlock()
		return
	}
	a.scanFilter = filter
	a.mu.Unlock()
	host.startScan(filter)
}

// scanFilterLocked is the union of every consumer's filter, or nil when one
// of them wants every device.
func (a *cbAdapter) scanFilterLocked() []string {
	var filter []string
	for s := range a.scans {
		if len(s.filter) == 0 {
			return nil
		}
		for _, uuid := range s.filter {
			if !slices.Contains(filter, uuid) {
				filter = append(filter, uuid)
			}
		}
	}
	slices.Sort(filter)
	return filter
}

func (a *cbAdapter) onDiscover(r *ScanResult) {
	a.mu.Lock()
	scans := make([]*cbScan, 0, len(a.scans))
	for s := range a.scans {
		scans = append(scans, s)
	}
	a.mu.Unlock()
	for _, s := range scans {
		s.deliver(r)
	}
}

func (a *cbAdapter) onConnect(id string) {
	if d := a.device(id); d != nil {
		d.connected(nil)
	}
}

func (a *cbAdapter) onConnectFail(id string, err error) {
	if d := a.device(id); d != nil {
		if err == nil {
			err = errors.New("connection failed")
		}
		d.connected(err)
	}
}

func (a *cbAdapter) onDisconnect(id string, err error) {
	d := a.device(id)
	if d == nil {
		return
	}
	if err != nil {
		log.Debug().Err(err).Str("device", id).Msg("bluetooth device disconnected")
	}
	d.connected(errDisconnected)
	d.drop()
}

func (a *cbAdapter) onServices(id string, uuids []string, err error) {
	if d := a.device(id); d != nil {
		d.mu.Lock()
		w := d.servicesWait
		d.servicesWait = nil
		d.mu.Unlock()
		send(w, cbListResult{uuids: uuids, err: err})
	}
}

func (a *cbAdapter) onCharacteristics(id, service string, uuids []string, err error) {
	if d := a.device(id); d != nil {
		d.mu.Lock()
		w := d.charsWait[service]
		delete(d.charsWait, service)
		d.mu.Unlock()
		send(w, cbListResult{uuids: uuids, err: err})
	}
}

func (a *cbAdapter) onNotifyState(id, service, char string, err error) {
	if d := a.device(id); d != nil {
		send(popWaiter(d, d.notifyWait, charKey(service, char)), err)
	}
}

// onValue completes the oldest read of the characteristic, if one is
// waiting, and otherwise is a notification. CoreBluetooth reports both the
// same way, so a notification that arrives while a read is outstanding is
// taken for the read's value.
func (a *cbAdapter) onValue(id, service, char string, value []byte, err error) {
	d := a.device(id)
	if d == nil {
		return
	}
	key := charKey(service, char)
	if w := popWaiter(d, d.readWait, key); w != nil {
		send(w, cbReadResult{value: value, err: err})
		return
	}
	if err != nil {
		log.Debug().Err(err).Str("device", id).Str("characteristic", char).Msg("bluetooth notification failed")
		return
	}
	d.mu.Lock()
	subs := make([]*cbSub, 0, len(d.subs[key]))
	for s := range d.subs[key] {
		subs = append(subs, s)
	}
	d.mu.Unlock()
	for _, s := range subs {
		s.deliver(value)
	}
}

func (a *cbAdapter) onWrite(id, service, char string, err error) {
	if d := a.device(id); d != nil {
		send(popWaiter(d, d.writeWait, charKey(service, char)), err)
	}
}

func (a *cbAdapter) onReadyToWrite(id string) {
	if d := a.device(id); d != nil {
		d.mu.Lock()
		waiters := d.readyWait
		d.readyWait = nil
		d.mu.Unlock()
		for _, w := range waiters {
			close(w)
		}
	}
}

// send delivers v to a waiter's buffered channel, if there is a waiter.
func send[T any](w chan T, v T) {
	if w != nil {
		select {
		case w <- v:
		default:
		}
	}
}

// popWaiter removes and returns the oldest waiter under key, or nil.
func popWaiter[T any](d *cbDevice, waiters map[string][]chan T, key string) chan T {
	d.mu.Lock()
	defer d.mu.Unlock()
	queue := waiters[key]
	if len(queue) == 0 {
		return nil
	}
	w := queue[0]
	if len(queue) == 1 {
		delete(waiters, key)
	} else {
		waiters[key] = queue[1:]
	}
	return w
}

func charKey(service, char string) string { return service + "|" + char }

// cbCentral is the macOS Central.
type cbCentral struct {
	a *cbAdapter
}

// Scan reports matching devices in range until ctx ends or the adapter is
// gone. A device is reported when first heard and again when something but
// its signal strength changes.
func (c *cbCentral) Scan(ctx context.Context, filter ScanFilter) (<-chan ScanResult, error) {
	want := make([]string, 0, len(filter.ServiceUUIDs))
	for _, uuid := range filter.ServiceUUIDs {
		// CoreBluetooth aborts the process on a UUID it cannot parse.
		if !cbValidUUID(uuid) {
			return nil, fmt.Errorf("scan: invalid service UUID %q", uuid)
		}
		want = append(want, cbUUIDIn(uuid))
	}
	return c.watch(ctx, want, func(r *ScanResult) bool {
		return advertisesAny(r.ServiceUUIDs, want)
	})
}

// watch joins the shared scan with the given service filter and reports
// every device that passes match.
func (c *cbCentral) watch(
	ctx context.Context,
	filter []string,
	match func(*ScanResult) bool,
) (<-chan ScanResult, error) {
	out := make(chan ScanResult, scanBuffer)
	var (
		mu     syncutil.Mutex
		seen   = make(map[string]*ScanResult)
		closed bool
	)
	s := &cbScan{filter: filter, deliver: func(update *ScanResult) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return
		}
		known, heard := seen[update.Address]
		if !heard {
			known = &ScanResult{Address: update.Address}
			seen[update.Address] = known
		}
		if !mergeScanResult(known, update) && heard {
			return
		}
		if match(known) {
			emitScanResult(out, known)
		}
	}}
	if err := c.a.addScan(s); err != nil {
		return nil, fmt.Errorf("scan: %w", err)
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-c.a.gone:
		}
		c.a.removeScan(s)
		mu.Lock()
		closed = true
		close(out)
		mu.Unlock()
	}()
	return out, nil
}

// Find returns the device with the given identifier. On macOS that is the
// UUID the system gave the device, not its address, which macOS never
// reveals. A device the system already knows is returned at once, in range
// or not, and connecting to it waits for it to advertise; one it has never
// seen is scanned for, until it is heard or ctx ends. An address is
// accepted but can never be matched, so Find waits for ctx to end.
func (c *cbCentral) Find(ctx context.Context, address string) (Device, error) {
	id, err := normalizeDeviceIDFor(address, true)
	if err != nil {
		return nil, err
	}
	if _, isUUID := normalizeDeviceUUID(id); !isUUID {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("find %s: macOS does not reveal device addresses: %w", id, ctx.Err())
		case <-c.a.gone:
			return nil, c.a.goneErr()
		}
	}
	if dev := c.lookup(id); dev != nil {
		return dev, nil
	}

	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results, err := c.watch(scanCtx, nil, func(r *ScanResult) bool { return strings.EqualFold(r.Address, id) })
	if err != nil {
		return nil, err
	}
	if _, found := <-results; !found {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("find %s: %w", id, ctx.Err())
		}
		return nil, c.a.goneErr()
	}
	if dev := c.lookup(id); dev != nil {
		return dev, nil
	}
	return nil, fmt.Errorf("%w: %s was heard but macOS has no peripheral for it", ErrNotFound, id)
}

// lookup asks the system for a peripheral it knows, and returns a device
// for it or nil.
func (c *cbCentral) lookup(id string) *cbDevice {
	host := c.a.currentHost()
	if host == nil || !host.retrieve(id) {
		return nil
	}
	d := newCBDevice(c.a, id)
	c.a.mu.Lock()
	c.a.devices[id] = d
	c.a.mu.Unlock()
	return d
}

// cbListResult is the outcome of a service or characteristic discovery.
type cbListResult struct {
	err   error
	uuids []string
}

// cbReadResult is the outcome of a read.
type cbReadResult struct {
	err   error
	value []byte
}

// cbDevice is the macOS Device. Events reach it through the adapter, by
// identifier; a device found again replaces the one before it.
type cbDevice struct {
	a            *cbAdapter
	disconnected chan struct{}
	connectWait  chan error
	servicesWait chan cbListResult
	charsWait    map[string]chan cbListResult
	// The waiters below are queued per characteristic. CoreBluetooth
	// completes operations on one characteristic in the order they were
	// started, so the oldest waiter takes each completion.
	notifyWait map[string][]chan error
	readWait   map[string][]chan cbReadResult
	writeWait  map[string][]chan error
	subs       map[string]map[*cbSub]struct{}
	// services maps each service found by Connect to its characteristics.
	services map[string][]string
	// notifyTurn is held from changing a characteristic's subscribers to
	// the peripheral acknowledging the notify command that follows, so an
	// old subscriber's disable cannot land after a newer one's enable.
	notifyTurn chan struct{}
	// writeTurn is held from checking for room for a write without
	// response to submitting it. The host runs the write before the next
	// writer's check, so that check sees the room this write took.
	writeTurn chan struct{}
	id        string
	readyWait []chan struct{}
	mu        syncutil.Mutex
	// opMu holds queueing a waiter and starting its operation together,
	// so waiters queue in the order operations start.
	opMu      syncutil.Mutex
	dropOnce  sync.Once
	closeOnce sync.Once
	// linked is set once the connection is up.
	linked bool
}

func newCBDevice(a *cbAdapter, id string) *cbDevice {
	return &cbDevice{
		a:            a,
		id:           id,
		disconnected: make(chan struct{}),
		charsWait:    make(map[string]chan cbListResult),
		notifyWait:   make(map[string][]chan error),
		readWait:     make(map[string][]chan cbReadResult),
		writeWait:    make(map[string][]chan error),
		subs:         make(map[string]map[*cbSub]struct{}),
		notifyTurn:   make(chan struct{}, 1),
		writeTurn:    make(chan struct{}, 1),
	}
}

// takeTurn waits for turn, giving up as cbAwait does.
func (d *cbDevice) takeTurn(ctx context.Context, turn chan struct{}) error {
	select {
	case turn <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-d.disconnected:
		return errDisconnected
	case <-d.a.gone:
		return d.a.goneErr()
	}
}

func (d *cbDevice) Address() string { return d.id }

func (d *cbDevice) Disconnected() <-chan struct{} { return d.disconnected }

func (d *cbDevice) drop() {
	d.dropOnce.Do(func() { close(d.disconnected) })
}

// connected completes a pending connect.
func (d *cbDevice) connected(err error) {
	d.mu.Lock()
	w := d.connectWait
	d.connectWait = nil
	if err == nil && w != nil {
		d.linked = true
	}
	d.mu.Unlock()
	send(w, err)
}

// cbAwait waits for an operation's outcome, the device dropping, the adapter
// going, or ctx.
func cbAwait[T any](ctx context.Context, d *cbDevice, w <-chan T) (T, error) {
	var zero T
	select {
	case v := <-w:
		return v, nil
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-d.disconnected:
		return zero, errDisconnected
	case <-d.a.gone:
		return zero, d.a.goneErr()
	}
}

// issue queues a waiter and starts its operation.
func (d *cbDevice) issue(queue func(), start func(cbHost)) error {
	d.opMu.Lock()
	defer d.opMu.Unlock()
	host := d.a.currentHost()
	if host == nil {
		return d.a.goneErr()
	}
	d.mu.Lock()
	queue()
	d.mu.Unlock()
	start(host)
	return nil
}

// Connect connects and discovers every service and characteristic. A
// device that fails to connect is released on the spot, as on Windows.
func (d *cbDevice) Connect(ctx context.Context) error {
	if err := d.connectAndDiscover(ctx); err != nil {
		_ = d.Disconnect(ctx)
		return fmt.Errorf("connect %s: %w", d.id, err)
	}
	return nil
}

func (d *cbDevice) connectAndDiscover(ctx context.Context) error {
	connectWait := make(chan error, 1)
	if err := d.issue(func() { d.connectWait = connectWait }, func(h cbHost) { h.connect(d.id) }); err != nil {
		return err
	}
	if err, waitErr := cbAwait(ctx, d, connectWait); waitErr != nil {
		return waitErr
	} else if err != nil {
		return err
	}

	servicesWait := make(chan cbListResult, 1)
	err := d.issue(func() { d.servicesWait = servicesWait }, func(h cbHost) { h.discoverServices(d.id) })
	if err != nil {
		return err
	}
	found, err := cbAwait(ctx, d, servicesWait)
	if err != nil {
		return fmt.Errorf("discover services: %w", err)
	}
	if found.err != nil {
		return fmt.Errorf("discover services: %w", found.err)
	}

	services := make(map[string][]string, len(found.uuids))
	for _, svc := range found.uuids {
		charsWait := make(chan cbListResult, 1)
		err := d.issue(func() { d.charsWait[svc] = charsWait }, func(h cbHost) { h.discoverCharacteristics(d.id, svc) })
		if err != nil {
			return err
		}
		chars, err := cbAwait(ctx, d, charsWait)
		if err != nil {
			return fmt.Errorf("discover characteristics of %s: %w", svc, err)
		}
		if chars.err != nil {
			// Some services refuse discovery, such as ones the system
			// keeps for itself. The others are still usable.
			log.Debug().Err(chars.err).Str("device", d.id).Str("service", svc).
				Msg("bluetooth characteristic discovery failed")
		}
		services[svc] = chars.uuids
	}
	d.mu.Lock()
	d.services = services
	d.mu.Unlock()
	return nil
}

// Disconnect ends the connection and waits, within ctx, for it to go, so a
// device found again straight after is not caught by this one's
// disconnection.
func (d *cbDevice) Disconnect(ctx context.Context) error {
	d.closeOnce.Do(func() {
		d.mu.Lock()
		linked := d.linked
		d.mu.Unlock()
		if host := d.a.currentHost(); host != nil {
			host.cancelConnection(d.id)
			if linked {
				select {
				case <-d.disconnected:
				case <-ctx.Done():
				case <-d.a.gone:
				}
			}
		}
		d.a.mu.Lock()
		current := d.a.devices[d.id] == d
		if current {
			delete(d.a.devices, d.id)
		}
		host := d.a.host
		d.a.mu.Unlock()
		if current && host != nil {
			host.forget(d.id)
		}
		d.drop()
	})
	return nil
}

// Characteristic finds a characteristic among those Connect discovered.
func (d *cbDevice) Characteristic(serviceUUID, charUUID string) (RemoteCharacteristic, error) {
	svc, char := cbUUIDIn(serviceUUID), cbUUIDIn(charUUID)
	d.mu.Lock()
	chars, ok := d.services[svc]
	d.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: service %s on %s", ErrNotFound, serviceUUID, d.id)
	}
	if !slices.Contains(chars, char) {
		return nil, fmt.Errorf("%w: characteristic %s in service %s on %s", ErrNotFound, charUUID, serviceUUID, d.id)
	}
	return &cbChar{d: d, service: svc, char: char}, nil
}

// cbSub is one notification subscriber.
type cbSub struct {
	out    chan []byte
	mu     syncutil.Mutex
	closed bool
}

func (s *cbSub) deliver(value []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	select {
	case s.out <- slices.Clone(value):
	default:
		log.Warn().Msg("bluetooth notification subscriber is behind, dropping a value")
	}
}

func (s *cbSub) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.out)
	}
}

// cbChar is the macOS RemoteCharacteristic.
type cbChar struct {
	d       *cbDevice
	service string
	char    string
}

func (c *cbChar) key() string { return charKey(c.service, c.char) }

// setNotify switches notifications and waits for the peripheral to agree.
func (c *cbChar) setNotify(ctx context.Context, on bool) error {
	w := make(chan error, 1)
	err := c.d.issue(func() {
		c.d.notifyWait[c.key()] = append(c.d.notifyWait[c.key()], w)
	}, func(h cbHost) { h.setNotify(c.d.id, c.service, c.char, on) })
	if err != nil {
		return err
	}
	result, err := cbAwait(ctx, c.d, w)
	if err != nil {
		return err
	}
	return result
}

// Subscribe enables notifications and streams values until ctx ends, the
// device disconnects or the adapter is gone.
func (c *cbChar) Subscribe(ctx context.Context) (<-chan []byte, error) {
	if err := c.d.takeTurn(ctx, c.d.notifyTurn); err != nil {
		return nil, fmt.Errorf("enable notifications: %w", err)
	}
	sub := &cbSub{out: make(chan []byte, notifyBuffer)}
	c.d.mu.Lock()
	if c.d.subs[c.key()] == nil {
		c.d.subs[c.key()] = make(map[*cbSub]struct{})
	}
	c.d.subs[c.key()][sub] = struct{}{}
	c.d.mu.Unlock()

	if err := c.setNotify(ctx, true); err != nil {
		if c.unsubscribe(sub) {
			// The peripheral may still accept the enable after giving up
			// on it here; turn notifications off behind it so none flow
			// with nobody reading them.
			go func() {
				defer func() { <-c.d.notifyTurn }()
				c.stopNotify()
			}()
		} else {
			<-c.d.notifyTurn
		}
		return nil, fmt.Errorf("enable notifications: %w", err)
	}
	<-c.d.notifyTurn
	go func() {
		select {
		case <-ctx.Done():
			c.d.notifyTurn <- struct{}{}
			if c.unsubscribe(sub) {
				c.stopNotify()
			}
			<-c.d.notifyTurn
		case <-c.d.disconnected:
			c.unsubscribe(sub)
		case <-c.d.a.gone:
			c.unsubscribe(sub)
		}
	}()
	return sub.out, nil
}

// unsubscribe ends a subscriber's stream and reports whether it was the
// characteristic's last.
func (c *cbChar) unsubscribe(sub *cbSub) bool {
	c.d.mu.Lock()
	subs := c.d.subs[c.key()]
	delete(subs, sub)
	last := len(subs) == 0
	if last {
		delete(c.d.subs, c.key())
	}
	c.d.mu.Unlock()
	sub.close()
	return last
}

// stopNotify turns notifications off, best effort, on a short context of
// its own: the subscription's has ended.
func (c *cbChar) stopNotify() {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultCallTimeout)
	defer cancel()
	if err := c.setNotify(ctx, false); err != nil {
		log.Debug().Err(err).Msg("bluetooth stop notify failed")
	}
}

// Read reads the characteristic's value from the device.
func (c *cbChar) Read(ctx context.Context) ([]byte, error) {
	w := make(chan cbReadResult, 1)
	err := c.d.issue(func() {
		c.d.readWait[c.key()] = append(c.d.readWait[c.key()], w)
	}, func(h cbHost) { h.read(c.d.id, c.service, c.char) })
	if err != nil {
		return nil, fmt.Errorf("read characteristic: %w", err)
	}
	result, err := cbAwait(ctx, c.d, w)
	if err != nil {
		return nil, fmt.Errorf("read characteristic: %w", err)
	}
	if result.err != nil {
		return nil, fmt.Errorf("read characteristic: %w", result.err)
	}
	return result.value, nil
}

// Write sends value as a write command or, with withResponse, a write
// request that waits for the peripheral's acknowledgement. A write command
// waits for room in the peripheral's queue first.
func (c *cbChar) Write(ctx context.Context, value []byte, withResponse bool) error {
	if !withResponse {
		if err := c.d.takeTurn(ctx, c.d.writeTurn); err != nil {
			return fmt.Errorf("write characteristic: %w", err)
		}
		defer func() { <-c.d.writeTurn }()
		if err := c.waitWriteRoom(ctx); err != nil {
			return fmt.Errorf("write characteristic: %w", err)
		}
		err := c.d.issue(func() {}, func(h cbHost) { h.write(c.d.id, c.service, c.char, value, false) })
		if err != nil {
			return fmt.Errorf("write characteristic: %w", err)
		}
		return nil
	}
	w := make(chan error, 1)
	err := c.d.issue(func() {
		c.d.writeWait[c.key()] = append(c.d.writeWait[c.key()], w)
	}, func(h cbHost) { h.write(c.d.id, c.service, c.char, value, true) })
	if err != nil {
		return fmt.Errorf("write characteristic: %w", err)
	}
	result, err := cbAwait(ctx, c.d, w)
	if err != nil {
		return fmt.Errorf("write characteristic: %w", err)
	}
	if result != nil {
		return fmt.Errorf("write characteristic: %w", result)
	}
	return nil
}

func (c *cbChar) waitWriteRoom(ctx context.Context) error {
	for {
		ready := make(chan struct{})
		c.d.mu.Lock()
		c.d.readyWait = append(c.d.readyWait, ready)
		c.d.mu.Unlock()
		host := c.d.a.currentHost()
		if host == nil {
			c.d.dropReadyWaiter(ready)
			return c.d.a.goneErr()
		}
		if host.canSendWriteWithoutResponse(c.d.id) {
			c.d.dropReadyWaiter(ready)
			return nil
		}
		if _, err := cbAwait(ctx, c.d, ready); err != nil {
			c.d.dropReadyWaiter(ready)
			return err
		}
	}
}

// dropReadyWaiter removes a waiter for write room that is no longer
// waiting.
func (d *cbDevice) dropReadyWaiter(ready chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.readyWait = slices.DeleteFunc(d.readyWait, func(w chan struct{}) bool { return w == ready })
}

// MTU is the ATT MTU: the longest write without response plus the three
// bytes of ATT header CoreBluetooth leaves out.
func (c *cbChar) MTU(_ context.Context) (int, error) {
	host := c.d.a.currentHost()
	if host == nil {
		return 0, c.d.a.goneErr()
	}
	n := host.maxWriteLength(c.d.id)
	if n <= 0 {
		return 0, nil
	}
	return n + 3, nil
}

// cbBaseSuffix is the tail of every UUID in the Bluetooth base range.
const cbBaseSuffix = "-0000-1000-8000-00805f9b34fb"

// cbUUIDIn turns a UUID as CoreBluetooth or a caller writes it into the
// lower-case 128-bit form the rest of this package uses. CoreBluetooth
// shortens UUIDs in the Bluetooth base range to 4 or 8 hex digits.
func cbUUIDIn(uuid string) string {
	uuid = strings.ToLower(strings.TrimSpace(uuid))
	switch len(uuid) {
	case 4:
		return "0000" + uuid + cbBaseSuffix
	case 8:
		return uuid + cbBaseSuffix
	default:
		return uuid
	}
}

// cbValidUUID reports whether uuid is in a form CoreBluetooth parses: 4 or
// 8 hex digits, or the full 8-4-4-4-12 form.
func cbValidUUID(uuid string) bool {
	uuid = strings.TrimSpace(uuid)
	switch len(uuid) {
	case 4, 8:
		_, err := hex.DecodeString(uuid)
		return err == nil
	default:
		_, ok := normalizeDeviceUUID(uuid)
		return ok
	}
}

// cbUUIDOut is the inverse of cbUUIDIn: a UUID in the base range is
// shortened, as CoreBluetooth reports it, so it compares equal there.
func cbUUIDOut(uuid string) string {
	uuid = cbUUIDIn(uuid)
	if strings.HasSuffix(uuid, cbBaseSuffix) {
		short := strings.TrimSuffix(uuid, cbBaseSuffix)
		short = strings.TrimPrefix(short, "0000")
		return strings.ToUpper(short)
	}
	return strings.ToUpper(uuid)
}

// cbUUIDList splits the bridge's comma-separated UUID list into this
// package's form.
func cbUUIDList(list string) []string {
	if list == "" {
		return nil
	}
	parts := strings.Split(list, ",")
	uuids := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			uuids = append(uuids, cbUUIDIn(p))
		}
	}
	return uuids
}

// cbScanResult builds a scan result from what the bridge reports about one
// advertisement: the service UUIDs comma-separated, the manufacturer data
// as CoreBluetooth gives it (company identifier first, little endian), and
// the service data as comma-separated uuid=hex pairs. rssi is 127 when
// unknown.
func cbScanResult(id, name, services string, manufacturer []byte, serviceData string, rssi int) *ScanResult {
	r := &ScanResult{
		Address:      strings.ToUpper(id),
		Name:         name,
		ServiceUUIDs: cbUUIDList(services),
	}
	if rssi != 127 && rssi >= -128 && rssi <= 20 {
		r.RSSI, r.HasRSSI = int16(rssi), true
	}
	if len(manufacturer) >= 2 {
		company := binary.LittleEndian.Uint16(manufacturer)
		r.ManufacturerData = map[uint16][]byte{company: slices.Clone(manufacturer[2:])}
	}
	for pair := range strings.SplitSeq(serviceData, ",") {
		uuid, data, ok := strings.Cut(pair, "=")
		if !ok || uuid == "" {
			continue
		}
		value, err := hex.DecodeString(data)
		if err != nil {
			continue
		}
		if r.ServiceData == nil {
			r.ServiceData = make(map[string][]byte)
		}
		r.ServiceData[cbUUIDIn(uuid)] = value
	}
	return r
}

// cbStateFrom converts the bridge's state number, treating anything
// unexpected as unknown.
func cbStateFrom(n int) cbState {
	if n < int(cbStateUnknown) || n > int(cbStatePoweredOn) {
		return cbStateUnknown
	}
	return cbState(n)
}
