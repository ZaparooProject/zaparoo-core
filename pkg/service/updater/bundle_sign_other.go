//go:build !darwin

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
	"errors"
)

var errNoCodesign = errors.New("app bundle signatures can only be checked on macOS")

// unsupportedChecker stands in for codesign where there is none. App bundles
// only exist on macOS, so nothing reaches it outside tests.
type unsupportedChecker struct{}

func defaultBundleChecker() bundleSignatureChecker {
	return unsupportedChecker{}
}

func (unsupportedChecker) identity(context.Context, string) (signingIdentity, error) {
	return signingIdentity{}, errNoCodesign
}

func (unsupportedChecker) verify(context.Context, string, signingIdentity) error {
	return errNoCodesign
}
