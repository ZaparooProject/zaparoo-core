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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/language"
)

func TestMatch(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"":        English,
		"  ":      English,
		"en-US":   English,
		"de-DE":   "de",
		"de":      "de",
		"fr-CA":   "fr",
		"zh-CN":   "zh-Hans",
		"ja-JP":   "ja",
		"ko-KR":   "ko",
		"nl-NL":   "nl",
		"es-ES":   "es",
		"tlh":     English,
		"!!bad!!": English,
	}
	for tag, want := range tests {
		assert.Equal(t, want, Match(tag), "tag %q", tag)
	}
}

func TestLoadEveryOption(t *testing.T) {
	t.Parallel()
	for _, option := range Options {
		localizer, err := Load(option.Tag)
		require.NoError(t, err, option.Tag)
		assert.Equal(t, option.Tag, localizer.Language())
	}
}

func testLocalizer(t *testing.T, tag, catalog string) *Localizer {
	t.Helper()
	localizer := &Localizer{tag: language.MustParse(tag)}
	require.NoError(t, json.Unmarshal([]byte(catalog), &localizer.messages))
	return localizer
}

func TestLocalizerT(t *testing.T) {
	t.Parallel()
	l := testLocalizer(t, "de", `{"Cancel": "Abbrechen", "Empty": ""}`)
	assert.Equal(t, "Abbrechen", l.T("Cancel"))
	assert.Equal(t, "Missing", l.T("Missing"), "untranslated text falls back to English")
	assert.Equal(t, "Empty", l.T("Empty"), "an empty translation falls back to English")
}

func TestLocalizerTf(t *testing.T) {
	t.Parallel()
	l := testLocalizer(t, "de", `{"%s on %s": "%[2]s: %[1]s"}`)
	assert.Equal(t, "MiSTer: SNES", l.Tf("%s on %s", "SNES", "MiSTer"))
}

func TestLocalizerTn(t *testing.T) {
	t.Parallel()
	english := &Localizer{tag: language.English}
	assert.Equal(t, "1 file", english.Tn("%d file", "%d files", 1, 1))
	assert.Equal(t, "0 files", english.Tn("%d file", "%d files", 0, 0))
	assert.Equal(t, "2 files", english.Tn("%d file", "%d files", 2, 2))

	// Russian is not in Options, but the plural rules come
	// from CLDR for whatever tag the localizer has.
	ru := testLocalizer(t, "ru", `{"%d file": {"one": "%d файл", "few": "%d файла", "many": "%d файлов"}}`)
	assert.Equal(t, "1 файл", ru.Tn("%d file", "%d files", 1, 1))
	assert.Equal(t, "3 файла", ru.Tn("%d file", "%d files", 3, 3))
	assert.Equal(t, "5 файлов", ru.Tn("%d file", "%d files", 5, 5))

	ja := testLocalizer(t, "ja", `{"%d file": {"other": "%d 個のファイル"}}`) //nolint:gosmopolitan // test catalog
	assert.Equal(t, "1 個のファイル", ja.Tn("%d file", "%d files", 1, 1))     //nolint:gosmopolitan // test catalog

	otherOnly := testLocalizer(t, "de", `{"%d file": {"other": "%d Dateien"}}`)
	assert.Equal(t, "1 Dateien", otherOnly.Tn("%d file", "%d files", 1, 1),
		"a missing form uses the other form")

	// Arabic uses every CLDR category.
	ar := testLocalizer(t, "ar", `{"%d file": {
		"zero": "zero %d", "one": "one %d", "two": "two %d",
		"few": "few %d", "many": "many %d", "other": "other %d"}}`)
	for n, want := range map[int]string{
		0: "zero 0", 1: "one 1", 2: "two 2", 3: "few 3", 11: "many 11", 100: "other 100", -2: "two -2",
	} {
		assert.Equal(t, want, ar.Tn("%d file", "%d files", n, n), "n=%d", n)
	}

	missing := testLocalizer(t, "de", `{"%d file": {"one": "%d Datei"}}`)
	assert.Equal(t, "4 files", missing.Tn("%d file", "%d files", 4, 4),
		"a missing form without other falls back to English")
}

func TestLocalizerKey(t *testing.T) {
	t.Parallel()
	l := testLocalizer(t, "de", `{"playlist.up_next.title": "Als Nächstes: {item}"}`)
	assert.Equal(t, "Als Nächstes: Zelda",
		l.Key("playlist.up_next.title", map[string]string{"item": "Zelda"}, "Up next: Zelda"))
	assert.Equal(t, "Up next: Zelda", l.Key("unknown.key", nil, "Up next: Zelda"))
	assert.Equal(t, "fallback", l.Key("", nil, "fallback"))
	assert.Equal(t, "Als Nächstes: {item}", l.Key("playlist.up_next.title", nil, "Up next"),
		"no params leaves placeholders as they are")
	assert.Equal(t, "Als Nächstes: {other}",
		l.Key("playlist.up_next.title", map[string]string{"item": "{other}", "other": "x"}, ""),
		"a parameter value is never substituted again")
}

func TestUnmarshalRejectsBadEntry(t *testing.T) {
	t.Parallel()
	var messages map[string]message
	require.Error(t, json.Unmarshal([]byte(`{"x": 3}`), &messages))
}

//nolint:paralleltest // changes the package language
func TestSetLanguage(t *testing.T) {
	t.Cleanup(func() { SetLanguage(English) })
	SetLanguage("de-DE")
	assert.Equal(t, "de", Language())
	SetLanguage("")
	assert.Equal(t, English, Language())
	assert.Equal(t, "Cancel", T("Cancel"))
	assert.Equal(t, "fallback", Key("unknown.key", nil, "fallback"))
}
