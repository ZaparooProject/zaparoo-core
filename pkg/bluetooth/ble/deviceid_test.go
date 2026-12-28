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
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const deviceIDTestUUID = "6F1C2A3B-4D5E-4F60-8A7B-9C0D1E2F3A4B"

func TestUUIDDeviceIDsOnlyOnMac(t *testing.T) {
	t.Parallel()
	assert.Equal(t, runtime.GOOS == "darwin", UUIDDeviceIDs)
}

func TestNormalizeDeviceIDWithUUIDs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   string
		want string
	}{
		{in: deviceIDTestUUID, want: deviceIDTestUUID},
		{in: " 6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b ", want: deviceIDTestUUID},
		{in: "aa:bb:cc:dd:ee:ff", want: "AA:BB:CC:DD:EE:FF"},
		{in: "AA-BB-CC-DD-EE-FF", want: "AA:BB:CC:DD:EE:FF"},
	}
	for _, tt := range tests {
		got, err := normalizeDeviceIDFor(tt.in, true)
		require.NoError(t, err, tt.in)
		assert.Equal(t, tt.want, got, tt.in)
	}
	for _, bad := range []string{
		"",
		"not-a-device",
		"6f1c2a3b4d5e4f608a7b9c0d1e2f3a4b",
		"{6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b}",
		"urn:uuid:6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b",
		"6g1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b",
	} {
		_, err := normalizeDeviceIDFor(bad, true)
		require.Error(t, err, bad)
	}
}

func TestNormalizeDeviceIDWithoutUUIDsIsNormalizeAddress(t *testing.T) {
	t.Parallel()
	_, err := normalizeDeviceIDFor(deviceIDTestUUID, false)
	require.Error(t, err, "Linux and Windows take addresses only")
	got, err := normalizeDeviceIDFor("aa:bb:cc:dd:ee:ff", false)
	require.NoError(t, err)
	assert.Equal(t, "AA:BB:CC:DD:EE:FF", got)

	if !UUIDDeviceIDs {
		_, err := NormalizeDeviceID(deviceIDTestUUID)
		require.Error(t, err)
		_, err = NormalizeAddress(deviceIDTestUUID)
		require.Error(t, err)
	}
}
