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
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests run the real BlueZ layer against a fake bluetoothd exported on
// a private session bus, so the D-Bus mechanics (object export, property
// emission, argument encoding, signal routing) are exercised end to end
// without hardware or a system bluetoothd.

const (
	fakeAdapterPath = dbus.ObjectPath("/org/bluez/hci0")
	fakeDevicePath  = dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_01")
	fakeDeviceAddr  = "AA:BB:CC:DD:EE:01"
	fakeServicePath = fakeDevicePath + "/service0001"
	fakeCharPath    = fakeServicePath + "/char0002"
	fakeServiceUUID = "6e400001-b5a3-f393-e0a9-e50e24dcca9e"
	fakeCharUUID    = "6e400003-b5a3-f393-e0a9-e50e24dcca9e"
	integrationWait = 5 * time.Second
)

// startSessionBus launches a private dbus-daemon and returns its address.
func startSessionBus(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping D-Bus integration test in short mode")
	}
	// On CI the daemon is a declared dependency of the workflow, so its
	// absence is a broken pipeline, not a reason to skip.
	onCI := os.Getenv("CI") != ""
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		if onCI {
			t.Fatal("dbus-daemon is not installed on this CI runner")
		}
		t.Skip("dbus-daemon not installed")
	}

	cmd := exec.CommandContext(t.Context(), "dbus-daemon", "--session", "--print-address", "--nofork", "--nopidfile")
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	addrCh := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			addrCh <- strings.TrimSpace(scanner.Text())
		}
		close(addrCh)
	}()
	select {
	case addr, ok := <-addrCh:
		if !ok || addr == "" {
			reason := "dbus-daemon exited before printing an address: " + strings.TrimSpace(stderr.String())
			if onCI {
				t.Fatal(reason)
			}
			t.Skip(reason)
		}
		return addr
	case <-time.After(integrationWait):
		t.Fatal("dbus-daemon did not print its address")
		return ""
	}
}

// fakeBluez is enough of bluetoothd for the layer to talk to.
type fakeBluez struct {
	conn        *dbus.Conn
	objects     managedObjects
	adapterProp *prop.Properties
	deviceProp  *prop.Properties
	charProp    *prop.Properties
	calls       chan string
	appRoot     chan appRegistration
	advPaths    chan appRegistration
	// agents receives each agent made the default.
	agents chan appRegistration
	// removed is every device RemoveDevice was called for, in order.
	removed []dbus.ObjectPath
	// pairableSets is every value Pairable was set to, in order.
	pairableSets []bool
	mu           syncutil.Mutex
	// failRemove is how many RemoveDevice calls still fail.
	failRemove int
	// failPairable is how many changes to Pairable are still rejected.
	failPairable int
	// discoveryBusy is how many StartDiscovery calls are still refused
	// because an earlier session is winding down.
	discoveryBusy int
	// refuseAdvert makes RegisterAdvertisement fail the way bluetoothd does
	// when the controller cannot advertise.
	refuseAdvert bool
	// refuseConnect makes the device's Connect fail the way bluetoothd does
	// for a device that is switched off.
	refuseConnect bool
	// refusePower makes bluetoothd reject a change to the adapter's Powered,
	// as it does when the radio is blocked.
	refusePower bool
}

type appRegistration struct {
	sender dbus.Sender
	path   dbus.ObjectPath
}

func (f *fakeBluez) GetManagedObjects() (managedObjects, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(managedObjects, len(f.objects))
	for path, ifaces := range f.objects {
		out[path] = ifaces
	}
	return out, nil
}

// setPairable is asked before Pairable changes.
func (f *fakeBluez) setPairable(c *prop.Change) *dbus.Error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if on, ok := c.Value.(bool); ok {
		f.pairableSets = append(f.pairableSets, on)
	}
	if f.failPairable > 0 {
		f.failPairable--
		return dbus.MakeFailedError(errors.New("busy"))
	}
	return nil
}

func (f *fakeBluez) record(call string) {
	select {
	case f.calls <- call:
	default:
	}
}

// fakeAdapter implements the adapter-side interfaces.
type fakeAdapter struct{ f *fakeBluez }

func (a *fakeAdapter) SetDiscoveryFilter(filter map[string]dbus.Variant) *dbus.Error {
	duplicates, isBool := filter["DuplicateData"].Value().(bool)
	a.f.record("SetDiscoveryFilter:" + stringProp(filter, "Transport") +
		":duplicates=" + strconv.FormatBool(!isBool || duplicates))
	return nil
}

func (a *fakeAdapter) StartDiscovery() *dbus.Error {
	a.f.record("StartDiscovery")
	a.f.mu.Lock()
	if a.f.discoveryBusy > 0 {
		a.f.discoveryBusy--
		a.f.mu.Unlock()
		return dbus.NewError(bluezErrInProgress, []any{"Operation already in progress"})
	}
	// Discovery "finds" the device: publish it and announce it.
	a.f.objects[fakeDevicePath] = map[string]map[string]dbus.Variant{
		deviceIface: {
			"Address":          dbus.MakeVariant(fakeDeviceAddr),
			"Name":             dbus.MakeVariant("Fake Reader"),
			"UUIDs":            dbus.MakeVariant([]string{fakeServiceUUID}),
			"RSSI":             dbus.MakeVariant(int16(-61)),
			"ManufacturerData": dbus.MakeVariant(map[uint16]dbus.Variant{0x0059: dbus.MakeVariant([]byte{1, 2})}),
			"ServiceData":      dbus.MakeVariant(map[string]dbus.Variant{fakeServiceUUID: dbus.MakeVariant([]byte{9})}),
			"Connected":        dbus.MakeVariant(false),
			"ServicesResolved": dbus.MakeVariant(false),
		},
	}
	a.f.mu.Unlock()
	_ = a.f.conn.Emit(bluezRootPath, signalInterfacesAdded, fakeDevicePath, a.f.objects[fakeDevicePath])
	return nil
}

func (a *fakeAdapter) StopDiscovery() *dbus.Error {
	a.f.record("StopDiscovery")
	return nil
}

func (a *fakeAdapter) RegisterApplication(
	sender dbus.Sender, path dbus.ObjectPath, _ map[string]dbus.Variant,
) *dbus.Error {
	a.f.record("RegisterApplication")
	a.f.appRoot <- appRegistration{sender: sender, path: path}
	return nil
}

func (a *fakeAdapter) UnregisterApplication(_ dbus.ObjectPath) *dbus.Error {
	a.f.record("UnregisterApplication")
	return nil
}

