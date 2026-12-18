//go:build linux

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
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/godbus/dbus/v5"
	"github.com/rs/zerolog/log"
)

// A phone bonds with Core when bluetoothd, as a GATT client of the phone,
// reads something that needs encryption. The pairing itself is Just Works:
// Core has no display to show a code on and the phone's code would prove
// nothing, since Core's own PIN is what authenticates the app. bluetoothd
// asks the default agent to authorize such a pairing, so while Core's pairing
// is open an agent accepts it. Outside that window the adapter is left as it
// was: not pairable, unless something else made it so.
//
// The agent cannot ask the device to prove anything first. bluetoothd often
// starts the pairing itself within a second of the connection, and iOS holds
// the app's requests until the pairing ends, so the app cannot use Core's
// service before it is asked about. Any device in range may bond while the
// window is open. A bonded device can use any profile bluetoothd offers, a
// HID keyboard included, and HOG never asks the agent. So a bond Core
// accepted is removed when the window closes unless the device went on to
// prove it is a Core client with Core's PIN or an existing credential.
//
// bluetoothd can leave a request from the phone unanswered when it arrives
// while bluetoothd is raising the link's security: an iOS phone's own
// discovery request did so, and the phone waited out its 30 second ATT
// timeout before the link, and the app on it, could do anything. So a device
// that bonds and then does not use Core's service soon after is disconnected,
// and reconnects already bonded.
//
// The agent is asked before the pairing is done. Android shows its user a
// "Pair with" dialog at that moment and finishes the pairing only once they
// accept, so the wait for a stall starts when bluetoothd reports the device
// paired, not when the agent accepts. A pairing that never finishes leaves
// nothing to drop.

const (
	agentManagerIface = "org.bluez.AgentManager1"
	agentIface        = "org.bluez.Agent1"
	agentCapability   = "NoInputNoOutput"
	bluezErrRejected  = "org.bluez.Error.Rejected"
	bluezErrNotExist  = "org.bluez.Error.DoesNotExist"
)

var bondAgentCounter atomic.Uint64

// bondStallTimeout is how long after its bond is made a device has to use
// Core's service before its link is taken as stalled. The app reaches Core's
// service within a second or two of the pairing finishing. An app holding the
// link while its user types the PIN keeps reading Core's info.
const bondStallTimeout = 3 * time.Second

// bondPairTimeout is how long a device whose pairing the agent accepted has
// to finish it. SMP gives up on a pairing whose other side has been silent
// for 30 seconds, and the phone's user answering a pairing dialog is one such
// wait.
const bondPairTimeout = 40 * time.Second

// bondDisconnectTimeout bounds dropping a stalled link.
const bondDisconnectTimeout = 5 * time.Second

// bondAgent answers bluetoothd while the window is open. Only D-Bus methods
// may be exported on this type.
type bondAgent struct {
	w *bondWindow
}

func rejected() *dbus.Error { return dbus.NewError(bluezErrRejected, nil) }

func (*bondAgent) Release() *dbus.Error { return nil }

func (*bondAgent) Cancel() *dbus.Error { return nil }

func (*bondAgent) RequestPinCode(dbus.ObjectPath) (string, *dbus.Error) { return "", rejected() }

func (*bondAgent) DisplayPinCode(dbus.ObjectPath, string) *dbus.Error { return rejected() }

func (*bondAgent) RequestPasskey(dbus.ObjectPath) (uint32, *dbus.Error) { return 0, rejected() }

func (*bondAgent) DisplayPasskey(dbus.ObjectPath, uint32, uint16) *dbus.Error { return nil }

func (*bondAgent) RequestConfirmation(dbus.ObjectPath, uint32) *dbus.Error { return rejected() }

func (*bondAgent) AuthorizeService(dbus.ObjectPath, string) *dbus.Error { return rejected() }

// RequestAuthorization is how bluetoothd asks about an incoming Just Works
// pairing.
func (g *bondAgent) RequestAuthorization(device dbus.ObjectPath) *dbus.Error {
	if g.w.authorize(device) {
		return nil
	}
	return rejected()
}

// bondWindow is the Linux BondWindow.
type bondWindow struct {
	p        *peripheral
	closed   chan struct{}
	accepted map[dbus.ObjectPath]bool
	kept     map[dbus.ObjectPath]bool
	// events is the management socket new bonds are read from, nil when
	// it could not be opened.
	events mgmtConn
	path   dbus.ObjectPath
	mu     syncutil.Mutex
	once   sync.Once
	// restorePairable is set when the window switched Pairable on.
	restorePairable bool
}

