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

package steamgriddb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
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
const ImageDir = "steamgriddb"

// imageMaxBytes bounds one downloaded image.
const imageMaxBytes = 32 << 20

// Image list endpoints.
const (
	endpointGrids  = "grids"
	endpointHeroes = "heroes"
	endpointLogos  = "logos"
	endpointIcons  = "icons"
)

// size is an image's width and height in pixels.
type size struct{ width, height int64 }

// kindSpec is one kind of art and where it comes from. No sizes takes any
// size.
type kindSpec struct {
	kind     string
	property tags.TagValue
	endpoint string
	sizes    []size
}

// kinds is every kind of art the scraper fetches, in download order. Grids
// in other sizes (460×215, 342×482) are not fetched.
var kinds = []kindSpec{
	{
		kind: config.ScraperMediaPoster, property: tags.TagPropertyImagePoster,
		endpoint: endpointGrids, sizes: []size{{600, 900}},
	},
	{
		kind: config.ScraperMediaBanner, property: tags.TagPropertyImageBanner,
		endpoint: endpointGrids, sizes: []size{{920, 430}},
	},
	{
		kind: config.ScraperMediaSquare, property: tags.TagPropertyImageSquare,
		endpoint: endpointGrids, sizes: []size{{1024, 1024}, {512, 512}},
	},
	{kind: config.ScraperMediaFanart, property: tags.TagPropertyImageFanart, endpoint: endpointHeroes},
	{kind: config.ScraperMediaWheel, property: tags.TagPropertyImageWheel, endpoint: endpointLogos},
	{kind: config.ScraperMediaIcon, property: tags.TagPropertyImageIcon, endpoint: endpointIcons},
}

// gridDimensions is the sizes the wanted grid kinds take, as the grids
// endpoint asks for them: "600x900,920x430".
func gridDimensions(wanted map[string]bool) string {
	var dims []string
	for i := range kinds {
		if kinds[i].endpoint != endpointGrids || !wanted[kinds[i].kind] {
			continue
		}
		for _, sz := range kinds[i].sizes {
			dims = append(dims, strconv.FormatInt(sz.width, 10)+"x"+strconv.FormatInt(sz.height, 10))
		}
	}
	return strings.Join(dims, ",")
}

// fits reports whether an image is one of a kind's sizes.
func (s *kindSpec) fits(width, height int64) bool {
	if len(s.sizes) == 0 {
		return true
	}
	for _, sz := range s.sizes {
		if width == sz.width && height == sz.height {
			return true
		}
	}
	return false
}

// staticMimes are the image types kept. Animated art comes as other types
// and is excluded by the request too.
var staticMimes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true}

// image is one picture chosen for download.
type image struct {
	kind     string
	property tags.TagValue
	url      string
	id       int64
}

// best picks the highest scoring image of a kind, the lowest ID on a tie,
// leaving out flagged, animated, wrongly sized and off-host images.
func (c *client) best(list []asset, spec *kindSpec) (image, bool) {
	var out image
	var top asset
	found := false
	for i := range list {
		a := &list[i]
		if a.NSFW || a.Humor || a.Epilepsy {
			continue
		}
		if !staticMimes[strings.ToLower(strings.TrimSpace(a.Mime))] {
			continue
		}
		if !spec.fits(int64(a.Width), int64(a.Height)) {
			continue
		}
		u, ok := c.imageURL(a.URL)
		if !ok {
			continue
		}
		if found && (a.Score < top.Score || a.Score == top.Score && a.ID >= top.ID) {
			continue
		}
		top, found = *a, true
		out = image{kind: spec.kind, property: spec.property, url: u, id: int64(a.ID)}
	}
	return out, found
}

// art is the images chosen for one game.
type art struct {
	images []image
}

