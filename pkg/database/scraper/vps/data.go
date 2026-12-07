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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/mediastore"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	// dbPath and stampPath are the database file and its change stamp, under
	// the base URL.
	dbPath    = "/db/vpsdb.json"
	stampPath = "/lastUpdated.json"
	// dbName and stampName are the stored copies.
	dbName    = "vpsdb.json"
	stampName = "vpsdb.stamp"
	// dbMaxBytes bounds the database file. It is about 8 MB.
	dbMaxBytes int64 = 128 << 20
	// stampMaxBytes bounds the change stamp, a millisecond time.
	stampMaxBytes = 64
	// maxGames bounds how many games are read. There are under 3,000.
	maxGames = 100_000
	// maxFiles bounds how many files of one kind a game keeps.
	maxFiles = 256
)

// errDBSpace means the database would not fit on disk.
var errDBSpace = errors.New("vps: not enough free space for the database")

// rawGame is one game as the database file has it. Only the fields used are
// read; the rest are skipped.
type rawGame struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Manufacturer string    `json:"manufacturer"`
	Type         string    `json:"type"`
	MPU          string    `json:"MPU"` //nolint:tagliatelle // the database's own field name
	IPDBURL      string    `json:"ipdbUrl"`
	ImgURL       string    `json:"imgUrl"`
	Theme        []string  `json:"theme"`
	Designers    []string  `json:"designers"`
	TableFiles   []rawFile `json:"tableFiles"`
	B2SFiles     []rawFile `json:"b2sFiles"`
	Year         int       `json:"year"`
	Players      int       `json:"players"`
}

