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
package android

import (
	"go/build"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbhost"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsUSBReader(t *testing.T) {
	t.Parallel()
	assert.True(t, IsUSBReader(0x1a86, 0x7523, []byte{0xFF}), "CH340")
	assert.True(t, IsUSBReader(0x072F, 0x2200, []byte{0x0B}), "ACR122U")
	assert.False(t, IsUSBReader(0x045E, 0x028E, []byte{0xFF, 0x03}), "gamepad")
	assert.False(t, IsUSBReader(0x0781, 0x5583, []byte{0x08}), "USB drive")
}

// The USB drivers have a stub for systems without usbfs. Building it for
// Android compiles, and then finds no reader ever.
func TestAndroidBuildsTheUSBDrivers(t *testing.T) {
	t.Parallel()
	target := build.Default
	target.GOOS = "android"
	target.CgoEnabled = true
	for _, dir := range []string{"../../readers/shared/usbserial", "../../readers/ccid"} {
		match, err := target.MatchFile(dir, "usbfs_linux.go")
		require.NoError(t, err)
		assert.True(t, match, dir)
	}
	match, err := target.MatchFile("../../readers/ccid", "backends_android.go")
	require.NoError(t, err)
	assert.True(t, match)
}

//nolint:paralleltest // the attached Bus is process-wide
func TestUSBReaders(t *testing.T) {
	without, err := New(platforms.Settings{}, nil)
	require.NoError(t, err)
	assert.Empty(t, without.SupportedReaders(&config.Instance{}))
	require.Error(t, without.SetUSBDevices(nil))
	assert.Empty(t, without.ReaderHotplugToken())

	platform, err := New(platforms.Settings{}, &fakeHost{})
	require.NoError(t, err)
	ids := make([]string, 0, 2)
	for _, reader := range platform.SupportedReaders(&config.Instance{}) {
		ids = append(ids, reader.Metadata().ID)
	}
	assert.Equal(t, []string{"pn532", "ccid"}, ids)

	assert.Nil(t, usbhost.Current())
	require.NoError(t, platform.StartPre(nil))
	assert.NotNil(t, usbhost.Current())

	before := platform.ReaderHotplugToken()
	descriptors := make([]byte, 18)
	require.NoError(t, platform.SetUSBDevices([]USBDevice{{Node: "/dev/bus/usb/001/002", Descriptors: descriptors}}))
	assert.NotEqual(t, before, platform.ReaderHotplugToken(), "auto-detect looks again straight away")
	require.Error(t, platform.SetUSBDevices([]USBDevice{{Node: "nonsense", Descriptors: descriptors}}))

	require.NoError(t, platform.Stop())
	assert.Nil(t, usbhost.Current())
}
