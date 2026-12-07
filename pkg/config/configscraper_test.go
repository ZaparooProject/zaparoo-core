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

package config

import (
	"path/filepath"
	"strconv"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScraperGamelistXMLCustomPath_Default(t *testing.T) {
	t.Parallel()

	assert.Empty(t, (*Instance)(nil).ScraperGamelistXMLCustomPath())
	assert.Empty(t, (&Instance{}).ScraperGamelistXMLCustomPath())
}

func TestScraperGamelistXMLCustomPath_Load(t *testing.T) {
	t.Parallel()

	customPath := filepath.Join(t.TempDir(), "gamelists")
	cfg := &Instance{}
	err := cfg.LoadTOML("[scraper.gamelist_xml]\ncustom_path = " + strconv.Quote(customPath) + "\n")
	require.NoError(t, err)

	assert.Equal(t, customPath, cfg.ScraperGamelistXMLCustomPath())
}

func TestScraperGamelistXMLCustomPath_SaveLoadRoundTrip(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	customPath := filepath.Join(t.TempDir(), "gamelists")
	cfg, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, cfg.LoadTOML(
		"[scraper.gamelist_xml]\ncustom_path = "+strconv.Quote(customPath)+"\n",
	))
	require.NoError(t, cfg.Save())

	contents, err := afero.ReadFile(cfg.getFs(), cfg.cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(contents), "[scraper.gamelist_xml]")
	assert.Contains(t, string(contents), "custom_path = ")

	reloaded, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	assert.Equal(t, customPath, reloaded.ScraperGamelistXMLCustomPath())
}

func TestScraperLibretroThumbnailsBaseURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		toml string
		want string
	}{
		{name: "unset", want: DefaultLibretroThumbnailsBaseURL},
		{name: "empty section", toml: "[scraper.libretro_thumbnails]\n", want: DefaultLibretroThumbnailsBaseURL},
		{
			name: "local mirror", want: "http://127.0.0.1:8080",
			toml: "[scraper.libretro_thumbnails]\nbase_url = \"http://127.0.0.1:8080/\"\n",
		},
		{
			name: "https with path", want: "https://mirror.example/thumbs",
			toml: "[scraper.libretro_thumbnails]\nbase_url = \" https://mirror.example/thumbs \"\n",
		},
		{
			name: "not http", want: DefaultLibretroThumbnailsBaseURL,
			toml: "[scraper.libretro_thumbnails]\nbase_url = \"ftp://mirror.example\"\n",
		},
		{
			name: "no host", want: DefaultLibretroThumbnailsBaseURL,
			toml: "[scraper.libretro_thumbnails]\nbase_url = \"mirror.example\"\n",
		},
		{
			name: "query", want: DefaultLibretroThumbnailsBaseURL,
			toml: "[scraper.libretro_thumbnails]\nbase_url = \"https://mirror.example/thumbs?token=x\"\n",
		},
		{
			name: "empty query", want: DefaultLibretroThumbnailsBaseURL,
			toml: "[scraper.libretro_thumbnails]\nbase_url = \"https://mirror.example/thumbs?\"\n",
		},
		{
			name: "fragment", want: DefaultLibretroThumbnailsBaseURL,
			toml: "[scraper.libretro_thumbnails]\nbase_url = \"https://mirror.example/thumbs#top\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			assert.Equal(t, tt.want, cfg.ScraperLibretroThumbnailsBaseURL())
		})
	}

	assert.Equal(t, DefaultLibretroThumbnailsBaseURL, (*Instance)(nil).ScraperLibretroThumbnailsBaseURL())
}

