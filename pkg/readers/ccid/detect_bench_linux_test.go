//go:build linux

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


package ccid

import "testing"

// BenchmarkDetectFreshReader is one auto-detect pass of this driver as the
// reader manager runs it: a new Reader, Detect, then Close. It lists the
// host's USB devices from sysfs and asks the PC/SC service for its readers;
// it opens no device unless a CCID reader is attached.
func BenchmarkDetectFreshReader(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		r := NewReader(nil)
		_ = r.Detect(nil)
		if err := r.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
