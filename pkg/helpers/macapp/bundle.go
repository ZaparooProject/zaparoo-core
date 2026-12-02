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

// Package macapp holds the parts of the macOS app bundle that are plain
// logic: finding the bundle Core runs from and the login item that starts
// it. It builds on every OS so its tests run everywhere.
package macapp

import (
	"path/filepath"
	"strings"
)

// BundleID is the app bundle's identifier and the login item's launchd label.
const BundleID = "org.zaparoo.core"

// BundlePath returns the .app directory an executable lives in, if it is a
// bundle's main executable at <name>.app/Contents/MacOS/<exe>.
func BundlePath(exe string) (string, bool) {
	if exe == "" {
		return "", false
	}
	macOSDir := filepath.Dir(filepath.Clean(exe))
	if filepath.Base(macOSDir) != "MacOS" {
		return "", false
	}
	contents := filepath.Dir(macOSDir)
	if filepath.Base(contents) != "Contents" {
		return "", false
	}
	bundle := filepath.Dir(contents)
	if !strings.HasSuffix(bundle, ".app") || filepath.Base(bundle) == ".app" {
		return "", false
	}
	return bundle, true
}

// IsInstalled reports whether a bundle sits directly in /Applications or the
// user's ~/Applications, rather than on a mounted disk image, in Downloads or
// in an App Translocation copy, none of which should be started at login.
func IsInstalled(bundle, home string) bool {
	parent := filepath.Dir(filepath.Clean(bundle))
	if parent == filepath.FromSlash("/Applications") {
		return true
	}
	return home != "" && parent == filepath.Join(home, "Applications")
}

// UserArgs drops the -psn_ argument older macOS versions add when Finder
// launches an app, so a double-click reads as a launch with no arguments.
func UserArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if strings.HasPrefix(arg, "-psn_") {
			continue
		}
		out = append(out, arg)
	}
	return out
}