func (a *fakeAdapter) RegisterAdvertisement(
	sender dbus.Sender, path dbus.ObjectPath, _ map[string]dbus.Variant,
) *dbus.Error {
	a.f.record("RegisterAdvertisement")
	a.f.mu.Lock()
	refuse := a.f.refuseAdvert
	a.f.mu.Unlock()
	if refuse {
		return dbus.NewError("org.bluez.Error.NotPermitted", []any{"Maximum advertisements reached"})
	}
	select {
	case a.f.advPaths <- appRegistration{sender: sender, path: path}:
	default:
	}
	return nil
}

func (a *fakeAdapter) UnregisterAdvertisement(_ dbus.ObjectPath) *dbus.Error {
	a.f.record("UnregisterAdvertisement")
	return nil
}

func (a *fakeAdapter) RemoveDevice(path dbus.ObjectPath) *dbus.Error {
	a.f.record("RemoveDevice:" + string(path))
	a.f.mu.Lock()
	a.f.removed = append(a.f.removed, path)
	fail := a.f.failRemove > 0
	if fail {
		a.f.failRemove--
	}
	a.f.mu.Unlock()
	if fail {
		return dbus.MakeFailedError(errors.New("busy"))
	}
	if path == fakeDevicePath+"_gone" {
		return dbus.NewError(bluezErrNotExist, []any{"Does Not Exist"})
	}
	return nil
}

// fakeAgentManager implements org.bluez.AgentManager1.
type fakeAgentManager struct{ f *fakeBluez }

func (m *fakeAgentManager) RegisterAgent(_ dbus.Sender, path dbus.ObjectPath, capability string) *dbus.Error {
	m.f.record("RegisterAgent:" + string(path) + ":" + capability)
	return nil
}

func (m *fakeAgentManager) RequestDefaultAgent(sender dbus.Sender, path dbus.ObjectPath) *dbus.Error {
	m.f.record("RequestDefaultAgent")
	select {
	case m.f.agents <- appRegistration{sender: sender, path: path}:
	default:
	}
	return nil
}

func (m *fakeAgentManager) UnregisterAgent(path dbus.ObjectPath) *dbus.Error {
	m.f.record("UnregisterAgent:" + string(path))
	return nil
}

// fakeDevice implements org.bluez.Device1 for the discovered device.
type fakeDevice struct{ f *fakeBluez }

func (d *fakeDevice) Connect() *dbus.Error {
	d.f.record("Connect")
	d.f.mu.Lock()
	if d.f.refuseConnect {
		d.f.mu.Unlock()
		return dbus.MakeFailedError(errors.New("le-connection-abort-by-local"))
	}
	d.f.objects[fakeServicePath] = map[string]map[string]dbus.Variant{
		gattServiceIface: {"UUID": dbus.MakeVariant(fakeServiceUUID), "Primary": dbus.MakeVariant(true)},
	}
	d.f.objects[fakeCharPath] = map[string]map[string]dbus.Variant{
		gattCharIface: {"UUID": dbus.MakeVariant(fakeCharUUID), "Service": dbus.MakeVariant(fakeServicePath)},
	}
	d.f.mu.Unlock()
	setFakeProp(d.f.deviceProp, deviceIface, "Connected", true)
	setFakeProp(d.f.deviceProp, deviceIface, "ServicesResolved", true)
	return nil
}

func (d *fakeDevice) Disconnect() *dbus.Error {
	d.f.record("Disconnect")
	// bluetoothd announces a change only when the link was up.
	if up, ok := d.f.deviceProp.GetMust(deviceIface, "Connected").(bool); ok && up {
		setFakeProp(d.f.deviceProp, deviceIface, "Connected", false)
	}
	return nil
}

// setFakeProp changes a property from a method Core calls. Core can still be
// acting on a peer while a test tears its bus down, as when it drops one that
// stalled, and a change signal that can no longer be sent is not a failure.
func setFakeProp(props *prop.Properties, iface, name string, value any) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		err, ok := r.(error)
		if ok && (errors.Is(err, dbus.ErrClosed) || errors.Is(err, syscall.EPIPE) || errors.Is(err, net.ErrClosed)) {
			return
		}
		panic(r)
	}()
	props.SetMust(iface, name, value)
}

// fakeChar implements org.bluez.GattCharacteristic1 for the device's TX.
type fakeChar struct{ f *fakeBluez }

func (c *fakeChar) StartNotify() *dbus.Error {
	c.f.record("StartNotify")
	return nil
}

func (c *fakeChar) StopNotify() *dbus.Error {
	c.f.record("StopNotify")
	return nil
}

func (c *fakeChar) ReadValue(_ map[string]dbus.Variant) ([]byte, *dbus.Error) {
	c.f.record("ReadValue")
	return []byte("read me"), nil
}

func (c *fakeChar) WriteValue(value []byte, options map[string]dbus.Variant) *dbus.Error {
	c.f.record("WriteValue:" + string(value) + ":" + stringProp(options, "type"))
	return nil
}

// newFakeBluez exports the fake on a fresh connection to the bus.
func newFakeBluez(t *testing.T, addr string) *fakeBluez {
	t.Helper()
	conn, err := dbus.Connect(addr)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	reply, err := conn.RequestName(bluezService, dbus.NameFlagDoNotQueue)
	require.NoError(t, err)
	require.Equal(t, dbus.RequestNameReplyPrimaryOwner, reply)

	f := &fakeBluez{
		conn:     conn,
		calls:    make(chan string, 64),
		appRoot:  make(chan appRegistration, 1),
		advPaths: make(chan appRegistration, 1),
	}
	adapterSpec := prop.Map{adapterIface: {
		"Address": {Value: "00:11:22:33:44:55", Emit: prop.EmitConst},
		"Powered": {Value: true, Writable: true, Emit: prop.EmitTrue, Callback: func(*prop.Change) *dbus.Error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.refusePower {
				return dbus.MakeFailedError(errors.New("blocked through rfkill"))
			}
			return nil
		}},
		"Pairable": {Value: false, Writable: true, Emit: prop.EmitTrue, Callback: f.setPairable},
		"Roles":    {Value: []string{"central", "peripheral", "central-peripheral"}, Emit: prop.EmitConst},
	}}
	f.objects = managedObjects{
		fakeAdapterPath: {
			adapterIface:     variantsOf(adapterSpec)[adapterIface],
			gattManagerIface: {},
			advManagerIface:  {},
		},
	}
	f.adapterProp, err = prop.Export(conn, fakeAdapterPath, adapterSpec)
	require.NoError(t, err)
	require.NoError(t, conn.Export(f, bluezRootPath, objectManagerIface))
	adapter := &fakeAdapter{f: f}
	require.NoError(t, conn.Export(adapter, fakeAdapterPath, adapterIface))
	require.NoError(t, conn.Export(adapter, fakeAdapterPath, gattManagerIface))
	require.NoError(t, conn.Export(adapter, fakeAdapterPath, advManagerIface))
	f.agents = make(chan appRegistration, 4)
	require.NoError(t, conn.Export(&fakeAgentManager{f: f}, bluezPathPrefix, agentManagerIface))

	f.deviceProp, err = prop.Export(conn, fakeDevicePath, prop.Map{deviceIface: {
		"Address":          {Value: fakeDeviceAddr, Emit: prop.EmitConst},
		"RSSI":             {Value: int16(-61), Writable: true, Emit: prop.EmitTrue},
		"Connected":        {Value: false, Writable: true, Emit: prop.EmitTrue},
		"ServicesResolved": {Value: false, Writable: true, Emit: prop.EmitTrue},
	}})
	require.NoError(t, err)
	require.NoError(t, conn.Export(&fakeDevice{f: f}, fakeDevicePath, deviceIface))

	f.charProp, err = prop.Export(conn, fakeCharPath, prop.Map{gattCharIface: {
		"UUID":  {Value: fakeCharUUID, Emit: prop.EmitConst},
		"Value": {Value: []byte{}, Writable: true, Emit: prop.EmitTrue},
		"MTU":   {Value: uint16(247), Emit: prop.EmitConst},
	}})
	require.NoError(t, err)
	require.NoError(t, conn.Export(&fakeChar{f: f}, fakeCharPath, gattCharIface))
	return f
}

