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
	"net/url"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"
)

// Scraper configures metadata scraper behavior.
type Scraper struct {
	// Media lists the image and file kinds downloading scrapers fetch. Nil
	// means DefaultScraperMedia; an empty list downloads nothing.
	Media              *[]string                 `toml:"media,omitempty"`
	Kodi               ScraperKodi               `toml:"kodi,omitempty"`
	Jellyfin           ScraperJellyfin           `toml:"jellyfin,omitempty"`
	Plex               ScraperPlex               `toml:"plex,omitempty"`
	LibretroThumbnails ScraperLibretroThumbnails `toml:"libretro_thumbnails,omitempty"`
	GamelistXML        ScraperGamelistXML        `toml:"gamelist_xml,omitempty"`
	ScreenScraper      ScraperScreenScraper      `toml:"screenscraper,omitempty"`
	Hasheous           ScraperHasheous           `toml:"hasheous,omitempty"`
	ArcadeDB           ScraperArcadeDB           `toml:"arcadedb,omitempty"`
	LaunchBox          ScraperLaunchBox          `toml:"launchbox,omitempty"`
	RetroAchievements  ScraperRetroAchievements  `toml:"retroachievements,omitempty"`
	SteamGridDB        ScraperSteamGridDB        `toml:"steamgriddb,omitempty"`
	VPS                ScraperVPS                `toml:"vps,omitempty"`
	// MaxImageSize caps the longest side, in pixels, of a downloaded image.
	// 0 means DefaultScraperMaxImageSize.
	MaxImageSize int `toml:"max_image_size,omitempty"`
}

// ScraperScreenScraper is [scraper.screenscraper]. The account login lives in
// auth.toml under the base URL, never here.
type ScraperScreenScraper struct {
	// Media overrides [scraper] media for this scraper when set.
	Media *[]string `toml:"media,omitempty"`
	// BaseURL replaces the API address, such as a test server.
	BaseURL string `toml:"base_url,omitempty"`
}

// ScraperHasheous is [scraper.hasheous].
type ScraperHasheous struct {
	// Media overrides [scraper] media for this scraper when set.
	Media *[]string `toml:"media,omitempty"`
	// BaseURL replaces the server address, such as a self-hosted instance.
	BaseURL string `toml:"base_url,omitempty"`
}

// ScraperArcadeDB is [scraper.arcadedb].
type ScraperArcadeDB struct {
	// Media overrides [scraper] media for this scraper when set.
	Media *[]string `toml:"media,omitempty"`
	// BaseURL replaces the server address, such as a test server.
	BaseURL string `toml:"base_url,omitempty"`
}

// ScraperLaunchBox is [scraper.launchbox].
type ScraperLaunchBox struct {
	// Media overrides [scraper] media for this scraper when set.
	Media *[]string `toml:"media,omitempty"`
	// BaseURL replaces the metadata server address, such as a test server.
	BaseURL string `toml:"base_url,omitempty"`
	// ImagesURL replaces the image server address.
	ImagesURL string `toml:"images_url,omitempty"`
}

// ScraperRetroAchievements is [scraper.retroachievements]. The username and
// web API key live in auth.toml under the base URL, never here.
type ScraperRetroAchievements struct {
	// Media overrides [scraper] media for this scraper when set.
	Media *[]string `toml:"media,omitempty"`
	// BaseURL replaces the web API server address, such as a test server.
	BaseURL string `toml:"base_url,omitempty"`
	// ImagesURL replaces the image server address.
	ImagesURL string `toml:"images_url,omitempty"`
}

// ScraperSteamGridDB is [scraper.steamgriddb]. The API key lives in auth.toml
// under the base URL, never here.
type ScraperSteamGridDB struct {
	// Media overrides [scraper] media for this scraper when set.
	Media *[]string `toml:"media,omitempty"`
	// BaseURL replaces the API address, such as a test server.
	BaseURL string `toml:"base_url,omitempty"`
	// ImagesURL replaces the image server address.
	ImagesURL string `toml:"images_url,omitempty"`
}