// rawFile is one file listed for a game: a table or a backglass.
type rawFile struct {
	ImgURL      string `json:"imgUrl"`
	TableFormat string `json:"tableFormat"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// dataStore keeps the database file on disk.
type dataStore struct {
	fs        afero.Fs
	client    *client
	freeSpace func(string) (uint64, error)
	dir       string
	base      string
}

// load returns the games of an up-to-date database. The stored copy is used
// when the server's change stamp matches it, or when the server cannot be
// reached; force downloads it again regardless.
func (d *dataStore) load(ctx context.Context, force bool) ([]rawGame, error) {
	if err := d.fs.MkdirAll(d.dir, 0o750); err != nil {
		return nil, fmt.Errorf("vps: create data folder: %w", err)
	}
	dbFile := filepath.Join(d.dir, dbName)
	stored := d.exists(dbFile)
	stamp, err := d.remoteStamp(ctx)
	if err != nil {
		if stored && ctx.Err() == nil {
			log.Warn().Err(err).Msg("vps: database not checked for changes, using the stored copy")
			return d.parseFile(dbFile)
		}
		return nil, err
	}
	if stored && !force && stamp == d.storedStamp() {
		games, parseErr := d.parseFile(dbFile)
		if parseErr == nil {
			log.Debug().Msg("vps: database unchanged")
			return games, nil
		}
		log.Warn().Err(parseErr).Msg("vps: stored database unreadable, downloading it again")
	}
	games, err := d.fetch(ctx, dbFile, stamp)
	if err != nil {
		if stored && ctx.Err() == nil {
			log.Warn().Err(err).Msg("vps: database not updated, using the stored copy")
			return d.parseFile(dbFile)
		}
		return nil, err
	}
	return games, nil
}

// remoteStamp reads the server's change stamp.
func (d *dataStore) remoteStamp(ctx context.Context) (string, error) {
	body, err := d.client.readAll(ctx, d.base+stampPath, "change stamp", stampMaxBytes)
	if err != nil {
		return "", err
	}
	stamp, ok := parseStamp(body)
	if !ok {
		return "", errors.New("vps: change stamp is not a number")
	}
	return stamp, nil
}

// parseStamp reads a change stamp: a positive whole number.
func parseStamp(b []byte) (string, bool) {
	s := strings.TrimSpace(string(b))
	if s == "" || len(s) > 20 {
		return "", false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return "", false
	}
	return strconv.FormatInt(n, 10), true
}

func (d *dataStore) storedStamp() string {
	f, err := d.fs.Open(filepath.Join(d.dir, stampName))
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, stampMaxBytes+1))
	if err != nil || len(b) > stampMaxBytes {
		return ""
	}
	stamp, _ := parseStamp(b)
	return stamp
}

// fetch downloads the database to a partial file, reads it, and only then
// puts it in place of the stored copy, so a broken download never replaces
// a good one.
func (d *dataStore) fetch(ctx context.Context, dbFile, stamp string) ([]rawGame, error) {
	if err := d.space(); err != nil {
		return nil, err
	}
	part := dbFile + ".part"
	if err := d.writePart(ctx, part); err != nil {
		_ = d.fs.Remove(part)
		return nil, err
	}
	games, err := d.parseFile(part)
	if err != nil {
		_ = d.fs.Remove(part)
		return nil, err
	}
	// The old stamp goes first, so a failed rename never pairs the old
	// database with the new stamp.
	stampFile := filepath.Join(d.dir, stampName)
	_ = d.fs.Remove(stampFile)
	if err := d.fs.Rename(part, dbFile); err != nil {
		_ = d.fs.Remove(part)
		return nil, fmt.Errorf("vps: store database: %w", err)
	}
	if err := afero.WriteFile(d.fs, stampFile, []byte(stamp), 0o600); err != nil {
		log.Debug().Err(err).Msg("vps: database change stamp not stored")
	}
	log.Info().Int("games", len(games)).Msg("vps: database downloaded")
	return games, nil
}

// space checks the database fits above the free space floor. Unknown free
// space is not a reason to refuse; the write still fails on a full disk.
func (d *dataStore) space() error {
	if d.freeSpace == nil {
		return nil
	}
	free, err := d.freeSpace(d.dir)
	if err != nil {
		return nil //nolint:nilerr // the download itself still fails on a full disk
	}
	if free < uint64(dbMaxBytes)+mediastore.FreeSpaceFloor {
		return errDBSpace
	}
	return nil
}

func (d *dataStore) writePart(ctx context.Context, part string) error {
	f, err := d.fs.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("vps: create database file: %w", err)
	}
	_, _, err = d.client.download(ctx, d.base+dbPath, "database", "application/json", dbMaxBytes, f)
	if closeErr := f.Close(); err == nil && closeErr != nil {
		err = fmt.Errorf("vps: write database file: %w", closeErr)
	}
	return err
}

func (d *dataStore) exists(p string) bool {
	st, err := d.fs.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func (d *dataStore) parseFile(p string) ([]rawGame, error) {
	f, err := d.fs.Open(p)
	if err != nil {
		return nil, fmt.Errorf("vps: open database: %w", err)
	}
	defer func() { _ = f.Close() }()
	return parseGames(io.LimitReader(f, dbMaxBytes+1))
}

// parseGames reads the database: a JSON array of games, decoded one at a
// time so the whole file is never held as one value. A field of the wrong
// type is left empty; anything else malformed fails the whole file.
func parseGames(r io.Reader) ([]rawGame, error) {
	dec := json.NewDecoder(r)
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("vps: read database: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '[' {
		return nil, errors.New("vps: database is not a list of games")
	}
	var games []rawGame
	for dec.More() {
		if len(games) >= maxGames {
			return nil, fmt.Errorf("vps: database has more than %d games", maxGames)
		}
		var g rawGame
		if err = dec.Decode(&g); err != nil {
			var typeErr *json.UnmarshalTypeError
			if !errors.As(err, &typeErr) {
				return nil, fmt.Errorf("vps: read database: %w", err)
			}
		}
		if len(g.TableFiles) > maxFiles {
			g.TableFiles = g.TableFiles[:maxFiles]
		}
		if len(g.B2SFiles) > maxFiles {
			g.B2SFiles = g.B2SFiles[:maxFiles]
		}
		games = append(games, g)
	}
	tok, err = dec.Token()
	if err != nil {
		return nil, fmt.Errorf("vps: read database: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != ']' {
		return nil, errors.New("vps: database is not a list of games")
	}
	// Anything after the list means the file is not the database, so a
	// stored copy is kept rather than replaced.
	if _, err = dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("vps: database has data after the list of games")
	}
	return games, nil
}
