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
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/rs/zerolog/log"
)

// ImageDir is the folder, under the configured image folder, downloads are
// stored in.
const ImageDir = "screenscraper"

const (
	imageMaxBytes = 16 << 20
	videoMaxBytes = 256 << 20
)

// mediaKind is one [scraper] media value: the server's media types, best
// first, and the property it fills.
type mediaKind struct {
	name     string
	property tags.TagValue
	types    []string
	// sized kinds are images the server can scale down.
	sized bool
}

// mediaKinds lists every kind in download order. A kind's later types are
// fallbacks for a game without the first.
//
// TODO: box-texture, steamgrid, wheel-carbon, wheel-steel, figurine,
// themehs, support-texture and the picto icons have no property, and what
// "background" holds is unclear.
var mediaKinds = []mediaKind{
	{config.ScraperMediaBoxart, tags.TagPropertyImageBoxart, []string{"box-2D"}, true},
	{config.ScraperMediaBoxart3D, tags.TagPropertyImageBoxart3D, []string{"box-3D"}, true},
	{config.ScraperMediaBoxartBack, tags.TagPropertyImageBoxartBack, []string{"box-2D-back"}, true},
	{config.ScraperMediaBoxartSide, tags.TagPropertyImageBoxartSide, []string{"box-2D-side"}, true},
	{config.ScraperMediaScreenshot, tags.TagPropertyImageScreenshot, []string{"ss"}, true},
	{config.ScraperMediaTitleshot, tags.TagPropertyImageTitleshot, []string{"sstitle"}, true},
	{config.ScraperMediaWheel, tags.TagPropertyImageWheel, []string{"wheel-hd", "wheel"}, true},
	{config.ScraperMediaMarquee, tags.TagPropertyImageMarquee, []string{"screenmarquee", "screenmarqueesmall"}, true},
	{config.ScraperMediaFanart, tags.TagPropertyImageFanart, []string{"fanart"}, true},
	{config.ScraperMediaMap, tags.TagPropertyImageMap, []string{"maps"}, true},
	{config.ScraperMediaPhysical, tags.TagPropertyImagePhysical, []string{"support-2D"}, true},
	{config.ScraperMediaBezel, tags.TagPropertyImageBezel, []string{"bezel-16-9", "bezel-4-3"}, true},
	{config.ScraperMediaMix, tags.TagPropertyImageMix, []string{"mixrbv2", "mixrbv1"}, true},
	{config.ScraperMediaVideo, tags.TagPropertyVideo, []string{"video-normalized", "video"}, false},
	{config.ScraperMediaManual, tags.TagPropertyManual, []string{"manuel"}, false},
}

// accepts is the file types the kind takes: images for the image kinds,
// video for video and PDF for manuals.
func (k *mediaKind) accepts() mediastore.Accepts {
	switch {
	case k.sized:
		return mediastore.Image
	case k.name == config.ScraperMediaVideo:
		return mediastore.Video
	default:
		return mediastore.PDF
	}
}

// mediaEndpoints are the download endpoints a media URL may name.
var mediaEndpoints = map[string]bool{
	"mediaJeu.php":       true,
	"mediaVideoJeu.php":  true,
	"mediaManuelJeu.php": true,
}

// pickMedia returns the preferred entry of the first type that has one.
// Disc art prefers the first disc.
func pickMedia(medias []apiMedia, types, regions []string) *apiMedia {
	for _, typ := range types {
		var best *apiMedia
		bestRank := 0
		for i := range medias {
			m := &medias[i]
			if m.Type != typ || m.URL == "" {
				continue
			}
			rk := rank(regions, m.Region)
			if m.Region == "" {
				rk = len(regions) // after every listed region, before unlisted
			} else if rk == len(regions) {
				rk = len(regions) + 1
			}
			if s := num(m.Support); s > 1 {
				rk += 100 * s
			}
			if best == nil || rk < bestRank {
				best, bestRank = m, rk
			}
		}
		if best != nil {
			return best
		}
	}
	return nil
}

