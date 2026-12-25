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

package tracker

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
)

type customCorePlatform struct {
	*mocks.MockPlatform
	expected string
}

func (p *customCorePlatform) TakeExpectedCustomCore() (string, bool) {
	expected := p.expected
	p.expected = ""
	return expected, expected != ""
}

func TestLearnCustomCore(t *testing.T) {
	t.Parallel()

	pl := &customCorePlatform{expected: systemdefs.SystemNintendo64}
	tr := &Tracker{
		pl:      pl,
		NameMap: []NameMapping{{CoreName: "SNES", System: systemdefs.SystemSNES, Name: systemdefs.SystemSNES}},
	}

	tr.learnCustomCore("N64Turbo")
	assert.True(t, coreMatchesSystem("N64Turbo", systemdefs.SystemNintendo64, tr.NameMap))

	// A name Core already knows is never remapped.
	pl.expected = systemdefs.SystemNintendo64
	tr.learnCustomCore("SNES")
	assert.False(t, coreMatchesSystem("SNES", systemdefs.SystemNintendo64, tr.NameMap))

	// Without a replacement launch, an unknown core stays unknown.
	tr.learnCustomCore("Mystery")
	assert.Nil(t, tr.LookupCoreName("Mystery"))
	assert.Len(t, tr.learnedCores, 1)

	// A launch that ended back at the menu claims nothing.
	pl.expected = systemdefs.SystemNintendo64
	tr.discardExpectedCustomCore()
	tr.learnCustomCore("Later")
	assert.Nil(t, tr.LookupCoreName("Later"))
}