func (f *fakeBluez) expectCall(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(integrationWait)
	for {
		select {
		case got := <-f.calls:
			if got == want {
				return
			}
		case <-deadline:
			t.Fatalf("fake bluetoothd never saw %q", want)
		}
	}
}

func TestIntegration_OpenReadsAdapter(t *testing.T) {
	addr := startSessionBus(t)
	_ = newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()

	assert.Equal(t, "00:11:22:33:44:55", adapter.Address())
	assert.ElementsMatch(t, []Role{"central", "peripheral", "central-peripheral"}, adapter.Roles())
	_, err = adapter.Peripheral()
	require.NoError(t, err)
	_, err = adapter.Central()
	require.NoError(t, err)

	require.NoError(t, adapter.Close())
	select {
	case <-adapter.Gone():
	case <-time.After(integrationWait):
		t.Fatal("Close did not mark the adapter gone")
	}
}

func TestIntegration_OpenWithoutBluetoothd(t *testing.T) {
	addr := startSessionBus(t)

	_, err := Open(t.Context(), WithBusAddress(addr), WithCallTimeout(time.Second))
	require.ErrorIs(t, err, ErrUnavailable)
}

// recordingHandler collects peripheral events.
type recordingHandler struct {
	writes      chan string
	disconnects chan Peer
	subscribes  chan bool
	info        []byte
}

func (h *recordingHandler) OnWrite(peer Peer, charUUID string, value []byte, mtu int) {
	h.writes <- peer.Address + "|" + charUUID + "|" + string(value) + "|" + strconv.Itoa(mtu)
}

func (h *recordingHandler) OnRead(Peer, string) ([]byte, error) { return h.info, nil }

func (h *recordingHandler) OnSubscribe(_ Peer, _ string, subscribed bool) { h.subscribes <- subscribed }

func (h *recordingHandler) OnDisconnect(peer Peer) { h.disconnects <- peer }