// ScraperVPS is [scraper.vps].
type ScraperVPS struct {
	// Media overrides [scraper] media for this scraper when set.
	Media *[]string `toml:"media,omitempty"`
	// BaseURL replaces the address the database files are read from, such as
	// a mirror.
	BaseURL string `toml:"base_url,omitempty"`
	// ImagesURL replaces the image server address.
	ImagesURL string `toml:"images_url,omitempty"`
}

// ScraperKodi is [scraper.kodi]. The server address and login come from the
// Kodi launcher settings, not here.
type ScraperKodi struct {
	// Media overrides [scraper] media for this scraper when set.
	Media *[]string `toml:"media,omitempty"`
}

// ScraperJellyfin is [scraper.jellyfin]. The server address and login come
// from the Jellyfin launcher settings and auth.toml, not here.
type ScraperJellyfin struct {
	// Media overrides [scraper] media for this scraper when set.
	Media *[]string `toml:"media,omitempty"`
}

// ScraperPlex is [scraper.plex]. The server address and token come from the
// Plex launcher settings and auth.toml, not here.
type ScraperPlex struct {
	// Media overrides [scraper] media for this scraper when set.
	Media *[]string `toml:"media,omitempty"`
}

// DefaultLibretroThumbnailsBaseURL is the libretro thumbnail server RetroArch
// downloads from.
const DefaultLibretroThumbnailsBaseURL = "https://thumbnails.libretro.com"

// ScraperLibretroThumbnails configures the libretro thumbnail scraper.
type ScraperLibretroThumbnails struct {
	// BaseURL replaces the thumbnail server, such as a local mirror.
	BaseURL string `toml:"base_url,omitempty"`
}

// ScraperGamelistXML configures the EmulationStation gamelist.xml scraper.
type ScraperGamelistXML struct {
	CustomPath string `toml:"custom_path,omitempty"`
}

// ScraperGamelistXMLCustomPath returns the optional directory containing
// per-system gamelist bundles at {custom_path}/{system_id}/gamelist.xml.
func (c *Instance) ScraperGamelistXMLCustomPath() string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Scraper.GamelistXML.CustomPath
}

// ScraperLibretroThumbnailsBaseURL returns the thumbnail server the libretro
// scraper downloads from, without a trailing slash: the configured base_url
// when it is an http(s) URL, otherwise the public libretro server. Image paths
// are appended to it, so a query or fragment would corrupt every lookup.
func (c *Instance) ScraperLibretroThumbnailsBaseURL() string {
	if c == nil {
		return DefaultLibretroThumbnailsBaseURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.LibretroThumbnails.BaseURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultLibretroThumbnailsBaseURL, "scraper.libretro_thumbnails")
}

// scraperBaseURL returns raw without a trailing slash, or def when raw is
// empty or not a plain http(s) address.
func scraperBaseURL(raw, def, section string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def
	}
	if !ValidScraperBaseURL(raw) {
		log.Warn().Str("section", section).Msg("ignoring invalid scraper base_url")
		return def
	}
	return strings.TrimRight(raw, "/")
}

// ValidScraperBaseURL reports whether raw is a plain http(s) address with a
// host and no credentials, query or fragment.
func ValidScraperBaseURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" &&
		u.User == nil && !strings.ContainsAny(raw, "?#")
}

// SetScraperLibretroThumbnailsBaseURL sets the thumbnail server the libretro
// scraper downloads from; "" restores the public server.
func (c *Instance) SetScraperLibretroThumbnailsBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.LibretroThumbnails.BaseURL = baseURL
}

// DefaultScreenScraperBaseURL is the ScreenScraper API.
const DefaultScreenScraperBaseURL = "https://api.screenscraper.fr/api2"

