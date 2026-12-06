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

package retroachievements

import (
	"context"
	"errors"
	"io"
	"path"
	"regexp"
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
const ImageDir = "retroachievements"

// imageMaxBytes bounds one downloaded image.
const imageMaxBytes = 16 << 20

// imagePathPattern is an image path the server gives, such as
// "/Images/012345.png".
var imagePathPattern = regexp.MustCompile(`^/Images/[A-Za-z0-9_-]{1,64}\.(?:png|jpg|jpeg|gif|webp)$`)

// image is one picture to download.
type image struct {
	kind     string
	property tags.TagValue
	id       string
	path     string
}

// images lists the pictures a game offers, skipping paths of an unexpected
// form and the server's placeholder.
func images(game *gameDetails) []image {
	if game == nil {
		return nil
	}
	var out []image
	add := func(kind string, property tags.TagValue, raw flexString) {
		p := strings.TrimSpace(string(raw))
		if !imagePathPattern.MatchString(p) {
			return
		}
		id := strings.TrimSuffix(path.Base(p), path.Ext(p))
		if id == "000001" || id == "000002" {
			// The server's "no image" placeholders.
			return
		}
		out = append(out, image{kind: kind, property: property, id: id, path: p})
	}
	add(config.ScraperMediaBoxart, tags.TagPropertyImageBoxart, game.ImageBoxArt)
	add(config.ScraperMediaTitleshot, tags.TagPropertyImageTitleshot, game.ImageTitle)
	add(config.ScraperMediaScreenshot, tags.TagPropertyImageScreenshot, game.ImageIngame)
	return out
}

// mediaResult is the downloads for one game.
type mediaResult struct {
	err   error
	props []database.MediaProperty
}

// downloadMedia fetches the configured kinds. A failed download leaves the
// row for a later run with whatever did arrive.
func (r *run) downloadMedia(ctx context.Context, systemID string, gameID int64, game *gameDetails) mediaResult {
	var out mediaResult
	relID := strconv.FormatInt(gameID, 10)
	for _, img := range images(game) {
		if !r.mediaWanted[img.kind] {
			continue
		}
		rel, err := r.storeImage(ctx, systemID+"/"+relID, &img)
		if errors.Is(err, ErrNotFound) || errors.Is(err, mediastore.ErrBadMedia) {
			log.Debug().Err(err).Str("game", relID).Str("kind", img.kind).Msg("retroachievements: media skipped")
			continue
		}
		if err != nil {
			// A cancellation replaces an earlier error, so the caller sees
			// the run was stopped.
			if out.err == nil || errors.Is(err, mediastore.ErrLowSpace) || fatal(err) || ctx.Err() != nil {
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