func TestIntegration_PeripheralServesApplication(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	peripheral, err := adapter.Peripheral()
	require.NoError(t, err)

	handler := &recordingHandler{
		writes:      make(chan string, 8),
		disconnects: make(chan Peer, 8),
		subscribes:  make(chan bool, 8),
		info:        []byte(`{"v":1}`),
	}
	app := Application{Services: []Service{{
		UUID:    "0da70001-b359-443b-836f-477d34b6a638",
		Handle:  0x0100,
		Primary: true,
		Characteristics: []Characteristic{
			{UUID: "0da70002-b359-443b-836f-477d34b6a638", Flags: []string{FlagWrite, FlagWriteWithoutResponse}},
			{UUID: "0da70003-b359-443b-836f-477d34b6a638", Flags: []string{FlagNotify}, Handle: 0x0102},
			{UUID: "0da70004-b359-443b-836f-477d34b6a638", Flags: []string{FlagRead}, Handle: 0x0105},
		},
	}}}
	adv := Advertisement{LocalName: "Test Zaparoo", ServiceUUIDs: []string{app.Services[0].UUID}}

	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Add(1)
	serveErr := make(chan error, 1)
	go func() {
		defer wg.Done()
		serveErr <- peripheral.Serve(ctx, app, adv, handler)
	}()

	// bluetoothd reads the application tree on registration.
	var reg appRegistration
	select {
	case reg = <-fake.appRoot:
	case <-time.After(integrationWait):
		t.Fatal("application was never registered")
	}
	var advReg appRegistration
	select {
	case advReg = <-fake.advPaths:
	case <-time.After(integrationWait):
		t.Fatal("advertisement was never registered")
	}

	var tree managedObjects
	require.NoError(t, fake.conn.Object(string(reg.sender), reg.path).
		Call(objectManagerIface+".GetManagedObjects", 0).Store(&tree))
	servicePath := reg.path + "/service0"
	require.Contains(t, tree, servicePath)
	assert.Equal(t, app.Services[0].UUID, stringProp(tree[servicePath][gattServiceIface], "UUID"))
	assert.Equal(t, uint16(0x0100), tree[servicePath][gattServiceIface]["Handle"].Value(),
		"the service asks for a fixed handle so a phone's cache stays valid")
	rxPath, txPath, infoPath := servicePath+"/char0", servicePath+"/char1", servicePath+"/char2"
	for _, p := range []dbus.ObjectPath{rxPath, txPath, infoPath} {
		require.Contains(t, tree, p)
		assert.Equal(t, servicePath, tree[p][gattCharIface]["Service"].Value())
	}
	flags, ok := tree[txPath][gattCharIface]["Flags"].Value().([]string)
	require.True(t, ok)
	assert.Equal(t, []string{FlagNotify}, flags)
	assert.Equal(t, uint16(0x0102), tree[txPath][gattCharIface]["Handle"].Value(),
		"a characteristic asks for its handle so the order bluetoothd adds them in does not move it")
	assert.Equal(t, uint16(0x0105), tree[infoPath][gattCharIface]["Handle"].Value())
	assert.NotContains(t, tree[rxPath][gattCharIface], "Handle",
		"a characteristic without a handle leaves it to bluetoothd")

	// The advertisement is readable the way bluetoothd reads it.
	var advType dbus.Variant
	require.NoError(t, fake.conn.Object(string(advReg.sender), advReg.path).
		Call(propertiesIface+".Get", 0, advIface, "Type").Store(&advType))
	assert.Equal(t, "peripheral", advType.Value())

	appObj := func(p dbus.ObjectPath) dbus.BusObject { return fake.conn.Object(string(reg.sender), p) }

	// A write from a peer arrives with its device path and MTU.
	writeOpts := map[string]dbus.Variant{
		"device": dbus.MakeVariant(fakeDevicePath),
		"mtu":    dbus.MakeVariant(uint16(185)),
	}
	require.NoError(t, appObj(rxPath).Call(gattCharIface+".WriteValue", 0, []byte("chunk"), writeOpts).Err)
	select {
	case got := <-handler.writes:
		assert.Equal(t, fakeDeviceAddr+"|0da70002-b359-443b-836f-477d34b6a638|chunk|185", got)
	case <-time.After(integrationWait):
		t.Fatal("write never reached the handler")
	}
	// That peer is now a client, so advertising restarts for the next one.
	fake.expectCall(t, "UnregisterAdvertisement")
	fake.expectCall(t, "RegisterAdvertisement")

	// Reads are answered by the handler.
	var value []byte
	require.NoError(t, appObj(infoPath).Call(gattCharIface+".ReadValue", 0, map[string]dbus.Variant{}).Store(&value))
	assert.Equal(t, `{"v":1}`, string(value))

	// Subscriptions are reported.
	require.NoError(t, appObj(txPath).Call(gattCharIface+".StartNotify", 0).Err)
	select {
	case subscribed := <-handler.subscribes:
		assert.True(t, subscribed)
	case <-time.After(integrationWait):
		t.Fatal("subscribe never reached the handler")
	}

	// Notify emits a Value change bluetoothd would forward to subscribers.
	changes := make(chan *dbus.Signal, 8)
	fake.conn.Signal(changes)
	require.NoError(t, fake.conn.AddMatchSignal(
		dbus.WithMatchInterface(propertiesIface), dbus.WithMatchMember("PropertiesChanged"),
		dbus.WithMatchObjectPath(txPath),
	))
	require.NoError(t, peripheral.Notify(Peer{}, app.Services[0].Characteristics[1].UUID, []byte("reply")))
	select {
	case sig := <-changes:
		iface, changed, ok := propertiesChanged(sig)
		require.True(t, ok)
		assert.Equal(t, gattCharIface, iface)
		got, _ := changedBytes(changed, "Value")
		assert.Equal(t, []byte("reply"), got)
	case <-time.After(integrationWait):
		t.Fatal("notify emitted no property change")
	}
	require.ErrorIs(t, peripheral.Notify(Peer{}, "00000000-0000-0000-0000-000000000000", []byte("x")), ErrNotFound)

	// A device that was only ever seen by a scan and is then forgotten is
	// not a peer leaving: it must not restart advertising.
	scanned := dbus.ObjectPath(string(fakeAdapterPath) + "/dev_AA_BB_CC_DD_EE_99")
	require.NoError(t, fake.conn.Emit(bluezRootPath, signalInterfacesAdded, scanned,
		map[string]map[string]dbus.Variant{deviceIface: {"Connected": dbus.MakeVariant(false)}}))
	require.NoError(t, fake.conn.Emit(bluezRootPath, signalInterfacesRemoved, scanned, []string{deviceIface}))
	select {
	case peer := <-handler.disconnects:
		assert.Equal(t, string(scanned), peer.Path)
	case <-time.After(integrationWait):
		t.Fatal("device removal never reached the handler")
	}
	quiet := time.After(advRestartDelay + 500*time.Millisecond)
	for waiting := true; waiting; {
		select {
		case call := <-fake.calls:
			require.NotEqual(t, "UnregisterAdvertisement", call, "a device that never connected restarted advertising")
		case <-quiet:
			waiting = false
		}
	}

	// A peer dropping its link is reported.
	fake.deviceProp.SetMust(deviceIface, "Connected", true)
	fake.deviceProp.SetMust(deviceIface, "Connected", false)
	select {
	case peer := <-handler.disconnects:
		assert.Equal(t, string(fakeDevicePath), peer.Path)
		assert.Equal(t, fakeDeviceAddr, peer.Address)
	case <-time.After(integrationWait):
		t.Fatal("disconnect never reached the handler")
	}

	// So is bluetoothd forgetting the device altogether, which it announces
	// from the root object with the device named in the signal body.
	require.NoError(t, fake.conn.Emit(bluezRootPath, signalInterfacesRemoved, fakeDevicePath, []string{deviceIface}))
	select {
	case peer := <-handler.disconnects:
		assert.Equal(t, string(fakeDevicePath), peer.Path)
	case <-time.After(integrationWait):
		t.Fatal("device removal never reached the handler")
	}

	// A controller stops advertising while a central is connected and is
	// not reliably restarted when it leaves, so the advertisement is
	// registered afresh: once for the two departures above, not per signal.
	fake.expectCall(t, "UnregisterAdvertisement")
	fake.expectCall(t, "RegisterAdvertisement")
	select {
	case call := <-fake.calls:
		t.Fatalf("a burst of departures restarted advertising more than once: %s", call)
	case <-time.After(advRestartDelay + 500*time.Millisecond):
	}

	// Disconnect asks bluetoothd to drop the peer.
	require.NoError(t, peripheral.Disconnect(t.Context(), Peer{Path: string(fakeDevicePath)}))
	fake.expectCall(t, "Disconnect")

	cancel()
	wg.Wait()
	require.NoError(t, <-serveErr)
	fake.expectCall(t, "UnregisterAdvertisement")
	fake.expectCall(t, "UnregisterApplication")
}