// ScraperScreenScraperBaseURL is [scraper.screenscraper] base_url, or the
// public API when unset or invalid.
func (c *Instance) ScraperScreenScraperBaseURL() string {
	if c == nil {
		return DefaultScreenScraperBaseURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.ScreenScraper.BaseURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultScreenScraperBaseURL, "scraper.screenscraper")
}

// SetScraperScreenScraperBaseURL sets base_url; "" restores the default.
func (c *Instance) SetScraperScreenScraperBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.ScreenScraper.BaseURL = baseURL
}

// DefaultHasheousBaseURL is the public Hasheous server.
const DefaultHasheousBaseURL = "https://hasheous.org"

// ScraperHasheousBaseURL is [scraper.hasheous] base_url, or the public
// server when unset or invalid.
func (c *Instance) ScraperHasheousBaseURL() string {
	if c == nil {
		return DefaultHasheousBaseURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.Hasheous.BaseURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultHasheousBaseURL, "scraper.hasheous")
}

// SetScraperHasheousBaseURL sets base_url; "" restores the default.
func (c *Instance) SetScraperHasheousBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.Hasheous.BaseURL = baseURL
}

// DefaultArcadeDBBaseURL is the public Arcade Database server.
const DefaultArcadeDBBaseURL = "https://adb.arcadeitalia.net"

// ScraperArcadeDBBaseURL is [scraper.arcadedb] base_url, or the public
// server when unset or invalid.
func (c *Instance) ScraperArcadeDBBaseURL() string {
	if c == nil {
		return DefaultArcadeDBBaseURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.ArcadeDB.BaseURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultArcadeDBBaseURL, "scraper.arcadedb")
}

// SetScraperArcadeDBBaseURL sets base_url; "" restores the default.
func (c *Instance) SetScraperArcadeDBBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.ArcadeDB.BaseURL = baseURL
}

// DefaultLaunchBoxBaseURL is the public LaunchBox Games Database server the
// metadata archive comes from.
const DefaultLaunchBoxBaseURL = "https://gamesdb.launchbox-app.com"

// DefaultLaunchBoxImagesURL is the public server LaunchBox images come from.
const DefaultLaunchBoxImagesURL = "https://images.launchbox-app.com"

// ScraperLaunchBoxBaseURL is [scraper.launchbox] base_url, or the public
// server when unset or invalid.
func (c *Instance) ScraperLaunchBoxBaseURL() string {
	if c == nil {
		return DefaultLaunchBoxBaseURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.LaunchBox.BaseURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultLaunchBoxBaseURL, "scraper.launchbox")
}

// SetScraperLaunchBoxBaseURL sets base_url; "" restores the default.
func (c *Instance) SetScraperLaunchBoxBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.LaunchBox.BaseURL = baseURL
}

// ScraperLaunchBoxImagesURL is [scraper.launchbox] images_url, or the public
// image server when unset or invalid.
func (c *Instance) ScraperLaunchBoxImagesURL() string {
	if c == nil {
		return DefaultLaunchBoxImagesURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.LaunchBox.ImagesURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultLaunchBoxImagesURL, "scraper.launchbox")
}

// SetScraperLaunchBoxImagesURL sets images_url; "" restores the default.
func (c *Instance) SetScraperLaunchBoxImagesURL(imagesURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.LaunchBox.ImagesURL = imagesURL
}

// DefaultRetroAchievementsBaseURL is the public RetroAchievements server.
const DefaultRetroAchievementsBaseURL = "https://retroachievements.org"

// DefaultRetroAchievementsImagesURL is the public server RetroAchievements
// images come from.
const DefaultRetroAchievementsImagesURL = "https://media.retroachievements.org"

// ScraperRetroAchievementsBaseURL is [scraper.retroachievements] base_url, or
// the public server when unset or invalid.
func (c *Instance) ScraperRetroAchievementsBaseURL() string {
	if c == nil {
		return DefaultRetroAchievementsBaseURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.RetroAchievements.BaseURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultRetroAchievementsBaseURL, "scraper.retroachievements")
}

