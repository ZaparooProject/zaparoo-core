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

package service

import (
	"context"
	"fmt"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio/cdda"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
)

// sourceTracksDir holds the local copies of source root tracks being played.
const sourceTracksDir = "tracks"

// sourceTrackCopyTimeout bounds copying one file, which is read whole
// through the host.
const sourceTrackCopyTimeout = 2 * time.Minute

// sourceTrackResolver plays a source root track from a local copy, since the
// decoders open files by path and a source root file has none. Each play gets
// its own copy under dir, named as the track so tags read from the name stay
// right (see sourceTrackCopyName), and it is removed once playback releases
// it. A cue sheet is copied with the files it plays. Any other path is played
// as it is.
func sourceTrackResolver(
	ctx context.Context,
	copier platforms.SourceFileCopier,
	dir string,
) audio.FileResolver {
	// Copies left by a previous run are never released.
	if err := os.RemoveAll(dir); err != nil {
		log.Warn().Err(err).Str("dir", dir).Msg("clear source track copies")
	}
	return func(playCtx context.Context, path string) (string, func(), error) {
		if !platforms.IsSourcePath(path) {
			return path, func() {}, nil
		}
		// The copy ends with the service or once the track is not wanted.
		copyCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		stopWatch := context.AfterFunc(playCtx, cancel)
		defer stopWatch()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", nil, fmt.Errorf("create source track dir: %w", err)
		}
		playDir, err := os.MkdirTemp(dir, "play-")
		if err != nil {
			return "", nil, fmt.Errorf("create source track copy dir: %w", err)
		}
		release := func() {
			if removeErr := os.RemoveAll(playDir); removeErr != nil {
				log.Warn().Err(removeErr).Str("dir", playDir).Msg("remove source track copy")
			}
		}
		local := filepath.Join(playDir, sourceTrackCopyName(path))
		if err := copySourceFile(copyCtx, copier, path, local); err != nil {
			release()
			return "", nil, fmt.Errorf("copy source track: %w", err)
		}
		if strings.EqualFold(filepath.Ext(local), ".cue") {
			if err := copyCueFiles(copyCtx, copier, path, local); err != nil {
				release()
				return "", nil, fmt.Errorf("copy source cue files: %w", err)
			}
		}
		return local, release, nil
	}
}

func copySourceFile(ctx context.Context, copier platforms.SourceFileCopier, path, dest string) error {
	ctx, cancel := context.WithTimeout(ctx, sourceTrackCopyTimeout)
	defer cancel()
	if err := copier.CopySourceFile(ctx, path, dest); err != nil {
		return fmt.Errorf("copy %s: %w", path, err)
	}
	return nil
}

// copyCueFiles copies the audio files named by the cue sheet at cuePath next
// to its copy at local, where the decoder looks for them.
func copyCueFiles(ctx context.Context, copier platforms.SourceFileCopier, cuePath, local string) error {
	info, err := os.Stat(local)
	if err != nil {
		return fmt.Errorf("stat cue sheet: %w", err)
	}
	if info.Size() > cdda.MaxCueBytes {
		return fmt.Errorf("cue sheet is %d bytes, more than %d", info.Size(), cdda.MaxCueBytes)
	}
	data, err := os.ReadFile(local) //nolint:gosec // Safe: a copy this package made
	if err != nil {
		return fmt.Errorf("read cue sheet: %w", err)
	}
	sheet, err := cdda.ParseCue(data)
	if err != nil {
		return fmt.Errorf("parse cue sheet: %w", err)
	}
	copied := make(map[string]struct{}, len(sheet.Files))
	for i := range sheet.Files {
		file := &sheet.Files[i]
		// The decoder reads only files with audio tracks, and reports one
		// it cannot play itself.
		if !file.Binary || !slices.ContainsFunc(file.Tracks, func(t cdda.CueTrack) bool { return t.Audio }) {
			continue
		}
		if err := cdda.ValidateFileName(file.Name); err != nil {
			return fmt.Errorf("check cue file name: %w", err)
		}
		dest := filepath.Join(filepath.Dir(local), filepath.FromSlash(file.Name))
		if dest == local {
			return fmt.Errorf("cue sheet names itself: %s", file.Name)
		}
		if _, ok := copied[dest]; ok {
			continue
		}
		copied[dest] = struct{}{}
		source, err := platforms.SourcePathBeside(cuePath, file.Name)
		if err != nil {
			return fmt.Errorf("resolve cue file %q: %w", file.Name, err)
		}
		// Sheets written on Windows often name their files in another case.
		if reader, ok := copier.(platforms.SourceRootReader); ok {
			found, exists, err := platforms.FindSourceFile(ctx, reader, source)
			if err != nil {
				return fmt.Errorf("find cue file %q: %w", file.Name, err)
			}
			if !exists {
				return fmt.Errorf("cue file %q: %w", file.Name, os.ErrNotExist)
			}
			source = found
		}
		//nolint:gosec // Safe: ValidateFileName keeps dest below the copy's own folder
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return fmt.Errorf("create cue file dir: %w", err)
		}
		if err := copySourceFile(ctx, copier, source, dest); err != nil {
			return err
		}
	}
	return nil
}

// sourceTrackCopyName names a source track's copy after the track's decoded
// file name, since source path segments are stored percent-escaped. A name
// that decodes to a path separator, a NUL or a dot entry is kept escaped.
func sourceTrackCopyName(path string) string {
	base := pathpkg.Base(path)
	decoded, err := url.PathUnescape(base)
	if err != nil || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\\x00") {
		return base
	}
	return decoded
}
