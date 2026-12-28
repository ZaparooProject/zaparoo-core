//go:build darwin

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
	"os/exec"
	"time"
)

const (
	codesignPath = "/usr/bin/codesign"

	// codesignTimeout bounds one codesign run. A deep verify of the bundle
	// hashes every file in it, which takes a few seconds on the slowest Mac.
	codesignTimeout = 2 * time.Minute
)

// codesignChecker asks the system codesign tool.
type codesignChecker struct{}

func defaultBundleChecker() bundleSignatureChecker {
	return codesignChecker{}
}

func (codesignChecker) identity(ctx context.Context, path string) (signingIdentity, error) {
	out, err := runCodesign(ctx, "-d", "--verbose=4", "--", path)
	if err != nil {
		return signingIdentity{}, err
	}
	return parseCodesignIdentity(out)
}

func (codesignChecker) verify(ctx context.Context, path string, want signingIdentity) error {
	requirement, err := designatedRequirement(want)
	if err != nil {
		return err
	}
	_, err = runCodesign(ctx, "--verify", "--deep", "--strict", "-R", "="+requirement, "--", path)
	return err
}

// runCodesign runs codesign and returns what it printed. codesign writes its
// display output to stderr, so both streams go to one capped buffer.
func runCodesign(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, codesignTimeout)
	defer cancel()

	//nolint:gosec // fixed system tool; the path arguments are bundles this package located or created
	cmd := exec.CommandContext(ctx, codesignPath, args...)
	var out cappedBuilder
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = probeWaitDelay
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("codesign %s: %w (%s)", args[0], err, clip(out.String(), 512))
	}
	return out.String(), nil
}