// ScraperRetroAchievementsLoginURL is ScraperRetroAchievementsBaseURL for
// sending a key, read once; ok is false when base_url is set but invalid.
// See ScraperSteamGridDBLoginURL.
func (c *Instance) ScraperRetroAchievementsLoginURL() (baseURL string, ok bool) {
	if c == nil {
		return DefaultRetroAchievementsBaseURL, true
	}
	c.mu.RLock()
	raw := c.vals.Scraper.RetroAchievements.BaseURL
	c.mu.RUnlock()
	return loginURL(raw, DefaultRetroAchievementsBaseURL, "scraper.retroachievements")
}

// SetScraperRetroAchievementsBaseURL sets base_url; "" restores the default.
func (c *Instance) SetScraperRetroAchievementsBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.RetroAchievements.BaseURL = baseURL
}

// ScraperRetroAchievementsImagesURL is [scraper.retroachievements]
// images_url, or the public image server when unset or invalid.
func (c *Instance) ScraperRetroAchievementsImagesURL() string {
	if c == nil {
		return DefaultRetroAchievementsImagesURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.RetroAchievements.ImagesURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultRetroAchievementsImagesURL, "scraper.retroachievements")
}

// SetScraperRetroAchievementsImagesURL sets images_url; "" restores the
// default.
func (c *Instance) SetScraperRetroAchievementsImagesURL(imagesURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.RetroAchievements.ImagesURL = imagesURL
}

// DefaultSteamGridDBBaseURL is the public SteamGridDB API.
const DefaultSteamGridDBBaseURL = "https://www.steamgriddb.com/api/v2"

// DefaultSteamGridDBImagesURL is the public server SteamGridDB images come
// from.
const DefaultSteamGridDBImagesURL = "https://cdn2.steamgriddb.com"

// ScraperSteamGridDBBaseURL is [scraper.steamgriddb] base_url, or the public
// API when unset or invalid.
func (c *Instance) ScraperSteamGridDBBaseURL() string {
	if c == nil {
		return DefaultSteamGridDBBaseURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.SteamGridDB.BaseURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultSteamGridDBBaseURL, "scraper.steamgriddb")
}

// ScraperSteamGridDBLoginURL is ScraperSteamGridDBBaseURL for sending a key,
// read once so a reload cannot change it between the check and the use. ok is
// false when base_url is set but invalid: the key is meant for that server,
// not the public API an invalid address falls back to.
func (c *Instance) ScraperSteamGridDBLoginURL() (baseURL string, ok bool) {
	if c == nil {
		return DefaultSteamGridDBBaseURL, true
	}
	c.mu.RLock()
	raw := c.vals.Scraper.SteamGridDB.BaseURL
	c.mu.RUnlock()
	return loginURL(raw, DefaultSteamGridDBBaseURL, "scraper.steamgriddb")
}

// loginURL resolves a base_url read once for sending a credential.
func loginURL(raw, def, section string) (string, bool) {
	if s := strings.TrimSpace(raw); s != "" && !ValidScraperBaseURL(s) {
		return "", false
	}
	return scraperBaseURL(raw, def, section), true
}

// SetScraperSteamGridDBBaseURL sets base_url; "" restores the default.
func (c *Instance) SetScraperSteamGridDBBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.SteamGridDB.BaseURL = baseURL
}

// ScraperSteamGridDBImagesURL is [scraper.steamgriddb] images_url, or the
// public image server when unset or invalid.
func (c *Instance) ScraperSteamGridDBImagesURL() string {
	if c == nil {
		return DefaultSteamGridDBImagesURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.SteamGridDB.ImagesURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultSteamGridDBImagesURL, "scraper.steamgriddb")
}

// SetScraperSteamGridDBImagesURL sets images_url; "" restores the default.
func (c *Instance) SetScraperSteamGridDBImagesURL(imagesURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.SteamGridDB.ImagesURL = imagesURL
}