func TestIntegration_CentralFindsConnectsAndSubscribes(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	central, err := adapter.Central()
	require.NoError(t, err)

	// The first attempts are refused the way bluetoothd refuses a scan
	// started while the previous one is still stopping.
	fake.mu.Lock()
	fake.discoveryBusy = 2
	fake.mu.Unlock()
	findCtx, cancelFind := context.WithTimeout(t.Context(), integrationWait)
	defer cancelFind()
	dev, err := central.Find(findCtx, strings.ToLower(fakeDeviceAddr))
	require.NoError(t, err)
	assert.Equal(t, fakeDeviceAddr, dev.Address())
	fake.expectCall(t, "SetDiscoveryFilter:le:duplicates=false")
	fake.expectCall(t, "StartDiscovery")
	fake.expectCall(t, "StopDiscovery")

	require.NoError(t, dev.Connect(t.Context()))
	fake.expectCall(t, "Connect")

	_, err = dev.Characteristic(fakeServiceUUID, "00000000-0000-0000-0000-000000000000")
	require.ErrorIs(t, err, ErrNotFound)
	tx, err := dev.Characteristic(strings.ToUpper(fakeServiceUUID), fakeCharUUID)
	require.NoError(t, err)

	subCtx, cancelSub := context.WithCancel(t.Context())
	defer cancelSub()
	values, err := tx.Subscribe(subCtx)
	require.NoError(t, err)
	fake.expectCall(t, "StartNotify")

	fake.charProp.SetMust(gattCharIface, "Value", []byte("SCAN\tuid=1\n"))
	select {
	case v := <-values:
		assert.Equal(t, "SCAN\tuid=1\n", string(v))
	case <-time.After(integrationWait):
		t.Fatal("notification never arrived")
	}

	require.NoError(t, tx.Write(t.Context(), []byte("hello"), false))
	fake.expectCall(t, "WriteValue:hello:command")
	require.NoError(t, tx.Write(t.Context(), []byte("ack"), true))
	fake.expectCall(t, "WriteValue:ack:request")

	// A device that rebuilds its services keeps the link but drops the
	// characteristic, which ends that subscription.
	rebuiltCtx, cancelRebuilt := context.WithCancel(t.Context())
	defer cancelRebuilt()
	rebuilt, err := tx.Subscribe(rebuiltCtx)
	require.NoError(t, err)
	require.NoError(t, fake.conn.Emit(bluezRootPath, signalInterfacesRemoved, fakeCharPath, []string{gattCharIface}))
	select {
	case _, open := <-rebuilt:
		assert.False(t, open, "stream closes when the characteristic is removed")
	case <-time.After(integrationWait):
		t.Fatal("stream outlived its characteristic")
	}
	select {
	case v, open := <-values:
		assert.False(t, open, "the other subscription to it closes too, got %q", v)
	case <-time.After(integrationWait):
		t.Fatal("second stream outlived its characteristic")
	}

	// The link dropping is visible on Disconnected.
	fake.deviceProp.SetMust(deviceIface, "Connected", false)
	select {
	case <-dev.Disconnected():
	case <-time.After(integrationWait):
		t.Fatal("disconnect was not noticed")
	}
	linkCtx, cancelLink := context.WithCancel(t.Context())
	defer cancelLink()
	if afterDrop, subErr := tx.Subscribe(linkCtx); subErr == nil {
		select {
		case _, open := <-afterDrop:
			assert.False(t, open, "stream closes after disconnect")
		case <-time.After(integrationWait):
			t.Fatal("stream did not close")
		}
	}

	// A device that never shows up times out cleanly.
	missingCtx, cancelMissing := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancelMissing()
	_, err = central.Find(missingCtx, "AA:BB:CC:DD:EE:02")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestIntegration_CentralScansReadsAndReportsMTU(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	central, err := adapter.Central()
	require.NoError(t, err)

	scanCtx, cancelScan := context.WithCancel(t.Context())
	defer cancelScan()
	results, err := central.Scan(scanCtx, ScanFilter{ServiceUUIDs: []string{strings.ToUpper(fakeServiceUUID)}})
	require.NoError(t, err)
	fake.expectCall(t, "SetDiscoveryFilter:le:duplicates=false")
	fake.expectCall(t, "StartDiscovery")

	select {
	case r := <-results:
		assert.Equal(t, fakeDeviceAddr, r.Address)
		assert.Equal(t, "Fake Reader", r.Name)
		assert.Equal(t, []string{fakeServiceUUID}, r.ServiceUUIDs)
		assert.True(t, r.HasRSSI)
		assert.Equal(t, int16(-61), r.RSSI)
		assert.Equal(t, map[uint16][]byte{0x0059: {1, 2}}, r.ManufacturerData)
		assert.Equal(t, map[string][]byte{fakeServiceUUID: {9}}, r.ServiceData)
	case <-time.After(integrationWait):
		t.Fatal("scan reported nothing")
	}

	// A later sighting updates the same device. The first sighting may be
	// reported more than once, so read until the update shows.
	fake.deviceProp.SetMust(deviceIface, "RSSI", int16(-40))
	deadline := time.After(integrationWait)
	for updated := false; !updated; {
		select {
		case r := <-results:
			assert.Equal(t, "Fake Reader", r.Name, "earlier details are kept")
			updated = r.RSSI == -40
		case <-deadline:
			t.Fatal("scan did not report the update")
		}
	}

	cancelScan()
	for open := true; open; {
		select {
		case _, open = <-results:
		case <-deadline:
			t.Fatal("scan did not stop")
		}
	}
	fake.expectCall(t, "StopDiscovery")

	// A scan for a service nothing advertises reports nothing.
	otherCtx, cancelOther := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancelOther()
	none, err := central.Scan(otherCtx, ScanFilter{ServiceUUIDs: []string{"0000180f-0000-1000-8000-00805f9b34fb"}})
	require.NoError(t, err)
	_, open := <-none
	assert.False(t, open)

	dev, err := central.Find(t.Context(), fakeDeviceAddr)
	require.NoError(t, err)
	require.NoError(t, dev.Connect(t.Context()))
	ch, err := dev.Characteristic(fakeServiceUUID, fakeCharUUID)
	require.NoError(t, err)

	value, err := ch.Read(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "read me", string(value))
	mtu, err := ch.MTU(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 247, mtu)

	// bluetoothd forgetting the device ends the link.
	require.NoError(t, fake.conn.Emit(bluezRootPath, signalInterfacesRemoved, fakeDevicePath, []string{deviceIface}))
	select {
	case <-dev.Disconnected():
	case <-time.After(integrationWait):
		t.Fatal("device removal was not noticed")
	}
}

// knownFakeDevice makes bluetoothd know the fake device, so Find returns it
// without a scan.
func knownFakeDevice(t *testing.T, fake *fakeBluez, central Central) Device {
	t.Helper()
	fake.mu.Lock()
	fake.objects[fakeDevicePath] = map[string]map[string]dbus.Variant{
		deviceIface: {"Address": dbus.MakeVariant(fakeDeviceAddr)},
	}
	fake.mu.Unlock()
	dev, err := central.Find(t.Context(), fakeDeviceAddr)
	require.NoError(t, err)
	return dev
}

// Every Find hands out a device with its own watch on the bus, and
// bluetoothd reports nothing for a link that never came up, so a device that
// fails to connect has to end that watch itself.
func TestIntegration_CentralReleasesDeviceThatFailedToConnect(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	central, err := adapter.Central()
	require.NoError(t, err)

	fake.mu.Lock()
	fake.refuseConnect = true
	fake.mu.Unlock()
	dev := knownFakeDevice(t, fake, central)
	require.Error(t, dev.Connect(t.Context()))
	fake.expectCall(t, "Connect")
	select {
	case <-dev.Disconnected():
	case <-time.After(integrationWait):
		t.Fatal("a device that failed to connect was not released")
	}
}

// Disconnecting a device that never connected changes nothing bluetoothd
// would report, so Disconnect ends the watch without waiting to be told.
func TestIntegration_CentralReleasesDeviceOnDisconnect(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	central, err := adapter.Central()
	require.NoError(t, err)

	dev := knownFakeDevice(t, fake, central)
	require.NoError(t, dev.Disconnect(t.Context()))
	fake.expectCall(t, "Disconnect")
	select {
	case <-dev.Disconnected():
	case <-time.After(integrationWait):
		t.Fatal("a disconnected device was not released")
	}
}

// Powering on is only attempted when asked for, and an adapter that stays
// off is reported rather than handed back as if it were usable.
func TestIntegration_OpenFailsWhenPowerOnIsRefused(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	fake.mu.Lock()
	fake.objects[fakeAdapterPath][adapterIface]["Powered"] = dbus.MakeVariant(false)
	fake.refusePower = true
	fake.mu.Unlock()

	_, err := Open(t.Context(), WithBusAddress(addr), WithPowerOn())
	require.ErrorIs(t, err, ErrPoweredOff)
	require.ErrorContains(t, err, "power on")
}

// waitGone fails unless the adapter is given up.
func waitGone(t *testing.T, adapter Adapter, why string) {
	t.Helper()
	select {
	case <-adapter.Gone():
	case <-time.After(integrationWait):
		t.Fatalf("adapter not marked gone after %s", why)
	}
}

// Everything registered with bluetoothd dies with it, and a restart sends
// no removal signals: losing the bus name is the only notice.
func TestIntegration_AdapterGoneWhenBluetoothdLeavesTheBus(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()

	_, err = fake.conn.ReleaseName(bluezService)
	require.NoError(t, err)
	waitGone(t, adapter, "bluetoothd left the bus")
}

func TestIntegration_AdapterGoneWhenPoweredOff(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()

	// Unrelated adapter changes are not a loss.
	fake.adapterProp.SetMust(adapterIface, "Powered", true)
	select {
	case <-adapter.Gone():
		t.Fatal("adapter given up while still powered")
	case <-time.After(200 * time.Millisecond):
	}

	fake.adapterProp.SetMust(adapterIface, "Powered", false)
	waitGone(t, adapter, "power off")
}

func serveTestApplication(t *testing.T, peripheral Peripheral) <-chan error {
	t.Helper()
	handler := &recordingHandler{
		writes:      make(chan string, 8),
		disconnects: make(chan Peer, 8),
		subscribes:  make(chan bool, 8),
	}
	app := Application{Services: []Service{{
		UUID:            "0da70001-b359-443b-836f-477d34b6a638",
		Primary:         true,
		Characteristics: []Characteristic{{UUID: "0da70003-b359-443b-836f-477d34b6a638", Flags: []string{FlagNotify}}},
	}}}
	adv := Advertisement{LocalName: "Test Zaparoo", ServiceUUIDs: []string{app.Services[0].UUID}}
	serveErr := make(chan error, 1)
	go func() { serveErr <- peripheral.Serve(t.Context(), app, adv, handler) }()
	return serveErr
}

// A controller reset makes bluetoothd drop the advertisement and tell us so.
// Nobody can find the device after that, so the adapter is given up.
func TestIntegration_AdapterGoneWhenAdvertisementIsReleased(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	peripheral, err := adapter.Peripheral()
	require.NoError(t, err)
	serveErr := serveTestApplication(t, peripheral)

	var advReg appRegistration
	select {
	case advReg = <-fake.advPaths:
	case <-time.After(integrationWait):
		t.Fatal("advertisement was never registered")
	}
	require.NoError(t, fake.conn.Object(string(advReg.sender), advReg.path).Call(advIface+".Release", 0).Err)

	waitGone(t, adapter, "advertisement release")
	select {
	case err := <-serveErr:
		require.NoError(t, err)
	case <-time.After(integrationWait):
		t.Fatal("Serve kept running on a lost adapter")
	}
}

// An adapter that refuses to advertise is given up rather than held open
// with nothing listening, so its owner tries again.
func TestIntegration_AdapterGoneWhenAdvertisingIsRefused(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)
	fake.mu.Lock()
	fake.refuseAdvert = true
	fake.mu.Unlock()

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	peripheral, err := adapter.Peripheral()
	require.NoError(t, err)

	select {
	case err := <-serveTestApplication(t, peripheral):
		require.ErrorContains(t, err, "Maximum advertisements reached")
	case <-time.After(integrationWait):
		t.Fatal("Serve did not report the refusal")
	}
	waitGone(t, adapter, "advertising refused")
	fake.expectCall(t, "UnregisterApplication")
}