// isHex reports whether s is a short hex digest safe in a file name.
func isHex(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// mediaRequest rebuilds a media download from the URL the server sent,
// keeping only the endpoint and the media selection so the request goes to
// the configured server with this run's own credentials.
func mediaRequest(raw string) (endpoint string, values url.Values, ok bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", nil, false
	}
	endpoint = path.Base(u.Path)
	if !mediaEndpoints[endpoint] {
		return "", nil, false
	}
	q := u.Query()
	values = url.Values{}
	for _, k := range []string{"systemeid", "jeuid", "media"} {
		v := q.Get(k)
		if v == "" || len(v) > 64 || strings.ContainsAny(v, "&=?#/\\") {
			return "", nil, false
		}
		values.Set(k, v)
	}
	return endpoint, values, true
}

// mediaResult is the downloads for one game.
type mediaResult struct {
	err   error
	props []database.MediaProperty
}

// downloadMedia fetches the configured kinds for a game. A kind the game
// lacks is not an error; a failed download is, and leaves the row for a
// later run with whatever did arrive.
func (r *run) downloadMedia(ctx context.Context, ssSystem int, g *apiGame, p *prefs) mediaResult {
	var out mediaResult
	if !isDigits(g.ID) {
		return out
	}
	for i := range mediaKinds {
		kind := &mediaKinds[i]
		if !r.mediaWanted[kind.name] {
			continue
		}
		m := pickMedia(g.Medias, kind.types, p.regions)
		if m == nil {
			continue
		}
		rel, err := r.storeMedia(ctx, ssSystem, g.ID, kind, m)
		if errors.Is(err, ErrNotFound) || errors.Is(err, mediastore.ErrBadMedia) {
			log.Debug().Err(err).Str("game", g.ID).Str("kind", kind.name).Msg("screenscraper: media skipped")
			continue
		}
		if err != nil {
			if out.err == nil || errors.Is(err, mediastore.ErrLowSpace) || fatal(err) {
				out.err = err
			}
			if errors.Is(err, mediastore.ErrLowSpace) || fatal(err) || ctx.Err() != nil {
				return out
			}
			continue
		}
		out.props = append(out.props, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(kind.property), Text: r.store.PropertyText(rel),
		})
	}
	return out
}

// storeMedia returns the slash path, under the scraper's folder, of one
// media file, downloading it unless the same file is already stored. Files
// are named after the server's digest and, for images, the size asked for,
// so a changed file or a changed max_image_size downloads again.
func (r *run) storeMedia(
	ctx context.Context, ssSystem int, gameID string, kind *mediaKind, m *apiMedia,
) (string, error) {
	digest := strings.ToLower(m.MD5)
	if !isHex(digest) {
		digest = strings.ToLower(m.CRC)
	}
	stem := kind.name
	if isHex(digest) {
		stem += "-" + digest[:min(len(digest), 12)]
	}
	if kind.sized {
		stem += "-" + strconv.Itoa(r.maxImageSize)
	}
	relDir := strconv.Itoa(ssSystem) + "/" + gameID
	if !r.opts.Force {
		if rel, ok := r.store.Cached(relDir, stem, kind.accepts()); ok {
			return rel, nil
		}
	}
	if !r.store.HasSpace() {
		return "", mediastore.ErrLowSpace
	}
	endpoint, values, ok := mediaRequest(m.URL)
	if !ok {
		return "", fmt.Errorf("%w: unexpected media link", mediastore.ErrBadMedia)
	}
	limit := int64(imageMaxBytes)
	if kind.sized {
		size := strconv.Itoa(r.maxImageSize)
		values.Set("maxwidth", size)
		values.Set("maxheight", size)
	} else {
		limit = videoMaxBytes
	}
	if err := r.gate.refused(); err != nil {
		return "", err
	}
	//nolint:wrapcheck // the store's and client's errors are already labelled
	return r.store.Save(relDir, stem, kind.accepts(), func(w io.Writer) ([]byte, int64, error) {
		head, n, err := r.client.download(ctx, endpoint, values, limit, w)
		if err != nil {
			r.gate.refuse(err)
		}
		return head, n, err
	})
}
