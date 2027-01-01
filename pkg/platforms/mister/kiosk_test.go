//go:build linux && !android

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

package mister

import (
	"fmt"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetMainKiosk_SendsTheForkCommand(t *testing.T) {
	t.Parallel()
	main, fs := newTestMainCommands(t, forkCapabilities(testMainPID))

	require.NoError(t, setMainKiosk(main, true))
	assert.Equal(t, "zaparoo_kiosk on\n", sentMainCommand(t, main, fs))
}

func TestSetMainKiosk_ReleasesTheLock(t *testing.T) {
	t.Parallel()
	main, fs := newTestMainCommands(t, forkCapabilities(testMainPID))

	require.NoError(t, setMainKiosk(main, false))
	assert.Equal(t, "zaparoo_kiosk off\n", sentMainCommand(t, main, fs))
}

func TestSetMainKiosk_StockMainIsLeftAlone(t *testing.T) {
	t.Parallel()
	main, fs := newTestMainCommands(t, "")

	// Stock Main reads its command file too, and must never be sent a
	// command it would not understand.
	require.ErrorIs(t, setMainKiosk(main, true), errMainCommandUnsupported)
	assert.Empty(t, sentMainCommand(t, main, fs))
}

func TestSetMainKiosk_MainWithoutTheLock(t *testing.T) {
	t.Parallel()
	main, fs := newTestMainCommands(t, fmt.Sprintf("1 %d cheat save\n", testMainPID))

	require.ErrorIs(t, setMainKiosk(main, true), errMainCommandUnsupported)
	assert.Empty(t, sentMainCommand(t, main, fs))
}

func TestCheckMainKiosk(t *testing.T) {
	t.Parallel()
	tests := []struct {
		want         error
		name         string
		capabilities string
	}{
		{name: "stock Main has no lock", want: platforms.ErrKioskHostTooOld},
		{
			name:         "a fork Main without the lock",
			capabilities: fmt.Sprintf("1 %d cheat save\n", testMainPID),
			want:         platforms.ErrKioskHostTooOld,
		},
		{
			name:         "a fork Main that locks its menu but not its controls",
			capabilities: fmt.Sprintf("1 %d cheat save mount osd kiosk frontend\n", testMainPID),
			want:         platforms.ErrKioskHostTooOld,
		},
		{
			name:         "a fork Main that locks both",
			capabilities: fmt.Sprintf("1 %d cheat save mount osd kiosk kiosk_sealed frontend\n", testMainPID),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			main, _ := newTestMainCommands(t, tt.capabilities)
			require.ErrorIs(t, checkMainKiosk(main), tt.want)
		})
	}
}