func TestScraperLibretroThumbnailsBaseURL_SetSaveLoad(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	cfg, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, cfg.Save())
	contents, err := afero.ReadFile(cfg.getFs(), cfg.cfgPath)
	require.NoError(t, err)
	assert.NotContains(t, string(contents), "libretro_thumbnails", "the default is not written out")

	cfg.SetScraperLibretroThumbnailsBaseURL("http://127.0.0.1:9000")
	require.NoError(t, cfg.Save())
	contents, err = afero.ReadFile(cfg.getFs(), cfg.cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(contents), "[scraper.libretro_thumbnails]")

	reloaded, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:9000", reloaded.ScraperLibretroThumbnailsBaseURL())

	reloaded.SetScraperLibretroThumbnailsBaseURL("")
	assert.Equal(t, DefaultLibretroThumbnailsBaseURL, reloaded.ScraperLibretroThumbnailsBaseURL())
}

func TestScraperScreenScraperBaseURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		toml string
		want string
	}{
		{name: "unset", want: DefaultScreenScraperBaseURL},
		{
			name: "test server", want: "http://127.0.0.1:8080/api2",
			toml: "[scraper.screenscraper]\nbase_url = \"http://127.0.0.1:8080/api2/\"\n",
		},
		{
			name: "query", want: DefaultScreenScraperBaseURL,
			toml: "[scraper.screenscraper]\nbase_url = \"https://example.test/api2?devid=x\"\n",
		},
		{
			name: "userinfo", want: DefaultScreenScraperBaseURL,
			toml: "[scraper.screenscraper]\nbase_url = \"https://user:pass@example.test/api2\"\n",
		},
		{
			name: "not http", want: DefaultScreenScraperBaseURL,
			toml: "[scraper.screenscraper]\nbase_url = \"file:///tmp\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			assert.Equal(t, tt.want, cfg.ScraperScreenScraperBaseURL())
		})
	}
	assert.Equal(t, DefaultScreenScraperBaseURL, (*Instance)(nil).ScraperScreenScraperBaseURL())
}

func TestScraperHasheousBaseURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		toml string
		want string
	}{
		{name: "unset", want: DefaultHasheousBaseURL},
		{
			name: "self hosted", want: "http://127.0.0.1:8080",
			toml: "[scraper.hasheous]\nbase_url = \"http://127.0.0.1:8080/\"\n",
		},
		{
			name: "query", want: DefaultHasheousBaseURL,
			toml: "[scraper.hasheous]\nbase_url = \"https://example.test/?key=x\"\n",
		},
		{ //nolint:gosec // test URL with fake userinfo
			name: "userinfo", want: DefaultHasheousBaseURL,
			toml: "[scraper.hasheous]\nbase_url = \"https://user:pass@example.test\"\n",
		},
		{
			name: "not http", want: DefaultHasheousBaseURL,
			toml: "[scraper.hasheous]\nbase_url = \"file:///tmp\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			assert.Equal(t, tt.want, cfg.ScraperHasheousBaseURL())
		})
	}
	assert.Equal(t, DefaultHasheousBaseURL, (*Instance)(nil).ScraperHasheousBaseURL())
}

func TestScraperMedia_HasheousOverride(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(
		"[scraper]\nmedia = [\"boxart\"]\n[scraper.hasheous]\nmedia = [\"fanart\", \"wheel\"]\n",
	))
	assert.Equal(t, []string{"fanart", "wheel"}, cfg.ScraperMedia("hasheous"))
	assert.Equal(t, []string{"boxart"}, cfg.ScraperMedia("screenscraper"), "an override is per scraper")

	cfg.SetScraperHasheousMedia(nil)
	assert.Equal(t, []string{"boxart"}, cfg.ScraperMedia("hasheous"))
}

