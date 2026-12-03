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
	"crypto/md5"  //nolint:gosec // ScreenScraper identifies files by MD5
	"crypto/sha1" //nolint:gosec // ScreenScraper identifies files by SHA1
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/rs/zerolog/log"
)

// maxHashBytes is the largest file hashed. Bigger files match by name and
// size only.
const maxHashBytes = 128 << 20

// fileInfo is what the match ladder knows about a row's file.
type fileInfo struct {
	name  string
	stat  string
	crc   string
	md5   string
	sha1  string
	size  int64
	found bool
	dir   bool
	// hashed is set when the hashes were computed in this run and need
	// storing.
	hashed bool
}

// propText returns the text of a row's first property of one type.
func propText(props []database.MediaProperty, value tags.TagValue) string {
	typeTag := tags.PropertyTypeTag(value)
	for i := range props {
		if props[i].TypeTag == typeTag {
			return strings.TrimSpace(props[i].Text)
		}
	}
	return ""
}

// inspect stats a row's file and hashes it when allowed. Stored hashes are
// reused while the file's size and modification time are unchanged.
func (r *run) inspect(row *database.MediaWithFullPath, props []database.MediaProperty) fileInfo {
	info := fileInfo{name: path.Base(row.Path)}
	st, err := r.fs.Stat(row.Path)
	if err != nil {
		return info
	}
	info.found = true
	if st.IsDir() {
		info.dir = true
		return info
	}
	info.size = st.Size()
	info.stat = strconv.FormatInt(st.Size(), 10) + ":" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
	if !r.hashing || info.size <= 0 || info.size > maxHashBytes {
		return info
	}
	if propText(props, tags.TagPropertyHashStat) == info.stat {
		info.crc = propText(props, tags.TagPropertyHashCRC32)
		info.md5 = propText(props, tags.TagPropertyHashMD5)
		info.sha1 = propText(props, tags.TagPropertyHashSHA1)
		if info.crc != "" && info.md5 != "" && info.sha1 != "" {
			return info
		}
	}
	if err := r.hashFile(row.Path, &info); err != nil {
		log.Debug().Err(err).Str("path", row.Path).Msg("screenscraper: file not hashed")
		info.crc, info.md5, info.sha1 = "", "", ""
	}
	return info
}

func (r *run) hashFile(p string, info *fileInfo) error {
	f, err := r.fs.Open(p)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = f.Close() }()
	c, m, s := crc32.NewIEEE(), md5.New(), sha1.New() //nolint:gosec // identification, not security
	n, err := io.Copy(io.MultiWriter(c, m, s), io.LimitReader(f, maxHashBytes+1))
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if n != info.size {
		return errors.New("file changed while hashing")
	}
	info.crc = hex.EncodeToString(c.Sum(nil))
	info.md5 = hex.EncodeToString(m.Sum(nil))
	info.sha1 = hex.EncodeToString(s.Sum(nil))
	info.hashed = true
	return nil
}

// hashProps are the properties that record freshly computed hashes.
func (info *fileInfo) hashProps() []database.MediaProperty {
	if !info.hashed {
		return nil
	}
	prop := func(v tags.TagValue, text string) database.MediaProperty {
		return database.MediaProperty{TypeTag: tags.PropertyTypeTag(v), Text: text}
	}
	return []database.MediaProperty{
		prop(tags.TagPropertyHashCRC32, info.crc),
		prop(tags.TagPropertyHashMD5, info.md5),
		prop(tags.TagPropertyHashSHA1, info.sha1),
		prop(tags.TagPropertyHashStat, info.stat),
	}
}

// matched is a game the ladder found, and whether it was found from the
// file itself, which makes the reply's file regions and languages apply.
type matched struct {
	game   *apiGame
	byFile bool
}

// isDigits reports whether s is a positive decimal ID.
func isDigits(s string) bool {
	if s == "" || len(s) > 12 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// match walks the ladder: a stored ScreenScraper ID, a gamelist game ID,
// the file's hashes with its name and size, its name and size alone, a disc
// serial, and last a title search that only takes an exact title on the
// same system. A miss is ErrNotFound; any other error stops the ladder.
func (r *run) match(
	ctx context.Context, ssSystem int, row *database.MediaWithFullPath,
	props []database.MediaProperty, info *fileInfo,
) (matched, error) {
	lookup := func(q *gameQuery) (*apiGame, error) {
		var game *apiGame
		err := r.request(ctx, func() error {
			got, quota, err := r.client.gameInfo(ctx, q)
			r.gate.set(quota)
			game = got
			return err
		})
		return game, err
	}
	for _, v := range []tags.TagValue{tags.TagPropertyScreenScraperID, tags.TagPropertyXMLGameID} {
		id := propText(props, v)
		if !isDigits(id) {
			continue
		}
		game, err := lookup(&gameQuery{GameID: id, SystemID: ssSystem})
		if err == nil {
			return matched{game: game}, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return matched{}, err
		}
	}
	if info.found {
		q := &gameQuery{
			RomName: info.name, RomType: "rom", SystemID: ssSystem, Size: info.size,
			CRC: info.crc, MD5: info.md5, SHA1: info.sha1,
		}
		if info.dir {
			q.RomType = "dossier"
		}
		game, err := lookup(q)
		if err == nil {
			return matched{game: game, byFile: true}, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return matched{}, err
		}
		if serial := propText(props, tags.TagPropertyGameID); serial != "" {
			game, err := lookup(&gameQuery{
				Serial: serial, RomName: info.name, RomType: q.RomType, SystemID: ssSystem, Size: max(info.size, 1),
			})
			if err == nil {
				return matched{game: game}, nil
			}
			if !errors.Is(err, ErrNotFound) {
				return matched{}, err
			}
		}
	}
	game, err := r.searchExact(ctx, ssSystem, row)
	if err != nil {
		return matched{}, err
	}
	return matched{game: game}, nil
}

// searchExact searches by the row's title and takes a result only when one
// game on the same system has exactly the row's title.
func (r *run) searchExact(ctx context.Context, ssSystem int, row *database.MediaWithFullPath) (*apiGame, error) {
	if row.TitleSlug == "" {
		return nil, ErrNotFound
	}
	base := path.Base(row.Path)
	title := filetitle.Parse(strings.TrimSuffix(base, path.Ext(base)), false, r.mediaType)
	if title == "" {
		return nil, ErrNotFound
	}
	var games []apiGame
	err := r.request(ctx, func() error {
		got, err := r.client.search(ctx, ssSystem, title)
		games = got
		return err
	})
	if err != nil {
		return nil, err
	}
	var found *apiGame
	for i := range games {
		g := &games[i]
		if num(g.Systeme.ID) != ssSystem || !r.titleMatches(g, row.TitleSlug) {
			continue
		}
		if found != nil && found.ID != g.ID {
			return nil, ErrNotFound // two games share the title
		}
		found = g
	}
	if found == nil {
		return nil, ErrNotFound
	}
	return found, nil
}

func (r *run) titleMatches(g *apiGame, slug string) bool {
	for _, n := range g.Noms {
		if slugs.Slugify(r.mediaType, filetitle.Parse(n.Text, false, r.mediaType)) == slug {
			return true
		}
	}
	return false
}
