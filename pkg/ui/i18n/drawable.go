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
	"unicode"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// CanDraw reports whether a screen's font has a glyph for a character. A nil
// CanDraw means the font's coverage is unknown, and every language is offered.
type CanDraw func(rune) bool

var (
	languageRunesMu syncutil.Mutex
	languageRunes   = make(map[string][]rune)
)

// runesOf returns every distinct character a language shows: its own name
// and all of its catalog's text.
func runesOf(tag string) []rune {
	languageRunesMu.Lock()
	defer languageRunesMu.Unlock()
	if runes, ok := languageRunes[tag]; ok {
		return runes
	}

	seen := make(map[rune]struct{})
	add := func(s string) {
		for _, r := range s {
			if !unicode.IsControl(r) {
				seen[r] = struct{}{}
			}
		}
	}
	for _, option := range Options {
		if option.Tag == tag {
			add(option.Name)
		}
	}
	for _, msg := range LoadOrEnglish(tag).messages {
		add(msg.text)
		for _, form := range msg.forms {
			add(form)
		}
	}

	runes := make([]rune, 0, len(seen))
	for r := range seen {
		runes = append(runes, r)
	}
	languageRunes[tag] = runes
	return runes
}

// Drawable reports whether every character of the selectable language
// closest to tag can be drawn. English is always drawable.
func Drawable(tag string, canDraw CanDraw) bool {
	tag = Match(tag)
	if canDraw == nil || tag == English {
		return true
	}
	for _, r := range runesOf(tag) {
		if !canDraw(r) {
			return false
		}
	}
	return true
}

// DrawableOptions returns the selectable languages whose text can be drawn,
// English first.
func DrawableOptions(canDraw CanDraw) []Option {
	options := make([]Option, 0, len(Options))
	for _, option := range Options {
		if Drawable(option.Tag, canDraw) {
			options = append(options, option)
		}
	}
	return options
}

// DrawableLanguage returns tag when its language can be drawn and English
// when it cannot, so a screen never shows a language as empty boxes.
func DrawableLanguage(tag string, canDraw CanDraw) string {
	if Drawable(tag, canDraw) {
		return tag
	}
	return English
}
