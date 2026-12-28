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

package librarysync

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/stretchr/testify/assert"
)

func TestRestoreSettledMessage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		mode      string
		wantTitle string
		want      []string
		wantNot   []string
		outcome   database.LibraryRestoreOutcome
	}{
		{name: "account, nothing differed", mode: database.LibraryRestoreModeAccount},
		{
			name: "account", mode: database.LibraryRestoreModeAccount,
			outcome:   database.LibraryRestoreOutcome{Games: 2, Decks: 1, DecksDeleted: 1},
			wantTitle: "Restore kept your account's library",
			want:      []string{"2 games", "1 deck,", "1 deck removed"},
		},
		{name: "backup, nothing differed", mode: database.LibraryRestoreModeBackup},
		{
			name: "backup", mode: database.LibraryRestoreModeBackup,
			outcome: database.LibraryRestoreOutcome{
				Games: 1, Decks: 2, DecksDeleted: 1, DecksRevived: 2, DecksWithoutImage: 1, KeptAccount: 1, Refused: 2,
			},
			wantTitle: "Restore replaced your account's library",
			want: []string{
				"1 game", "2 decks", "1 deck deleted from the account", "2 deleted decks brought back",
				"(1 without its image)", "1 deck is locked on the account", "did not take 2 items",
				"sends back what this device held then",
			},
		},
		{
			name: "backup, everything refused", mode: database.LibraryRestoreModeBackup,
			outcome:   database.LibraryRestoreOutcome{Refused: 1},
			wantTitle: "Restore replaced your account's library",
			want:      []string{"Nothing from the backup changed your Zaparoo account.", "did not take 1 item"},
			wantNot:   []string{"other devices will follow", "sends back"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			title, body := restoreSettledMessage(&database.LibraryRestorePending{Mode: tt.mode, Outcome: tt.outcome})
			assert.Equal(t, tt.wantTitle, title)
			for _, part := range tt.want {
				assert.Contains(t, body, part)
			}
			for _, part := range tt.wantNot {
				assert.NotContains(t, body, part)
			}
		})
	}
}
