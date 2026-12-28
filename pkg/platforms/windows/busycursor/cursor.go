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

package busycursor

import (
	"fmt"
	"path/filepath"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// api is the platform-specific cursor work Cursor drives.
type api interface {
	// pointerShowing reports whether the pointer is visible.
	pointerShowing() bool
	// arrowBlank reports whether the system arrow draws no pixels.
	arrowBlank() (bool, error)
	// setArrowBusy replaces the system arrow with the busy cursor.
	setArrowBusy() error
	// restoreCursors reloads the user's system cursors.
	restoreCursors() error
}

// Cursor swaps the system arrow for the busy cursor while a launch runs.
// A marker file exists from just before the arrow is swapped until it is
// restored, so a crashed session can restore the pointer on the next start.
type Cursor struct {
	api    api
	fs     afero.Fs
	marker string
	mu     syncutil.Mutex
	busy   bool
	closed bool
}

func newCursor(a api, fs afero.Fs, marker string) *Cursor {
	return &Cursor{api: a, fs: fs, marker: marker}
}

// Show swaps the arrow for the busy cursor. It does nothing when the cursor
// is already busy, the pointer is hidden, the arrow is already blank, the
// marker cannot be written or the swap fails.
func (c *Cursor) Show() {
	if c == nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.busy || c.closed {
		return
	}
	if !c.api.pointerShowing() {
		log.Debug().Msg("pointer is hidden; not showing the busy cursor")
		return
	}
	blank, err := c.api.arrowBlank()
	if err != nil {
		log.Debug().Err(err).Msg("cannot tell whether the arrow is blank; not showing the busy cursor")
		return
	}
	if blank {
		log.Debug().Msg("the arrow is already blank; not showing the busy cursor")
		return
	}
	if err := c.writeMarker(); err != nil {
		log.Warn().Err(err).Msg("cannot write the busy cursor marker")
		return
	}
	if err := c.api.setArrowBusy(); err != nil {
		log.Warn().Err(err).Msg("cannot swap the pointer for the busy cursor")
		_ = c.fs.Remove(c.marker)
		return
	}
	c.busy = true
}

func (c *Cursor) writeMarker() error {
	if err := c.fs.MkdirAll(filepath.Dir(c.marker), 0o750); err != nil {
		return fmt.Errorf("create the marker directory: %w", err)
	}
	if err := afero.WriteFile(c.fs, c.marker, nil, 0o600); err != nil {
		return fmt.Errorf("write the busy cursor marker: %w", err)
	}
	return nil
}

// Hide restores the system cursors and removes the marker. When the restore
// fails it keeps the marker and the busy state, so the next Hide or start
// retries.
func (c *Cursor) Hide() {
	if c == nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.hideLocked()
}

// Close restores the cursors like Hide and stops later Show calls from
// swapping the arrow, so a launch timer firing during shutdown cannot leave
// the pointer busy.
func (c *Cursor) Close() {
	if c == nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.closed = true
	c.hideLocked()
}

func (c *Cursor) hideLocked() {
	if !c.busy {
		return
	}
	if err := c.api.restoreCursors(); err != nil {
		log.Warn().Err(err).Msg("cannot restore the system cursors")
		return
	}
	_ = c.fs.Remove(c.marker)
	c.busy = false
}

// RecoverStale restores the cursors and removes the marker a crashed
// session left behind. It does nothing when no marker exists. When the
// restore fails it keeps the marker and treats the arrow as still busy, so a
// later Hide retries and Show leaves the marker alone.
func (c *Cursor) RecoverStale() {
	if c == nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, err := c.fs.Stat(c.marker); err != nil {
		return
	}
	if err := c.api.restoreCursors(); err != nil {
		log.Warn().Err(err).Msg("cannot restore the system cursors")
		c.busy = true
		return
	}
	_ = c.fs.Remove(c.marker)
	log.Info().Msg("restored the pointer left busy by the last session")
}
