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

package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/rs/zerolog/log"
)

// MaxRemoteObjectFetchBytes caps the size of a single object fetched with
// FetchRemoteObject. Callers fetch small device files such as arcade card
// images, never whole backups.
const MaxRemoteObjectFetchBytes int64 = 1 << 20

// FetchRemoteObject downloads one content-addressed object from the linked
// account's remote backup storage and writes it to destination. The bytes
// are verified against hash and size before an atomic rename, so destination
// is either the verified object or untouched.
//
// It returns ErrRemoteObjectNotFound when the server has no live copy of the
// object, and an error matching IsRemoteUnlinkedError when the device has no
// usable link. Other failures wrap the underlying error.
func (m *Manager) FetchRemoteObject(ctx context.Context, hash string, size int64, destination string) error {
	if !isContentHash(hash) {
		return fmt.Errorf("invalid remote object hash %q", hash)
	}
	if size <= 0 || size > MaxRemoteObjectFetchBytes {
		return fmt.Errorf("invalid remote object size %d", size)
	}
	if destination == "" {
		return errors.New("remote object destination is empty")
	}
	client, err := m.newRemoteClient()
	if err != nil {
		return err
	}
	packs, err := locateRemotePacks(ctx, client, map[string]int64{hash: size})
	if err != nil {
		return fmt.Errorf("locating remote object %s: %w", hash, err)
	}
	// locateRemotePacks guarantees the one requested object is located
	// exactly once, so exactly one pack holds exactly one object.
	if len(packs) != 1 || len(packs[0].Objects) != 1 {
		return fmt.Errorf("remote locate returned an unexpected layout for %s", hash)
	}
	pack := &packs[0]

	if mkdirErr := os.MkdirAll(m.backupDir(), 0o750); mkdirErr != nil {
		return fmt.Errorf("creating backup directory: %w", mkdirErr)
	}
	free, err := helpers.FreeDiskSpace(m.backupDir())
	if err != nil {
		return fmt.Errorf("checking remote object staging space: %w", err)
	}
	//nolint:gosec // pack.SizeBytes is validated positive and capped by locateRemotePacks.
	if uint64(pack.SizeBytes) > free {
		return fmt.Errorf("insufficient disk space to stage remote object: need %d bytes", pack.SizeBytes)
	}
	// The restore staging prefix lets a crash's leftovers be swept with
	// every other stale staging directory.
	stagingDir, err := os.MkdirTemp(m.backupDir(), remoteRestoreStagingPrefix)
	if err != nil {
		return fmt.Errorf("creating remote object staging directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(stagingDir); removeErr != nil {
			log.Warn().Err(removeErr).Str("dir", stagingDir).Msg("failed to remove remote object staging directory")
		}
	}()

	destDir := filepath.Dir(destination)
	if mkdirErr := os.MkdirAll(destDir, 0o750); mkdirErr != nil {
		return fmt.Errorf("creating remote object destination directory: %w", mkdirErr)
	}
	return client.withDownloadedPack(ctx, pack, stagingDir, func(packFile *os.File) error {
		return writeRemoteObjectAtomically(packFile, &pack.Objects[0], destination)
	})
}

// writeRemoteObjectAtomically writes one verified pack object to a temporary
// file beside destination and renames it into place. The temporary file is
// removed on any failure.
func writeRemoteObjectAtomically(packFile *os.File, ref *remotePackObjectRef, destination string) error {
	out, err := os.CreateTemp(filepath.Dir(destination), "."+filepath.Base(destination)+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating remote object temporary file: %w", err)
	}
	tmpPath := out.Name()
	writeErr := writePackObject(packFile, ref, out)
	if closeErr := out.Close(); writeErr == nil && closeErr != nil {
		writeErr = fmt.Errorf("closing remote object temporary file: %w", closeErr)
	}
	if writeErr == nil {
		if renameErr := os.Rename(tmpPath, destination); renameErr != nil {
			writeErr = fmt.Errorf("moving remote object into place: %w", renameErr)
		}
	}
	if writeErr != nil {
		if removeErr := os.Remove(tmpPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			log.Warn().Err(removeErr).Str("path", tmpPath).Msg("failed to remove remote object temporary file")
		}
		return writeErr
	}
	return nil
}

// isContentHash reports whether hash is a lowercase hex sha256 digest.
func isContentHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	for i := range len(hash) {
		c := hash[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