// DefaultVPSBaseURL is where the Virtual Pinball Spreadsheet database files
// are published.
const DefaultVPSBaseURL = "https://raw.githubusercontent.com/VirtualPinballSpreadsheet/vps-db/main"

// DefaultVPSImagesURL is the public server Virtual Pinball Spreadsheet images
// come from.
const DefaultVPSImagesURL = "https://virtualpinballspreadsheet.github.io/vps-db/img"

// ScraperVPSBaseURL is [scraper.vps] base_url, or the public copy when unset
// or invalid.
func (c *Instance) ScraperVPSBaseURL() string {
	if c == nil {
		return DefaultVPSBaseURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.VPS.BaseURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultVPSBaseURL, "scraper.vps")
}

// SetScraperVPSBaseURL sets base_url; "" restores the default.
func (c *Instance) SetScraperVPSBaseURL(baseURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.VPS.BaseURL = baseURL
}

// ScraperVPSImagesURL is [scraper.vps] images_url, or the public image server
// when unset or invalid.
func (c *Instance) ScraperVPSImagesURL() string {
	if c == nil {
		return DefaultVPSImagesURL
	}
	c.mu.RLock()
	raw := c.vals.Scraper.VPS.ImagesURL
	c.mu.RUnlock()
	return scraperBaseURL(raw, DefaultVPSImagesURL, "scraper.vps")
}

// SetScraperVPSImagesURL sets images_url; "" restores the default.
func (c *Instance) SetScraperVPSImagesURL(imagesURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.VPS.ImagesURL = imagesURL
}

// Media kinds a downloading scraper can fetch.
const (
	ScraperMediaBoxart     = "boxart"
	ScraperMediaBoxart3D   = "boxart3d"
	ScraperMediaBoxartBack = "boxartback"
	ScraperMediaBoxartSide = "boxartside"
	ScraperMediaScreenshot = "screenshot"
	ScraperMediaTitleshot  = "titleshot"
	ScraperMediaWheel      = "wheel"
	ScraperMediaMarquee    = "marquee"
	ScraperMediaFanart     = "fanart"
	ScraperMediaMap        = "map"
	ScraperMediaPhysical   = "physical"
	ScraperMediaBezel      = "bezel"
	ScraperMediaMix        = "mix"
	ScraperMediaVideo      = "video"
	ScraperMediaManual     = "manual"
	ScraperMediaFlyer      = "flyer"
	ScraperMediaCabinet    = "cabinet"
	ScraperMediaPoster     = "poster"
	ScraperMediaBanner     = "banner"
	ScraperMediaClearart   = "clearart"
	ScraperMediaThumbnail  = "thumbnail"
	ScraperMediaSquare     = "square"
	ScraperMediaIcon       = "icon"
	ScraperMediaLandscape  = "landscape"
)

// ScraperMediaKinds is every valid [scraper] media value.
var ScraperMediaKinds = []string{
	ScraperMediaBoxart, ScraperMediaBoxart3D, ScraperMediaBoxartBack, ScraperMediaBoxartSide,
	ScraperMediaScreenshot, ScraperMediaTitleshot, ScraperMediaWheel, ScraperMediaMarquee,
	ScraperMediaFanart, ScraperMediaMap, ScraperMediaPhysical, ScraperMediaBezel,
	ScraperMediaMix, ScraperMediaVideo, ScraperMediaManual, ScraperMediaFlyer, ScraperMediaCabinet,
	ScraperMediaPoster, ScraperMediaBanner, ScraperMediaClearart, ScraperMediaThumbnail,
	ScraperMediaSquare, ScraperMediaIcon, ScraperMediaLandscape,
}

// DefaultScraperMedia is what downloading scrapers fetch when [scraper]
// media is unset. Video and manuals are large, so they are opt-in.
var DefaultScraperMedia = []string{
	ScraperMediaBoxart, ScraperMediaScreenshot, ScraperMediaTitleshot, ScraperMediaWheel,
}

