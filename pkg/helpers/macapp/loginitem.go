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

package macapp

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/spf13/afero"
)

// offeredMarker is the file, in Core's data directory, that records that the
// login item was turned on once on first run. A user who later turns it off
// keeps it off.
const offeredMarker = ".login-item-offered"

// LoginItem starts Core at login through a per-user LaunchAgent. The agent's
// plist is the only state: present means on, absent means off.
type LoginItem struct {
	Fs afero.Fs
	// Home is the user's home directory.
	Home string
	// Exe is the bundle executable the agent runs.
	Exe string
	// DataDir is Core's data directory, where the first-run marker lives.
	DataDir string
}

// PlistPath is where the LaunchAgent is written.
func (l *LoginItem) PlistPath() string {
	return filepath.Join(l.Home, "Library", "LaunchAgents", BundleID+".plist")
}

// Enabled reports whether the LaunchAgent exists.
func (l *LoginItem) Enabled() (bool, error) {
	ok, err := afero.Exists(l.Fs, l.PlistPath())
	if err != nil {
		return false, fmt.Errorf("checking login item: %w", err)
	}
	return ok, nil
}

// SetEnabled writes or removes the LaunchAgent. It takes effect at the next
// login; the running Core is not affected either way.
func (l *LoginItem) SetEnabled(enabled bool) error {
	if !enabled {
		err := l.Fs.Remove(l.PlistPath())
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing login item: %w", err)
		}
		return nil
	}
	if l.Exe == "" {
		return errors.New("login item has no executable to start")
	}
	body, err := LaunchAgentPlist(l.Exe)
	if err != nil {
		return err
	}
	dir := filepath.Dir(l.PlistPath())
	if err := l.Fs.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	if err := pathutil.WriteFileAtomic(l.Fs, l.PlistPath(), body, 0o644); err != nil {
		return fmt.Errorf("writing login item: %w", err)
	}
	return nil
}

// Sync is called each time Core starts from an installed bundle. On the first
// such start it turns the login item on and records that it did. On later
// starts it only repoints an enabled item at the current executable, so moving
// the app does not leave login starting a path that is gone.
func (l *LoginItem) Sync() error {
	marker := filepath.Join(l.DataDir, offeredMarker)
	offered, err := afero.Exists(l.Fs, marker)
	if err != nil {
		return fmt.Errorf("checking login item marker: %w", err)
	}
	if !offered {
		return l.enableFirstRun(marker)
	}

	current, err := afero.ReadFile(l.Fs, l.PlistPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading login item: %w", err)
	}
	want, err := LaunchAgentPlist(l.Exe)
	if err != nil {
		return err
	}
	if bytes.Equal(current, want) {
		return nil
	}
	return l.SetEnabled(true)
}

// enableFirstRun records the first-run decision before acting on it. A
// marker that cannot be written would otherwise turn the item back on at
// every start, overriding a user who turned it off; an enable that fails
// after the marker is written is left to the tray toggle.
func (l *LoginItem) enableFirstRun(marker string) error {
	if err := l.Fs.MkdirAll(l.DataDir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", l.DataDir, err)
	}
	if err := afero.WriteFile(l.Fs, marker, nil, 0o644); err != nil {
		return fmt.Errorf("writing login item marker: %w", err)
	}
	return l.SetEnabled(true)
}

// LaunchAgentPlist renders the agent that starts exe in tray mode at login.
// It runs only in the graphical session and is not kept alive, so quitting
// Core from the tray stays quit.
func LaunchAgentPlist(exe string) ([]byte, error) {
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(exe)); err != nil {
		return nil, fmt.Errorf("escaping executable path: %w", err)
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + BundleID + `</string>
	<key>AssociatedBundleIdentifiers</key>
	<array>
		<string>` + BundleID + `</string>
	</array>
	<key>ProgramArguments</key>
	<array>
		<string>`)
	b.Write(escaped.Bytes())
	b.WriteString(`</string>
		<string>-gui</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<false/>
	<key>LimitLoadToSessionType</key>
	<string>Aqua</string>
	<key>ProcessType</key>
	<string>Interactive</string>
</dict>
</plist>
`)
	return b.Bytes(), nil
}

// NewLoginItem returns the login item for exe on the real filesystem.
func NewLoginItem(exe, dataDir string) (*LoginItem, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("finding home directory: %w", err)
	}
	return &LoginItem{Fs: afero.NewOsFs(), Home: home, Exe: exe, DataDir: dataDir}, nil
}
