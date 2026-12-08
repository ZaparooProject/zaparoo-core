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
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.bug.st/serial/enumerator"
)

func TestIgnoreSerialDevice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		path     string
		expected bool
	}{
		{
			name:     "invalid path without /dev/ prefix",
			path:     "/home/user/device",
			expected: true, // Returns true for invalid paths (should ignore)
		},
		{
			name:     "empty path",
			path:     "",
			expected: true,
		},
		{
			name:     "relative path",
			path:     "../device",
			expected: true, // Returns true for invalid paths (should ignore)
		},
		{
			name:     "valid /dev/ path but non-existent file",
			path:     "/dev/nonexistent",
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result := ignoreSerialDevice(tt.path)
			assert.Equal(t, tt.expected, result)
		})
	}

	// Test with temporary file (works on all platforms)
	t.Run("temporary device file handling", func(t *testing.T) {
		t.Parallel()

		// Create a temporary device file to pass the file existence check
		tmpDir := t.TempDir()
		devicePath := filepath.Join(tmpDir, "ttyUSB0")
		file, err := os.Create(devicePath) //nolint:gosec // Test file creation is safe
		if err != nil {
			t.Fatalf("Failed to create test device file: %v", err)
		}
		_ = file.Close()

		// This should return false since the path doesn't start with /dev/
		// but the temporary file exists
		result := ignoreSerialDevice(devicePath)
		assert.False(t, result, "Non-/dev/ path should return false even if file exists")

		// Test with a /dev/ prefixed path that doesn't exist
		nonExistentDevPath := "/dev/test_nonexistent_device"
		result = ignoreSerialDevice(nonExistentDevPath)
		assert.True(t, result, "Non-existent /dev/ path should return true")
	})
}

func TestGetSerialDeviceList(t *testing.T) {
	t.Parallel()

	// Test that the function executes without error
	// We can't test specific device paths as they depend on hardware
	devices, err := GetSerialDeviceList()

	// Should not return an error on any platform
	require.NoError(t, err)

	// Result should be a slice (can be empty)
	assert.NotNil(t, devices)

	// All returned devices should be valid non-empty paths
	for _, device := range devices {
		assert.NotEmpty(t, device, "Device path should not be empty")
	}
}

func TestSerialDevicePathValidation(t *testing.T) {
	t.Parallel()

	// Test expected path patterns for different platforms
	// This doesn't depend on runtime OS, just validates the patterns
	testCases := []struct {
		name       string
		platform   string
		validPaths []string
	}{
		{
			name:     "linux_device_paths",
			platform: "linux",
			validPaths: []string{
				"/dev/ttyUSB0",
				"/dev/ttyUSB1",
				"/dev/ttyACM0",
				"/dev/ttyACM1",
			},
		},
		{
			name:     "darwin_device_paths",
			platform: "darwin",
			validPaths: []string{
				"/dev/tty.usbserial-1410",
				"/dev/tty.usbserial-A5027H18",
			},
		},
		{
			name:     "windows_device_paths",
			platform: "windows",
			validPaths: []string{
				"COM1",
				"COM2",
				"COM10",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Just validate the path format without OS-specific checks
			for _, path := range tc.validPaths {
				assert.NotEmpty(t, path)
				switch tc.platform {
				case "linux", "darwin":
					assert.True(t, strings.HasPrefix(path, "/dev/"),
						"Unix device path should start with /dev/: %s", path)
				case "windows":
					assert.True(t, strings.HasPrefix(path, "COM"),
						"Windows device path should start with COM: %s", path)
				}
			}
		})
	}
}

func TestSerialDeviceIgnoreList(t *testing.T) {
	t.Parallel()

	assert.Len(t, ignoreDevices, 22, "ignore list should contain expected number of devices")

	expectedDevices := []serialDevice{
		{Vid: "16c0", Pid: "0f38"}, // Sinden Lightgun
		{Vid: "16d0", Pid: "1094"}, // Sinden Lightgun
		{Vid: "16d0", Pid: "123d"}, // GB Operator
		{Vid: "16d0", Pid: "123e"}, // SN Operator
		{Vid: "16d0", Pid: "134d"}, // 64 Operator
		{Vid: "1209", Pid: "4d69"}, // Greaseweazle
	}
	for _, device := range expectedDevices {
		assert.Contains(t, ignoreDevices, device)
	}

	for _, device := range ignoreDevices {
		assert.NotEmpty(t, device.Vid, "VID should not be empty")
		assert.NotEmpty(t, device.Pid, "PID should not be empty")
	}
}

func TestFilterDarwinPorts(t *testing.T) {
	t.Parallel()

	ports := []*enumerator.PortDetails{
		{Name: "/dev/cu.usbserial-1410", IsUSB: true, VID: "0403", PID: "6001"},
		{Name: "/dev/cu.usbmodem14201", IsUSB: true, VID: "2E8A", PID: "000A"},
		{Name: "/dev/cu.SLAB_USBtoUART", IsUSB: true, VID: "10C4", PID: "EA60"},
		{Name: "/dev/cu.wchusbserial1420", IsUSB: true, VID: "1A86", PID: "7523"},
		{Name: "/dev/cu.Bluetooth-Incoming-Port"},
		{Name: "/dev/cu.debug-console"},
		// Sinden Lightgun, on the ignore list.
		{Name: "/dev/cu.usbmodem1", IsUSB: true, VID: "16C0", PID: "0F38"},
		nil,
	}

	assert.Equal(t, []string{
		"/dev/tty.usbserial-1410",
		"/dev/tty.usbmodem14201",
		"/dev/tty.SLAB_USBtoUART",
		"/dev/tty.wchusbserial1420",
	}, filterDarwinPorts(ports))
}

// fakeSerialHost builds a /dev and a /sys/class/tty with a USB device behind
// each named port, the way the kernel lays them out.
func fakeSerialHost(t *testing.T, ports map[string][2]string) (dev, sysTTY string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		// sysfs interface folders are named like "1-1:1.0", which Windows
		// cannot create; the lister only runs on Linux.
		t.Skip("fake sysfs tree needs Linux path names")
	}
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

func TestSerialListerMissingDirectory(t *testing.T) {
	t.Parallel()

	l := &serialLister{dev: filepath.Join(t.TempDir(), "missing"), sysTTY: t.TempDir()}
	devices, err := l.list()
	require.NoError(t, err)
	assert.Empty(t, devices)
}
