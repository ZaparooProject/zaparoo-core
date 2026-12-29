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
package usbhost

import (
	"encoding/binary"
	"errors"
	"os"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func device(node string, vendor, product uint16) Device {
	raw := make([]byte, 18)
	raw[0], raw[1] = 18, 1
	binary.LittleEndian.PutUint16(raw[8:], vendor)
	binary.LittleEndian.PutUint16(raw[10:], product)
	return Device{Node: node, Descriptors: raw, Manufacturer: "QinHeng", Product: "USB Serial"}
}

func names(t *testing.T, bus *Bus) []string {
	t.Helper()
	entries, err := afero.ReadDir(bus.FS(), sysfsUSBDevices)
	require.NoError(t, err)
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out
}

func read(t *testing.T, bus *Bus, name, file string) string {
	t.Helper()
	data, err := afero.ReadFile(bus.FS(), sysfsUSBDevices+"/"+name+"/"+file)
	require.NoError(t, err)
	return string(data)
}

func TestSetDevicesListsThemAsSysfs(t *testing.T) {
	t.Parallel()
	bus := New(nil)
	assert.Empty(t, names(t, bus), "an empty tree lists nothing rather than failing")

	require.NoError(t, bus.SetDevices([]Device{device("/dev/bus/usb/001/014", 0x1a86, 0x7523)}))
	listed := names(t, bus)
	require.Len(t, listed, 1)
	assert.Regexp(t, `^0-[0-9]{1,3}$`, listed[0])
	assert.Equal(t, "1", read(t, bus, listed[0], "busnum"))
	assert.Equal(t, "14", read(t, bus, listed[0], "devnum"))
	assert.Equal(t, "USB Serial", read(t, bus, listed[0], "product"))
}

// A reader's identity comes from its port name, which must not change when it
// is plugged in again and gets a new node.
func TestDeviceKeepsItsNameAcrossPlugs(t *testing.T) {
	t.Parallel()
	bus := New(nil)
	require.NoError(t, bus.SetDevices([]Device{device("/dev/bus/usb/001/002", 0x1a86, 0x7523)}))
	first := names(t, bus)
	firstPlug, err := bus.PlugID("/dev/bus/usb/001/002")
	require.NoError(t, err)

	require.NoError(t, bus.SetDevices(nil))
	_, err = bus.PlugID("/dev/bus/usb/001/002")
	require.ErrorIs(t, err, ErrGone)

	require.NoError(t, bus.SetDevices([]Device{device("/dev/bus/usb/001/003", 0x1a86, 0x7523)}))
	assert.Equal(t, first, names(t, bus))

	require.NoError(t, bus.SetDevices([]Device{device("/dev/bus/usb/001/002", 0x1a86, 0x7523)}))
	again, err := bus.PlugID("/dev/bus/usb/001/002")
	require.NoError(t, err)
	assert.NotEqual(t, firstPlug, again, "a node the kernel reuses is a new plug")
}

func TestTwoOfTheSameDevice(t *testing.T) {
	t.Parallel()
	bus := New(nil)
	second := device("/dev/bus/usb/001/005", 0x1a86, 0x7523)
	require.NoError(t, bus.SetDevices([]Device{second}))
	kept := names(t, bus)[0]

	require.NoError(t, bus.SetDevices([]Device{device("/dev/bus/usb/001/002", 0x1a86, 0x7523), second}))
	assert.Len(t, names(t, bus), 2)
	assert.Equal(t, "5", read(t, bus, kept, "devnum"), "the one already plugged in keeps its name")
}

func TestSetDevicesRefusesBadReports(t *testing.T) {
	t.Parallel()
	good := device("/dev/bus/usb/001/002", 1, 2)
	bus := New(nil)
	require.NoError(t, bus.SetDevices([]Device{good}))
	token := bus.Token()

	short := good
	short.Descriptors = short.Descriptors[:10]
	for _, bad := range [][]Device{
		{device("/dev/bus/usb/1/2", 1, 2)},
		{device("/dev/bus/usb/001/../../../etc", 1, 2)},
		{device("/etc/passwd", 1, 2)},
		{device("", 1, 2)},
		{short},
		make([]Device, maxDevices+1),
	} {
		require.Error(t, bus.SetDevices(bad))
	}
	assert.Equal(t, token, bus.Token(), "a refused report changes nothing")
	assert.Len(t, names(t, bus), 1)
}

func TestOpen(t *testing.T) {
	t.Parallel()
	file, err := os.CreateTemp(t.TempDir(), "node")
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	var refuse error
	bus := New(func(string) (*os.File, error) { return file, refuse })

	_, err = bus.Open("/dev/bus/usb/001/002")
	require.ErrorIs(t, err, ErrGone, "the host is not asked for a device it never listed")

	require.NoError(t, bus.SetDevices([]Device{device("/dev/bus/usb/001/002", 1, 2)}))
	got, err := bus.Open("/dev/bus/usb/001/002")
	require.NoError(t, err)
	assert.Same(t, file, got)

	refuse = errors.New("no permission")
	_, err = bus.Open("/dev/bus/usb/001/002")
	require.ErrorIs(t, err, ErrRefused)
	require.ErrorIs(t, err, refuse)
}

//nolint:paralleltest // the attached Bus is process-wide
func TestAttach(t *testing.T) {
	first, second := New(nil), New(nil)
	detachFirst := Attach(first)
	assert.Same(t, first, Current())
	detachSecond := Attach(second)
	detachFirst()
	assert.Same(t, second, Current(), "an earlier Bus does not detach a later one")
	detachSecond()
	assert.Nil(t, Current())
}