func TestScraperMedia(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		toml string
		want []string
	}{
		{name: "unset", want: DefaultScraperMedia},
		{
			name: "global list", want: []string{"boxart", "video"},
			toml: "[scraper]\nmedia = [\"boxart\", \"Video\", \"boxart\"]\n",
		},
		{
			name: "global empty downloads nothing", want: []string{},
			toml: "[scraper]\nmedia = []\n",
		},
		{
			name: "unknown kinds dropped", want: []string{"wheel"},
			toml: "[scraper]\nmedia = [\"wheel\", \"hologram\"]\n",
		},
		{
			name: "override wins", want: []string{"bezel", "mix"},
			toml: "[scraper]\nmedia = [\"boxart\"]\n[scraper.screenscraper]\nmedia = [\"bezel\", \"mix\"]\n",
		},
		{
			name: "empty override wins", want: []string{},
			toml: "[scraper]\nmedia = [\"boxart\"]\n[scraper.screenscraper]\nmedia = []\n",
		},
		{
			name: "override unset falls back to global", want: []string{"fanart"},
			toml: "[scraper]\nmedia = [\"fanart\"]\n[scraper.screenscraper]\nbase_url = \"http://127.0.0.1:1\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			assert.Equal(t, tt.want, cfg.ScraperMedia("screenscraper"))
		})
	}

	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML("[scraper.screenscraper]\nmedia = [\"bezel\"]\n"))
	assert.Equal(t, DefaultScraperMedia, cfg.ScraperMedia("libretrothumbs"), "an override is per scraper")

	got := cfg.ScraperMedia("other")
	got[0] = "changed"
	assert.Equal(t, ScraperMediaBoxart, DefaultScraperMedia[0], "the result is a copy")
	assert.Equal(t, DefaultScraperMedia, (*Instance)(nil).ScraperMedia("screenscraper"))
}

func TestScraperMaxImageSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		toml string
		want int
	}{
		{name: "unset", want: DefaultScraperMaxImageSize},
		{name: "set", toml: "[scraper]\nmax_image_size = 640\n", want: 640},
		{name: "too small", toml: "[scraper]\nmax_image_size = 10\n", want: DefaultScraperMaxImageSize},
		{name: "too large", toml: "[scraper]\nmax_image_size = 99999\n", want: DefaultScraperMaxImageSize},
		{name: "negative", toml: "[scraper]\nmax_image_size = -5\n", want: DefaultScraperMaxImageSize},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			assert.Equal(t, tt.want, cfg.ScraperMaxImageSize())
		})
	}
	assert.Equal(t, DefaultScraperMaxImageSize, (*Instance)(nil).ScraperMaxImageSize())
}

func TestScraperMediaSettings_SetSaveLoad(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	cfg, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, cfg.Save())
	contents, err := afero.ReadFile(cfg.getFs(), cfg.cfgPath)
	require.NoError(t, err)
	assert.NotContains(t, string(contents), "[scraper", "defaults are not written out")
	assert.Equal(t, DefaultScraperMedia, cfg.ScraperMedia("screenscraper"))
	assert.Equal(t, DefaultScraperMaxImageSize, cfg.ScraperMaxImageSize())

	cfg.SetScraperMedia([]string{"boxart", "manual"})
	cfg.SetScraperScreenScraperMedia([]string{})
	cfg.SetScraperMaxImageSize(800)
	cfg.SetScraperScreenScraperBaseURL("http://127.0.0.1:9000/api2")
	cfg.SetScraperHasheousMedia([]string{"fanart"})
	cfg.SetScraperHasheousBaseURL("http://127.0.0.1:9001")
	cfg.SetScraperArcadeDBBaseURL("http://127.0.0.1:9002")
	require.NoError(t, cfg.Save())

	reloaded, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	assert.Equal(t, []string{"boxart", "manual"}, reloaded.ScraperMedia("other"))
	assert.Equal(t, []string{}, reloaded.ScraperMedia("screenscraper"), "an empty override survives a save")
	assert.Equal(t, 800, reloaded.ScraperMaxImageSize())
	assert.Equal(t, "http://127.0.0.1:9000/api2", reloaded.ScraperScreenScraperBaseURL())
	assert.Equal(t, []string{"fanart"}, reloaded.ScraperMedia("hasheous"))
	assert.Equal(t, "http://127.0.0.1:9001", reloaded.ScraperHasheousBaseURL())
	assert.Equal(t, "http://127.0.0.1:9002", reloaded.ScraperArcadeDBBaseURL())

	reloaded.SetScraperMedia(nil)
	reloaded.SetScraperScreenScraperMedia(nil)
	reloaded.SetScraperMaxImageSize(0)
	assert.Nil(t, reloaded.ScraperMediaSetting())
	assert.Equal(t, DefaultScraperMedia, reloaded.ScraperMedia("screenscraper"))
	assert.Equal(t, DefaultScraperMaxImageSize, reloaded.ScraperMaxImageSize())
}

