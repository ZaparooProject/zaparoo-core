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
	"runtime"
	"testing"
)

// BenchmarkGetSerialDeviceList measures one listing of the host's serial
// ports, which reader auto-detection asks for on every pass. It only reads
// the device directory and sysfs; no port is opened.
func BenchmarkGetSerialDeviceList(b *testing.B) {
	if runtime.GOOS != "linux" {
		b.Skip("lists /dev")
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := GetSerialDeviceList(); err != nil {
			b.Fatal(err)
		}
	}
}
