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

package arcadecards

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
)

// maxCardFileSize bounds a card file read from disk. It covers the largest
// save file a card is spliced into.
const maxCardFileSize = 1 << 20

// ledger is what a session changed on disk, written before the change, so a
// crash or power cut can be undone at the next start.
type ledger struct {
	Family string        `json:"family"`
	Files  []ledgerFile  `json:"files"`
	Aside  []string      `json:"aside"`
	Owners []ledgerOwner `json:"owners"`
}

type ledgerFile struct {
	Region   *arcadecard.Region `json:"region,omitempty"`
	Path     string             `json:"path"`
	Placed   string             `json:"placed"`
	Original []byte             `json:"original,omitempty"`
	Seat     int                `json:"seat"`
	Aside    bool               `json:"aside,omitempty"`
}

type ledgerOwner struct {
	UID      string `json:"uid"`
	ReaderID string `json:"readerId"`
	Seat     int    `json:"seat"`
	Revision uint64 `json:"revision"`
}

func (m *Manager) ledgerPath() string {
	return filepath.Join(m.dir(), ledgerName)
}

func (m *Manager) writeLedger(l *ledger) error {
	data, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("encode arcade card ledger: %w", err)
	}
	if err := m.d.Fs.MkdirAll(m.dir(), 0o750); err != nil {
		return fmt.Errorf("create cards directory: %w", err)
	}
	if err := pathutil.WriteFileAtomic(m.d.Fs, m.ledgerPath(), data, 0o600); err != nil {
		return fmt.Errorf("write arcade card ledger: %w", err)
	}
	return nil
}

func (m *Manager) readLedger() (*ledger, error) {
	data, err := m.readFile(m.ledgerPath())
	if err != nil {
		return nil, err
	}
	var l ledger
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("decode arcade card ledger: %w", err)
	}
	return &l, nil
}

func (m *Manager) removeLedger() {
	if err := m.d.Fs.Remove(m.ledgerPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		logErr(err, "could not remove arcade card ledger")
	}
}

// readFile reads a card file or the ledger, refusing one too large to be
// either.
func (m *Manager) readFile(path string) ([]byte, error) {
	f, err := m.d.Fs.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxCardFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if len(data) > maxCardFileSize {
		return nil, fmt.Errorf("%s is too large for a card file", filepath.Base(path))
	}
	return data, nil
}

func (m *Manager) exists(path string) bool {
	_, err := m.d.Fs.Stat(path)
	return err == nil
}