// A device bluetoothd remembers is returned without a scan, so that waiting
// for it costs the controller almost nothing; only an unknown one is scanned
// for.
func TestIntegration_FindReturnsARememberedDeviceWithoutScanning(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)
	fake.mu.Lock()
	fake.objects[fakeDevicePath] = map[string]map[string]dbus.Variant{
		deviceIface: {
			"Address":   dbus.MakeVariant(fakeDeviceAddr),
			"Connected": dbus.MakeVariant(false),
		},
	}
	fake.mu.Unlock()

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	central, err := adapter.Central()
	require.NoError(t, err)

	dev, err := central.Find(t.Context(), fakeDeviceAddr)
	require.NoError(t, err)
	assert.Equal(t, fakeDeviceAddr, dev.Address())
	select {
	case call := <-fake.calls:
		t.Fatalf("a remembered device was scanned for: %s", call)
	case <-time.After(200 * time.Millisecond):
	}

	// One bluetoothd has never seen has to be scanned for.
	fake.mu.Lock()
	delete(fake.objects, fakeDevicePath)
	fake.mu.Unlock()
	dev, err = central.Find(t.Context(), fakeDeviceAddr)
	require.NoError(t, err)
	assert.Equal(t, fakeDeviceAddr, dev.Address())
	fake.expectCall(t, "StartDiscovery")
}

