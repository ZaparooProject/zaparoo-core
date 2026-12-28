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

package standalone

import (
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/spf13/afero"
)

const (
	// CardBackupCategory is the backup category emulator card files go in.
	CardBackupCategory = "saves"

	cardBackupRoot = "arcade-cards"
)

// CardBackupRoot is a folder an emulator keeps arcade card files in.
type CardBackupRoot struct {
	// Name identifies the emulator install in the backup, such as
	// "flycast" or "dolphin-flatpak". The same name restores to the same
	// emulator's folder on another machine.
	Name string
	Dir  string
	// Parent, when set, is the folder that must exist instead of Dir. A
	// fresh Dolphin profile has no Triforce folder until a card game runs,
	// and a restore must still be able to put its cards there.
	Parent  string
	Include []platforms.BackupPattern
}

// FlycastCardBackupRoot is the card folder of a Flycast install.
func FlycastCardBackupRoot(name, dir string) CardBackupRoot {
	return CardBackupRoot{Name: name, Dir: dir, Include: []platforms.BackupPattern{{Glob: "*.card"}}}
}

// DolphinCardBackupRoot is the Triforce card folder of a Dolphin install
// whose user directory is userDir.
func DolphinCardBackupRoot(name, userDir string) CardBackupRoot {
	return CardBackupRoot{
		Name:    name,
		Dir:     filepath.Join(userDir, DolphinTriforceDir),
		Parent:  userDir,
		Include: []platforms.BackupPattern{{Glob: "tricard_*.bin"}},
	}
}

// CardBackupDefinitions returns backup definitions for the card folders that
// exist, or whose parent folder does when one is set. Only the card files are
// taken, so the rest of an emulator's folder, which can be large, stays out of
// the backup.
func CardBackupDefinitions(fs afero.Fs, roots []CardBackupRoot) []platforms.BackupDefinition {
	definitions := make([]platforms.BackupDefinition, 0, len(roots))
	seenRoots := make(map[string]struct{}, len(roots))
	seenNames := make(map[string]struct{}, len(roots))
	for _, root := range roots {
		if root.Name == "" || root.Dir == "" || !filepath.IsAbs(root.Dir) {
			continue
		}
		dir := filepath.Clean(root.Dir)
		// Two emulators can share a folder and still take different files.
		globs := make([]string, 0, len(root.Include)+1)
		globs = append(globs, dir)
		for _, p := range root.Include {
			globs = append(globs, p.Glob)
		}
		key := strings.Join(globs, "\x00")
		if _, ok := seenRoots[key]; ok {
			continue
		}
		if _, ok := seenNames[root.Name]; ok {
			continue
		}
		mustExist := dir
		if root.Parent != "" {
			mustExist = filepath.Clean(root.Parent)
		}
		if !dirExists(fs, mustExist) {
			continue
		}
		seenRoots[key] = struct{}{}
		seenNames[root.Name] = struct{}{}
		definitions = append(definitions, platforms.BackupDefinition{
			SourceRoot:         dir,
			RestoreRoot:        filepath.Join(cardBackupRoot, root.Name),
			RestoreTargetRoot:  dir,
			Category:           CardBackupCategory,
			Include:            root.Include,
			SourceTrustedRoots: []string{dir},
			NonRecursive:       true,
		})
	}
	return definitions
}