// readCard returns the card held in a file: the whole file, or its region.
// A missing file holds no card.
func (m *Manager) readCard(f *platforms.ArcadeCardFile) (data []byte, found bool, err error) {
	data, err = m.readFile(f.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if f.Region != nil {
		card, extractErr := f.Region.Extract(data)
		if extractErr != nil {
			return nil, false, fmt.Errorf("read card region: %w", extractErr)
		}
		return card, true, nil
	}
	return data, true, nil
}

// putCard writes data into a card file; nil for a blank card removes a
// whole-file card and clears a region.
func (m *Manager) putCard(f *platforms.ArcadeCardFile, data []byte) error {
	if f.Region == nil {
		if data == nil {
			if err := m.d.Fs.Remove(f.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove card file: %w", err)
			}
			return nil
		}
		if err := m.d.Fs.MkdirAll(filepath.Dir(f.Path), 0o750); err != nil {
			return fmt.Errorf("create card folder: %w", err)
		}
		if err := pathutil.WriteFileAtomic(m.d.Fs, f.Path, data, 0o644); err != nil {
			return fmt.Errorf("write card file: %w", err)
		}
		return nil
	}
	file, err := m.readFile(f.Path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	spliced, err := f.Region.Splice(file, data)
	if err != nil {
		return fmt.Errorf("splice card: %w", err)
	}
	if err := m.d.Fs.MkdirAll(filepath.Dir(f.Path), 0o750); err != nil {
		return fmt.Errorf("create card folder: %w", err)
	}
	if err := pathutil.WriteFileAtomic(m.d.Fs, f.Path, spliced, 0o644); err != nil {
		return fmt.Errorf("write card file: %w", err)
	}
	return nil
}

func (m *Manager) moveAside(path string) (bool, error) {
	if !m.exists(path) {
		return false, nil
	}
	aside := path + asideSuffix
	if m.exists(aside) {
		// A copy already aside is the player's own file from a session
		// that never finished; it is the one to keep.
		if err := m.d.Fs.Remove(path); err != nil {
			return false, fmt.Errorf("remove card file: %w", err)
		}
		return true, nil
	}
	if err := m.d.Fs.Rename(path, aside); err != nil {
		return false, fmt.Errorf("move card file aside: %w", err)
	}
	return true, nil
}

func (m *Manager) putBack(path string) error {
	aside := path + asideSuffix
	if !m.exists(aside) {
		return nil
	}
	if err := m.d.Fs.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove session card file: %w", err)
	}
	if err := m.d.Fs.Rename(aside, path); err != nil {
		return fmt.Errorf("put card file back: %w", err)
	}
	return nil
}

// place prepares the files of a seat for data and records what it changed
// in l. Files already recorded keep their first record, so a swap never
// loses the player's own file.
func (m *Manager) place(l *ledger, files []platforms.ArcadeCardFile, data []byte) error {
	placed := ""
	if data != nil {
		placed = hashOf(data)
	}
	for i := range files {
		f := &files[i]
		entry := findLedgerFile(l, f.Path)
		if entry == nil {
			lf := ledgerFile{Path: f.Path, Seat: f.Seat, Region: f.Region}
			if f.Region != nil {
				orig, _, err := m.readCard(f)
				if err != nil {
					return err
				}
				if orig == nil {
					orig = make([]byte, f.Region.Size)
				}
				lf.Original = orig
			} else {
				lf.Aside = m.exists(f.Path)
			}
			l.Files = append(l.Files, lf)
			entry = &l.Files[len(l.Files)-1]
			// Recorded before the file is touched, so a crash part way
			// through still knows to put it back.
			if err := m.writeLedger(l); err != nil {
				return err
			}
			if f.Region == nil {
				if _, err := m.moveAside(f.Path); err != nil {
					return err
				}
			}
		}
		entry.Placed = placed
		if err := m.putCard(f, data); err != nil {
			return err
		}
	}
	return m.writeLedger(l)
}

func findLedgerFile(l *ledger, path string) *ledgerFile {
	for i := range l.Files {
		if l.Files[i].Path == path {
			return &l.Files[i]
		}
	}
	return nil
}

// restore puts every file a session changed back as it was. It keeps going
// past a failure so one stuck file does not strand the others, and leaves
// the ledger in place when anything failed so the next start tries again.
func (m *Manager) restore(l *ledger) error {
	var errs []error
	for i := range l.Files {
		lf := &l.Files[i]
		f := platforms.ArcadeCardFile{Path: lf.Path, Region: lf.Region, Seat: lf.Seat}
		if lf.Region != nil {
			if m.exists(lf.Path) {
				errs = append(errs, m.putCard(&f, lf.Original))
			}
			continue
		}
		if lf.Aside {
			errs = append(errs, m.putBack(lf.Path))
			continue
		}
		errs = append(errs, m.putCard(&f, nil))
	}
	for _, p := range l.Aside {
		errs = append(errs, m.putBack(p))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	m.removeLedger()
	return nil
}

// changedCard returns the card a file holds when it is not what Core put
// there.
func (m *Manager) changedCard(lf *ledgerFile) ([]byte, bool) {
	f := platforms.ArcadeCardFile{Path: lf.Path, Region: lf.Region, Seat: lf.Seat}
	data, ok, err := m.readCard(&f)
	if err != nil || !ok {
		return nil, false
	}
	if lf.Region != nil && bytes.Equal(data, make([]byte, lf.Region.Size)) && lf.Placed == "" {
		return nil, false
	}
	if hashOf(data) == lf.Placed {
		return nil, false
	}
	return data, true
}
