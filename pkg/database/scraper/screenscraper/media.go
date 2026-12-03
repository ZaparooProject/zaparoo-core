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
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// ImageDir is the folder, under the configured image folder, downloads are
// stored in.
const ImageDir = "screenscraper"

const (
	imageMaxBytes = 16 << 20
	videoMaxBytes = 256 << 20
	// minMediaBytes rejects the short text replies the server sends in
	// place of a file ("NOMEDIA", "CRCOK").
	minMediaBytes = 64
)

var (
	// errLowSpace stops downloads that would eat into the free-space reserve.
	errLowSpace = errors.New("screenscraper: image folder is low on space")
	// errBadMedia is a reply that is not the file it claims to be.
	errBadMedia = errors.New("screenscraper: unusable media")
)

// freeSpaceFloor is the free space a download must leave. A variable so
// tests can lower it.
var freeSpaceFloor = uint64(config.MinFreeDiskBytes)

// mediaKind is one [scraper] media value: the server's media types, best
// first, and the property it fills.
type mediaKind struct {
	name     string
	property tags.TagValue
	types    []string
	// sized kinds are images the server can scale down.
	sized bool
}

// mediaKinds lists every kind in download order.
// TODO: box-texture, steamgrid, wheel-carbon, wheel-steel,
// screenmarqueesmall, figurine, background, themehs, support-texture and
// the picto icons have no property.
var mediaKinds = []mediaKind{
	{config.ScraperMediaBoxart, tags.TagPropertyImageBoxart, []string{"box-2D"}, true},
	{config.ScraperMediaBoxart3D, tags.TagPropertyImageBoxart3D, []string{"box-3D"}, true},
	{config.ScraperMediaBoxartBack, tags.TagPropertyImageBoxartBack, []string{"box-2D-back"}, true},
	{config.ScraperMediaBoxartSide, tags.TagPropertyImageBoxartSide, []string{"box-2D-side"}, true},
	{config.ScraperMediaScreenshot, tags.TagPropertyImageScreenshot, []string{"ss"}, true},
	{config.ScraperMediaTitleshot, tags.TagPropertyImageTitleshot, []string{"sstitle"}, true},
	{config.ScraperMediaWheel, tags.TagPropertyImageWheel, []string{"wheel-hd", "wheel"}, true},
	{config.ScraperMediaMarquee, tags.TagPropertyImageMarquee, []string{"screenmarquee"}, true},
	{config.ScraperMediaFanart, tags.TagPropertyImageFanart, []string{"fanart"}, true},
	{config.ScraperMediaMap, tags.TagPropertyImageMap, []string{"maps"}, true},
	{config.ScraperMediaPhysical, tags.TagPropertyImagePhysical, []string{"support-2D"}, true},
	{config.ScraperMediaBezel, tags.TagPropertyImageBezel, []string{"bezel-16-9", "bezel-4-3"}, true},
	{config.ScraperMediaMix, tags.TagPropertyImageMix, []string{"mixrbv2", "mixrbv1"}, true},
	{config.ScraperMediaVideo, tags.TagPropertyVideo, []string{"video-normalized", "video"}, false},
	{config.ScraperMediaManual, tags.TagPropertyManual, []string{"manuel"}, false},
}

// accepts reports whether a sniffed content type suits the kind: images for
// the image kinds, video for video and PDF for manuals.
func (k *mediaKind) accepts(mime string) bool {
	switch {
	case k.sized:
		return strings.HasPrefix(mime, "image/")
	case k.name == config.ScraperMediaVideo:
		return strings.HasPrefix(mime, "video/")
	default:
		return mime == "application/pdf"
	}
}

// fileTypes are the formats kept, by sniffed content type.
var fileTypes = map[string]string{
	"image/png":       ".png",
	"image/jpeg":      ".jpg",
	"image/webp":      ".webp",
	"image/gif":       ".gif",
	"video/mp4":       ".mp4",
	"video/webm":      ".webm",
	"application/pdf": ".pdf",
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
		if errors.Is(err, ErrNotFound) || errors.Is(err, errBadMedia) {
			log.Debug().Err(err).Str("game", g.ID).Str("kind", kind.name).Msg("screenscraper: media skipped")
			continue
		}
		if err != nil {
			if out.err == nil || errors.Is(err, errLowSpace) || fatal(err) {
				out.err = err
			}
			if errors.Is(err, errLowSpace) || fatal(err) || ctx.Err() != nil {
				return out
			}
			continue
		}
		out.props = append(out.props, database.MediaProperty{
			TypeTag: tags.PropertyTypeTag(kind.property), Text: config.ImagePath(ImageDir + "/" + rel),
		})
	}
	return out
}

