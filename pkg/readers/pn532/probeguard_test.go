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

//nolint:paralleltest // these tests swap the package's detection hooks
package pn532

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ZaparooProject/go-pn532/detection"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/serialport"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbserial"
	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
)

// stubGuard feeds Detect the given ports and a guard reporting busy as held
// by another program, and returns the port lists each tick asked to guard.
func stubGuard(t *testing.T, ports []serialport.USBPort, busy ...string) *[][]string {
	t.Helper()
	origList, origGuard := listProbePorts, guardProbes
	probeStateMu.Lock()
	origUnprobed := unprobedPaths
	unprobedPaths = make(map[string]unprobedEntry)
	probeStateMu.Unlock()
	t.Cleanup(func() {
		listProbePorts, guardProbes = origList, origGuard
		probeStateMu.Lock()
		unprobedPaths = origUnprobed
		probeStateMu.Unlock()
	})

	var guarded [][]string
	listProbePorts = func() []serialport.USBPort { return ports }
	guardProbes = func(paths []string) *serialport.ProbeGuard {
		guarded = append(guarded, paths)
		return serialport.StaticProbeGuard(busy...)
	}
	return &guarded
}

func TestDetect_LeavesPortsOpenInAnotherProgramAlone(t *testing.T) {
	// A MIDI adapter another program is driving must not be opened: the
	// probe would change its baud rate and write to it.
	resetFailedProbes(t)
	resetDetectSummary(t)
	stubProbeNodeID(t, map[string]string{"/dev/ttyUSB0": "a", "/dev/ttyUSB1": "b"})
	guarded := stubGuard(t, []serialport.USBPort{
		{Path: "/dev/ttyUSB0", VIDPID: "0403:6001"},
		{Path: "/dev/ttyUSB1", VIDPID: "1A86:7523"},
		{Path: "/dev/ttyACM0", VIDPID: "1209:4D69"}, // Greaseweazle, blocklisted
		{Path: "/dev/ttyACM1"},
	}, "/dev/ttyUSB0")

	orig := detectAll
	t.Cleanup(func() { detectAll = orig })
	var ignored []string
	detectAll = func(_ context.Context, opts *detection.Options) ([]detection.DeviceInfo, error) {
		ignored = opts.IgnorePaths
		opts.ReportProbe(detection.ProbeResult{Transport: detection.TransportUART, Path: "/dev/ttyUSB1"})
		return nil, detection.ErrNoDevicesFound
	}

	assert.Empty(t, (&Reader{}).Detect([]string{"simple_serial:/dev/ttyACM1"}))

	assert.Equal(t, [][]string{{"/dev/ttyUSB0", "/dev/ttyUSB1"}}, *guarded,
		"connected and blocklisted ports are not guarded, which would open them")
	assert.Contains(t, ignored, "/dev/ttyUSB0", "detection must be told to skip the busy port")
	assert.NotContains(t, ignored, "/dev/ttyUSB1")

	probeStateMu.RLock()
	defer probeStateMu.RUnlock()
	assert.NotContains(t, failedProbePaths, "/dev/ttyUSB0",
		"a busy port is checked again once the other program lets go of it")
	assert.Contains(t, failedProbePaths, "/dev/ttyUSB1")
}