// AllowBonding implements Bonder.
func (p *peripheral) AllowBonding(ctx context.Context) (BondWindow, error) {
	a := p.a
	// What an earlier window left owed goes first, so the bonds it could
	// not remove are not carried into this window as if nobody accepted
	// them.
	p.settleBondDebts(ctx)

	w := &bondWindow{
		p:        p,
		closed:   make(chan struct{}),
		accepted: make(map[dbus.ObjectPath]bool),
		kept:     make(map[dbus.ObjectPath]bool),
		path: dbus.ObjectPath("/org/zaparoo/ble/agent" +
			strconv.FormatUint(bondAgentCounter.Add(1), 10)),
	}

	if err := a.export(&bondAgent{w: w}, w.path, agentIface); err != nil {
		return nil, fmt.Errorf("export bonding agent: %w", err)
	}
	manager := a.conn.Object(bluezService, bluezPathPrefix)
	if err := a.call(ctx, manager, agentManagerIface+".RegisterAgent", w.path, agentCapability); err != nil {
		_ = a.export(nil, w.path, agentIface)
		return nil, fmt.Errorf("register bonding agent: %w", err)
	}
	if err := a.call(ctx, manager, agentManagerIface+".RequestDefaultAgent", w.path); err != nil {
		w.unregister(ctx)
		return nil, fmt.Errorf("make bonding agent the default: %w", err)
	}

	if err := w.makePairable(ctx); err != nil {
		w.unregister(ctx)
		return nil, err
	}
	w.watchBonds()
	log.Info().Msg("bluetooth bonding open for Core's pairing")
	return w, nil
}

// makePairable switches Pairable on for the window and works out whether
// switching it back off is the window's to do. It is when the window found
// it off, and when an earlier window found it off and could not switch it
// back: that window's restore becomes this one's, since switching it off
// now would close this window too.
func (w *bondWindow) makePairable(ctx context.Context) error {
	a := w.p.a
	debts := w.p.debts
	debts.settling.Lock()
	defer debts.settling.Unlock()

	v, err := a.getProperty(ctx, a.obj, adapterIface, "Pairable")
	if err != nil {
		return err
	}
	if pairable, ok := v.Value().(bool); !ok || !pairable {
		if err := a.setProperty(ctx, a.obj, adapterIface, "Pairable", true); err != nil {
			return err
		}
		w.restorePairable = true
	}
	if debts.takePairable(a.bondDebtKey()) {
		w.restorePairable = true
	}
	return nil
}

// watchBonds starts reading the bonds bluetoothd makes without the agent.
// Without the management socket such a bond is not checked for a stall,
// which leaves a re-paired phone waiting out its own timeout.
func (w *bondWindow) watchBonds() {
	index, err := controllerIndex(string(w.p.a.path))
	if err != nil {
		log.Info().Err(err).Msg("bluetooth bonds bluetoothd renews go unwatched")
		return
	}
	conn, err := w.p.openBondEvents()
	if err != nil {
		log.Info().Err(err).Msg("bluetooth bonds bluetoothd renews go unwatched")
		return
	}
	w.mu.Lock()
	w.events = conn
	w.mu.Unlock()
	go w.watchRenewedBonds(conn, index)
}

// authorize accepts a pairing while the window is open and remembers the
// device, so its bond goes when the window closes unless it is kept.
func (w *bondWindow) authorize(device dbus.ObjectPath) bool {
	if w.isClosed() {
		log.Debug().Str("device", string(device)).Msg("bluetooth bond refused: window closed")
		return false
	}
	// Subscribed before bluetoothd hears the answer, so the pairing cannot
	// finish unseen.
	paired, stopPaired := w.p.a.signals.subscribe(func(sig *dbus.Signal) bool {
		return signalObject(sig) == device && reportsPaired(sig)
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.isClosed() {
		stopPaired()
		log.Debug().Str("device", string(device)).Msg("bluetooth bond refused: window closed")
		return false
	}
	w.accepted[device] = true
	log.Info().Str("peer", addressFromPath(device)).Msg("bluetooth bond accepted for Core's pairing")
	go w.p.dropIfStalledOncePaired(device, w.p.awaitUse(device), paired, stopPaired)
	return true
}

// isClosed reports whether the window has closed.
func (w *bondWindow) isClosed() bool {
	select {
	case <-w.closed:
		return true
	default:
		return false
	}
}

// reportsPaired reports whether sig says a device became paired.
func reportsPaired(sig *dbus.Signal) bool {
	iface, changed, ok := propertiesChanged(sig)
	if !ok || iface != deviceIface {
		return false
	}
	paired, present := changedBool(changed, "Paired")
	return present && paired
}

// dropIfStalledOncePaired waits for the pairing the agent accepted to finish,
// then gives the device bondStallTimeout to use Core's service. A device that
// uses it before then, even mid-pairing, is talking to Core and stays.
func (p *peripheral) dropIfStalledOncePaired(
	device dbus.ObjectPath, used <-chan struct{}, paired <-chan *dbus.Signal, stopPaired func(),
) {
	defer stopPaired()
	timer := time.NewTimer(p.bondPairTimeout)
	defer timer.Stop()
	for {
		select {
		case <-used:
			return
		case <-p.a.gone:
			p.stopAwaitingUse(device, used)
			return
		case <-timer.C:
			p.stopAwaitingUse(device, used)
			log.Debug().Str("peer", addressFromPath(device)).Msg("bluetooth pairing accepted but never finished")
			return
		case _, ok := <-paired:
			if !ok {
				p.stopAwaitingUse(device, used)
				return
			}
			if !p.devicePaired(device) {
				continue
			}
		}
		break
	}
	stopPaired()
	p.dropIfStalled(device, used, p.bondStallTimeout)
}

// devicePaired asks bluetoothd whether the device is paired. Any program on
// the bus can send a signal that looks like bluetoothd's, but a call to
// bluetoothd's name reaches only bluetoothd.
func (p *peripheral) devicePaired(device dbus.ObjectPath) bool {
	ctx, cancel := context.WithTimeout(context.Background(), bondDisconnectTimeout)
	defer cancel()
	v, err := p.a.getProperty(ctx, p.a.conn.Object(bluezService, device), deviceIface, "Paired")
	if err != nil {
		log.Debug().Err(err).Str("peer", addressFromPath(device)).Msg("bluetooth pairing state could not be read")
		return false
	}
	paired, ok := v.Value().(bool)
	return ok && paired
}

// dropIfStalled disconnects a device that just bonded unless it uses Core's
// service within timeout.
func (p *peripheral) dropIfStalled(device dbus.ObjectPath, used <-chan struct{}, timeout time.Duration) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-used:
		return
	case <-p.a.gone:
		p.stopAwaitingUse(device, used)
		return
	case <-timer.C:
		p.stopAwaitingUse(device, used)
	}
	ctx, cancel := context.WithTimeout(context.Background(), bondDisconnectTimeout)
	defer cancel()
	if err := p.Disconnect(ctx, Peer{Path: string(device)}); err != nil {
		log.Debug().Err(err).Str("peer", addressFromPath(device)).
			Msg("disconnect a bluetooth peer that stalled after bonding")
		return
	}
	log.Info().Str("peer", addressFromPath(device)).
		Msg("disconnected a bluetooth peer that bonded but did not reach Core's service; it reconnects bonded")
}

