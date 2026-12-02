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

package esde

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
)

// AttachGamelistScanners gives each system's first folder-scanned launcher in
// catalog a scanner that fills in names and metadata from the ES-DE
// gamelists in gamelistsPath, for ROMs under roots. Launchers that already
// have a scanner, or skip the filesystem scan, are left alone.
func AttachGamelistScanners(catalog []platforms.Launcher, roots []string, gamelistsPath string) {
	attached := make(map[string]struct{})
	for i := range catalog {
		launcher := &catalog[i]
		if launcher.SystemID == "" || launcher.Scanner != nil || launcher.SkipFilesystemScan ||
			len(launcher.Folders) == 0 {
			continue
		}
		if _, exists := attached[launcher.SystemID]; exists {
			continue
		}
		folder := firstRelativeFolder(launcher.Folders)
		if folder == "" {
			continue
		}
		launcher.Scanner = gamelistScanner(roots, gamelistsPath, folder)
		attached[launcher.SystemID] = struct{}{}
	}
}

func gamelistScanner(
	roots []string,
	gamelistsPath, folder string,
) func(context.Context, *config.Instance, string, []platforms.ScanResult) ([]platforms.ScanResult, error) {
	rootCopy := append([]string(nil), roots...)
	return func(
		ctx context.Context,
		_ *config.Instance,
		_ string,
		results []platforms.ScanResult,
	) ([]platforms.ScanResult, error) {
		byPath := make(map[string]platforms.ScanResult, len(results))
		for i := range results {
			byPath[results[i].Path] = results[i]
		}
		for _, root := range rootCopy {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := EnhanceResultsFromGamelist(byPath, ScannerConfig{
				RomsBasePath: root, GamelistBasePath: gamelistsPath, SystemFolder: folder,
			}); err != nil {
				return nil, fmt.Errorf("enhance ES-DE results: %w", err)
			}
		}
		output := make([]platforms.ScanResult, len(results))
		for i := range results {
			output[i] = byPath[results[i].Path]
		}
		return output, nil
	}
}

func firstRelativeFolder(folders []string) string {
	for _, folder := range folders {
		if folder != "" && !filepath.IsAbs(folder) {
			return folder
		}
	}
	return ""
}
