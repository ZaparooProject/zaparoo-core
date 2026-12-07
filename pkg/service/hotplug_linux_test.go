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


package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeviceHotplugToken_ChangesWhenANodeComesOrGoes(t *testing.T) {
	t.Parallel()

	dev := t.TempDir()
	usbBus := filepath.Join(dev, "bus", "usb")
	bus1 := filepath.Join(usbBus, "001")
	require.NoError(t, os.MkdirAll(bus1, 0o750))
	// Fixed times, so the test does not depend on the filesystem's
	// timestamp resolution.
	stamp := func(path string, sec int64) {
		require.NoError(t, os.Chtimes(path, time.Unix(sec, 0), time.Unix(sec, 0)))
	}
	stamp(dev, 100)
	stamp(bus1, 100)

	first := deviceHotplugToken(dev, usbBus)
	assert.Equal(t, first, deviceHotplugToken(dev, usbBus), "nothing changed, same token")

	stamp(bus1, 200)
	afterUSB := deviceHotplugToken(dev, usbBus)
	assert.NotEqual(t, first, afterUSB, "a USB device node added or removed changes the token")

	stamp(dev, 300)
	assert.NotEqual(t, afterUSB, deviceHotplugToken(dev, usbBus), "a /dev node added or removed changes it")

	bus2 := filepath.Join(usbBus, "002")
	require.NoError(t, os.Mkdir(bus2, 0o750))
	stamp(usbBus, 100)
	stamp(dev, 300)
	assert.Contains(t, deviceHotplugToken(dev, usbBus), "002=", "a new bus is watched too")
}

func TestDeviceHotplugToken_MissingDirectories(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "missing")
	assert.Equal(t, "-", deviceHotplugToken(missing, filepath.Join(missing, "usb")))
}
