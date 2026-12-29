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

package helpers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixtures below are a Linux sysfs tree: its interface directories are
// named like "1-1:1.0", which other systems cannot create, and the lister
// they test only runs on Linux.

// fakeSerialHost builds a /dev and a /sys/class/tty with a USB device behind
// each named port, the way the kernel lays them out.
func fakeSerialHost(t *testing.T, ports map[string][2]string) (dev, sysTTY string) {
	t.Helper()
	root := t.TempDir()
	dev = filepath.Join(root, "dev")
	sysTTY = filepath.Join(root, "sys", "class", "tty")
	require.NoError(t, os.MkdirAll(dev, 0o750))
	require.NoError(t, os.MkdirAll(sysTTY, 0o750))
	i := 0
	for name, ids := range ports {
		i++
		usbDev := filepath.Join(root, "sys", "devices", "usb1", "1-"+strings.Repeat("1", i))
		iface := filepath.Join(usbDev, "1-1:1.0")
		require.NoError(t, os.MkdirAll(iface, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(usbDev, "idVendor"), []byte(ids[0]+"\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(usbDev, "idProduct"), []byte(ids[1]+"\n"), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Join(sysTTY, name), 0o750))
		require.NoError(t, os.Symlink(iface, filepath.Join(sysTTY, name, "device")))
		require.NoError(t, os.WriteFile(filepath.Join(dev, name), nil, 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dev, "null"), nil, 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dev, "ttyUSBdir"), 0o750))
	return dev, sysTTY
}

func TestSerialListerFiltersIgnoredDevicesFromSysfs(t *testing.T) {
	t.Parallel()

	dev, sysTTY := fakeSerialHost(t, map[string][2]string{
		"ttyUSB0": {"1a86", "7523"}, // CH340, kept
		"ttyACM0": {"16d0", "0f38"}, // Sinden Lightgun, ignored
		"ttyACM1": {"16D0", "123D"}, // GB Operator in upper case, ignored
	})
	l := &serialLister{dev: dev, sysTTY: sysTTY}

	devices, err := l.list()
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(dev, "ttyUSB0")}, devices)
}

func TestSerialListerKeepsListUntilDirectoryChanges(t *testing.T) {
	t.Parallel()

	dev, sysTTY := fakeSerialHost(t, map[string][2]string{"ttyUSB0": {"1a86", "7523"}})
	stamp := func(sec int64) {
		require.NoError(t, os.Chtimes(dev, time.Unix(sec, 0), time.Unix(sec, 0)))
	}
	stamp(100)
	l := &serialLister{dev: dev, sysTTY: sysTTY}
	first, err := l.list()
	require.NoError(t, err)
	require.Len(t, first, 1)

	// A node added without the directory's time moving is not seen: the
	// list is served from the cache.
	require.NoError(t, os.WriteFile(filepath.Join(dev, "ttyUSB1"), nil, 0o600))
	stamp(100)
	cached, err := l.list()
	require.NoError(t, err)
	assert.Equal(t, first, cached)

	// The kernel moves the time on every add or remove.
	stamp(200)
	fresh, err := l.list()
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(dev, "ttyUSB0"), filepath.Join(dev, "ttyUSB1")}, fresh)

	// Callers get their own copy.
	fresh[0] = "changed"
	again, err := l.list()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dev, "ttyUSB0"), again[0])
}

// A device with two serial ports has one vendor and product ID for both, so the
// interface name is the only thing that tells them apart.
func TestUSBInterfaceNameTellsPortsOfOneDeviceApart(t *testing.T) {
	t.Parallel()

	sysTTY := filepath.Join(t.TempDir(), "sys", "class", "tty")
	for name, iface := range map[string]string{
		"ttyACM0": DisplayPortInterface + "\n",
		"ttyACM1": DisplayReaderPortInterface + "\n",
		"ttyACM2": "",
	} {
		device := filepath.Join(sysTTY, name, "device")
		require.NoError(t, os.MkdirAll(device, 0o750))
		if iface != "" {
			require.NoError(t, os.WriteFile(filepath.Join(device, "interface"), []byte(iface), 0o600))
		}
	}

	assert.Equal(t, DisplayPortInterface, usbInterfaceName(sysTTY, "/dev/ttyACM0"))
	assert.Equal(t, DisplayReaderPortInterface, usbInterfaceName(sysTTY, "/dev/ttyACM1"))
	assert.Empty(t, usbInterfaceName(sysTTY, "/dev/ttyACM2"), "a device need not name its interfaces")
	assert.Empty(t, usbInterfaceName(sysTTY, "/dev/ttyACM9"))
}
