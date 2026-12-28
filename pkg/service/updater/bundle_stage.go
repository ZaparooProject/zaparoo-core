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

package updater

import (
	"context"
	"fmt"
	"os"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/updater/otameta"
	"github.com/rs/zerolog/log"
)

// stageBundle unpacks a downloaded bundle archive into the install candidate
// beside the installed bundle, then proves it before anything else may touch
// it: the signature first, because nothing from the bundle runs until its
// signer is known, then the version probe.
func (s *stager) stageBundle(
	ctx context.Context, dir, archivePath, ext string, want []byte, version string,
) (*StagedUpdate, error) {
	if ext != otameta.ArchiveExtZip {
		return nil, fmt.Errorf("%w: an app bundle has to arrive as a zip, not %q", ErrArchiveRejected, ext)
	}
	candidate := s.bundle.candidatePath
	if err := removeTree(candidate); err != nil {
		return nil, fmt.Errorf("clearing a previously staged app bundle: %w", err)
	}

	staged, err := s.unpackBundle(ctx, dir, archivePath, want, version)
	if err != nil {
		if rmErr := removeTree(candidate); rmErr != nil {
			log.Warn().Err(rmErr).Str("path", candidate).Msg("could not remove a rejected staged app bundle")
		}
		return nil, err
	}
	return staged, nil
}

func (s *stager) unpackBundle(
	ctx context.Context, dir, archivePath string, want []byte, version string,
) (*StagedUpdate, error) {
	candidate := s.bundle.candidatePath
	s.progress.stage(ProgressVerifying)

	//nolint:gosec // the path is built by this package inside its own staging directory
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, fmt.Errorf("opening the update archive: %w", err)
	}
	defer closeQuietly(f, "update archive")
	size, err := verifyOpenArchive(ctx, f, want)
	if err != nil {
		return nil, err
	}
	if err := extractBundleZip(ctx, f, size, candidate, s.bundleLimits); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("staging the update was cancelled: %w", err)
	}

	if err := verifyStagedBundle(ctx, s.bundle.checker, candidate, s.bundle.running); err != nil {
		return nil, err
	}

	exe := bundleExecutableIn(candidate)
	s.progress.stage(ProgressProbing)
	if err := s.probeBinary(ctx, exe, version); err != nil {
		return nil, err
	}

	log.Info().Str("bundle", candidate).Str("team", s.bundle.running.TeamID).
		Msg("staged app bundle is signed by the running bundle's team")
	return &StagedUpdate{
		Dir:         dir,
		BinaryPath:  exe,
		BundlePath:  candidate,
		ArchivePath: archivePath,
		Version:     version,
	}, nil
}
