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
	"strconv"
	"strings"
)

// deviceHotplugDirs are the directories whose contents change when a device
// a reader driver can use comes or goes: /dev gains or loses serial and
// optical nodes, and each /dev/bus/usb bus directory gains or loses a node
// for every USB device, including the CCID readers and driverless serial
// adapters that have no node of their own.
var deviceHotplugDirs = struct {
	dev    string
	usbBus string
}{dev: "/dev", usbBus: "/dev/bus/usb"}

// deviceHotplugSource returns a token built from the modification times of
// the device directories. Adding or removing a node moves its directory's
// time, so the token changes on every hotplug, while reading it costs a few
// stat calls rather than an enumeration.
func deviceHotplugSource() func() string {
	return func() string {
		return deviceHotplugToken(deviceHotplugDirs.dev, deviceHotplugDirs.usbBus)
	}
}

func deviceHotplugToken(dev, usbBus string) string {
	var b strings.Builder
	appendModTime(&b, dev)
	entries, err := os.ReadDir(usbBus)
	if err == nil {
		for _, entry := range entries {
			b.WriteByte(' ')
			b.WriteString(entry.Name())
			b.WriteByte('=')
			appendModTime(&b, filepath.Join(usbBus, entry.Name()))
		}
	}
	return b.String()
}

func appendModTime(b *strings.Builder, path string) {
	info, err := os.Stat(path)
	if err != nil {
		b.WriteByte('-')
		return
	}
	b.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
}