// storeMedia returns the slash path, under the scraper's folder, of one
// media file, downloading it unless the same file is already stored. Files
// are named after the server's digest and, for images, the size asked for,
// so a changed file or a changed max_image_size downloads again. Older
// files stay until cleanDirs, since another row may still point at one.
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
	dir := filepath.Join(r.root, strconv.Itoa(ssSystem), gameID)
	if !r.opts.Force {
		for mime, ext := range fileTypes {
			if !kind.accepts(mime) {
				continue
			}
			if st, err := r.fs.Stat(filepath.Join(dir, stem+ext)); err == nil && st.Size() > 0 {
				return relDir + "/" + stem + ext, nil
			}
		}
	}
	if !r.hasSpaceFor(0) {
		return "", errLowSpace
	}
	endpoint, values, ok := mediaRequest(m.URL)
	if !ok {
		return "", fmt.Errorf("%w: unexpected media link", errBadMedia)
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
	if err := r.fs.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	tmpFile, err := afero.TempFile(r.fs, dir, stem+".*.part")
	if err != nil {
		return "", fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmp := tmpFile.Name()
	head, n, err := r.client.download(ctx, endpoint, values, limit, tmpFile)
	if closeErr := tmpFile.Close(); err == nil && closeErr != nil {
		err = fmt.Errorf("write %s: %w", tmp, closeErr)
	}
	ext, err := r.checkDownload(kind, head, n, err)
	if err != nil {
		_ = r.fs.Remove(tmp)
		return "", err
	}
	final := filepath.Join(dir, stem+ext)
	if err := r.fs.Rename(tmp, final); err != nil {
		_ = r.fs.Remove(tmp)
		return "", fmt.Errorf("replace %s: %w", final, err)
	}
	r.touchedMu.Lock()
	if r.touched == nil {
		r.touched = map[string]struct{}{}
	}
	r.touched[relDir] = struct{}{}
	r.touchedMu.Unlock()
	return relDir + "/" + stem + ext, nil
}

// takeDirs returns and clears the folders downloaded into since the last
// call.
func (r *run) takeDirs() map[string]struct{} {
	r.touchedMu.Lock()
	defer r.touchedMu.Unlock()
	dirs := r.touched
	r.touched = nil
	return dirs
}

// cleanDirs removes the files no row points at from the folders this run
// downloaded into: copies a newer file or size replaced, and leftovers of
// an interrupted download. Run it only after the rows are saved. Two rows
// for one game can use different files, so a file is kept while any media,
// title or folder property names it.
func (r *run) cleanDirs(ctx context.Context) {
	dirs := r.takeDirs()
	if len(dirs) == 0 {
		return
	}
	prefix := config.ImagePath(ImageDir) + "/"
	texts, err := r.db.PropertyTextsWithPrefix(ctx, prefix)
	if err != nil {
		log.Warn().Err(err).Msg("screenscraper: unused media not cleaned up")
		return
	}
	used := make(map[string]struct{}, len(texts))
	for _, t := range texts {
		used[t] = struct{}{}
	}
	for relDir := range dirs {
		dir := filepath.Join(r.root, filepath.FromSlash(relDir))
		entries, err := afero.ReadDir(r.fs, dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if _, ok := used[config.ImagePath(ImageDir+"/"+relDir+"/"+e.Name())]; ok {
				continue
			}
			if err := r.fs.Remove(filepath.Join(dir, e.Name())); err != nil {
				log.Debug().Err(err).Msg("screenscraper: unused media not removed")
			}
		}
	}
}

// checkDownload vets a finished download and returns its file extension.
// The file is already on disk, so the free-space check is that the reserve
// is still intact.
func (r *run) checkDownload(kind *mediaKind, head []byte, n int64, err error) (string, error) {
	if err != nil {
		r.gate.refuse(err)
		return "", err
	}
	if n < minMediaBytes {
		return "", fmt.Errorf("%w: short reply", errBadMedia)
	}
	mime := http.DetectContentType(head)
	ext, ok := fileTypes[mime]
	if !ok {
		return "", fmt.Errorf("%w: unsupported file type", errBadMedia)
	}
	if !kind.accepts(mime) {
		return "", fmt.Errorf("%w: %s is not a %s file", errBadMedia, mime, kind.name)
	}
	if !r.hasSpaceFor(0) {
		return "", errLowSpace
	}
	return ext, nil
}

// hasSpaceFor reports whether the folder can take size more bytes and keep
// freeSpaceFloor free. Once it cannot, downloads stop for the run.
func (r *run) hasSpaceFor(size uint64) bool {
	if r.freeSpace == nil {
		return true
	}
	free, err := r.freeSpace(r.root)
	if err != nil || free >= freeSpaceFloor && free-freeSpaceFloor >= size {
		return true
	}
	log.Warn().Uint64("freeMB", free/(1024*1024)).Msg("screenscraper: not enough free space for media")
	return false
}
