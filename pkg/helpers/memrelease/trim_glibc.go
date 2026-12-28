//go:build linux && cgo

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

package memrelease

/*
#include <stdlib.h>
#if defined(__GLIBC__)
#include <malloc.h>
static int zaparoo_malloc_trim(void) { return malloc_trim(0); }
static int zaparoo_have_malloc_trim(void) { return 1; }
#else
static int zaparoo_malloc_trim(void) { return 0; }
static int zaparoo_have_malloc_trim(void) { return 0; }
#endif
*/
import "C"

// trimCHeap asks glibc to return free C heap pages, and reports whether the
// C library has malloc_trim at all.
func trimCHeap() bool {
	if C.zaparoo_have_malloc_trim() == 0 {
		return false
	}
	C.zaparoo_malloc_trim()
	return true
}