// DefaultScraperMediaKodi is what the Kodi, Jellyfin and Plex scrapers fetch
// when neither their own media list nor [scraper] media is set. Films, shows
// and albums are shown by their poster, backdrop, logo and cover, which the
// shared default would mostly leave out.
var DefaultScraperMediaKodi = []string{
	ScraperMediaPoster, ScraperMediaFanart, ScraperMediaWheel, ScraperMediaThumbnail, ScraperMediaBoxart,
}

// DefaultScraperMediaSteamGridDB is what the SteamGridDB scraper fetches when
// no media list is set: every kind it has.
var DefaultScraperMediaSteamGridDB = []string{
	ScraperMediaPoster, ScraperMediaBanner, ScraperMediaFanart, ScraperMediaWheel,
}

// DefaultScraperMediaVPS is what the VPS scraper fetches when no media list
// is set: every kind it has.
var DefaultScraperMediaVPS = []string{ScraperMediaMarquee, ScraperMediaScreenshot}

// scraperDefaultMedia is the default for a scraper whose sources differ
// from games enough to want its own.
func scraperDefaultMedia(scraperID string) []string {
	switch scraperID {
	case "kodi", "jellyfin", "plex":
		return DefaultScraperMediaKodi
	case "steamgriddb":
		return DefaultScraperMediaSteamGridDB
	case "vps":
		return DefaultScraperMediaVPS
	}
	return DefaultScraperMedia
}

// IsScraperMediaKind reports whether kind is a valid media value.
func IsScraperMediaKind(kind string) bool {
	return slices.Contains(ScraperMediaKinds, kind)
}

const (
	// DefaultScraperMaxImageSize is the longest image side, in pixels,
	// downloaded when [scraper] max_image_size is unset.
	DefaultScraperMaxImageSize = 1280
	// MinScraperMaxImageSize and MaxScraperMaxImageSize bound the setting.
	MinScraperMaxImageSize = 64
	MaxScraperMaxImageSize = 4096
)

// ScraperMedia returns the media kinds scraperID downloads: its own
// [scraper.<id>] media when set, else [scraper] media, else the scraper's
// default (DefaultScraperMedia for most). Unknown kinds are dropped. The result is a copy.
func (c *Instance) ScraperMedia(scraperID string) []string {
	if c == nil {
		return slices.Clone(scraperDefaultMedia(scraperID))
	}
	c.mu.RLock()
	var raw *[]string
	section := "scraper"
	if override := c.scraperMediaOverride(scraperID); override != nil {
		raw = override
		section = "scraper." + scraperID
	} else {
		raw = c.vals.Scraper.Media
	}
	var list []string
	if raw != nil {
		list = slices.Clone(*raw)
	}
	c.mu.RUnlock()
	if raw == nil {
		return slices.Clone(scraperDefaultMedia(scraperID))
	}
	return cleanScraperMedia(list, section)
}

// scraperMediaOverride is the per-scraper media list. Callers hold c.mu.
func (c *Instance) scraperMediaOverride(scraperID string) *[]string {
	switch scraperID {
	case "screenscraper":
		return c.vals.Scraper.ScreenScraper.Media
	case "hasheous":
		return c.vals.Scraper.Hasheous.Media
	case "arcadedb":
		return c.vals.Scraper.ArcadeDB.Media
	case "launchbox":
		return c.vals.Scraper.LaunchBox.Media
	case "retroachievements":
		return c.vals.Scraper.RetroAchievements.Media
	case "steamgriddb":
		return c.vals.Scraper.SteamGridDB.Media
	case "vps":
		return c.vals.Scraper.VPS.Media
	case "kodi":
		return c.vals.Scraper.Kodi.Media
	case "jellyfin":
		return c.vals.Scraper.Jellyfin.Media
	case "plex":
		return c.vals.Scraper.Plex.Media
	default:
		return nil
	}
}