func TestScraperConfig_ExistingInstallUnchanged(t *testing.T) {
	t.Parallel()

	// A config written before these keys existed keeps loading and keeps
	// its other scraper settings.
	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(
		"[scraper.libretro_thumbnails]\nbase_url = \"http://127.0.0.1:8080\"\n"+
			"[scraper.gamelist_xml]\ncustom_path = \"/x\"\n",
	))
	assert.Equal(t, "http://127.0.0.1:8080", cfg.ScraperLibretroThumbnailsBaseURL())
	assert.Equal(t, "/x", cfg.ScraperGamelistXMLCustomPath())
	assert.Equal(t, DefaultScraperMedia, cfg.ScraperMedia("screenscraper"))
	assert.Equal(t, DefaultScraperMaxImageSize, cfg.ScraperMaxImageSize())
	assert.Equal(t, DefaultScreenScraperBaseURL, cfg.ScraperScreenScraperBaseURL())
	assert.Equal(t, DefaultHasheousBaseURL, cfg.ScraperHasheousBaseURL())
	assert.Equal(t, DefaultScraperMedia, cfg.ScraperMedia("hasheous"))
}

func TestScraperArcadeDBBaseURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		toml string
		want string
	}{
		{name: "unset", want: DefaultArcadeDBBaseURL},
		{
			name: "mirror", want: "http://127.0.0.1:8080",
			toml: "[scraper.arcadedb]\nbase_url = \"http://127.0.0.1:8080/\"\n",
		},
		{
			name: "query", want: DefaultArcadeDBBaseURL,
			toml: "[scraper.arcadedb]\nbase_url = \"https://example.test/?key=x\"\n",
		},
		{
			name: "not http", want: DefaultArcadeDBBaseURL,
			toml: "[scraper.arcadedb]\nbase_url = \"file:///tmp\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			assert.Equal(t, tt.want, cfg.ScraperArcadeDBBaseURL())
		})
	}
	assert.Equal(t, DefaultArcadeDBBaseURL, (*Instance)(nil).ScraperArcadeDBBaseURL())
}

func TestScraperMedia_ArcadeDBOverride(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(
		"[scraper]\nmedia = [\"boxart\"]\n[scraper.arcadedb]\nmedia = [\"flyer\", \"cabinet\", \"marquee\"]\n",
	))
	assert.Equal(t, []string{"flyer", "cabinet", "marquee"}, cfg.ScraperMedia("arcadedb"))
	assert.Equal(t, []string{"boxart"}, cfg.ScraperMedia("hasheous"), "an override is per scraper")

	cfg.SetScraperArcadeDBMedia(nil)
	assert.Equal(t, []string{"boxart"}, cfg.ScraperMedia("arcadedb"))
}

func TestScraperMedia_KodiOverride(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(
		"[scraper]\nmedia = [\"boxart\"]\n[scraper.kodi]\nmedia = [\"poster\", \"fanart\", \"banner\", \"clearart\"]\n",
	))
	assert.Equal(t, []string{"poster", "fanart", "banner", "clearart"}, cfg.ScraperMedia("kodi"))
	assert.Equal(t, []string{"boxart"}, cfg.ScraperMedia("arcadedb"), "an override is per scraper")

	cfg.SetScraperKodiMedia([]string{"poster"})
	assert.Equal(t, []string{"poster"}, cfg.ScraperMedia("kodi"))
	cfg.SetScraperKodiMedia(nil)
	assert.Equal(t, []string{"boxart"}, cfg.ScraperMedia("kodi"))
}

