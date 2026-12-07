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

package vps

import (
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/stretchr/testify/assert"
)

const testImages = "https://mirror.test/img"

func mediaRun(kinds ...string) *run {
	r := &run{imagesURL: testImages, mediaWanted: map[string]bool{}}
	for _, k := range kinds {
		r.mediaWanted[k] = true
	}
	return r
}

func TestImageURL(t *testing.T) {
	t.Parallel()
	r := mediaRun()
	for in, want := range map[string]string{
		upstream + "afm_b2s_1.webp":                testImages + "/afm_b2s_1.webp",
		"https://elsewhere.test/a/b/Tbl-2.png?x=1": testImages + "/Tbl-2.png",
		"plain_name.jpg":                           testImages + "/plain_name.jpg",
		upstream + "../../etc/passwd":              "",
		upstream + "a%2F..%2Fb.webp":               testImages + "/b.webp",
		upstream + "name with space.webp":          "",
		upstream + "script.svg":                    "",
		upstream + "undefined_x.gif":               "",
		upstream:                                   "",
		"":                                         "",
		"::":                                       "",
	} {
		got, name, ok := r.imageURL(in)
		assert.Equal(t, want, got, in)
		assert.Equal(t, want != "", ok, in)
		if ok {
			assert.Equal(t, testImages+"/"+name, got, in)
		}
	}
}

func TestChoose(t *testing.T) {
	t.Parallel()
	afm := gameOf(t, afmJSON)
	r := mediaRun(config.ScraperMediaMarquee, config.ScraperMediaScreenshot)
	names := func(rowPath string, g *game) map[string]string {
		out := map[string]string{}
		for _, img := range r.choose(g, rowPath) {
			out[img.kind] = img.name
		}
		return out
	}
	assert.Equal(t, map[string]string{
		config.ScraperMediaMarquee: "afm_b2s_1.webp", config.ScraperMediaScreenshot: "afm_vpx_new.webp",
	}, names("/t/afm.VPX", afm))
	assert.Equal(t, "afm_fp.webp", names("/t/afm.fpt", afm)[config.ScraperMediaScreenshot])
	assert.Equal(t, "afm_fp.webp", names("/t/afm.zip", afm)[config.ScraperMediaScreenshot],
		"another format takes the newest of any")
	assert.Equal(t, "afm_fp.webp", names("/t/afm.vpt", afm)[config.ScraperMediaScreenshot],
		"a format with no playfield takes the newest of any")

	noGameImage := *afm
	noGameImage.imgURL = ""
	assert.Equal(t, "afm_b2s_2.webp", names("/t/afm.vpx", &noGameImage)[config.ScraperMediaMarquee],
		"the backglass file's image stands in")

	bare := gameOf(t, mmJSON)
	assert.Empty(t, names("/t/mm.vpx", bare))

	gif := *afm
	gif.imgURL = upstream + "afm.gif"
	for _, img := range r.choose(&gif, "/t/afm.vpx") {
		if img.kind == config.ScraperMediaMarquee {
			assert.Empty(t, img.url, "an unusable name is listed without an address")
		}
	}

	r = mediaRun(config.ScraperMediaScreenshot)
	assert.Equal(t, map[string]string{config.ScraperMediaScreenshot: "afm_vpx_new.webp"}, names("/t/afm.vpx", afm))
}
