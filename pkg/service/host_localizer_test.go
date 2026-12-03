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

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostLocalizerFallsBackWhenFontLacksGlyphs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, config.TUIFile), []byte("language = 'ja'\n"), 0o600))

	asciiOnly := func() i18n.CanDraw { return func(r rune) bool { return r < 0x80 } }
	assert.Equal(t, i18n.English, hostLocalizer(dir, asciiOnly)().Language(),
		"a language the renderer cannot draw falls back to English")
	assert.Equal(t, "ja", hostLocalizer(dir, nil)().Language(),
		"a renderer without a known font keeps the picked language")
	assert.Equal(t, "ja", hostLocalizer(dir, func() i18n.CanDraw { return nil })().Language(),
		"a font that cannot be read keeps the picked language")

	assert.Nil(t, hostLocalizer(t.TempDir(), asciiOnly)(), "no picked language uses the default")
}