func TestScraperMedia_KodiDefault(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(""))
	assert.Equal(t, DefaultScraperMediaKodi, cfg.ScraperMedia("kodi"))
	assert.Equal(t, DefaultScraperMediaKodi, (*Instance)(nil).ScraperMedia("kodi"))
	assert.Equal(t, DefaultScraperMedia, cfg.ScraperMedia("arcadedb"))
}

func TestScraperMedia_JellyfinOverride(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(
		"[scraper]\nmedia = [\"boxart\"]\n[scraper.jellyfin]\nmedia = [\"poster\", \"banner\"]\n",
	))
	assert.Equal(t, []string{"poster", "banner"}, cfg.ScraperMedia("jellyfin"))
	assert.Equal(t, []string{"boxart"}, cfg.ScraperMedia("kodi"), "an override is per scraper")

	cfg.SetScraperJellyfinMedia([]string{"poster"})
	assert.Equal(t, []string{"poster"}, cfg.ScraperMedia("jellyfin"))
	cfg.SetScraperJellyfinMedia(nil)
	assert.Equal(t, []string{"boxart"}, cfg.ScraperMedia("jellyfin"))
}

func TestScraperMedia_JellyfinDefault(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(""))
	assert.Equal(t, DefaultScraperMediaKodi, cfg.ScraperMedia("jellyfin"))
	assert.Equal(t, DefaultScraperMediaKodi, (*Instance)(nil).ScraperMedia("jellyfin"))
}

func TestScraperLaunchBoxURLs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		toml       string
		wantBase   string
		wantImages string
	}{
		{name: "unset", wantBase: DefaultLaunchBoxBaseURL, wantImages: DefaultLaunchBoxImagesURL},
		{
			name: "mirror", wantBase: "http://127.0.0.1:8080", wantImages: "http://127.0.0.1:8081",
			toml: "[scraper.launchbox]\nbase_url = \"http://127.0.0.1:8080/\"\n" +
				"images_url = \"http://127.0.0.1:8081/\"\n",
		},
		{
			name: "query", wantBase: DefaultLaunchBoxBaseURL, wantImages: DefaultLaunchBoxImagesURL,
			toml: "[scraper.launchbox]\nbase_url = \"https://example.test/?key=x\"\n" +
				"images_url = \"https://example.test/?key=x\"\n",
		},
		{
			name: "not http", wantBase: DefaultLaunchBoxBaseURL, wantImages: DefaultLaunchBoxImagesURL,
			toml: "[scraper.launchbox]\nbase_url = \"file:///tmp\"\nimages_url = \"ftp://x\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			assert.Equal(t, tt.wantBase, cfg.ScraperLaunchBoxBaseURL())
			assert.Equal(t, tt.wantImages, cfg.ScraperLaunchBoxImagesURL())
		})
	}
	assert.Equal(t, DefaultLaunchBoxBaseURL, (*Instance)(nil).ScraperLaunchBoxBaseURL())
	assert.Equal(t, DefaultLaunchBoxImagesURL, (*Instance)(nil).ScraperLaunchBoxImagesURL())
}

