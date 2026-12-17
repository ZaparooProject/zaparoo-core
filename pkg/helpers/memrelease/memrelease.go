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

// Package memrelease hands memory freed by one-time heavy work back to the
// operating system.
package memrelease

import (
	"runtime/debug"
	"time"

	"github.com/rs/zerolog/log"
)

// Release returns memory freed by a finished one-off job, such as a cache
// rebuild or a database optimization, to the operating system now instead of
// over the next minutes. It runs a full garbage collection, so call it only
// after work of that size, never on a hot path.
//
// Go's heap is released with debug.FreeOSMemory. On glibc Linux, which
// MiSTer uses, malloc_trim also releases the C heap SQLite and other C code
// allocate from; elsewhere that step does nothing.
func Release(reason string) {
	start := time.Now()
	debug.FreeOSMemory()
	trimmed := trimCHeap()
	log.Debug().
		Str("reason", reason).
		Bool("c_heap_trimmed", trimmed).
		Dur("duration", time.Since(start)).
		Msg("released freed memory to the OS")
}
