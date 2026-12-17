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

package launchbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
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
const ImageDir = "launchbox"

// imageMaxBytes bounds one downloaded image. Images come at their original
// size and are scaled down after download.
const imageMaxBytes = 32 << 20

// imageTries bounds how many images of one kind a row downloads when the
// first ones are missing or unusable, such as a bitmap saved under a .jpg
// name.
const imageTries = 3

// imageNamePattern is a GameImage file name: one path segment, a UUID-like
// stem and an image extension.
//
//nolint:gochecknoglobals // Compiled once.
var imageNamePattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}\.(?i:jpe?g|png|gif|webp|bmp)$`)
})

// kind is one media kind: the image types that fill it, best first.
type kind struct {
	name     string
	property tags.TagValue
	types    []string
}

// kinds are the media kinds LaunchBox images fill, in download order. A
// kind's later types are fallbacks, tried only after every image of the
// earlier ones: a reconstructed box follows the scanned boxes, and fan-made
// box, cart and disc art follows both.
//
// TODO: Fanart - Cart - Back, Cart - Back, Cart - 3D,
// Advertisement Flyer - Back, Screenshot - Game Select, Screenshot - Game
// Over, Screenshot - High Scores, Arcade - Controls Information, Arcade -
// Control Panel and Arcade - Circuit Board have no media kind.
//
//nolint:gochecknoglobals // Static mapping table.
var kinds = []kind{
	{
		name: config.ScraperMediaBoxart, property: tags.TagPropertyImageBoxart,
		types: []string{"Box - Front", "Box - Front - Reconstructed", "Fanart - Box - Front"},
	},
	{name: config.ScraperMediaBoxart3D, property: tags.TagPropertyImageBoxart3D, types: []string{"Box - 3D"}},
	{
		name: config.ScraperMediaBoxartBack, property: tags.TagPropertyImageBoxartBack,
		types: []string{"Box - Back", "Box - Back - Reconstructed", "Fanart - Box - Back"},
	},
	{name: config.ScraperMediaBoxartSide, property: tags.TagPropertyImageBoxartSide, types: []string{"Box - Spine"}},
	{
		name: config.ScraperMediaScreenshot, property: tags.TagPropertyImageScreenshot,
		types: []string{"Screenshot - Gameplay"},
	},
	{
		name: config.ScraperMediaTitleshot, property: tags.TagPropertyImageTitleshot,
		types: []string{"Screenshot - Game Title"},
	},
	{name: config.ScraperMediaWheel, property: tags.TagPropertyImageWheel, types: []string{"Clear Logo"}},
	{name: config.ScraperMediaFanart, property: tags.TagPropertyImageFanart, types: []string{"Fanart - Background"}},
	{
		name: config.ScraperMediaPhysical, property: tags.TagPropertyImagePhysical,
		types: []string{"Disc", "Cart - Front", "Fanart - Disc", "Fanart - Cart - Front"},
	},
	{name: config.ScraperMediaBanner, property: tags.TagPropertyImageBanner, types: []string{"Banner"}},
	{
		name: config.ScraperMediaFlyer, property: tags.TagPropertyImageFlyer,
		types: []string{"Advertisement Flyer - Front"},
	},
	{name: config.ScraperMediaMarquee, property: tags.TagPropertyImageMarquee, types: []string{"Arcade - Marquee"}},
	{name: config.ScraperMediaCabinet, property: tags.TagPropertyImageCabinet, types: []string{"Arcade - Cabinet"}},
	{name: config.ScraperMediaPoster, property: tags.TagPropertyImagePoster, types: []string{"Poster"}},
	{name: config.ScraperMediaSquare, property: tags.TagPropertyImageSquare, types: []string{"Square"}},
	{name: config.ScraperMediaIcon, property: tags.TagPropertyImageIcon, types: []string{"Icon"}},
}

// regionValues maps LaunchBox's region names onto region values. Oceania's
// art is Australia's and South America's is mostly Brazil's, so those pick
// that country's images.
//
//nolint:gochecknoglobals // Static mapping table.
var regionValues = sync.OnceValue(func() map[string]tags.TagValue {
	return map[string]tags.TagValue{
		"north america":   tags.TagRegionUS,
		"united states":   tags.TagRegionUS,
		"world":           tags.TagRegionWorld,
		"japan":           tags.TagRegionJP,
		"europe":          tags.TagRegionEU,
		"united kingdom":  tags.TagRegionGB,
		"germany":         tags.TagRegionDE,
		"spain":           tags.TagRegionES,
		"france":          tags.TagRegionFR,
		"australia":       tags.TagRegionAU,
		"oceania":         tags.TagRegionAU,
		"south america":   tags.TagRegionBR,
		"italy":           tags.TagRegionIT,
		"china":           tags.TagRegionCN,
		"korea":           tags.TagRegionKR,
		"asia":            tags.TagRegionAsia,
		"brazil":          tags.TagRegionBR,
		"russia":          tags.TagRegionRU,
		"the netherlands": tags.TagRegionNL,
		"canada":          tags.TagRegionCA,
		"sweden":          tags.TagRegionSE,
		"hong kong":       tags.TagRegionHK,
		"finland":         tags.TagRegionFI,
		"norway":          tags.TagRegionNO,
		"greece":          tags.TagRegionGR,
	}
})

// regionOf is an image's region value, "" for none or an unknown one.
func regionOf(raw string) tags.TagValue {
	return regionValues()[strings.ToLower(strings.TrimSpace(raw))]
}

// candidates are a kind's images, best first. A kind's types come in turn, so
// a fallback type follows every image of the first. Within a type, images of
// the row's own regions come first, then the configured regions in order,
// then images with no region, then the rest; ties keep the archive's order.
func candidates(images []image, k *kind, rowRegions, defaults []tags.TagValue) []image {
	var out []image
	for _, typ := range k.types {
		start := len(out)
		for i := range images {
			im := &images[i]
			if strings.EqualFold(im.kind, typ) && imageNamePattern().MatchString(im.fileName) {
				out = append(out, *im)
			}
		}
		slices.SortStableFunc(out[start:], func(a, b image) int {
			return regionRank(regionOf(a.region), a.region, rowRegions, defaults) -
				regionRank(regionOf(b.region), b.region, rowRegions, defaults)
		})
	}
	return out
}

func regionRank(value tags.TagValue, raw string, rowRegions, defaults []tags.TagValue) int {
	if value != "" {
		if i := slices.Index(rowRegions, value); i >= 0 {
			return i
		}
		if i := slices.Index(defaults, value); i >= 0 {
			return len(rowRegions) + i
		}
	}
	if strings.TrimSpace(raw) == "" {
		return len(rowRegions) + len(defaults)
	}
	return len(rowRegions) + len(defaults) + 1
}

// rowRegions are the regions a row's filename names.
func rowRegions(filename string) []tags.TagValue {
	var out []tags.TagValue
	for _, t := range tags.ParseFilenameToCanonicalTags(filename) {
		if t.Type == tags.TagTypeRegion {
			out = appendUnique(out, t.Value)
		}
	}
	return out
}

// mediaResult is the downloads for one row.
type mediaResult struct {
	err   error
	props []database.MediaProperty
}

// downloadMedia fetches the configured kinds. A failed download leaves the
// row for a later run with whatever did arrive.
func (r *run) downloadMedia(ctx context.Context, relDir string, images []image, regions []tags.TagValue) mediaResult {
	var out mediaResult
	for i := range kinds {
		k := &kinds[i]
		if !r.mediaWanted[k.name] {
			continue
		}
		rel, err := r.storeKind(ctx, relDir, k, candidates(images, k, regions, r.defaultRegions))
		if err != nil {
			if ctx.Err() != nil {
				// Cancellation wins over an earlier image's error, so the
				// row is left as interrupted rather than counted.
				out.err = fmt.Errorf("launchbox: %w", ctx.Err())
				return out
			}
			if out.err == nil || errors.Is(err, mediastore.ErrLowSpace) || fatal(err) {
				out.err = err
			}
			if errors.Is(err, mediastore.ErrLowSpace) || fatal(err) {
				return out
			}
			continue
		}
		if rel == "" {
			continue
		}
		out.props = append(out.props, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(k.property), Text: r.store.PropertyText(rel),
		})
	}
	return out
}

// storeKind stores the first usable image of a kind, trying the next one
// when an image is missing or unusable. It returns "" when none could be
// used, and stops at any other error.
func (r *run) storeKind(ctx context.Context, relDir string, k *kind, images []image) (string, error) {
	for i := range images[:min(len(images), imageTries)] {
		rel, err := r.storeImage(ctx, relDir, k.name, &images[i])
		if unusable(err) {
			log.Debug().Err(err).Str("kind", k.name).Str("image", images[i].fileName).
				Msg("launchbox: media skipped")
			continue
		}
		return rel, err
	}
	return "", nil
}

// unusable reports an image error that the next image of the kind may avoid:
// missing, not an image, too large or off the server.
func unusable(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, mediastore.ErrBadMedia) ||
		errors.Is(err, errTooLarge) || errors.Is(err, errForeignURL)
}

// storeImage returns the slash path, under the scraper's folder, of one
// image, downloading it unless it is already stored. The stored name carries
// the image's checksum and the size asked for, so a replaced image or a
// changed max_image_size downloads again.
func (r *run) storeImage(ctx context.Context, relDir, kindName string, im *image) (string, error) {
	stem := kindName + "-" + imageStem(im) + "-" + strconv.Itoa(r.maxImageSize)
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
		return r.images.download(ctx, "/"+im.fileName, "image", imageMaxBytes, w)
	})
}

// imageStem names an image by its checksum, or its file name without the
// extension when it has none.
func imageStem(im *image) string {
	if crc := strings.TrimSpace(im.crc); digitsPattern().MatchString(crc) {
		return crc
	}
	stem, _, _ := strings.Cut(im.fileName, ".")
	return strings.ToLower(stem)
}
