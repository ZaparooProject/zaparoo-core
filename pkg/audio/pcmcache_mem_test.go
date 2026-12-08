/*
Zaparoo Core
Copyright (c) 2026 The Zaparoo Project Contributors.
SPDX-License-Identifier: GPL-3.0-or-later

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package audio

import (
	"runtime"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
)

// BenchmarkPCMCacheDefaultSounds reports the heap the PCM cache holds for the
// three embedded scan sounds once each has played.
func BenchmarkPCMCacheDefaultSounds(b *testing.B) {
	var held uint64
	for b.Loop() {
		runtime.GC()
		var before runtime.MemStats
		runtime.ReadMemStats(&before)
		p := NewMalgoPlayer()
		for _, sound := range [][]byte{assets.SuccessSound, assets.FailSound, assets.PendingSound} {
			if _, err := p.loadPCMFromBytes(sound); err != nil {
				b.Fatal(err)
			}
		}
		runtime.GC()
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		held = after.HeapAlloc - before.HeapAlloc
		runtime.KeepAlive(p)
	}
	b.ReportMetric(float64(held)/1024, "KiB-held")
}
