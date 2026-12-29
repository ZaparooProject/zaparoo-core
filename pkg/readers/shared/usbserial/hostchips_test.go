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
package usbserial

import (
	"os"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbhost"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.bug.st/serial"
)

var line115200 = lineSettings{baud: 115200, dataBits: 8}

func noSleep(time.Duration) {}

// sending adds the data stage to an expected OUT transfer.
func sending(call ctrlCall, data ...byte) ctrlCall {
	call.data, call.length = data, len(data)
	return call
}

func answering(reply ...byte) *fakeDevice {
	return &fakeDevice{onControl: func(call ctrlCall, buf []byte) (int, error) {
		if call.reqType&0x80 != 0 {
			copy(buf, reply)
		}
		return len(buf), nil
	}}
}

func TestCP210x(t *testing.T) {
	t.Parallel()
	dev := answering(modemCTS | modemDCD)
	c, err := newCP210x(dev, serialInterface{number: 1})
	require.NoError(t, err)
	require.NoError(t, c.setLine(line115200))
	require.NoError(t, c.setControl(false, true))
	status, err := c.modemStatus()
	require.NoError(t, err)
	require.NoError(t, c.sendBreak(time.Millisecond, nil, noSleep))
	assert.Equal(t, []ctrlCall{
		out(0x41, cp210xIfcEnable, 1, 1),
		sending(out(0x41, cp210xSetBaud, 0, 1), 0x00, 0xC2, 0x01, 0x00),
		out(0x41, cp210xSetLineCtl, 0x0800, 1),
		out(0x41, cp210xSetMHS, 0x0302, 1),
		in(0xC1, cp210xGetMDMSTS, 0, 1, 1),
		out(0x41, cp210xSetBreak, 1, 1),
		out(0x41, cp210xSetBreak, 0, 1),
	}, dev.takeCalls())
	assert.Equal(t, &serial.ModemStatusBits{CTS: true, DCD: true}, status)

	require.NoError(t, c.setLine(lineSettings{
		baud: 9600, dataBits: 7, parity: serial.EvenParity, stopBits: serial.TwoStopBits,
	}))
	assert.Equal(t, uint16(0x0722), dev.takeCalls()[1].value)
}

func TestFTDIDivisor(t *testing.T) {
	t.Parallel()
	// Values from the Linux ftdi_sio driver's FT232BM divisor calculation.
	for _, tc := range []struct {
		baud  int
		value uint16
		index uint16
	}{
		{baud: 3000000, value: 0x0000},
		{baud: 2000000, value: 0x0001},
		{baud: 1000000, value: 0x0003},
		{baud: 921600, value: 0x8003},
		{baud: 115200, value: 0x001A},
		{baud: 57600, value: 0xC034},
		{baud: 38400, value: 0xC04E},
		{baud: 9600, value: 0x4138},
	} {
		value, index, err := ftdiDivisor(tc.baud)
		require.NoError(t, err, tc.baud)
		assert.Equal(t, tc.value, value, "baud %d: %#04x", tc.baud, value)
		assert.Equal(t, tc.index, index, "baud %d", tc.baud)
	}
	for _, baud := range []int{0, 100, 10_000_000} {
		_, _, err := ftdiDivisor(baud)
		require.Error(t, err, baud)
	}
}

func TestFTDI(t *testing.T) {
	t.Parallel()
	dev := answering(modemDSR, 0)
	f, err := newFTDI(dev, deviceDescriptor{productID: 0x6001}, serialInterface{})
	require.NoError(t, err)
	require.NoError(t, f.setLine(line115200))
	require.NoError(t, f.setControl(true, false))
	status, err := f.modemStatus()
	require.NoError(t, err)
	assert.Equal(t, []ctrlCall{
		out(reqTypeVendorOut, ftdiReset, 0, 0),
		out(reqTypeVendorOut, ftdiSetFlow, 0, 0),
		out(reqTypeVendorOut, ftdiSetLatency, ftdiLatency, 0),
		out(reqTypeVendorOut, ftdiSetBaud, 0x001A, 0),
		out(reqTypeVendorOut, ftdiSetData, 0x0008, 0),
		out(reqTypeVendorOut, ftdiModemCtrl, 0x0301, 0),
		in(reqTypeVendorIn, ftdiModemStatus, 0, 0, 2),
	}, dev.takeCalls())
	assert.Equal(t, &serial.ModemStatusBits{DSR: true}, status)
	require.ErrorIs(t, f.setLine(lineSettings{baud: 9600, dataBits: 5}), ErrUnsupportedChip)

	assert.Empty(t, f.payload([]byte{0x01, 0x60}))
	assert.Empty(t, f.payload([]byte{0x01}))
	assert.Equal(t, []byte("ok"), f.payload([]byte{0x01, 0x60, 'o', 'k'}))
}

func TestFTDISecondPort(t *testing.T) {
	t.Parallel()
	dev := answering()
	f, err := newFTDI(dev, deviceDescriptor{productID: ftdiProductFT2232}, serialInterface{number: 1})
	require.NoError(t, err)
	require.NoError(t, f.setLine(line115200))
	for _, call := range dev.takeCalls() {
		assert.Equal(t, uint16(2), call.index&0xFF)
	}
}