func cleanScraperMedia(list []string, section string) []string {
	out := make([]string, 0, len(list))
	for _, kind := range list {
		kind = strings.ToLower(strings.TrimSpace(kind))
		if !IsScraperMediaKind(kind) {
			log.Warn().Str("section", section).Str("kind", kind).Msg("ignoring unknown scraper media kind")
			continue
		}
		if !slices.Contains(out, kind) {
			out = append(out, kind)
		}
	}
	return out
}

// ScraperMediaSetting returns [scraper] media as written, nil when unset.
func (c *Instance) ScraperMediaSetting() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.Scraper.Media == nil {
		return nil
	}
	return slices.Clone(*c.vals.Scraper.Media)
}

// SetScraperMedia sets [scraper] media; nil restores the default.
func (c *Instance) SetScraperMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.Media = &v
}

// SetScraperScreenScraperMedia sets [scraper.screenscraper] media; nil
// removes the override.
func (c *Instance) SetScraperScreenScraperMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.ScreenScraper.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.ScreenScraper.Media = &v
}

// SetScraperHasheousMedia sets [scraper.hasheous] media; nil removes the
// override.
func (c *Instance) SetScraperHasheousMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.Hasheous.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.Hasheous.Media = &v
}

// SetScraperArcadeDBMedia sets [scraper.arcadedb] media; nil removes the
// override.
func (c *Instance) SetScraperArcadeDBMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.ArcadeDB.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.ArcadeDB.Media = &v
}

// SetScraperLaunchBoxMedia sets [scraper.launchbox] media; nil removes the
// override.
func (c *Instance) SetScraperLaunchBoxMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.LaunchBox.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.LaunchBox.Media = &v
}

// SetScraperRetroAchievementsMedia sets [scraper.retroachievements] media;
// nil removes the override.
func (c *Instance) SetScraperRetroAchievementsMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.RetroAchievements.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.RetroAchievements.Media = &v
}

// SetScraperSteamGridDBMedia sets [scraper.steamgriddb] media; nil removes
// the override.
func (c *Instance) SetScraperSteamGridDBMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.SteamGridDB.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.SteamGridDB.Media = &v
}

// SetScraperVPSMedia sets [scraper.vps] media; nil removes the override.
func (c *Instance) SetScraperVPSMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.VPS.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.VPS.Media = &v
}

// SetScraperKodiMedia sets [scraper.kodi] media; nil removes the override.
func (c *Instance) SetScraperKodiMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.Kodi.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.Kodi.Media = &v
}

// SetScraperJellyfinMedia sets [scraper.jellyfin] media; nil removes the
// override.
func (c *Instance) SetScraperJellyfinMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.Jellyfin.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.Jellyfin.Media = &v
}

// SetScraperPlexMedia sets [scraper.plex] media; nil removes the override.
func (c *Instance) SetScraperPlexMedia(kinds []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kinds == nil {
		c.vals.Scraper.Plex.Media = nil
		return
	}
	v := slices.Clone(kinds)
	c.vals.Scraper.Plex.Media = &v
}

// ScraperMaxImageSize is [scraper] max_image_size, or the default when unset
// or out of bounds.
func (c *Instance) ScraperMaxImageSize() int {
	if c == nil {
		return DefaultScraperMaxImageSize
	}
	c.mu.RLock()
	size := c.vals.Scraper.MaxImageSize
	c.mu.RUnlock()
	if size == 0 {
		return DefaultScraperMaxImageSize
	}
	if size < MinScraperMaxImageSize || size > MaxScraperMaxImageSize {
		log.Warn().Int("max_image_size", size).Msg("ignoring out of range scraper max_image_size")
		return DefaultScraperMaxImageSize
	}
	return size
}

// ScraperMaxImageSizeSetting is max_image_size as written, 0 when unset.
func (c *Instance) ScraperMaxImageSizeSetting() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Scraper.MaxImageSize
}

// SetScraperMaxImageSize sets max_image_size; 0 restores the default.
func (c *Instance) SetScraperMaxImageSize(size int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Scraper.MaxImageSize = size
}
