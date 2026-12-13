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
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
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
const ImageDir = "vps"

// imageMaxBytes bounds one downloaded image.
const imageMaxBytes = 32 << 20

// imageNamePattern is an image file name VPS gives: URL-safe, with an image
// extension.
var imageNamePattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}\.(?:webp|png|jpg|jpeg)$`)
})

// staticMimes are the image types kept.
var staticMimes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true}

// kindSpec is one kind of art and its property.
type kindSpec struct {
	kind     string
	property tags.TagValue
}

// kinds is every kind of art the scraper stores, in download order: the
// backglass as the marquee and the playfield as the screenshot. VPS lists
// wheel images without addresses and has no cover art.
var kinds = []kindSpec{
	{kind: config.ScraperMediaMarquee, property: tags.TagPropertyImageMarquee},
	{kind: config.ScraperMediaScreenshot, property: tags.TagPropertyImageScreenshot},
}

// tableFormats maps a table file's extension onto VPS's table format, so
// the playfield shown is the one of the file's own build.
var tableFormats = map[string]string{".vpx": "VPX", ".vpt": "VP9", ".fpt": "FP"}

// image is one picture chosen for download.
type image struct {
	kind     string
	property tags.TagValue
	// url is empty when the database names a file that cannot be fetched.
	url string
	// name is the file's name on the server, which names the stored copy.
	name string
}

// imageURL builds the address of an image VPS names. Only the file name is
// taken from the database; the server is always the configured one.
func (r *run) imageURL(raw string) (addr, name string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Path == "" {
		return "", "", false
	}
	name = path.Base(u.Path)
	if !imageNamePattern().MatchString(name) {
		return "", "", false
	}
	return r.imagesURL + "/" + name, name, true
}

// newest is the most recently updated file with an image, among those
// format accepts; nil format accepts all.
func newest(files []rawFile, format func(string) bool) *rawFile {
	var pick *rawFile
	for i := range files {
		f := &files[i]
		if strings.TrimSpace(f.ImgURL) == "" || (format != nil && !format(f.TableFormat)) {
			continue
		}
		if pick == nil || f.UpdatedAt > pick.UpdatedAt {
			pick = f
		}
	}
	return pick
}

// choose picks the images to download for a row: the game's own backglass
// image, else the newest backglass file's, and the newest playfield of the
// row's table format, else of any format.
func (r *run) choose(g *game, rowPath string) []image {
	var out []image
	for i := range kinds {
		spec := &kinds[i]
		if !r.mediaWanted[spec.kind] {
			continue
		}
		var raw string
		switch spec.kind {
		case config.ScraperMediaMarquee:
			raw = g.imgURL
			if raw == "" {
				if f := newest(g.b2sFiles, nil); f != nil {
					raw = f.ImgURL
				}
			}
		case config.ScraperMediaScreenshot:
			var f *rawFile
			if want, ok := tableFormats[strings.ToLower(path.Ext(rowPath))]; ok {
				f = newest(g.tableFiles, func(format string) bool { return strings.EqualFold(format, want) })
			}
			if f == nil {
				f = newest(g.tableFiles, nil)
			}
			if f != nil {
				raw = f.ImgURL
			}
		}
		if raw == "" {
			continue
		}
		// A name that cannot be fetched is still listed, without an address,
		// so the kind's earlier art is not taken as gone.
		u, name, _ := r.imageURL(raw)
		out = append(out, image{kind: spec.kind, property: spec.property, url: u, name: name})
	}
	return out
}

// mediaResult is the downloads for one row.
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

// downloadMedia fetches a row's chosen images. A failed download leaves the
// row for a later run with whatever did arrive. An unusable file is skipped
// but leaves its kind unchecked, so the earlier art of that kind stays.
func (r *run) downloadMedia(ctx context.Context, systemID string, g *game, images []image) mediaResult {
	var out mediaResult
	listed := make(map[string]bool, len(images))
	for i := range images {
		listed[images[i].kind] = true
	}
	for i := range kinds {
		if r.mediaWanted[kinds[i].kind] && !listed[kinds[i].kind] {
			out.checked = append(out.checked, tags.PropertyTypeTag(kinds[i].property))
		}
	}
	relDir := systemID + "/" + g.id
	for i := range images {
		img := &images[i]
		if img.url == "" {
			log.Debug().Str("game", g.id).Str("kind", img.kind).Msg("vps: image name not usable")
			continue
		}
		rel, err := r.storeImage(ctx, relDir, img)
		if errors.Is(err, ErrNotFound) {
			log.Debug().Str("game", g.id).Str("kind", img.kind).Msg("vps: image gone from the server")
			out.checked = append(out.checked, tags.PropertyTypeTag(img.property))
			continue
		}
		if errors.Is(err, mediastore.ErrBadMedia) {
			log.Debug().Err(err).Str("game", g.id).Str("kind", img.kind).Msg("vps: media skipped")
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
// the server's file name and the size asked for, so a new image or a
// changed max_image_size downloads again.
func (r *run) storeImage(ctx context.Context, relDir string, img *image) (string, error) {
	// The server's extension stays in the name, so a.png and a.jpg are
	// stored apart.
	stem := img.kind + "-" + strings.Replace(img.name, ".", "-", 1) + "-" + strconv.Itoa(r.maxImageSize)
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
		head, n, err := r.client.download(ctx, img.url, "image", "image/*", imageMaxBytes, w)
		if err == nil && !staticMimes[http.DetectContentType(head)] {
			err = fmt.Errorf("%w: not a static image", mediastore.ErrBadMedia)
		}
		return head, n, err
	})
}
