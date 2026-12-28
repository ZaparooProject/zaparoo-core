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

package platforms_test

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
)

type declaringPlatform struct {
	*mocks.MockPlatform
	exts []string
}

func (p declaringPlatform) ContainerExtensions() []string { return p.exts }

func TestContainerExtensions(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{".zip", ".7z", ".txt", ".vhd"},
		platforms.ContainerExtensions(mocks.NewMockPlatform()))
	assert.Equal(t, []string{".zip"},
		platforms.ContainerExtensions(declaringPlatform{MockPlatform: mocks.NewMockPlatform(), exts: []string{".zip"}}))
	assert.Empty(t,
		platforms.ContainerExtensions(declaringPlatform{MockPlatform: mocks.NewMockPlatform(), exts: []string{}}))
}
