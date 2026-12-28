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

package steam

import (
	"bytes"
	"math"
	"path/filepath"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/internal/vdfbinary"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// ShortcutLookup resolves a running non-Steam shortcut's 32-bit App ID to the
// name and media path the library scan indexes it under. It runs on every
// external game start, so it never stats shortcut targets and reparses a
// user's shortcuts.vdf only after the file changes.
type ShortcutLookup struct {
	fs    afero.Fs
	files map[string]shortcutNames
	mu    syncutil.Mutex
}

type shortcutNames struct {
	modTime time.Time
	names   map[uint32]string
	size    int64
}

// NewShortcutLookup creates a lookup that reads Steam user data from fs.
func NewShortcutLookup(fs afero.Fs) *ShortcutLookup {
	return &ShortcutLookup{fs: fs, files: make(map[string]shortcutNames)}
}

// Lookup returns the name and indexed media path of the shortcut with appID
// in any Steam user's shortcuts.vdf under steamDir.
func (l *ShortcutLookup) Lookup(steamDir string, appID int) (name, path string, found bool) {
	if steamDir == "" || appID < 0 || int64(appID) > math.MaxUint32 {
		return "", "", false
	}
	shortcutID := uint32(appID)

	l.mu.Lock()
	defer l.mu.Unlock()

	userdataDir := filepath.Join(steamDir, "userdata")
	userDirs, err := afero.ReadDir(l.fs, userdataDir)
	if err != nil {
		log.Debug().Err(err).Str("path", userdataDir).Msg("cannot read Steam userdata for shortcut lookup")
		return "", "", false
	}

	files := make(map[string]shortcutNames, len(userDirs))
	for _, userDir := range userDirs {
		if !userDir.IsDir() {
			continue
		}
		shortcutsPath := filepath.Join(userdataDir, userDir.Name(), "config", "shortcuts.vdf")
		names, ok := l.namesFor(shortcutsPath)
		if !ok {
			continue
		}
		files[shortcutsPath] = names
		if !found {
			name, found = names.names[shortcutID]
		}
	}
	l.files = files

	if !found {
		return "", "", false
	}
	return name, ShortcutMediaPath(shortcutID, name), true
}

func (l *ShortcutLookup) namesFor(shortcutsPath string) (shortcutNames, bool) {
	info, err := l.fs.Stat(shortcutsPath)
	if err != nil {
		return shortcutNames{}, false
	}
	if cached, ok := l.files[shortcutsPath]; ok &&
		cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) {
		return cached, true
	}

	data, err := afero.ReadFile(l.fs, shortcutsPath)
	if err != nil {
		log.Debug().Err(err).Str("path", shortcutsPath).Msg("cannot read shortcuts.vdf for shortcut lookup")
		return shortcutNames{}, false
	}
	shortcuts, err := vdfbinary.ParseShortcuts(bytes.NewReader(data))
	if err != nil {
		log.Debug().Err(err).Str("path", shortcutsPath).Msg("cannot parse shortcuts.vdf for shortcut lookup")
		return shortcutNames{}, false
	}

	names := make(map[uint32]string, len(shortcuts))
	for i := range shortcuts {
		if shortcuts[i].AppName == "" {
			continue
		}
		if _, exists := names[shortcuts[i].AppID]; !exists {
			names[shortcuts[i].AppID] = shortcuts[i].AppName
		}
	}
	return shortcutNames{modTime: info.ModTime(), size: info.Size(), names: names}, true
}