// When a central starts using Core's service, the advertisement is
// restarted so another can find the device. A controller that cannot
// advertise while connected refuses, which is not a reason to give the
// adapter up; the restart after the client leaves is. Devices that never
// touch the service, such as gamepads, never cause a restart.
func TestIntegration_AdvertisingRestartsWhenAClientConnects(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	peripheral, err := adapter.Peripheral()
	require.NoError(t, err)
	serveErr := serveTestApplication(t, peripheral)
	var reg appRegistration
	select {
	case reg = <-fake.appRoot:
	case <-time.After(integrationWait):
		t.Fatal("application was never registered")
	}
	select {
	case <-fake.advPaths:
	case <-time.After(integrationWait):
		t.Fatal("advertisement was never registered")
	}
	fake.expectCall(t, "RegisterAdvertisement")
	txPath := reg.path + "/service0/char0"
	readAs := func(device dbus.ObjectPath) {
		t.Helper()
		opts := map[string]dbus.Variant{"device": dbus.MakeVariant(device)}
		require.NoError(t, fake.conn.Object(string(reg.sender), txPath).
			Call(gattCharIface+".ReadValue", 0, opts).Err)
	}

	// A gamepad connecting and leaving is none of Core's business.
	gamepad := dbus.ObjectPath(string(fakeAdapterPath) + "/dev_AA_BB_CC_DD_EE_77")
	require.NoError(t, fake.conn.Emit(bluezRootPath, signalInterfacesAdded, gamepad,
		map[string]map[string]dbus.Variant{deviceIface: {"Connected": dbus.MakeVariant(true)}}))
	require.NoError(t, fake.conn.Emit(bluezRootPath, signalInterfacesRemoved, gamepad, []string{deviceIface}))
	expectNoCall(t, fake, "UnregisterAdvertisement", "a gamepad restarted advertising")

	// A client uses the service: advertising is restarted for the next one,
	// once, however many requests it makes.
	readAs(fakeDevicePath)
	readAs(fakeDevicePath)
	fake.expectCall(t, "UnregisterAdvertisement")
	fake.expectCall(t, "RegisterAdvertisement")
	expectNoCall(t, fake, "UnregisterAdvertisement", "a known client restarted advertising again")

	// A second arrives while the controller is at its limit: the refusal
	// is tolerated and the adapter stays.
	fake.mu.Lock()
	fake.refuseAdvert = true
	fake.mu.Unlock()
	second := dbus.ObjectPath(string(fakeAdapterPath) + "/dev_AA_BB_CC_DD_EE_02")
	fake.connectDevice(t, second)
	readAs(second)
	fake.expectCall(t, "RegisterAdvertisement")
	select {
	case <-adapter.Gone():
		t.Fatal("a refusal while a peer is connected gave the adapter up")
	case err := <-serveErr:
		t.Fatalf("Serve stopped: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	// When a client leaves and the restart is still refused, nobody can
	// find the device, and the adapter is given up to be reopened.
	fake.mu.Lock()
	delete(fake.objects, second)
	fake.mu.Unlock()
	require.NoError(t, fake.conn.Emit(bluezRootPath, signalInterfacesRemoved, second, []string{deviceIface}))
	waitGone(t, adapter, "a refused restart after a client left")
}

// connectDevice adds a connected device of the adapter to bluetoothd's
// objects, which is how a gamepad or a client looks.
func (f *fakeBluez) connectDevice(t *testing.T, path dbus.ObjectPath) {
	t.Helper()
	ifaces := map[string]map[string]dbus.Variant{deviceIface: {"Connected": dbus.MakeVariant(true)}}
	f.mu.Lock()
	f.objects[path] = ifaces
	f.mu.Unlock()
	require.NoError(t, f.conn.Emit(bluezRootPath, signalInterfacesAdded, path, ifaces))
}

// disconnectDevice marks a device of the adapter disconnected.
func (f *fakeBluez) disconnectDevice(t *testing.T, path dbus.ObjectPath) {
	t.Helper()
	f.mu.Lock()
	f.objects[path] = map[string]map[string]dbus.Variant{deviceIface: {"Connected": dbus.MakeVariant(false)}}
	f.mu.Unlock()
	require.NoError(t, f.conn.Emit(path, signalPropertiesChanged, deviceIface,
		map[string]dbus.Variant{"Connected": dbus.MakeVariant(false)}, []string{}))
}

func (f *fakeBluez) setRefuseAdvert(refuse bool) {
	f.mu.Lock()
	f.refuseAdvert = refuse
	f.mu.Unlock()
}

func expectServing(t *testing.T, adapter Adapter, serveErr <-chan error, why string) {
	t.Helper()
	select {
	case <-adapter.Gone():
		t.Fatalf("adapter given up: %s", why)
	case err := <-serveErr:
		t.Fatalf("Serve stopped (%s): %v", why, err)
	case <-time.After(300 * time.Millisecond):
	}
}

// Any central can connect and take the advertisement without ever using
// Core's service, and a connection that fails to finish leaves some kernels
// unable to switch advertising back on while bluetoothd still holds it
// registered. Every disconnection registers it afresh; a device that goes
// away without having disconnected, as a scan's devices do, does not.
func TestIntegration_AdvertisingRestartsAfterAnyDisconnection(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	peripheral, err := adapter.Peripheral()
	require.NoError(t, err)
	serveErr := serveTestApplication(t, peripheral)
	fake.expectCall(t, "RegisterAdvertisement")

	scanned := dbus.ObjectPath(string(fakeAdapterPath) + "/dev_AA_BB_CC_DD_EE_55")
	require.NoError(t, fake.conn.Emit(bluezRootPath, signalInterfacesRemoved, scanned, []string{deviceIface}))
	expectNoCall(t, fake, "UnregisterAdvertisement", "a scanned device going away restarted advertising")

	stranger := dbus.ObjectPath(string(fakeAdapterPath) + "/dev_AA_BB_CC_DD_EE_66")
	fake.connectDevice(t, stranger)
	fake.disconnectDevice(t, stranger)
	fake.expectCall(t, "UnregisterAdvertisement")
	fake.expectCall(t, "RegisterAdvertisement")
	expectServing(t, adapter, serveErr, "advertising restarted after a disconnection")

	// Paused advertising stays paused.
	peripheral.SetAdvertising(false)
	fake.expectCall(t, "UnregisterAdvertisement")
	fake.connectDevice(t, stranger)
	fake.disconnectDevice(t, stranger)
	expectNoCall(t, fake, "RegisterAdvertisement", "a disconnection brought paused advertising back")
}

// Many controllers cannot advertise while they hold a connection, and a
// gamepad is enough. Serving starts anyway and advertising waits, trying
// again whenever a device disconnects: some controllers can advertise
// beside a classic link but not beside an LE one, so a refusal while
// anything is still connected keeps it waiting rather than failing.
func TestIntegration_AdvertisingWaitsForConnectionsToEnd(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)
	gamepad := dbus.ObjectPath(string(fakeAdapterPath) + "/dev_AA_BB_CC_DD_EE_77")
	headset := dbus.ObjectPath(string(fakeAdapterPath) + "/dev_AA_BB_CC_DD_EE_78")
	fake.connectDevice(t, gamepad)
	fake.connectDevice(t, headset)
	fake.setRefuseAdvert(true)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	peripheral, err := adapter.Peripheral()
	require.NoError(t, err)
	serveErr := serveTestApplication(t, peripheral)
	fake.expectCall(t, "RegisterAdvertisement")
	expectServing(t, adapter, serveErr, "advertising refused while a gamepad is connected")

	// The controller still says no while the headset is connected.
	fake.disconnectDevice(t, gamepad)
	fake.expectCall(t, "RegisterAdvertisement")
	expectServing(t, adapter, serveErr, "advertising refused while the headset is connected")

	fake.setRefuseAdvert(false)
	fake.disconnectDevice(t, headset)
	select {
	case <-fake.advPaths:
	case <-time.After(integrationWait):
		t.Fatal("advertising did not start once nothing was connected")
	}
	expectServing(t, adapter, serveErr, "advertising started")
}

// A refusal with nothing connected is still a fault once advertising was
// waiting: the adapter is given up to be reopened.
func TestIntegration_AdvertisingWaitGivesUpWhenStillRefused(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)
	gamepad := dbus.ObjectPath(string(fakeAdapterPath) + "/dev_AA_BB_CC_DD_EE_77")
	fake.connectDevice(t, gamepad)
	fake.setRefuseAdvert(true)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	peripheral, err := adapter.Peripheral()
	require.NoError(t, err)
	serveErr := serveTestApplication(t, peripheral)
	fake.expectCall(t, "RegisterAdvertisement")
	expectServing(t, adapter, serveErr, "advertising refused while a gamepad is connected")

	fake.disconnectDevice(t, gamepad)
	waitGone(t, adapter, "advertising refused with nothing connected")
}

