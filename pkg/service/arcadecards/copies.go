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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/rs/zerolog/log"
)

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// storeCopy keeps data as a device copy and returns its hash.
func (m *Manager) storeCopy(data []byte) (string, error) {
	hash := hashOf(data)
	p := m.copyPath(hash)
	if existing, err := m.readCopy(hash, int64(len(data))); err == nil && len(existing) == len(data) {
		return hash, nil
	}
	if err := m.d.Fs.MkdirAll(m.dir(), 0o750); err != nil {
		return "", fmt.Errorf("create cards directory: %w", err)
	}
	if err := pathutil.WriteFileAtomic(m.d.Fs, p, data, 0o600); err != nil {
		return "", fmt.Errorf("write device copy: %w", err)
	}
	return hash, nil
}

// readCopy returns the device copy named by hash, checked against its hash
// and size.
func (m *Manager) readCopy(hash string, size int64) ([]byte, error) {
	f, err := m.d.Fs.Open(m.copyPath(hash))
	if err != nil {
		return nil, fmt.Errorf("open device copy: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, arcadecard.MaxReferenceSize+1))
	if err != nil {
		return nil, fmt.Errorf("read device copy: %w", err)
	}
	if int64(len(data)) != size || hashOf(data) != hash {
		return nil, errors.New("device copy does not match its hash")
	}
	return data, nil
}

// cardData returns the bytes of the chosen card: nil for a blank card, the
// card's own data, or the device copy a reference names, fetched from
// another device when this one has none.
func (m *Manager) cardData(ctx context.Context, slot *arcadecard.Slot, family *arcadecard.Family) ([]byte, error) {
	if slot.Blank {
		return nil, nil
	}
	c := &slot.Card
	if !c.Reference {
		if !family.ValidData(c.Data) {
			return nil, fmt.Errorf("%w: %d bytes is not a %s card", arcadecard.ErrInvalid, len(c.Data), family.Name)
		}
		return c.Data, nil
	}
	hash := c.HashHex()
	size := int64(c.Size) //nolint:gosec // bounded by MaxReferenceSize when decoded
	if data, err := m.readCopy(hash, size); err == nil {
		if !family.ValidData(data) {
			return nil, fmt.Errorf("%w: %d bytes is not a %s card", arcadecard.ErrInvalid, len(data), family.Name)
		}
		return data, nil
	}
	if m.d.Fetch == nil {
		return nil, fmt.Errorf("%w: it was saved on another device", ErrMissingCopy)
	}
	if err := m.d.Fs.MkdirAll(m.dir(), 0o750); err != nil {
		return nil, fmt.Errorf("create cards directory: %w", err)
	}
	fetchCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	if err := m.d.Fetch(fetchCtx, hash, size, m.copyPath(hash)); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMissingCopy, err)
	}
	data, err := m.readCopy(hash, size)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMissingCopy, err)
	}
	if !family.ValidData(data) {
		return nil, fmt.Errorf("%w: %d bytes is not a %s card", arcadecard.ErrInvalid, len(data), family.Name)
	}
	log.Info().Str("family", family.ID).Msg("fetched arcade card kept by another device")
	return data, nil
}

// saveRecord keeps data as the newest copy of a card, and removes the copy it
// replaces once no card uses it. Saves run one at a time, so one cannot prune
// a copy another is about to name.
func (m *Manager) saveRecord(uid string, family *arcadecard.Family, data []byte, revision uint64) error {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	return m.saveRecordLocked(uid, family, data, revision)
}

func (m *Manager) saveRecordLocked(uid string, family *arcadecard.Family, data []byte, revision uint64) error {
	hash, err := m.storeCopy(data)
	if err != nil {
		return err
	}
	key := recordKey(uid, family.ID)
	old, hadOld, err := m.d.Store.GetArcadeCard(key)
	if err != nil {
		return fmt.Errorf("read arcade card record: %w", err)
	}
	rec := &Record{
		Key:       key,
		Family:    family.ID,
		Hash:      hash,
		Size:      int64(len(data)),
		Revision:  revision,
		UpdatedAt: m.d.Clock.Now(),
	}
	if err := m.d.Store.SetArcadeCard(rec); err != nil {
		return fmt.Errorf("save arcade card record: %w", err)
	}
	if hadOld && old.Hash != hash {
		m.pruneCopy(old.Hash)
	}
	return nil
}

func (m *Manager) pruneCopy(hash string) {
	inUse, err := m.d.Store.ArcadeCardHashInUse(hash)
	if err != nil || inUse {
		return
	}
	if err := m.d.Fs.Remove(m.copyPath(hash)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Debug().Err(err).Msg("could not remove old arcade card copy")
	}
}

// adopt records a card loaded from a Zaparoo card as the device's newest
// copy when it is newer than what the device holds, so the device always
// has the latest copy of every card it has seen.
func (m *Manager) adopt(uid string, family *arcadecard.Family, data []byte, revision uint64) {
	if data == nil {
		return
	}
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	rec, ok, err := m.d.Store.GetArcadeCard(recordKey(uid, family.ID))
	if err != nil {
		logErr(err, "could not read arcade card record")
		return
	}
	if ok && rec.Revision >= revision {
		return
	}
	if err := m.saveRecordLocked(uid, family, data, revision); err != nil {
		logErr(err, "could not keep a copy of the arcade card")
	}
}
