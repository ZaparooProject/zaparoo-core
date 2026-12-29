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

//nolint:paralleltest // these tests swap the package's usbserial and detection hooks
package pn532

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/go-pn532/detection"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbhost"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbserial"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.bug.st/serial"
)

// usbPort is a serial.Port that records what the UART transport sets on it.
type usbPort struct {
	serial.Port
	mode    *serial.Mode
	timeout time.Duration
	closed  int
}

func (p *usbPort) SetMode(mode *serial.Mode) error {
	p.mode = mode
	return nil
}

func (p *usbPort) SetReadTimeout(t time.Duration) error {
	p.timeout = t
	return nil
}

func (p *usbPort) Close() error {
	p.closed++
	return nil
}

func swapUSBSerialOpen(t *testing.T, open func(string, *serial.Mode) (serial.Port, error)) {
	t.Helper()
	orig := openUSBSerialPort
	t.Cleanup(func() { openUSBSerialPort = orig })
	openUSBSerialPort = open
}

func TestDefaultTransportFactory_USBSerialPath(t *testing.T) {
	port := &usbPort{}
	var opened []string
	swapUSBSerialOpen(t, func(path string, mode *serial.Mode) (serial.Port, error) {
		opened = append(opened, path)
		assert.Equal(t, 115200, mode.BaudRate)
		return port, nil
	})

	transport, err := DefaultTransportFactory(detection.DeviceInfo{Transport: "uart", Path: "usbserial:1-2"})
	require.NoError(t, err)
	require.NotNil(t, transport)
	assert.Equal(t, []string{"usbserial:1-2"}, opened)
	require.NotNil(t, port.mode, "the transport applies the PN532 UART mode")
	assert.Equal(t, 115200, port.mode.BaudRate)
	assert.Positive(t, port.timeout)

	require.NoError(t, transport.Close())
	assert.Equal(t, 1, port.closed)
}

func TestDefaultTransportFactory_USBSerialOpenError(t *testing.T) {
	errOpen := errors.New("adapter bound to a driver")
	swapUSBSerialOpen(t, func(string, *serial.Mode) (serial.Port, error) { return nil, errOpen })

	_, err := DefaultTransportFactory(detection.DeviceInfo{Transport: "uart", Path: "usbserial:1-2"})
	require.ErrorIs(t, err, errOpen)

	// The default probe treats an adapter that will not open as no PN532.
	found, probed := probeUSBSerialPort(context.Background(), "usbserial:1-2")
	assert.False(t, found)
	assert.True(t, probed)

	swapUSBSerialOpen(t, func(string, *serial.Mode) (serial.Port, error) { return nil, usbserial.ErrDriverBound })
	_, probed = probeUSBSerialPort(context.Background(), "usbserial:1-2")
	assert.False(t, probed, "another program having the adapter is not a failed probe")
}

func TestDetect_ProbesUSBSerialAdapters(t *testing.T) {
	s := newProbeState()

	origDetect, origList, origProbe := detectAll, listUSBSerial, probeUSBSerial
	t.Cleanup(func() { detectAll, listUSBSerial, probeUSBSerial = origDetect, origList, origProbe })
	detectAll = func(context.Context, *detection.Options) ([]detection.DeviceInfo, error) {
		return nil, detection.ErrNoDevicesFound
	}
	listUSBSerial = func() ([]usbserial.PortInfo, error) {
		return []usbserial.PortInfo{
			// A Sinden Lightgun's ID is on the blocklist.
			{Path: "usbserial:1-1", VendorID: 0x16C0, ProductID: 0x0F38},
			{Path: "usbserial:1-2", VendorID: 0x1A86, ProductID: 0x7523},
			{Path: "usbserial:1-3", VendorID: 0x1A86, ProductID: 0x7523},
			{Path: "usbserial:1-4", VendorID: 0x067B, ProductID: 0x2303},
		}, nil
	}
	var probed []string
	probeUSBSerial = func(ctx context.Context, path string) (found, answered bool) {
		deadline, ok := ctx.Deadline()
		assert.True(t, ok)
		assert.LessOrEqual(t, time.Until(deadline), usbSerialProbeTimeout)
		probed = append(probed, path)
		return path == "usbserial:1-4", true
	}

	got := (&Reader{probes: s}).Detect([]string{"usbserial:1-2"})
	assert.Equal(t, "pn532_uart:usbserial:1-4", got)
	assert.Equal(t, []string{"usbserial:1-3", "usbserial:1-4"}, probed,
		"blocklisted and connected adapters are not probed")
}

