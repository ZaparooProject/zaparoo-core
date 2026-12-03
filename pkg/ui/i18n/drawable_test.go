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
package i18n

import (
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
)

// latinOnly stands in for a Linux console font: Latin script, digits,
// punctuation and arrows, but no Chinese, Japanese or Korean.
func latinOnly(r rune) bool {
	return r < 0x2500 && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func optionTags(options []Option) []string {
	tags := make([]string, 0, len(options))
	for _, option := range options {
		tags = append(tags, option.Tag)
	}
	return tags
}

func TestDrawable(t *testing.T) {
	t.Parallel()
	for _, tag := range []string{English, "de", "es", "fr", "nl"} {
		assert.True(t, Drawable(tag, latinOnly), tag)
	}
	for _, tag := range []string{"ja", "ko", "zh-Hans", "ja-JP"} {
		assert.False(t, Drawable(tag, latinOnly), tag)
	}
	assert.True(t, Drawable("ja", nil), "an unknown font offers every language")
	assert.True(t, Drawable(English, func(rune) bool { return false }), "English is always drawable")
	assert.False(t, Drawable("de", func(r rune) bool { return r < 0x80 }),
		"a font without umlauts cannot draw German")
}

func TestDrawableOptions(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{English, "de", "es", "fr", "nl"}, optionTags(DrawableOptions(latinOnly)))
	assert.Equal(t, optionTags(Options), optionTags(DrawableOptions(nil)))
}

func TestDrawableLanguage(t *testing.T) {
	t.Parallel()
	assert.Equal(t, English, DrawableLanguage("ja", latinOnly))
	assert.Equal(t, "de", DrawableLanguage("de", latinOnly))
	assert.Equal(t, "ja", DrawableLanguage("ja", nil))
}