func TestScraperLaunchBoxSettingsSurviveSave(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	cfg, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	cfg.SetScraperLaunchBoxBaseURL("http://127.0.0.1:9003")
	cfg.SetScraperLaunchBoxImagesURL("http://127.0.0.1:9004")
	cfg.SetScraperLaunchBoxMedia([]string{"boxart", "wheel"})
	require.NoError(t, cfg.Save())

	reloaded, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:9003", reloaded.ScraperLaunchBoxBaseURL())
	assert.Equal(t, "http://127.0.0.1:9004", reloaded.ScraperLaunchBoxImagesURL())
	assert.Equal(t, []string{"boxart", "wheel"}, reloaded.ScraperMedia("launchbox"))
	assert.Equal(t, DefaultScraperMedia, reloaded.ScraperMedia("arcadedb"), "an override is per scraper")

	reloaded.SetScraperLaunchBoxBaseURL("")
	reloaded.SetScraperLaunchBoxImagesURL("")
	reloaded.SetScraperLaunchBoxMedia(nil)
	assert.Equal(t, DefaultLaunchBoxBaseURL, reloaded.ScraperLaunchBoxBaseURL())
	assert.Equal(t, DefaultLaunchBoxImagesURL, reloaded.ScraperLaunchBoxImagesURL())
	assert.Equal(t, DefaultScraperMedia, reloaded.ScraperMedia("launchbox"))
}

func TestScraperRetroAchievementsURLs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		toml       string
		wantBase   string
		wantImages string
	}{
		{
			name: "unset", wantBase: DefaultRetroAchievementsBaseURL,
			wantImages: DefaultRetroAchievementsImagesURL,
		},
		{
			name: "mirror", wantBase: "http://127.0.0.1:8080", wantImages: "http://127.0.0.1:8081",
			toml: "[scraper.retroachievements]\nbase_url = \"http://127.0.0.1:8080/\"\n" +
				"images_url = \"http://127.0.0.1:8081/\"\n",
		},
		{
			name: "query", wantBase: DefaultRetroAchievementsBaseURL,
			wantImages: DefaultRetroAchievementsImagesURL,
			toml: "[scraper.retroachievements]\nbase_url = \"https://example.test/?y=x\"\n" +
				"images_url = \"https://example.test/?y=x\"\n",
		},
		{
			name: "credentials", wantBase: DefaultRetroAchievementsBaseURL,
			wantImages: DefaultRetroAchievementsImagesURL,
			toml: "[scraper.retroachievements]\nbase_url = \"https://u:p@example.test\"\n" +
				"images_url = \"ftp://x\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			assert.Equal(t, tt.wantBase, cfg.ScraperRetroAchievementsBaseURL())
			assert.Equal(t, tt.wantImages, cfg.ScraperRetroAchievementsImagesURL())
		})
	}
	assert.Equal(t, DefaultRetroAchievementsBaseURL, (*Instance)(nil).ScraperRetroAchievementsBaseURL())
	assert.Equal(t, DefaultRetroAchievementsImagesURL, (*Instance)(nil).ScraperRetroAchievementsImagesURL())
}

func TestScraperRetroAchievementsSettingsSurviveSave(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	cfg, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	cfg.SetScraperRetroAchievementsBaseURL("http://127.0.0.1:9005")
	cfg.SetScraperRetroAchievementsImagesURL("http://127.0.0.1:9006")
	cfg.SetScraperRetroAchievementsMedia([]string{"boxart", "titleshot"})
	require.NoError(t, cfg.Save())

	reloaded, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:9005", reloaded.ScraperRetroAchievementsBaseURL())
	assert.Equal(t, "http://127.0.0.1:9006", reloaded.ScraperRetroAchievementsImagesURL())
	assert.Equal(t, []string{"boxart", "titleshot"}, reloaded.ScraperMedia("retroachievements"))
	assert.Equal(t, DefaultScraperMedia, reloaded.ScraperMedia("launchbox"), "an override is per scraper")

	reloaded.SetScraperRetroAchievementsBaseURL("")
	reloaded.SetScraperRetroAchievementsImagesURL("")
	reloaded.SetScraperRetroAchievementsMedia(nil)
	assert.Equal(t, DefaultRetroAchievementsBaseURL, reloaded.ScraperRetroAchievementsBaseURL())
	assert.Equal(t, DefaultRetroAchievementsImagesURL, reloaded.ScraperRetroAchievementsImagesURL())
	assert.Equal(t, DefaultScraperMedia, reloaded.ScraperMedia("retroachievements"))
}

