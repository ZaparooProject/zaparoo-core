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

package serialport

import (
	"strings"

	"go.bug.st/serial/enumerator"
)

// nonUSBPortPaths returns both device nodes of every port that is not on USB.
// On macOS those are Bluetooth serial ports and the debug console; opening a
// Bluetooth one makes macOS connect to the paired device behind it.
func nonUSBPortPaths(details []*enumerator.PortDetails) []string {
	var paths []string
	for _, d := range details {
		if d == nil || d.IsUSB {
			continue
		}
		paths = append(paths, d.Name)
		if rest, ok := strings.CutPrefix(d.Name, "/dev/cu."); ok {
			paths = append(paths, "/dev/tty."+rest)
		} else if rest, ok := strings.CutPrefix(d.Name, "/dev/tty."); ok {
			paths = append(paths, "/dev/cu."+rest)
		}
	}
	return paths
}
