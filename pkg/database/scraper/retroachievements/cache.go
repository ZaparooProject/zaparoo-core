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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// listMaxAge is how long a stored game list is used before it is fetched
// again.
const listMaxAge = 7 * 24 * time.Hour

// listPath is where one console's game list is kept. Another server's lists
// are kept apart, since its game IDs need not be the public server's.
func (r *run) listPath(consoleID int) string {
	name := "gamelist-" + strconv.Itoa(consoleID) + ".json"
	if r.client.base != config.DefaultRetroAchievementsBaseURL {
		sum := sha256.Sum256([]byte(r.client.base))
		name = "gamelist-" + hex.EncodeToString(sum[:6]) + "-" + strconv.Itoa(consoleID) + ".json"
	}
	return filepath.Join(r.cacheDir, name)
}

// gameList returns a console's games with their hashes: the stored copy
// while it is less than a week old and the run is not forced, else a fresh
// one. A failed fetch falls back to the stored copy, whatever its age, unless
// the failure ends the run.
func (r *run) gameList(ctx context.Context, consoleID int) ([]listEntry, error) {
	p := r.listPath(consoleID)
	st, statErr := r.fs.Stat(p)
	stored := statErr == nil && !st.IsDir()
	if stored && !r.opts.Force && r.clock.Since(st.ModTime()) < listMaxAge {
		if list, err := r.readList(p); err == nil {
			return list, nil
		}
		log.Debug().Int("console", consoleID).Msg("retroachievements: stored game list unreadable; fetching")
	}
	body, err := r.client.gameListBody(ctx, consoleID)
	var list []listEntry
	if err == nil {
		list, err = parseGameList(body)
	}
	if err == nil {
		if werr := r.writeList(p, body); werr != nil {
			log.Warn().Err(werr).Int("console", consoleID).Msg("retroachievements: game list not stored")
		}
		return list, nil
	}
	if fatal(err) || ctx.Err() != nil || !stored {
		return nil, err
	}
	old, rerr := r.readList(p)
	if rerr != nil {
		return nil, err
	}
	log.Warn().Err(err).Int("console", consoleID).
		Msg("retroachievements: game list fetch failed; using the stored copy")
	return old, nil
}

func (r *run) readList(p string) ([]listEntry, error) {
	f, err := r.fs.Open(p)
	if err != nil {
		return nil, fmt.Errorf("open game list: %w", err)
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, maxReplyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read game list: %w", err)
	}
	if len(body) > maxReplyBytes {
		return nil, errors.New("stored game list too large")
	}
	return parseGameList(body)
}

// writeList stores a game list through a temporary file, so a crash never
// leaves half a list, and dates it by the run's clock.
func (r *run) writeList(p string, body []byte) error {
	if err := r.fs.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return fmt.Errorf("create cache folder: %w", err)
	}
	part := p + ".part"
	if err := afero.WriteFile(r.fs, part, body, 0o600); err != nil {
		_ = r.fs.Remove(part)
		return fmt.Errorf("write game list: %w", err)
	}
	if err := r.fs.Rename(part, p); err != nil {
		_ = r.fs.Remove(part)
		return fmt.Errorf("store game list: %w", err)
	}
	now := r.clock.Now()
	if err := r.fs.Chtimes(p, now, now); err != nil {
		return fmt.Errorf("date game list: %w", err)
	}
	return nil
}