// Resuming after a pause while a gamepad holds the controller waits the same
// way, and a Core client leaving while a gamepad stays does too.
func TestIntegration_ResumeAndRestartWaitWhileConnected(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	peripheral, err := adapter.Peripheral()
	require.NoError(t, err)
	serveErr := serveTestApplication(t, peripheral)
	var reg appRegistration
	select {
	case reg = <-fake.appRoot:
	case <-time.After(integrationWait):
		t.Fatal("application was never registered")
	}
	fake.expectCall(t, "RegisterAdvertisement")

	// Paused for controller pairing; the new gamepad stays connected.
	peripheral.SetAdvertising(false)
	fake.expectCall(t, "UnregisterAdvertisement")
	gamepad := dbus.ObjectPath(string(fakeAdapterPath) + "/dev_AA_BB_CC_DD_EE_77")
	fake.connectDevice(t, gamepad)
	fake.setRefuseAdvert(true)
	peripheral.SetAdvertising(true)
	fake.expectCall(t, "RegisterAdvertisement")
	expectServing(t, adapter, serveErr, "resume refused while a gamepad is connected")

	// A client comes and goes while the gamepad stays.
	client := dbus.ObjectPath(string(fakeAdapterPath) + "/dev_AA_BB_CC_DD_EE_02")
	fake.connectDevice(t, client)
	opts := map[string]dbus.Variant{"device": dbus.MakeVariant(client)}
	require.NoError(t, fake.conn.Object(string(reg.sender), reg.path+"/service0/char0").
		Call(gattCharIface+".ReadValue", 0, opts).Err)
	fake.expectCall(t, "RegisterAdvertisement")
	fake.disconnectDevice(t, client)
	fake.expectCall(t, "RegisterAdvertisement")
	expectServing(t, adapter, serveErr, "restart refused after a client left while a gamepad stays")

	fake.setRefuseAdvert(false)
	fake.disconnectDevice(t, gamepad)
	select {
	case <-fake.advPaths:
	case <-time.After(integrationWait):
		t.Fatal("advertising did not start once the gamepad left")
	}
}

// Pausing advertising takes the advertisement down without ending Serve,
// and resuming puts it back. While paused, a new client does not bring it
// back.
func TestIntegration_SetAdvertisingPausesAndResumes(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	peripheral, err := adapter.Peripheral()
	require.NoError(t, err)
	serveErr := serveTestApplication(t, peripheral)
	var reg appRegistration
	select {
	case reg = <-fake.appRoot:
	case <-time.After(integrationWait):
		t.Fatal("application was never registered")
	}
	fake.expectCall(t, "RegisterAdvertisement")

	peripheral.SetAdvertising(false)
	fake.expectCall(t, "UnregisterAdvertisement")
	peripheral.SetAdvertising(false)

	opts := map[string]dbus.Variant{"device": dbus.MakeVariant(fakeDevicePath)}
	require.NoError(t, fake.conn.Object(string(reg.sender), reg.path+"/service0/char0").
		Call(gattCharIface+".ReadValue", 0, opts).Err)
	expectNoCall(t, fake, "RegisterAdvertisement", "a client brought advertising back while paused")

	peripheral.SetAdvertising(true)
	fake.expectCall(t, "RegisterAdvertisement")
	select {
	case err := <-serveErr:
		t.Fatalf("Serve stopped: %v", err)
	case <-adapter.Gone():
		t.Fatal("pausing advertising gave the adapter up")
	default:
	}
}

// A peripheral paused before Serve starts serves without advertising.
func TestIntegration_ServeStartsPaused(t *testing.T) {
	addr := startSessionBus(t)
	fake := newFakeBluez(t, addr)

	adapter, err := Open(t.Context(), WithBusAddress(addr))
	require.NoError(t, err)
	defer func() { _ = adapter.Close() }()
	peripheral, err := adapter.Peripheral()
	require.NoError(t, err)
	peripheral.SetAdvertising(false)
	_ = serveTestApplication(t, peripheral)
	select {
	case <-fake.appRoot:
	case <-time.After(integrationWait):
		t.Fatal("application was never registered")
	}
	expectNoCall(t, fake, "RegisterAdvertisement", "a paused peripheral advertised")

	peripheral.SetAdvertising(true)
	fake.expectCall(t, "RegisterAdvertisement")
}

// expectNoCall fails if the fake sees want within the advertising restart
// delay and a margin.
func expectNoCall(t *testing.T, fake *fakeBluez, want, msg string) {
	t.Helper()
	quiet := time.After(advRestartDelay + 500*time.Millisecond)
	for {
		select {
		case call := <-fake.calls:
			require.NotEqual(t, want, call, msg)
		case <-quiet:
			return
		}
	}
}
