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

package screenscraper

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaRequest(t *testing.T) {
	t.Parallel()
	endpoint, values, ok := mediaRequest("https://neoclone.screenscraper.fr/api2/mediaJeu.php?devid=x" +
		"&devpassword=" + testDevPassword + "&ssid=u&sspassword=" + testPassword +
		"&systemeid=3&jeuid=1234&media=box-2D(us)")
	require.True(t, ok)
	assert.Equal(t, "mediaJeu.php", endpoint)
	assert.Equal(t, map[string][]string{
		"systemeid": {"3"}, "jeuid": {"1234"}, "media": {"box-2D(us)"},
	}, map[string][]string(values), "only the media selection is kept")

	for _, raw := range []string{
		"https://x/api2/jeuInfos.php?systemeid=3&jeuid=1&media=ss",
		"https://x/api2/mediaJeu.php?systemeid=3&jeuid=1",
		"https://x/api2/mediaJeu.php?systemeid=3&jeuid=..%2F..&media=ss",
		"https://x/api2/mediaJeu.php?systemeid=3&jeuid=1&media=a%26devid%3Dx",
		"://bad",
	} {
		_, _, ok := mediaRequest(raw)
		assert.False(t, ok, raw)
	}
}

func TestPickMedia(t *testing.T) {
	t.Parallel()
	medias := []apiMedia{
		{Type: "wheel", Region: "us", URL: "wheel-us"},
		{Type: "box-2D", Region: "jp", URL: "box-jp"},
		{Type: "box-2D", Region: "", URL: "box-none"},
		{Type: "box-2D", Region: "us", URL: "box-us-disc2", Support: "2"},
		{Type: "box-2D", Region: "eu", URL: "box-eu"},
		{Type: "box-2D", Region: "us", URL: ""},
		{Type: "wheel-hd", Region: "jp", URL: "wheelhd-jp"},
	}
	regions := []string{"us", "eu"}
	assert.Equal(t, "box-eu", pickMedia(medias, []string{"box-2D"}, regions).URL)
	assert.Equal(t, "wheelhd-jp", pickMedia(medias, []string{"wheel-hd", "wheel"}, regions).URL,
		"an earlier type wins over a better region")
	assert.Nil(t, pickMedia(medias, []string{"fanart"}, regions))

	noRegion := []apiMedia{{Type: "ss", Region: "br", URL: "br"}, {Type: "ss", URL: "none"}}
	assert.Equal(t, "none", pickMedia(noRegion, []string{"ss"}, regions).URL,
		"an entry without a region beats an unlisted region")
}

func TestIsHex(t *testing.T) {
	t.Parallel()
	assert.True(t, isHex("0aF9"))
	assert.False(t, isHex(""))
	assert.False(t, isHex("../x"))
	assert.False(t, isHex(string(make([]byte, 65))))
}

func TestMarqueeFallsBackToSmallMarquee(t *testing.T) {
	t.Parallel()
	var types []string
	for i := range mediaKinds {
		if mediaKinds[i].name == config.ScraperMediaMarquee {
			types = mediaKinds[i].types
		}
	}
	small := []apiMedia{{Type: "screenmarqueesmall", Region: "wor", URL: "small"}}
	assert.Equal(t, "small", pickMedia(small, types, []string{"us"}).URL)
	both := append([]apiMedia{{Type: "screenmarquee", Region: "wor", URL: "full"}}, small...)
	assert.Equal(t, "full", pickMedia(both, types, []string{"us"}).URL, "the full marquee wins")
}
