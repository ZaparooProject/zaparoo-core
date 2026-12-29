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

package helpers

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"go.bug.st/serial"
	"go.bug.st/serial/enumerator"
)

type serialDevice struct {
	Vid string
	Pid string
}

var ignoreDevices = []serialDevice{
	// Sinden Lightgun
	{Vid: "16c0", Pid: "0f38"},
	{Vid: "16c0", Pid: "0f39"},
	{Vid: "16c0", Pid: "0f01"},
	{Vid: "16c0", Pid: "0f02"},
	{Vid: "16d0", Pid: "0f38"},
	{Vid: "16d0", Pid: "0f39"},
	{Vid: "16d0", Pid: "0f01"},
	{Vid: "16d0", Pid: "0f02"},
	{Vid: "16d0", Pid: "1094"},
	{Vid: "16d0", Pid: "1095"},
	{Vid: "16d0", Pid: "1096"},
	{Vid: "16d0", Pid: "1097"},
	{Vid: "16d0", Pid: "1098"},
	{Vid: "16d0", Pid: "1099"},
	{Vid: "16d0", Pid: "109a"},
	{Vid: "16d0", Pid: "109b"},
	{Vid: "16d0", Pid: "109c"},
	{Vid: "16d0", Pid: "109d"},
	// Epilogue Operator
	{Vid: "16d0", Pid: "123d"}, // GB Operator
	{Vid: "16d0", Pid: "123e"}, // SN Operator
	{Vid: "16d0", Pid: "134d"}, // 64 Operator
	// Greaseweazle floppy controller
	{Vid: "1209", Pid: "4d69"},
}

// serialSysTTYDir is where sysfs describes each tty, including the USB
// device behind a USB serial port.
const serialSysTTYDir = "/sys/class/tty"

// ignoreSerialDevice reports whether the serial port at path should be left
// out of the list: it no longer exists, or its USB device is on the ignore
// list. The IDs come from sysfs, which holds the same vendor and product IDs
// udev reports, without starting a udevadm process per port on every
// auto-detect pass, and on systems such as MiSTer that have no udevadm.
func ignoreSerialDevice(path string) bool {
	return ignoreSerialDeviceIn(serialSysTTYDir, path)
}

func ignoreSerialDeviceIn(sysTTY, path string) bool {
	if _, err := os.Stat(path); err != nil { //nolint:gosec // G703: device path from OS
		return true
	}
	vid, pid := usbSerialIDs(filepath.Join(sysTTY, filepath.Base(path), "device"))
	if vid == "" || pid == "" {
		return false
	}
	return ignoredSerialIDs(vid, pid)
}

// usbSerialIDs reads the vendor and product ID of the USB device a tty
// belongs to. The tty's device link points at a USB interface, or at a port
// below one, so the IDs are a level or two further up.
func usbSerialIDs(sysDevice string) (vid, pid string) {
	dir, err := filepath.EvalSymlinks(sysDevice)
	if err != nil {
		return "", ""
	}
	for range 4 {
		vidRaw, vidErr := os.ReadFile(filepath.Join(dir, "idVendor"))  //nolint:gosec // sysfs path
		pidRaw, pidErr := os.ReadFile(filepath.Join(dir, "idProduct")) //nolint:gosec // sysfs path
		if vidErr == nil && pidErr == nil {
			return strings.TrimSpace(string(vidRaw)), strings.TrimSpace(string(pidRaw))
		}
		dir = filepath.Dir(dir)
	}
	return "", ""
}

// SerialDeviceVIDPID returns the USB vendor and product IDs of a serial port,
// lowercased.
//
// ok is false when they cannot be determined, which is the case for a port that
// is not on USB and on every system but Linux. A caller deciding whether to
// probe a port should treat that as "cannot rule out" rather than as a mismatch.
func SerialDeviceVIDPID(path string) (vid, pid string, ok bool) {
	vid, pid = usbSerialIDs(filepath.Join(serialSysTTYDir, filepath.Base(path), "device"))
	return strings.ToLower(vid), strings.ToLower(pid), vid != "" && pid != ""
}

// Interface names of the Zaparoo display accessory, which is one USB device with
// two serial ports: its own protocol, and a bridge to an NFC reader wired to the
// same board. The firmware sets them; see usb_ports.c in zaparoo-display-firmware.
const (
	DisplayPortInterface       = "Zaparoo Display"
	DisplayReaderPortInterface = "Zaparoo Reader Port"
)

// SerialDeviceInterface returns the name a USB device gives the interface
// behind a serial port, or an empty string when it has none or it cannot be
// read. A device with several serial ports has one vendor and product ID for all
// of them, so this name is what tells them apart.
func SerialDeviceInterface(path string) string {
	return usbInterfaceName(serialSysTTYDir, path)
}

