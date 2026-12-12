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

package hasheous

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/rs/zerolog/log"
)

// ImageDir is the folder, under the configured image folder, downloads are
// stored in.
const ImageDir = "hasheous"

// imageMaxBytes bounds one downloaded image. IGDB images come at their
// original size and are scaled down after download.
const imageMaxBytes = 16 << 20

var (
	// imageIDPattern is an IGDB image ID.
	imageIDPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	})
	// logoPattern is the Hasheous image path a Logo attribute links to.
	logoPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^/api/v1/images/[A-Za-z0-9_-]{1,128}$`)
	})
)

// image is one picture to download: its kind, the property it fills, a
// short ID for the file name and the server path it comes from.
type image struct {
	kind     string
	property tags.TagValue
	id       string
	path     string
}

// images lists the pictures a match offers, in download order, skipping
// any whose ID or link is not of the expected form.
func images(reply *lookupReply, game *igdbDetails) []image {
	var out []image
	addIGDB := func(kind string, property tags.TagValue, id string) {
		if !imageIDPattern().MatchString(id) {
			return
		}
		out = append(out, image{
			kind: kind, property: property, id: id,
			path: "/api/v1/MetadataProxy/IGDB/Image/" + id + ".jpg",
		})
	}
	if game != nil {
		addIGDB(config.ScraperMediaBoxart, tags.TagPropertyImageBoxart, game.coverID)
		addIGDB(config.ScraperMediaScreenshot, tags.TagPropertyImageScreenshot, game.screenshotID)
		addIGDB(config.ScraperMediaFanart, tags.TagPropertyImageFanart, game.artworkID)
	}
	if reply != nil {
		for i := range reply.Attributes {
			a := &reply.Attributes[i]
			if a.AttributeName != "Logo" || a.Link == nil || !logoPattern().MatchString(*a.Link) {
				continue
			}
			id := strings.TrimPrefix(*a.Link, "/api/v1/images/")
			out = append(out, image{
				kind: config.ScraperMediaWheel, property: tags.TagPropertyImageWheel,
				id: id[:min(len(id), 32)], path: *a.Link,
			})
			break
		}
	}
	return out
}

// mediaResult is the downloads for one game.
type mediaResult struct {
	err   error
	props []database.MediaProperty
}

// downloadMedia fetches the configured kinds. A failed download leaves the
// row for a later run with whatever did arrive.
func (r *run) downloadMedia(
	ctx context.Context, systemID, relID string, reply *lookupReply, game *igdbDetails,
) mediaResult {
	var out mediaResult
	for _, img := range images(reply, game) {
		if !r.mediaWanted[img.kind] {
			continue
		}
		rel, err := r.storeImage(ctx, systemID+"/"+relID, &img)
		if errors.Is(err, ErrNotFound) || errors.Is(err, mediastore.ErrBadMedia) {
			log.Debug().Err(err).Str("game", relID).Str("kind", img.kind).Msg("hasheous: media skipped")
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
			TypeTag: tags.PropertyTypeTag(img.property), Text: r.store.PropertyText(rel),
		})
	}
	return out
}

// storeImage returns the slash path, under the scraper's folder, of one
// image, downloading it unless it is already stored. Files are named after
// the image ID and the size asked for, so a new image or a changed
// max_image_size downloads again.
func (r *run) storeImage(ctx context.Context, relDir string, img *image) (string, error) {
	stem := img.kind + "-" + img.id + "-" + strconv.Itoa(r.maxImageSize)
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
		return r.client.download(ctx, img.path, imageMaxBytes, w)
	})
}
