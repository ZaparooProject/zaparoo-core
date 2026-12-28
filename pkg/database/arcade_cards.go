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

package database

import "time"

// ArcadeCard maps one arcade card to the device copy of its latest data, a
// content-addressed file named by Hash. Key is the card's UID plus Family,
// built by the caller. Revision increases with every write to the card.
type ArcadeCard struct {
	UpdatedAt time.Time
	Key       string
	Family    string
	Hash      string
	Size      int64
	Revision  uint64
}
