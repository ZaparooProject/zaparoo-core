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
package ccid

import (
	"context"
	"encoding/hex"
	"os"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbhost"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Where a host application offers the USB devices, readers come from it and
// from nothing else.
//
//nolint:paralleltest // the attached Bus is process-wide
func TestPlatformBackends_HostUSB(t *testing.T) {
	var opened []string
	bus := usbhost.New(func(node string) (*os.File, error) {
		opened = append(opened, node)
		// Not a USB device, so claiming its interface fails.
		return os.CreateTemp(t.TempDir(), "node")
	})
	t.Cleanup(usbhost.Attach(bus))

	backends := platformBackends()
	require.Len(t, backends, 1)
	infos, err := backends[0].List(context.Background())
	require.NoError(t, err)
	assert.Empty(t, infos)

	descriptors, err := hex.DecodeString(descACR122U)
	require.NoError(t, err)
	const node = "/dev/bus/usb/001/009"
	require.NoError(t, bus.SetDevices([]usbhost.Device{{
		Node: node, Manufacturer: "ACS", Product: "ACR122U", Descriptors: descriptors,
	}}))
	infos, err = backends[0].List(context.Background())
	require.NoError(t, err)
	require.Len(t, infos, 1)
	assert.Equal(t, "ACS ACR122U", infos[0].Name)
	assert.True(t, infos[0].Known)
	assert.Empty(t, infos[0].Unusable)

	_, err = backends[0].Open(context.Background(), &infos[0])
	require.ErrorContains(t, err, "claim USB interface")
	assert.Equal(t, []string{node}, opened)

	usb, ok := backends[0].(*usbBackend)
	require.True(t, ok)
	before := usb.pinned()
	require.NoError(t, bus.SetDevices(nil))
	infos, err = before.List(context.Background())
	require.NoError(t, err)
	require.Len(t, infos, 1, "one operation sees one set of devices")
	_, err = backends[0].Open(context.Background(), &infos[0])
	require.ErrorIs(t, err, errReaderGone)
}