func TestScraperMedia_PlexOverride(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(
		"[scraper]\nmedia = [\"boxart\"]\n[scraper.plex]\nmedia = [\"poster\", \"banner\"]\n",
	))
	assert.Equal(t, []string{"poster", "banner"}, cfg.ScraperMedia("plex"))
	assert.Equal(t, []string{"boxart"}, cfg.ScraperMedia("jellyfin"), "an override is per scraper")

	cfg.SetScraperPlexMedia([]string{"poster"})
	assert.Equal(t, []string{"poster"}, cfg.ScraperMedia("plex"))
	cfg.SetScraperPlexMedia(nil)
	assert.Equal(t, []string{"boxart"}, cfg.ScraperMedia("plex"))
}

func TestScraperMedia_PlexDefault(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(""))
	assert.Equal(t, DefaultScraperMediaKodi, cfg.ScraperMedia("plex"))
	assert.Equal(t, DefaultScraperMediaKodi, (*Instance)(nil).ScraperMedia("plex"))
}

func TestScraperSteamGridDBURLs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		toml        string
		wantBase    string
		wantImages  string
		wantInvalid bool
	}{
		{name: "unset", wantBase: DefaultSteamGridDBBaseURL, wantImages: DefaultSteamGridDBImagesURL},
		{
			name: "mirror", wantBase: "http://127.0.0.1:8080/api/v2", wantImages: "http://127.0.0.1:8081",
			toml: "[scraper.steamgriddb]\nbase_url = \"http://127.0.0.1:8080/api/v2/\"\n" +
				"images_url = \"http://127.0.0.1:8081/\"\n",
		},
		{
			name: "query", wantBase: DefaultSteamGridDBBaseURL, wantImages: DefaultSteamGridDBImagesURL,
			wantInvalid: true,
			toml: "[scraper.steamgriddb]\nbase_url = \"https://example.test/?y=x\"\n" +
				"images_url = \"https://example.test/?y=x\"\n",
		},
		{
			name: "credentials", wantBase: DefaultSteamGridDBBaseURL, wantImages: DefaultSteamGridDBImagesURL,
			wantInvalid: true,
			toml: "[scraper.steamgriddb]\nbase_url = \"https://u:p@example.test\"\n" +
				"images_url = \"ftp://x\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			assert.Equal(t, tt.wantBase, cfg.ScraperSteamGridDBBaseURL())
			assert.Equal(t, tt.wantImages, cfg.ScraperSteamGridDBImagesURL())
			login, ok := cfg.ScraperSteamGridDBLoginURL()
			assert.Equal(t, !tt.wantInvalid, ok)
			if ok {
				assert.Equal(t, tt.wantBase, login)
			}
		})
	}
	assert.Equal(t, DefaultSteamGridDBBaseURL, (*Instance)(nil).ScraperSteamGridDBBaseURL())
	assert.Equal(t, DefaultSteamGridDBImagesURL, (*Instance)(nil).ScraperSteamGridDBImagesURL())
	login, ok := (*Instance)(nil).ScraperSteamGridDBLoginURL()
	assert.True(t, ok)
	assert.Equal(t, DefaultSteamGridDBBaseURL, login)
}

