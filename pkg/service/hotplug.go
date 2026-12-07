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


package service

import "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"

// readerHotplugTokener is a platform that can tell when its reader devices
// change, such as the sim, whose devices exist only in memory.
type readerHotplugTokener interface {
	ReaderHotplugToken() string
}

// readerHotplugSource returns what auto-detect watches to rescan as soon as
// a device may have been plugged in or removed, or nil when there is nothing
// to watch and the backoff alone paces detection.
func readerHotplugSource(pl platforms.Platform) func() string {
	if src, ok := pl.(readerHotplugTokener); ok {
		return src.ReaderHotplugToken
	}
	return deviceHotplugSource()
}
