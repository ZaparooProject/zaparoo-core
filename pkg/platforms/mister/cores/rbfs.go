//go:build linux && !android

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

package cores

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/spf13/afero"
)

type RBFInfo struct {
	Path      string // full path to RBF file
	Filename  string // base filename of RBF file
	ShortName string // base filename without date or extension
	MglName   string // relative path launch-able from MGL file
}

var nestedRBFDirectories = []string{
	filepath.Join("_RA_Cores", "Cores"),
	filepath.Join("_Custom Cores", "Cores"),
	filepath.Join("_Other", "_BennuGD"),
}

// officialDateSuffix returns the YYYYMMDD build date of an official release
// RBF name such as "PSX_20241010".
func officialDateSuffix(name string) (string, bool) {
	if len(name) < 10 || name[len(name)-9] != '_' {
		return "", false
	}
	date := name[len(name)-8:]
	if !isNDigits(date, 8) {
		return "", false
	}
	return date, true
}

func stripOfficialDateSuffix(name string) string {
	if _, ok := officialDateSuffix(name); !ok {
		return name
	}
	return name[:len(name)-9]
}

// MglExactName is MglName with the RBF's full filename stem, such as
// "_Console/PSX_20241010". Main loads the alphabetically last RBF whose name
// starts with an MGL's <rbf> value followed by "." or "_", so the date-stripped
// MglName can resolve to a different build in the same folder, such as an
// unstable nightly.
func (r RBFInfo) MglExactName() string {
	stem := strings.TrimSuffix(r.Filename, filepath.Ext(r.Filename))
	dir := filepath.Dir(r.MglName)
	if dir == "." {
		return stem
	}
	return filepath.Join(dir, stem)
}

func ParseRBFPath(path string) RBFInfo {
	return parseRBFPathAt(config.SDRootDir, path)
}

func parseRBFPathAt(root, path string) RBFInfo {
	info := RBFInfo{
		Path:     path,
		Filename: filepath.Base(path),
	}

	info.ShortName = stripOfficialDateSuffix(strings.TrimSuffix(info.Filename, filepath.Ext(info.Filename)))

	if strings.HasPrefix(path, root) {
		relDir, err := filepath.Rel(root, filepath.Dir(path))
		switch {
		case err != nil || relDir == ".." || strings.HasPrefix(relDir, ".."+string(os.PathSeparator)):
			info.MglName = path
		case relDir == "." || relDir == "":
			info.MglName = info.ShortName
		default:
			info.MglName = filepath.Join(relDir, info.ShortName)
		}
	} else {
		info.MglName = path
	}

	return info
}

func lstatIfPossible(fs afero.Fs, path string) (os.FileInfo, error) {
	if lstater, ok := fs.(afero.Lstater); ok {
		info, _, err := lstater.LstatIfPossible(path)
		if err != nil {
			return nil, fmt.Errorf("filesystem lstat: %w", err)
		}
		return info, nil
	}
	info, err := fs.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("filesystem stat: %w", err)
	}
	return info, nil
}

func readlinkIfPossible(fs afero.Fs, path string) (string, error) {
	reader, ok := fs.(afero.LinkReader)
	if !ok {
		return "", errors.New("filesystem does not support reading symlinks")
	}
	target, err := reader.ReadlinkIfPossible(path)
	if err != nil {
		return "", fmt.Errorf("filesystem readlink: %w", err)
	}
	return target, nil
}

// Find all rbf files in the top 2 menu levels of the SD card, plus
// supported nested custom-core directories.
func shallowScanRBF() ([]RBFInfo, error) {
	return shallowScanRBFWithFS(afero.NewOsFs(), config.SDRootDir)
}

func shallowScanRBFAt(root string) ([]RBFInfo, error) {
	return shallowScanRBFWithFS(afero.NewOsFs(), root)
}

func shallowScanRBFWithFS(fs afero.Fs, root string) ([]RBFInfo, error) {
	results := make([]RBFInfo, 0)

	isRbf := func(file os.FileInfo) bool {
		return filepath.Ext(strings.ToLower(file.Name())) == ".rbf"
	}

	infoSymlink := func(path string) (RBFInfo, error) {
		info, err := lstatIfPossible(fs, path)
		if err != nil {
			return RBFInfo{}, fmt.Errorf("failed to lstat %s: %w", path, err)
		}

		if info.Mode()&os.ModeSymlink != 0 {
			newPath, readlinkErr := readlinkIfPossible(fs, path)
			if readlinkErr != nil {
				return RBFInfo{}, fmt.Errorf("failed to readlink %s: %w", path, readlinkErr)
			}

			return parseRBFPathAt(root, newPath), nil
		}
		return parseRBFPathAt(root, path), nil
	}

	addRBF := func(path string) {
		info, err := infoSymlink(path)
		if err != nil {
			return
		}
		results = append(results, info)
	}

	files, err := afero.ReadDir(fs, root)
	if err != nil {
		return results, fmt.Errorf("failed to read SD root directory %s: %w", root, err)
	}

	for _, file := range files {
		// Scan "_"-prefixed core menu folders plus the "Light Gun" folder
		// used by modern MiSTer Sinden cores (which has no "_" prefix).
		if file.IsDir() && (strings.HasPrefix(file.Name(), "_") || strings.EqualFold(file.Name(), "Light Gun")) {
			subFiles, subErr := afero.ReadDir(fs, filepath.Join(root, file.Name()))
			if subErr != nil {
				continue
			}

			for _, subFile := range subFiles {
				if isRbf(subFile) {
					addRBF(filepath.Join(root, file.Name(), subFile.Name()))
				}
			}
		} else if isRbf(file) {
			addRBF(filepath.Join(root, file.Name()))
		}
	}

	for _, relativeDir := range nestedRBFDirectories {
		coreDir := filepath.Join(root, relativeDir)
		coreFiles, readErr := afero.ReadDir(fs, coreDir)
		if readErr != nil {
			continue
		}
		for _, file := range coreFiles {
			if isRbf(file) {
				addRBF(filepath.Join(coreDir, file.Name()))
			}
		}
	}

	return results, nil
}

func SystemsWithRBF() map[string]RBFInfo {
	results := make(map[string]RBFInfo)

	rbfFiles, err := shallowScanRBF()
	if err != nil {
		return results
	}

	for _, rbfFile := range rbfFiles {
		for systemID := range Systems() {
			system := Systems()[systemID]
			shortName := system.RBF

			if strings.Contains(shortName, "/") {
				shortName = shortName[strings.LastIndex(shortName, "/")+1:]
			}

			if strings.EqualFold(rbfFile.ShortName, shortName) {
				results[system.ID] = rbfFile
			}
		}
	}

	return results
}
