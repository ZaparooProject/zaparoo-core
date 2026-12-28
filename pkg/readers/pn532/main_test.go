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

package pn532

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/serialport"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbserial"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	// Tests must not open the host's serial ports or read its process list.
	guardProbes = func([]string) *serialport.ProbeGuard { return &serialport.ProbeGuard{} }
	listProbePorts = func() []serialport.USBPort { return nil }
	listNonUSBPorts = func() ([]string, error) { return nil, nil }
	listDisplayPorts = func() []string { return nil }
	listUSBSerial = func() ([]usbserial.PortInfo, error) { return nil, nil }
	goleak.VerifyTestMain(m)
}