func TestDetect_DefersAPortDetectionPassesOverThenOffersItAgain(t *testing.T) {
	// go-pn532 serves a found reader from its cache for a while and probes
	// nothing. A port plugged in meanwhile is guarded once, which opens it,
	// and must then be left alone rather than opened on every tick. It must
	// also stay out of detection until it is guarded again: once the cache
	// expires it would otherwise be probed with no settings saved and no
	// check for another program holding it.
	resetFailedProbes(t)
	resetDetectSummary(t)
	stubProbeNodeID(t, map[string]string{"/dev/ttyUSB0": "a"})
	guarded := stubGuard(t, []serialport.USBPort{{Path: "/dev/ttyUSB0"}})
	clock := clockwork.NewFakeClock()
	origClock := probeClock
	t.Cleanup(func() { probeClock = origClock })
	probeClock = clock

	orig := detectAll
	t.Cleanup(func() { detectAll = orig })
	cacheHit := true
	var ignored [][]string
	detectAll = func(_ context.Context, opts *detection.Options) ([]detection.DeviceInfo, error) {
		ignored = append(ignored, opts.IgnorePaths)
		if !cacheHit && !slices.Contains(opts.IgnorePaths, "/dev/ttyUSB0") {
			opts.ReportProbe(detection.ProbeResult{Transport: detection.TransportUART, Path: "/dev/ttyUSB0"})
		}
		return nil, detection.ErrNoDevicesFound
	}

	reader := &Reader{}
	assert.Empty(t, reader.Detect(nil))
	assert.Empty(t, reader.Detect(nil))
	assert.Equal(t, [][]string{{"/dev/ttyUSB0"}, {}}, *guarded, "a passed-over port is not opened again next tick")
	assert.NotContains(t, ignored[0], "/dev/ttyUSB0")
	assert.Contains(t, ignored[1], "/dev/ttyUSB0", "an unguarded port must be kept out of detection")

	cacheHit = false
	clock.Advance(unprobedRetry - time.Second)
	assert.Empty(t, reader.Detect(nil))
	assert.Empty(t, (*guarded)[2], "the cache expiring must not get the port probed unguarded")
	assert.Contains(t, ignored[2], "/dev/ttyUSB0")

	clock.Advance(time.Second)
	assert.Empty(t, reader.Detect(nil))
	assert.Equal(t, []string{"/dev/ttyUSB0"}, (*guarded)[3], "the port is guarded again and offered to detection")
	assert.NotContains(t, ignored[3], "/dev/ttyUSB0")

	probeStateMu.RLock()
	defer probeStateMu.RUnlock()
	assert.Contains(t, failedProbePaths, "/dev/ttyUSB0", "this time it was probed, and did not answer")
	assert.Empty(t, unprobedPaths)
}

func TestDetect_OffersAReplacedPortStraightAway(t *testing.T) {
	resetFailedProbes(t)
	resetDetectSummary(t)
	ids := map[string]string{"/dev/ttyUSB0": "a"}
	stubProbeNodeID(t, ids)
	guarded := stubGuard(t, []serialport.USBPort{{Path: "/dev/ttyUSB0"}})

	orig := detectAll
	t.Cleanup(func() { detectAll = orig })
	detectAll = func(context.Context, *detection.Options) ([]detection.DeviceInfo, error) {
		return nil, detection.ErrNoDevicesFound
	}

	reader := &Reader{}
	assert.Empty(t, reader.Detect(nil))
	ids["/dev/ttyUSB0"] = "b"
	assert.Empty(t, reader.Detect(nil))
	assert.Equal(t, [][]string{{"/dev/ttyUSB0"}, {"/dev/ttyUSB0"}}, *guarded,
		"a different device at the same path is not held to the old one's deferral")
}

func TestDetect_NeverProbesNonUSBPorts(t *testing.T) {
	// On macOS, opening a Bluetooth serial port makes the system connect to
	// the paired headset or controller behind it.
	resetFailedProbes(t)
	resetDetectSummary(t)
	stubGuard(t, nil)
	origNonUSB := listNonUSBPorts
	t.Cleanup(func() { listNonUSBPorts = origNonUSB })
	listNonUSBPorts = func() ([]string, error) {
		return []string{"/dev/cu.Headphones", "/dev/tty.Headphones"}, nil
	}

	orig := detectAll
	t.Cleanup(func() { detectAll = orig })
	var ignored []string
	detectAll = func(_ context.Context, opts *detection.Options) ([]detection.DeviceInfo, error) {
		ignored = opts.IgnorePaths
		return nil, detection.ErrNoDevicesFound
	}

	assert.Empty(t, (&Reader{}).Detect(nil))
	assert.Contains(t, ignored, "/dev/cu.Headphones")
	assert.Contains(t, ignored, "/dev/tty.Headphones")
}

func TestDetect_SkipsProbingWhenNonUSBPortsUnknown(t *testing.T) {
	// A port listing that failed cannot say which ports are Bluetooth, and
	// go-pn532's own fallback listing would then probe them.
	resetFailedProbes(t)
	resetDetectSummary(t)
	stubGuard(t, nil)
	origNonUSB := listNonUSBPorts
	t.Cleanup(func() { listNonUSBPorts = origNonUSB })
	listNonUSBPorts = func() ([]string, error) {
		return nil, errors.New("IOKit unavailable")
	}

	orig := detectAll
	t.Cleanup(func() { detectAll = orig })
	called := false
	detectAll = func(context.Context, *detection.Options) ([]detection.DeviceInfo, error) {
		called = true
		return nil, detection.ErrNoDevicesFound
	}

	assert.Empty(t, (&Reader{}).Detect(nil))
	assert.False(t, called, "nothing is probed while the non-USB ports are unknown")
}

