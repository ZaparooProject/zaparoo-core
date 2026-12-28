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
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMergeScanResultKeepsRSSIWithoutAReading(t *testing.T) {
	t.Parallel()
	known := &ScanResult{Address: cbTestID}
	assert.True(t, mergeScanResult(known, &ScanResult{RSSI: -60, HasRSSI: true}), "a first reading is news")
	assert.False(t, mergeScanResult(known, &ScanResult{}), "a sighting with no reading is not")
	assert.Equal(t, int16(-60), known.RSSI)
	assert.True(t, known.HasRSSI)

	bare := &ScanResult{Address: cbTestID}
	mergeScanResult(bare, &ScanResult{Name: "Zap"})
	assert.False(t, bare.HasRSSI, "no reading is not reported as 0 dBm")
}

func TestMergeScanResultRecordsEmptyPayloads(t *testing.T) {
	t.Parallel()
	known := &ScanResult{Address: cbTestID}
	update := &ScanResult{
		ManufacturerData: map[uint16][]byte{0x1234: {}},
		ServiceData:      map[string][]byte{cbTestBattS: {}},
	}
	assert.True(t, mergeScanResult(known, update))
	assert.Contains(t, known.ManufacturerData, uint16(0x1234))
	assert.Contains(t, known.ServiceData, cbTestBattS)
	assert.False(t, mergeScanResult(known, update), "an identical repeat is not news")
}