func TestCDCACM(t *testing.T) {
	t.Parallel()
	dev := answering()
	c, err := newCDCACM(dev, serialInterface{number: 1})
	require.NoError(t, err)
	require.NoError(t, c.setLine(line115200))
	require.NoError(t, c.setControl(true, true))
	assert.Equal(t, []ctrlCall{
		sending(out(reqTypeClassOut, cdcSetLineCoding, 0, 0), 0x00, 0xC2, 0x01, 0x00, 0, 0, 8),
		out(reqTypeClassOut, cdcSetControlLine, 3, 0),
	}, dev.takeCalls())
	require.NoError(t, c.sendBreak(1500*time.Microsecond, nil, noSleep))
	assert.Equal(t, []ctrlCall{out(reqTypeClassOut, cdcSendBreak, 2, 0)}, dev.takeCalls())
	require.Error(t, c.sendBreak(time.Hour, nil, noSleep))
	assert.Empty(t, dev.takeCalls())

	_, err = newCDCACM(dev, serialInterface{number: 0})
	require.ErrorIs(t, err, ErrUnsupportedChip)
}

// The kernel serves these chips on every other system, where one without a
// driver usually has another program using it.
func TestHostOnlyChips(t *testing.T) {
	t.Parallel()
	for id := range hostDevices {
		assert.True(t, HostSupports(id.vendor, id.product))
		_, ok := supportedChip(id.vendor, id.product)
		assert.False(t, ok, "%04x:%04x", id.vendor, id.product)
	}
	assert.True(t, HostSupports(vendorWCH, 0x7523))
	assert.False(t, HostSupports(0x045e, 0x028e))
}

// An adapter a host offers is found, and opening it asks the host.
//
//nolint:paralleltest // the attached Bus is process-wide
func TestHostDevices(t *testing.T) {
	if !supported {
		t.Skip("no usbfs here")
	}
	var opened []string
	bus := usbhost.New(func(node string) (*os.File, error) {
		opened = append(opened, node)
		// Not a USB device, so claiming its interface fails.
		return os.CreateTemp(t.TempDir(), "node")
	})
	t.Cleanup(usbhost.Attach(bus))
	const node = "/dev/bus/usb/001/007"
	require.NoError(t, bus.SetDevices([]usbhost.Device{{
		Node: node, Product: "CP2102", Descriptors: usbDescriptors(0x10c4, 0xea60, 0x200, 0x100, 0, 64),
	}}))

	ports, err := List()
	require.NoError(t, err)
	require.Len(t, ports, 1)
	assert.Equal(t, "CP210x", ports[0].Chip)
	assert.Equal(t, "CP2102", ports[0].Name)
	require.NoError(t, Exists(ports[0].Path))
	assert.Equal(t, node, DeviceNode(ports[0].Path))

	_, err = Open(ports[0].Path, &serial.Mode{BaudRate: 115200})
	require.ErrorContains(t, err, "claim interface 0")
	assert.Equal(t, []string{node}, opened)

	require.NoError(t, bus.SetDevices(nil))
	require.ErrorIs(t, Exists(ports[0].Path), ErrNotFound)
}

func TestPortReadsPastFTDIStatusPackets(t *testing.T) {
	t.Parallel()
	packets := [][]byte{{1, 0x60}, {1, 0x60, 'a', 'b', 'c'}}
	dev := &fakeDevice{onTransfer: func(_ uint8, data []byte, _ time.Duration) (int, error) {
		if len(packets) == 0 {
			return 0, errTimeout
		}
		n := copy(data, packets[0])
		packets = packets[1:]
		return n, nil
	}}
	port := &Port{dev: dev, chip: &ftdi{dev: dev}, clock: clockwork.NewRealClock(), buf: make([]byte, 64)}
	port.readTimeout.Store(int64(time.Second))
	buf := make([]byte, 2)
	n, err := port.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "ab", string(buf[:n]))
	n, err = port.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "c", string(buf[:n]))
}

// Clearing the input must get past a packet that only holds FTDI's status
// bytes, or data queued behind it is read as the reply to the next command.
func TestResetInputBufferPastFTDIStatusPackets(t *testing.T) {
	t.Parallel()
	packets := [][]byte{{1, 0x60}, {1, 0x60, 'o', 'l', 'd'}, {1, 0x60}}
	dev := &fakeDevice{onTransfer: func(_ uint8, data []byte, _ time.Duration) (int, error) {
		if len(packets) == 0 {
			return 0, errTimeout
		}
		n := copy(data, packets[0])
		packets = packets[1:]
		return n, nil
	}}
	port := &Port{dev: dev, chip: &ftdi{dev: dev}, clock: clockwork.NewRealClock(), buf: make([]byte, 64)}
	require.NoError(t, port.ResetInputBuffer())
	assert.Empty(t, packets)
}

func TestLineFromModeRefusesRatesTheChipsCannotEncode(t *testing.T) {
	t.Parallel()
	rate := int64(1) << 33
	if int64(int(rate)) != rate {
		t.Skip("int is 32 bits")
	}
	_, err := lineFromMode(&serial.Mode{BaudRate: int(rate)})
	require.Error(t, err)
}