// Keep implements BondWindow. A device kept after its window failed to close
// keeps its bond too.
func (w *bondWindow) Keep(peer Peer) {
	device := dbus.ObjectPath(peer.Path)
	w.mu.Lock()
	w.kept[device] = true
	w.mu.Unlock()
	w.p.debts.forget(w.p.a.bondDebtKey(), device)
}

// unregister removes the agent from bluetoothd and the bus.
func (w *bondWindow) unregister(ctx context.Context) {
	a := w.p.a
	manager := a.conn.Object(bluezService, bluezPathPrefix)
	if err := a.call(ctx, manager, agentManagerIface+".UnregisterAgent", w.path); err != nil {
		log.Debug().Err(err).Msg("unregister bonding agent")
	}
	_ = a.export(nil, w.path, agentIface)
}

// Close implements BondWindow. A close that could not undo everything
// returns an error and leaves the rest owed; closing again tries what the
// adapter is still owed and returns nil once nothing is.
func (w *bondWindow) Close(ctx context.Context) error {
	first := false
	var err error
	w.once.Do(func() {
		first = true
		err = w.shut(ctx)
	})
	if first {
		return err
	}
	return w.p.debts.settle(ctx, w.p.a)
}

// shut stops the window and undoes what it did to the adapter. Whatever
// cannot be undone now is recorded as owed.
func (w *bondWindow) shut(ctx context.Context) error {
	close(w.closed)
	a := w.p.a
	w.mu.Lock()
	events := w.events
	w.events = nil
	w.mu.Unlock()
	if events != nil {
		_ = events.Close()
	}
	w.unregister(ctx)

	var errs []error
	pairableOwed := false
	if w.restorePairable {
		if err := a.setProperty(ctx, a.obj, adapterIface, "Pairable", false); err != nil {
			errs = append(errs, err)
			pairableOwed = true
		}
	}

	w.mu.Lock()
	var drop []dbus.ObjectPath
	for path := range w.accepted {
		if !w.kept[path] {
			drop = append(drop, path)
		}
	}
	w.mu.Unlock()

	// Every accepted device that did not prove itself goes, paired or
	// not yet: one still pairing would otherwise finish with a bond
	// nobody checks.
	var owed []dbus.ObjectPath
	for _, path := range drop {
		if err := a.removeDevice(ctx, path); err != nil {
			errs = append(errs, err)
			owed = append(owed, path)
			continue
		}
		log.Info().Str("peer", addressFromPath(path)).
			Msg("removed a bluetooth bond that never completed Core's pairing")
	}
	log.Info().Msg("bluetooth bonding closed")
	if len(errs) == 0 {
		return nil
	}
	slices.Sort(owed)
	w.p.debts.add(a.bondDebtKey(), pairableOwed, owed)
	return fmt.Errorf("bonding cleanup incomplete (%s): %w",
		describeBondDebt(pairableOwed, owed), errors.Join(errs...))
}