// art returns the images to download for a game, cached for the run. Only
// the endpoints a wanted kind needs are asked.
func (r *run) art(ctx context.Context, gameID int64) (*art, error) {
	if a, ok := r.arts[gameID]; ok {
		return a, nil
	}
	lists := make(map[string][]asset)
	out := &art{}
	for i := range kinds {
		spec := &kinds[i]
		if !r.mediaWanted[spec.kind] {
			continue
		}
		list, asked := lists[spec.endpoint]
		if !asked {
			dims := ""
			if spec.endpoint == endpointGrids {
				dims = gridDimensions(r.mediaWanted)
			}
			var err error
			list, err = r.client.assets(ctx, spec.endpoint, gameID, dims)
			if err != nil {
				return nil, err
			}
			lists[spec.endpoint] = list
		}
		if img, ok := r.client.best(list, spec); ok {
			out.images = append(out.images, img)
		}
	}
	r.arts[gameID] = out
	return out, nil
}

// mediaResult is the downloads for one game.
type mediaResult struct {
	err   error
	props []database.MediaProperty
	// checked are the art property type tags the downloads speak for: the
	// kinds stored and the wanted kinds the game does not have.
	checked []string
}

// allArtTypes is the property type tag of every kind the scraper stores.
func allArtTypes() []string {
	out := make([]string, 0, len(kinds))
	for i := range kinds {
		out = append(out, tags.PropertyTypeTag(kinds[i].property))
	}
	return out
}

// downloadMedia fetches a game's chosen images. A failed download leaves the
// row for a later run with whatever did arrive. An unusable file is skipped
// but leaves its kind unchecked, so the earlier art of that kind stays.
func (r *run) downloadMedia(ctx context.Context, systemID string, gameID int64, a *art) mediaResult {
	var out mediaResult
	listed := make(map[string]bool, len(a.images))
	for i := range a.images {
		listed[a.images[i].kind] = true
	}
	for i := range kinds {
		if r.mediaWanted[kinds[i].kind] && !listed[kinds[i].kind] {
			out.checked = append(out.checked, tags.PropertyTypeTag(kinds[i].property))
		}
	}
	relDir := systemID + "/" + strconv.FormatInt(gameID, 10)
	for i := range a.images {
		img := &a.images[i]
		rel, err := r.storeImage(ctx, relDir, img)
		if errors.Is(err, ErrNotFound) {
			log.Debug().Int64("game", gameID).Str("kind", img.kind).Msg("steamgriddb: image gone from the server")
			out.checked = append(out.checked, tags.PropertyTypeTag(img.property))
			continue
		}
		if errors.Is(err, mediastore.ErrBadMedia) {
			log.Debug().Err(err).Int64("game", gameID).Str("kind", img.kind).Msg("steamgriddb: media skipped")
			continue
		}
		if err != nil {
			// A cancellation replaces an earlier error, so the caller sees the
			// run was stopped.
			stop := errors.Is(err, mediastore.ErrLowSpace) || fatal(err) || ctx.Err() != nil
			if out.err == nil || stop {
				out.err = err
			}
			if stop {
				return out
			}
			continue
		}
		typeTag := tags.PropertyTypeTag(img.property)
		out.props = append(out.props, database.MediaProperty{TypeTag: typeTag, Text: r.store.PropertyText(rel)})
		out.checked = append(out.checked, typeTag)
	}
	return out
}

// storeImage returns the slash path, under the scraper's folder, of one
// image, downloading it unless it is already stored. Files are named after
// the image ID and the size asked for, so a new image or a changed
// max_image_size downloads again.
func (r *run) storeImage(ctx context.Context, relDir string, img *image) (string, error) {
	stem := img.kind + "-" + strconv.FormatInt(img.id, 10) + "-" + strconv.Itoa(r.maxImageSize)
	if !r.opts.Force {
		if rel, ok := r.store.Cached(relDir, stem, mediastore.Image); ok {
			return rel, nil
		}
	}
	if !r.store.HasSpace() {
		return "", mediastore.ErrLowSpace
	}
	//nolint:wrapcheck // the store's and client's errors are already labelled
	return r.store.SaveImage(relDir, stem, r.maxImageSize, func(w io.Writer) ([]byte, int64, error) {
		head, n, err := r.client.download(ctx, img.url, imageMaxBytes, w)
		// The list's mime is the server's word; the file itself must be a
		// static format too, not, say, an animated GIF.
		if err == nil && !staticMimes[http.DetectContentType(head)] {
			err = fmt.Errorf("%w: not a static image", mediastore.ErrBadMedia)
		}
		return head, n, err
	})
}
