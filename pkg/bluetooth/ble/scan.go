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
	"errors"
	"slices"
	"strings"
)

const (
	// scanBuffer is how many scan results a consumer may leave unread
	// before the oldest are dropped.
	scanBuffer = 64

	// notifyBuffer is how many notifications a subscriber may leave unread.
	// On Linux a full buffer blocks bluetoothd's signal delivery to us.
	notifyBuffer = 64
)

var errDisconnected = errors.New("bluetooth: device disconnected")

// advertisesAny reports whether have contains one of want; an empty want
// accepts everything.
func advertisesAny(have, want []string) bool {
	if len(want) == 0 {
		return true
	}
	for _, w := range want {
		if slices.ContainsFunc(have, func(h string) bool { return strings.EqualFold(h, w) }) {
			return true
		}
	}
	return false
}

// mergeScanResult folds a new sighting into what is known and reports
// whether anything but the signal strength changed. A sighting without a
// signal reading keeps the last one. The caller reports a device's first
// sighting whatever this returns: it may carry nothing at all.
func mergeScanResult(known, update *ScanResult) bool {
	changed := false
	if update.HasRSSI {
		changed = !known.HasRSSI
		known.RSSI, known.HasRSSI = update.RSSI, true
	}
	if update.Name != "" && update.Name != known.Name {
		known.Name = update.Name
		changed = true
	}
	for _, uuid := range update.ServiceUUIDs {
		if !slices.Contains(known.ServiceUUIDs, uuid) {
			known.ServiceUUIDs = append(known.ServiceUUIDs, uuid)
			changed = true
		}
	}
	// Presence is checked as well as the bytes: an entry with an empty
	// payload is still news the first time.
	for id, data := range update.ManufacturerData {
		if known.ManufacturerData == nil {
			known.ManufacturerData = make(map[uint16][]byte)
		}
		if old, ok := known.ManufacturerData[id]; !ok || !slices.Equal(old, data) {
			known.ManufacturerData[id] = data
			changed = true
		}
	}
	for uuid, data := range update.ServiceData {
		if known.ServiceData == nil {
			known.ServiceData = make(map[string][]byte)
		}
		if old, ok := known.ServiceData[uuid]; !ok || !slices.Equal(old, data) {
			known.ServiceData[uuid] = data
			changed = true
		}
	}
	return changed
}

// emitScanResult delivers a copy of r, making room by dropping the oldest
// undelivered result when the consumer is behind: a newer sighting is worth
// more.
func emitScanResult(out chan ScanResult, r *ScanResult) {
	snapshot := r.clone()
	for {
		select {
		case out <- snapshot:
			return
		default:
		}
		select {
		case <-out:
		default:
		}
	}
}

// clone returns a deep copy, so the consumer and the scan never share maps
// or slices.
func (r *ScanResult) clone() ScanResult {
	out := *r
	out.ServiceUUIDs = slices.Clone(r.ServiceUUIDs)
	out.ManufacturerData = make(map[uint16][]byte, len(r.ManufacturerData))
	for id, data := range r.ManufacturerData {
		out.ManufacturerData[id] = slices.Clone(data)
	}
	out.ServiceData = make(map[string][]byte, len(r.ServiceData))
	for uuid, data := range r.ServiceData {
		out.ServiceData[uuid] = slices.Clone(data)
	}
	return out
}
