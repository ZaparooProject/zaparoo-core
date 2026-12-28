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

package artwork

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/stretchr/testify/assert"
)

func TestDetailsFromTags(t *testing.T) {
	t.Parallel()

	assert.Equal(t, readers.MediaDetails{
		Year: "1992", Developer: "Sega Technical Institute", Genre: "Platformer", Players: "1-2",
	}, *detailsFromTags([]database.TagInfo{
		{Type: "region", Tag: "us"},
		{Type: "year", Tag: "1992"},
		{Type: "developer", Tag: "sega-technical-institute", Label: "Sega Technical Institute"},
		{Type: "genre", Tag: "action:platformer"},
		{Type: "genre", Tag: "sports"},
		{Type: "players", Tag: "1"},
		{Type: "players", Tag: "2"},
		{Type: "players", Tag: "coop"},
	}))

	// A value with no label is spelled out.
	assert.Equal(t, "Beat Em Up", detailsFromTags([]database.TagInfo{{Type: "genre", Tag: "beat-em-up"}}).Genre)
	assert.Equal(t, "1", detailsFromTags([]database.TagInfo{{Type: "players", Tag: "1"}}).Players)
	assert.Empty(t, detailsFromTags([]database.TagInfo{{Type: "players", Tag: "mmo"}}).Players)
	assert.Equal(t, readers.MediaDetails{}, *detailsFromTags(nil))
}
