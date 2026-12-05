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

package libraryserver

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/scrapertest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
)

func TestTruncate(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "short", Truncate("short", 10))
	got := Truncate("aé", 2)
	assert.Equal(t, "a", got, "never splits a character")
	assert.True(t, utf8.ValidString(Truncate(strings.Repeat("é€", 3000), MaxDescriptionLength)))
	assert.Equal(t, "one\ntwo", TruncateLines([]string{"one", "two", "three"}, 9))
}

func TestIDValidation(t *testing.T) {
	t.Parallel()
	assert.True(t, IsMusicBrainzID("9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eaa"))
	assert.False(t, IsMusicBrainzID("9fdaa16b-a6c4-4831-b87c-bc9ca8ce7eag"))
	assert.False(t, IsMusicBrainzID("9fdaa16ba-6c4-4831-b87c-bc9ca8ce7eaa"))
	assert.True(t, IsDigits("603"))
	assert.False(t, IsDigits(""))
	assert.False(t, IsDigits("12a"))
	assert.False(t, IsDigits(strings.Repeat("1", 21)))

	b := NewBuilder("test", &scraper.UnmappedValues{})
	b.IDs(map[string]string{"imdb": "tt", "tmdb": "-1", "tvdb": "81189"})
	assert.Empty(t, scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyIMDBID))
	assert.Empty(t, scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyTMDBID))
	assert.Equal(t, "81189", scrapertest.PropText(b.Write().TitleProps, tags.TagPropertyTVDBID))
}