func TestDetect_StopsProbingAPortThatNeverAnswers(t *testing.T) {
	// Every probe opens the port, which resets an Arduino-style board, and
	// writes PN532 frames at it. A USB serial device that is not a reader
	// gets two probes per plug, then is left alone until it is plugged in
	// again (seen on a MiSTer: a PL2303 that was probed every 30 s forever).
	resetFailedProbes(t)
	resetDetectSummary(t)
	nodes := map[string]string{"/dev/ttyUSB0": "a"}
	stubProbeNodeID(t, nodes)
	stubGuard(t, []serialport.USBPort{{Path: "/dev/ttyUSB0", VIDPID: "1A86:7523"}})
	clock := clockwork.NewFakeClock()
	origClock := probeClock
	t.Cleanup(func() { probeClock = origClock })
	probeClock = clock
	origUSB := listUSBSerial
	t.Cleanup(func() { listUSBSerial = origUSB })
	listUSBSerial = func() ([]usbserial.PortInfo, error) { return nil, nil }

	orig := detectAll
	t.Cleanup(func() { detectAll = orig })
	var probedAt []time.Duration
	start := clock.Now()
	detectAll = func(_ context.Context, opts *detection.Options) ([]detection.DeviceInfo, error) {
		if !slices.Contains(opts.IgnorePaths, "/dev/ttyUSB0") {
			probedAt = append(probedAt, clock.Since(start))
			opts.ReportProbe(detection.ProbeResult{Transport: detection.TransportUART, Path: "/dev/ttyUSB0"})
		}
		return nil, detection.ErrNoDevicesFound
	}

	reader := &Reader{}
	for range 20 * 60 {
		assert.Empty(t, reader.Detect(nil))
		clock.Advance(time.Second)
	}
	assert.Equal(t, []time.Duration{0, 30 * time.Second}, probedAt,
		"probed once, retried once for a PN532 that was busy, then never again")

	// Plugged in again: a new device node, so it is probed straight away.
	nodes["/dev/ttyUSB0"] = "b"
	probedAt = nil
	start = clock.Now()
	assert.Empty(t, reader.Detect(nil))
	assert.Equal(t, []time.Duration{0}, probedAt, "a replugged device starts again")

	// A reader that closes at the path clears the count too.
	for range 10 * 60 {
		assert.Empty(t, reader.Detect(nil))
		clock.Advance(time.Second)
	}
	ClearFailedProbe("/dev/ttyUSB0")
	probedAt = nil
	start = clock.Now()
	assert.Empty(t, reader.Detect(nil))
	assert.Equal(t, []time.Duration{0}, probedAt, "clearing the path makes it probe-able again")
}

// A driverless CH34x adapter is set up with USB control transfers on every
// probe, which can move its usbfs node's change time. Its plug identity must
// stay the same, or each probe looks like a replug and it is probed every
// 30 s for as long as it is plugged in.
func TestDetect_StopsProbingAUSBSerialAdapterWhoseNodeTimeMoves(t *testing.T) {
	resetFailedProbes(t)
	resetDetectSummary(t)
	stubGuard(t, nil)
	clock := clockwork.NewFakeClock()
	origClock := probeClock
	t.Cleanup(func() { probeClock = origClock })
	probeClock = clock

	// NodeID would change after every probe; the plug identity does not.
	nodeTime := 0
	origNode, origUSBNode := probeNodeID, probeUSBNodeID
	t.Cleanup(func() { probeNodeID, probeUSBNodeID = origNode, origUSBNode })
	probeNodeID = func(string) (string, error) { return fmt.Sprint("ctime-", nodeTime), nil }
	probeUSBNodeID = func(string) (string, error) { return "plug-1", nil }

	origList, origProbe := listUSBSerial, probeUSBSerial
	t.Cleanup(func() { listUSBSerial, probeUSBSerial = origList, origProbe })
	listUSBSerial = func() ([]usbserial.PortInfo, error) {
		return []usbserial.PortInfo{{Path: "usbserial:1-2", VendorID: 0x1A86, ProductID: 0x7523}}, nil
	}
	var probedAt []time.Duration
	start := clock.Now()
	probeUSBSerial = func(context.Context, string) bool {
		probedAt = append(probedAt, clock.Since(start))
		nodeTime++
		return false
	}
	orig := detectAll
	t.Cleanup(func() { detectAll = orig })
	detectAll = func(context.Context, *detection.Options) ([]detection.DeviceInfo, error) {
		return nil, detection.ErrNoDevicesFound
	}

	reader := &Reader{}
	for range 10 * 60 {
		assert.Empty(t, reader.Detect(nil))
		clock.Advance(time.Second)
	}
	assert.Equal(t, []time.Duration{0, 30 * time.Second}, probedAt)
}