func TestDetect_USBSerialListErrorKeepsDetectionResult(t *testing.T) {
	s := newProbeState()

	origDetect, origList := detectAll, listUSBSerial
	t.Cleanup(func() { detectAll, listUSBSerial = origDetect, origList })
	detectAll = func(context.Context, *detection.Options) ([]detection.DeviceInfo, error) {
		return []detection.DeviceInfo{{Transport: "uart", Path: "/dev/ttyUSB0"}}, nil
	}
	listUSBSerial = func() ([]usbserial.PortInfo, error) { return nil, errors.New("no sysfs") }

	assert.Equal(t, "pn532_uart:/dev/ttyUSB0", (&Reader{probes: s}).Detect(nil))
}

func TestDetectUSBSerial_SkipsIgnoredAndStopsWhenCancelled(t *testing.T) {
	origList, origProbe := listUSBSerial, probeUSBSerial
	t.Cleanup(func() { listUSBSerial, probeUSBSerial = origList, origProbe })
	listUSBSerial = func() ([]usbserial.PortInfo, error) {
		return []usbserial.PortInfo{{Path: "usbserial:1-1"}, {Path: "usbserial:1-2"}}, nil
	}
	probeUSBSerial = func(context.Context, string) (found, probed bool) {
		t.Fatal("no adapter may be probed")
		return false, true
	}

	devices, probes := detectUSBSerial(context.Background(), []string{"usbserial:1-1", "usbserial:1-2"})
	assert.Empty(t, devices)
	assert.Empty(t, probes)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	devices, probes = detectUSBSerial(ctx, nil)
	assert.Empty(t, devices)
	assert.Empty(t, probes)
}

func TestProbeIdentity(t *testing.T) {
	stubProbeNodeID(t, map[string]string{"/dev/ttyUSB0": "tty-node"})
	id, err := probeIdentity("/dev/ttyUSB0")
	require.NoError(t, err)
	assert.Equal(t, "tty-node", id, "a serial device node is identified by its node")

	// An adapter that is not plugged in has no usbfs node to identify.
	_, err = probeIdentity("usbserial:250-9")
	require.Error(t, err)
}

// Where a host application offers the USB devices, only those are looked at,
// and one that never answers is not probed for as long as it stays plugged in.
//
//nolint:paralleltest // replaces package seams and the attached Bus
func TestDetect_HostUSB(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("usbfs is Linux's")
	}
	origDetect, origList, origProbe, origClock := detectAll, listUSBSerial, probeUSBSerial, probeClock
	t.Cleanup(func() {
		detectAll, listUSBSerial, probeUSBSerial, probeClock = origDetect, origList, origProbe, origClock
	})
	listUSBSerial = usbserial.List
	detectAll = func(context.Context, *detection.Options) ([]detection.DeviceInfo, error) {
		t.Error("the system's own serial ports must not be probed")
		return nil, detection.ErrNoDevicesFound
	}
	clock := clockwork.NewFakeClock()
	probeClock = clock
	probes, answers, taken := 0, false, false
	probeUSBSerial = func(context.Context, string) (found, probed bool) {
		if taken {
			return false, false
		}
		probes++
		return answers, true
	}

	bus := usbhost.New(nil)
	t.Cleanup(usbhost.Attach(bus))
	reader := NewReader(&config.Instance{})
	reader.probes = newProbeState()
	assert.Empty(t, reader.Detect(nil))
	assert.Zero(t, probes)

	// A CH340, as its descriptors read.
	descriptors := []byte{
		18, 1, 0x10, 0x01, 0xFF, 0, 0, 8, 0x86, 0x1a, 0x23, 0x75, 0x64, 0x02, 0, 2, 0, 1,
		9, 2, 39, 0, 1, 1, 0, 0x80, 49,
		9, 4, 0, 0, 3, 0xFF, 1, 2, 0,
		7, 5, 0x82, 2, 32, 0, 0,
		7, 5, 0x02, 2, 32, 0, 0,
		7, 5, 0x81, 3, 8, 0, 1,
	}
	plug := func(node string) {
		require.NoError(t, bus.SetDevices([]usbhost.Device{{Node: node, Descriptors: descriptors}}))
	}
	plug("/dev/bus/usb/001/002")
	taken = true
	for range 10 {
		assert.Empty(t, reader.Detect(nil))
		clock.Advance(time.Hour)
	}
	taken = false
	for range 10 {
		assert.Empty(t, reader.Detect(nil))
		clock.Advance(time.Hour)
	}
	assert.Equal(t, maxFailedProbes, probes)

	answers = true
	plug("/dev/bus/usb/001/003")
	found := reader.Detect(nil)
	assert.Regexp(t, `^pn532_uart:usbserial:0-[0-9]+$`, found)
	path := strings.TrimPrefix(found, "pn532_uart:")
	assert.Empty(t, reader.Detect([]string{path}), "a connected reader is left alone")
}