func TestScraperSteamGridDBSettingsSurviveSave(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	cfg, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	assert.Equal(t, DefaultScraperMediaSteamGridDB, cfg.ScraperMedia("steamgriddb"))
	cfg.SetScraperSteamGridDBBaseURL("http://127.0.0.1:9005")
	cfg.SetScraperSteamGridDBImagesURL("http://127.0.0.1:9006")
	cfg.SetScraperSteamGridDBMedia([]string{"poster", "wheel"})
	require.NoError(t, cfg.Save())

	reloaded, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:9005", reloaded.ScraperSteamGridDBBaseURL())
	assert.Equal(t, "http://127.0.0.1:9006", reloaded.ScraperSteamGridDBImagesURL())
	assert.Equal(t, []string{"poster", "wheel"}, reloaded.ScraperMedia("steamgriddb"))
	assert.Equal(t, DefaultScraperMedia, reloaded.ScraperMedia("launchbox"), "an override is per scraper")

	reloaded.SetScraperSteamGridDBBaseURL("")
	reloaded.SetScraperSteamGridDBImagesURL("")
	reloaded.SetScraperSteamGridDBMedia(nil)
	assert.Equal(t, DefaultSteamGridDBBaseURL, reloaded.ScraperSteamGridDBBaseURL())
	assert.Equal(t, DefaultSteamGridDBImagesURL, reloaded.ScraperSteamGridDBImagesURL())
	assert.Equal(t, DefaultScraperMediaSteamGridDB, reloaded.ScraperMedia("steamgriddb"))
	assert.Equal(t, DefaultScraperMediaSteamGridDB, (*Instance)(nil).ScraperMedia("steamgriddb"))
}

func TestScraperVPSURLs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		toml       string
		wantBase   string
		wantImages string
	}{
		{name: "unset", wantBase: DefaultVPSBaseURL, wantImages: DefaultVPSImagesURL},
		{
			name: "mirror", wantBase: "http://127.0.0.1:8080/vps-db", wantImages: "http://127.0.0.1:8081/img",
			toml: "[scraper.vps]\nbase_url = \"http://127.0.0.1:8080/vps-db/\"\n" +
				"images_url = \"http://127.0.0.1:8081/img/\"\n",
		},
		{
			name: "query", wantBase: DefaultVPSBaseURL, wantImages: DefaultVPSImagesURL,
			toml: "[scraper.vps]\nbase_url = \"https://example.test/?y=x\"\n" +
				"images_url = \"https://example.test/?y=x\"\n",
		},
		{
			name: "credentials", wantBase: DefaultVPSBaseURL, wantImages: DefaultVPSImagesURL,
			toml: "[scraper.vps]\nbase_url = \"https://u:p@example.test\"\n" +
				"images_url = \"ftp://x\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Instance{}
			require.NoError(t, cfg.LoadTOML(tt.toml))
			assert.Equal(t, tt.wantBase, cfg.ScraperVPSBaseURL())
			assert.Equal(t, tt.wantImages, cfg.ScraperVPSImagesURL())
		})
	}
	assert.Equal(t, DefaultVPSBaseURL, (*Instance)(nil).ScraperVPSBaseURL())
	assert.Equal(t, DefaultVPSImagesURL, (*Instance)(nil).ScraperVPSImagesURL())
}

func TestScraperVPSSettingsSurviveSave(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	cfg, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	assert.Equal(t, DefaultScraperMediaVPS, cfg.ScraperMedia("vps"))
	cfg.SetScraperVPSBaseURL("http://127.0.0.1:9007")
	cfg.SetScraperVPSImagesURL("http://127.0.0.1:9008")
	cfg.SetScraperVPSMedia([]string{"marquee"})
	require.NoError(t, cfg.Save())

	reloaded, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:9007", reloaded.ScraperVPSBaseURL())
	assert.Equal(t, "http://127.0.0.1:9008", reloaded.ScraperVPSImagesURL())
	assert.Equal(t, []string{"marquee"}, reloaded.ScraperMedia("vps"))
	assert.Equal(t, DefaultScraperMedia, reloaded.ScraperMedia("launchbox"), "an override is per scraper")

	reloaded.SetScraperVPSBaseURL("")
	reloaded.SetScraperVPSImagesURL("")
	reloaded.SetScraperVPSMedia(nil)
	assert.Equal(t, DefaultVPSBaseURL, reloaded.ScraperVPSBaseURL())
	assert.Equal(t, DefaultVPSImagesURL, reloaded.ScraperVPSImagesURL())
	assert.Equal(t, DefaultScraperMediaVPS, reloaded.ScraperMedia("vps"))
	assert.Equal(t, DefaultScraperMediaVPS, (*Instance)(nil).ScraperMedia("vps"))
}
