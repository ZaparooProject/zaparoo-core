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

// Package gentleman is the shared, cross-platform client for the Gentleman
// frontend's local remote API. Windows registers it as the "Gentleman"
// launcher; the package itself has no OS-specific code.
package gentleman

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
)

const (
	// LauncherID identifies the Gentleman launcher to users and in ActiveMedia.
	LauncherID = "Gentleman"
	// DefaultServerURL is where Gentleman listens when no server_url is set.
	DefaultServerURL = "http://127.0.0.1:8755"

	appName           = "Gentleman"
	apiName           = "Gentleman Remote API"
	supportedMajor    = "0"
	applicationSystem = "Application"
	maxSystemLength   = 128
)

// ErrInvalidPath reports a path that is not a valid gentleman:// virtual path.
var ErrInvalidPath = errors.New("invalid Gentleman path")

// Target is a parsed gentleman:// path. Launcher is the menu-relative launcher
// .json path that is the path's identity; Game is the ROM-relative path (or the
// item name for applications and shortcuts) with segments joined by "/".
type Target struct {
	Launcher string
	Game     string
	Segments []string
}

// ValidLauncherPath reports whether p is a usable Gentleman launcher identity:
// a menu-relative .json path using "/" separators with no parent-directory,
// absolute, or drive-qualified segments.
func ValidLauncherPath(p string) bool {
	if p == "" || len(p) > 1024 || !utf8.ValidString(p) {
		return false
	}
	if strings.ContainsAny(p, `\:`) || strings.HasPrefix(p, "/") {
		return false
	}
	if !strings.HasSuffix(strings.ToLower(p), ".json") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if !virtualpath.ValidSegment(part) {
			return false
		}
	}
	return true
}

// GamePath builds the gentleman:// virtual path for a launcher and its ROM
// segments (or the single application item name).
func GamePath(launcher string, segments []string) (string, error) {
	if !ValidLauncherPath(launcher) {
		return "", ErrInvalidPath
	}
	path, err := virtualpath.CreateVirtualPathSegments(shared.SchemeGentleman, launcher, segments)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidPath, err)
	}
	return path, nil
}

// ParseGamePath parses a gentleman:// virtual path back into its launcher and
// game segments.
func ParseGamePath(path string) (Target, error) {
	res, err := virtualpath.ParseVirtualPathSegments(path)
	switch {
	case err != nil:
		return Target{}, fmt.Errorf("%w: %w", ErrInvalidPath, err)
	case !strings.EqualFold(res.Scheme, shared.SchemeGentleman):
		return Target{}, fmt.Errorf("%w: scheme is not %s", ErrInvalidPath, shared.SchemeGentleman)
	case !ValidLauncherPath(res.ID):
		return Target{}, fmt.Errorf("%w: invalid launcher path", ErrInvalidPath)
	}
	return Target{
		Launcher: res.ID,
		Game:     strings.Join(res.Segments, "/"),
		Segments: res.Segments,
	}, nil
}

// MapSystem maps a Gentleman system string to a Zaparoo system ID. Gentleman's
// picker offers exactly the Zaparoo system IDs plus "Application". Hand-edited
// files may hold anything else: a Zaparoo system name or alias still maps, as
// LookupSystem accepts those, and any other value is not indexed.
func MapSystem(system string) (string, bool) {
	s := strings.TrimSpace(system)
	if s == "" || len(s) > maxSystemLength || virtualpath.ContainsControlChar(s) {
		return "", false
	}
	// Gentleman's "Application" entries are PC media, not the Zaparoo
	// "Application" system; check it before LookupSystem, which would match
	// that system instead.
	if strings.EqualFold(s, applicationSystem) {
		return systemdefs.SystemPC, true
	}
	if sys, err := systemdefs.LookupSystem(s); err == nil {
		return sys.ID, true
	}
	return "", false
}
