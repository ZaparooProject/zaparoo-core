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

package arcadedb

import (
	"context"
	"errors"
	"io"
	"strconv"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/rs/zerolog/log"
)

// ImageDir is the folder, under the configured image folder, downloads are
// stored in.
const ImageDir = "arcadedb"

const (
	// imageMaxBytes bounds one downloaded image. The service sends images
	// at their original size; they are scaled down after download.
	imageMaxBytes = 16 << 20
	// videoMaxBytes bounds one downloaded video.
	videoMaxBytes = 256 << 20
)

// asset is one file to download: its media kind, the property it fills and
// the reply's links to it, best first.
type asset struct {
	kind     string
	property tags.TagValue
	urls     []string
	video    bool
}

// assets lists the files a reply offers, in download order.
//
// The service has no logo, box, bezel or manual images. Its YouTube video ID
// is not used because the video property holds a downloaded file.
func assets(g *game) []asset {
	return []asset{
		{
			kind: config.ScraperMediaScreenshot, property: tags.TagPropertyImageScreenshot,
			urls: []string{g.URLImageInGame},
		},
		{kind: config.ScraperMediaTitleshot, property: tags.TagPropertyImageTitleshot, urls: []string{g.URLImageTitle}},
		{kind: config.ScraperMediaMarquee, property: tags.TagPropertyImageMarquee, urls: []string{g.URLImageMarquee}},
		{kind: config.ScraperMediaFlyer, property: tags.TagPropertyImageFlyer, urls: []string{g.URLImageFlyer}},
		{kind: config.ScraperMediaCabinet, property: tags.TagPropertyImageCabinet, urls: []string{g.URLImageCabinet}},
		{
			kind: config.ScraperMediaVideo, property: tags.TagPropertyVideo, video: true,
			urls: []string{g.URLVideoShortplay, g.URLVideoShortplayHD},
		},
	}
}

// mediaResult is the downloads for one set.
type mediaResult struct {
	err   error
	props []database.MediaProperty
}

// downloadMedia fetches the configured kinds. A failed download leaves the
// row for a later run with whatever did arrive.
func (r *run) downloadMedia(ctx context.Context, systemID, setName string, g *game) mediaResult {
	var out mediaResult
	for _, a := range assets(g) {
		if !r.mediaWanted[a.kind] {
			continue
		}
		rel, err := r.storeAsset(ctx, systemID+"/"+setName, setName, &a)
		if errors.Is(err, ErrNotFound) || errors.Is(err, mediastore.ErrBadMedia) || errors.Is(err, errForeignURL) {
			log.Debug().Err(err).Str("set", setName).Str("kind", a.kind).Msg("arcadedb: media skipped")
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
			TypeTag: tags.PropertyTypeTag(a.property), Text: r.store.PropertyText(rel),
		})
	}
	return out
}

// storeAsset returns the slash path, under the scraper's folder, of one
// file, downloading it unless it is already stored. Images are named after
// the size asked for, so a changed max_image_size downloads again. The
// first link that answers is used.
func (r *run) storeAsset(ctx context.Context, relDir, setName string, a *asset) (string, error) {
	accepts := mediastore.Image
	stem := a.kind + "-" + setName
	if a.video {
		accepts = mediastore.Video
	} else {
		stem += "-" + strconv.Itoa(r.maxImageSize)
	}
	if !r.opts.Force {
		if rel, ok := r.store.Cached(relDir, stem, accepts); ok {
			return rel, nil
		}
	}
	err := ErrNotFound
	for _, link := range a.urls {
		if link == "" {
			continue
		}
		if !r.store.HasSpace() {
			return "", mediastore.ErrLowSpace
		}
		var rel string
		rel, err = r.save(ctx, relDir, stem, link, a.video)
		if !errors.Is(err, ErrNotFound) && !errors.Is(err, errForeignURL) {
			return rel, err
		}
	}
	return "", err
}

func (r *run) save(ctx context.Context, relDir, stem, link string, video bool) (string, error) {
	if video {
		//nolint:wrapcheck // the store's and client's errors are already labelled
		return r.store.Save(relDir, stem, mediastore.Video, func(w io.Writer) ([]byte, int64, error) {
			return r.client.download(ctx, link, videoMaxBytes, w)
		})
	}
	//nolint:wrapcheck // the store's and client's errors are already labelled
	return r.store.SaveImage(relDir, stem, r.maxImageSize, func(w io.Writer) ([]byte, int64, error) {
		return r.client.download(ctx, link, imageMaxBytes, w)
	})
}
