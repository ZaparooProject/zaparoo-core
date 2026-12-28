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

package ble

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/google/uuid"
)

// UUIDDeviceIDs reports whether this platform identifies remote devices by
// an identifier of its own instead of their Bluetooth address. macOS never
// tells apps a device's address: it hands out a UUID that is stable on one
// Mac and different on every other, and that is what Device.Address and
// Find use there.
const UUIDDeviceIDs = runtime.GOOS == "darwin"

// NormalizeDeviceID validates the identifier of a remote device as this
// platform's Find takes it, and returns it in canonical form: an address in
// the upper-case colon form, or, where UUIDDeviceIDs is set, also a device
// UUID in upper-case 8-4-4-4-12 form. Elsewhere it is NormalizeAddress.
// An address is still accepted where UUIDDeviceIDs is set, but Find there
// can never match one and waits for its context to end. Callers accept it
// so they can keep scanning meanwhile and show the UUIDs of the devices
// nearby, one of which is what Find needs.
func NormalizeDeviceID(id string) (string, error) {
	return normalizeDeviceIDFor(id, UUIDDeviceIDs)
}

func normalizeDeviceIDFor(id string, uuids bool) (string, error) {
	if !uuids {
		return NormalizeAddress(id)
	}
	if u, ok := normalizeDeviceUUID(id); ok {
		return u, nil
	}
	if addr, err := NormalizeAddress(id); err == nil {
		return addr, nil
	}
	return "", fmt.Errorf("invalid bluetooth device id %q: want a device UUID or address", id)
}

// normalizeDeviceUUID accepts only the plain 8-4-4-4-12 form, so a typo
// that happens to parse in another form is not taken for an identifier.
func normalizeDeviceUUID(id string) (string, bool) {
	id = strings.TrimSpace(id)
	if len(id) != len("00000000-0000-0000-0000-000000000000") {
		return "", false
	}
	u, err := uuid.Parse(id)
	if err != nil {
		return "", false
	}
	return strings.ToUpper(u.String()), true
}