func usbInterfaceName(sysTTY, path string) string {
	name, err := os.ReadFile(filepath.Join( //nolint:gosec // sysfs path
		sysTTY, filepath.Base(path), "device", "interface"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(name))
}

// serialLister lists the USB serial ports in a device directory. Reader
// auto-detection asks on every pass, so the answer is kept until the
// directory changes, which it does whenever a node is added or removed.
type serialLister struct {
	modTime time.Time
	dev     string
	sysTTY  string
	devices []string
	mu      syncutil.Mutex
	listed  bool
}

var linuxSerialLister = &serialLister{dev: "/dev", sysTTY: serialSysTTYDir}

func getLinuxList() ([]string, error) {
	return linuxSerialLister.list()
}

func (l *serialLister) list() ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	info, err := os.Stat(l.dev)
	if os.IsNotExist(err) {
		l.listed = false
		return []string{}, nil
	}
	if err != nil {
		l.listed = false
		return nil, fmt.Errorf("failed to stat %s: %w", l.dev, err)
	}
	if l.listed && info.ModTime().Equal(l.modTime) {
		return slices.Clone(l.devices), nil
	}

	// ReadDir, unlike Readdir, does not lstat every entry of /dev.
	entries, err := os.ReadDir(l.dev)
	if err != nil {
		l.listed = false
		return nil, fmt.Errorf("failed to read %s directory: %w", l.dev, err)
	}

	devices := make([]string, 0, 4)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			continue
		}
		if !strings.HasPrefix(name, "ttyUSB") && !strings.HasPrefix(name, "ttyACM") {
			continue
		}
		path := filepath.Join(l.dev, name)
		if ignoreSerialDeviceIn(l.sysTTY, path) {
			continue
		}
		devices = append(devices, path)
	}

	l.devices, l.modTime, l.listed = devices, info.ModTime(), true
	return slices.Clone(devices), nil
}

// ignoredSerialIDs reports whether a USB vendor and product ID pair is on the
// ignore list.
func ignoredSerialIDs(vid, pid string) bool {
	vid = strings.ToLower(vid)
	pid = strings.ToLower(pid)
	for _, v := range ignoreDevices {
		if vid == v.Vid && pid == v.Pid {
			return true
		}
	}
	return false
}

// filterDarwinPorts keeps the USB serial ports a reader can be on. macOS names
// them after the driver (usbserial, usbmodem, SLAB_USBtoUART, wchusbserial and
// others), so the USB flag decides rather than the name, which also drops the
// Bluetooth and debug console ports. The enumerator reports the /dev/cu.*
// callout node; the matching /dev/tty.* node is returned because that is the
// path Core has always used for these ports.
func filterDarwinPorts(details []*enumerator.PortDetails) []string {
	devices := make([]string, 0, len(details))
	for _, d := range details {
		if d == nil || !d.IsUSB {
			continue
		}
		if ignoredSerialIDs(d.VID, d.PID) {
			continue
		}
		name := d.Name
		if rest, ok := strings.CutPrefix(name, "/dev/cu."); ok {
			name = "/dev/tty." + rest
		}
		if !strings.HasPrefix(name, "/dev/tty.") {
			continue
		}
		devices = append(devices, name)
	}
	return devices
}

func GetSerialDeviceList() ([]string, error) {
	switch runtime.GOOS {
	case "linux":
		return getLinuxList()
	case "darwin":
		details, err := enumerator.GetDetailedPortsList()
		if err != nil {
			return nil, fmt.Errorf("failed to get serial ports list on darwin: %w", err)
		}
		return filterDarwinPorts(details), nil
	case "windows":
		devices := make([]string, 0)
		ports, err := serial.GetPortsList()
		if err != nil {
			return nil, fmt.Errorf("failed to get serial ports list on windows: %w", err)
		}

		for _, v := range ports {
			if !strings.HasPrefix(v, "COM") {
				continue
			}

			devices = append(devices, v)
		}

		return devices, nil
	default:
		ports, err := serial.GetPortsList()
		if err != nil {
			return nil, fmt.Errorf("failed to get serial ports list: %w", err)
		}
		return ports, nil
	}
}

// IsUSBCDCDeviceName reports whether a serial device path looks like a USB
// CDC-ACM node for the current platform.
//
// Split out from the listing function so the naming rules can be tested without
// the host actually having such a device attached.
func IsUSBCDCDeviceName(goos, path string) bool {
	name := filepath.Base(path)
	switch goos {
	case "linux":
		return strings.HasPrefix(name, "ttyACM")
	case "darwin":
		// Native-USB devices appear as tty.usbmodem; tty.usbserial is a
		// USB-to-UART bridge and never a CDC-ACM device.
		return strings.HasPrefix(name, "tty.usbmodem")
	case "windows":
		// Windows exposes every serial port as COMn with no way to tell a
		// CDC-ACM device from a bridge, so the caller's handshake has to.
		return strings.HasPrefix(name, "COM")
	default:
		return true
	}
}

// GetUSBCDCDeviceList returns the ports from GetSerialDeviceList that are USB
// CDC-ACM interfaces, which is how a microcontroller with a native USB
// peripheral such as the ESP32-S3 enumerates. The narrower list keeps a driver's
// probes away from bridge-attached hardware it could never be.
func GetUSBCDCDeviceList() ([]string, error) {
	paths, err := GetSerialDeviceList()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(paths, func(path string) bool {
		return !IsUSBCDCDeviceName(runtime.GOOS, path)
	}), nil
}
