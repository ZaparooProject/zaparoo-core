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

package libraryserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
)

// Art is one artwork file an item offers: the media kind it is, the property
// it fills and the server's reference to it.
type Art struct {
	Kind     string
	Property tags.TagValue
	Ref      string
}

// Slot names one key of an item's art map and what it becomes.
type Slot struct {
	Key      string
	Kind     string
	Property tags.TagValue
}

// ArtRefs lists an item's artwork in slot order. The first key that names a
// file fills a property; later keys for the same property are fallbacks.
func ArtRefs(art map[string]string, slots []Slot) []Art {
	var out []Art
	for _, slot := range slots {
		ref := strings.TrimSpace(art[slot.Key])
		if ref == "" || slices.ContainsFunc(out, func(a Art) bool { return a.Property == slot.Property }) {
			continue
		}
		out = append(out, Art{Kind: slot.Kind, Property: slot.Property, Ref: ref})
	}
	return out
}

// downloadArt stores the configured kinds of an item's artwork. A file is
// stored once per server and art reference, so episodes share their show's
// poster. A download that failed but may work later is returned as the
// error, with whatever did arrive.
func (r *run[C]) downloadArt(ctx context.Context, c Client, art []Art) ([]database.MediaProperty, error) {
	var (
		props    []database.MediaProperty
		firstErr error
	)
	for _, a := range art {
		if !r.mediaWanted[a.Kind] {
			continue
		}
		rel, err := r.storeArt(ctx, c, a.Ref)
		if err != nil {
			r.artworkPending = true
			if firstErr == nil {
				firstErr = err
			}
			if r.imageErr != nil || ctx.Err() != nil {
				return props, firstErr
			}
			continue
		}
		if rel == "" {
			continue
		}
		props = append(props, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(a.Property), Text: r.store.PropertyText(rel),
		})
	}
	return props, firstErr
}

// storeArt returns the slash path, under the scraper's folder, of one art
// reference's file, downloading it unless it is already stored. It returns
// "" for art the server does not have or sent unusable. Files are named
// after the size asked for, so a changed max_image_size downloads again.
func (r *run[C]) storeArt(ctx context.Context, c Client, ref string) (string, error) {
	if r.imageErr != nil {
		return "", r.imageErr
	}
	key := r.server + "\x00" + ref
	if rel, ok := r.images[key]; ok {
		return rel, nil
	}
	digest := fmt.Sprintf("%016x", scraper.NameDigest(ref))
	relDir := r.server + "/" + digest[:2]
	stem := fmt.Sprintf("%s-%d", digest, r.maxImageSize)
	if !r.opts.Force {
		if rel, ok := r.store.Cached(relDir, stem, mediastore.Image); ok {
			r.images[key] = rel
			return rel, nil
		}
	}
	//nolint:wrapcheck // the store's and client's errors are already labelled
	rel, err := r.store.SaveImage(relDir, stem, r.maxImageSize, func(w io.Writer) ([]byte, int64, error) {
		return c.DownloadImage(ctx, ref, r.maxImageSize, r.def.ImageMaxBytes, w)
	})
	switch {
	case err == nil:
		r.images[key] = rel
		return rel, nil
	case errors.Is(err, r.def.ImageNotFound) || errors.Is(err, mediastore.ErrBadMedia):
		log.Debug().Err(err).Msgf("%s: artwork skipped", r.def.ID)
		r.images[key] = ""
		return "", nil
	case errors.Is(err, mediastore.ErrLowSpace) || errors.Is(err, platforms.ErrScannerSourceUnreachable):
		log.Warn().Err(err).Msgf("%s: artwork downloads stopped for this run", r.def.ID)
		r.imageErr = err
	}
	return "", fmt.Errorf("%s: store artwork: %w", r.def.ID, err)
}
