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
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// maxInfoPlistSize caps how much of an app's Info.plist is read.
const maxInfoPlistSize = 1 << 20

// MacEmulator is one standalone emulator with a macOS build. Its launchers
// are the Windows table entry of the same name, so launcher IDs, systems and
// arguments are the same on both platforms.
type MacEmulator struct {
	// Name is the WindowsEmulators entry this emulator shares launchers with.
	Name string
	// Bundles are app bundle names, matched case-insensitively. A name
	// ending in "*" matches any bundle starting with the text before it, so
	// "PCSX2*" matches "PCSX2.app" and "PCSX2-v2.2.0.app".
	Bundles []string
	// Bins are command line executable names looked up in the Homebrew and
	// system bin folders, for emulators also shipped without an app bundle.
	Bins []string
}

// MacInstall is a discovered emulator executable.
type MacInstall struct {
	// Exe is the executable inside the app bundle, or a command line binary.
	Exe string
	// App is the app bundle path, empty for a command line binary.
	App    string
	Source string
}

// MacEnv is everything macOS discovery reads from the machine. Every field is
// optional, so tests can supply only what they exercise.
type MacEnv struct {
	FS afero.Fs
	// Configured returns the install_dir set for a launcher ID or an
	// emulator name, if any. It may name an app bundle, a folder holding
	// one, or an executable.
	Configured func(launcherID string) string
	// AppDirs are the folders searched for app bundles, in priority order.
	AppDirs []string
	// BinDirs are the folders searched for command line executables.
	BinDirs []string
}

// MacAppDirs returns the standard app folders for a home directory.
func MacAppDirs(home string) []string {
	dirs := []string{"/Applications"}
	if home != "" {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	return append(dirs, "/Applications/Utilities")
}

// MacBinDirs are the Homebrew and system bin folders.
func MacBinDirs() []string {
	return []string{"/opt/homebrew/bin", "/usr/local/bin"}
}

// MacEmulators returns the built-in macOS standalone emulators, in launcher
// priority order.
func MacEmulators() []MacEmulator {
	return []MacEmulator{
		{Name: "MAME", Bundles: []string{"MAME*"}, Bins: []string{"mame"}},
		{Name: "Flycast", Bundles: []string{"Flycast*"}},
		{Name: "Dolphin", Bundles: []string{"Dolphin*"}},
		{Name: "Cemu", Bundles: []string{"Cemu*"}},
		{Name: "Ryujinx", Bundles: []string{"Ryujinx*", "Ryubing*"}},
		{Name: "Azahar", Bundles: []string{"Azahar*"}},
		{Name: "melonDS", Bundles: []string{"melonDS*"}},
		{Name: "mGBA", Bundles: []string{"mGBA*"}, Bins: []string{"mgba"}},
		{Name: "SameBoy", Bundles: []string{"SameBoy*"}},
		{Name: "Mesen", Bundles: []string{"Mesen*"}},
		{Name: "Snes9x", Bundles: []string{"Snes9x*"}},
		{Name: "DuckStation", Bundles: []string{"DuckStation*"}},
		{Name: "PCSX2", Bundles: []string{"PCSX2*"}},
		{Name: "PPSSPP", Bundles: []string{"PPSSPP*"}},
		{Name: "RPCS3", Bundles: []string{"RPCS3*"}},
		{Name: "Vita3K", Bundles: []string{"Vita3K*"}},
		{Name: "shadPS4", Bundles: []string{"shadPS4*"}},
		{Name: "Mednafen", Bins: []string{"mednafen"}},
		{Name: "xemu", Bundles: []string{"xemu*"}},
		{Name: "ares", Bundles: []string{"ares*"}},
		{Name: "Stella", Bundles: []string{"Stella*"}},
		{Name: "Hatari", Bundles: []string{"Hatari*"}},
		{Name: "openMSX", Bundles: []string{"openMSX*"}},
		{Name: "DOSBox Staging", Bundles: []string{"DOSBox Staging*"}},
		{Name: "DOSBox-X", Bundles: []string{"dosbox-x*"}},
		{Name: "ScummVM", Bundles: []string{"ScummVM*"}},
		{Name: "Ruffle", Bundles: []string{"Ruffle*"}},
	}
}

// MacEmulatorSystems returns the Windows table entry each macOS emulator
// shares its launchers with, adjusted for macOS: app bundles find their own
// data, so none runs from its install folder. Emulators missing from the
// Windows table are left out.
func MacEmulatorSystems(emulators []MacEmulator) map[string]WindowsEmulator {
	byName := make(map[string]WindowsEmulator)
	for _, emu := range WindowsEmulators() {
		byName[emu.Name] = emu
	}
	result := make(map[string]WindowsEmulator, len(emulators))
	for _, mac := range emulators {
		emu, ok := byName[mac.Name]
		if !ok {
			log.Warn().Str("emulator", mac.Name).Msg("macOS emulator has no launcher table entry")
			continue
		}
		emu.WorkDirInstall = false
		result[mac.Name] = emu
	}
	return result
}

// DiscoverMac returns the install of every emulator found, keyed by name.
func DiscoverMac(env *MacEnv, emulators []MacEmulator, systems map[string]WindowsEmulator) map[string]MacInstall {
	if env.FS == nil {
		env.FS = afero.NewOsFs()
	}
	d := &macDiscovery{env: env, listings: make(map[string][]os.FileInfo)}
	result := make(map[string]MacInstall, len(emulators))
	for i := range emulators {
		emu := systems[emulators[i].Name]
		if install, ok := d.find(&emulators[i], &emu); ok {
			result[emulators[i].Name] = install
		}
	}
	return result
}

// MacLaunchers returns a launcher for every system of every discovered
// emulator, in table order, leaving out IDs for which skip returns true.
func MacLaunchers(
	emulators []MacEmulator,
	systems map[string]WindowsEmulator,
	installs map[string]MacInstall,
	skip func(id string) bool,
) []platforms.Launcher {
	result := make([]platforms.Launcher, 0, len(installs)*2)
	for i := range emulators {
		install, ok := installs[emulators[i].Name]
		if !ok {
			continue
		}
		emu, ok := systems[emulators[i].Name]
		if !ok {
			continue
		}
		winInstall := WindowsInstall{Exe: install.Exe, Dir: filepath.Dir(install.Exe), Source: install.Source}
		for j := range emu.Systems {
			if skip != nil && skip(emu.Systems[j].ID) {
				continue
			}
			result = append(result, NewWindowsLauncher(&emu, &emu.Systems[j], winInstall, nil))
		}
	}
	return result
}

type macDiscovery struct {
	env      *MacEnv
	listings map[string][]os.FileInfo
}

func (d *macDiscovery) find(mac *MacEmulator, emu *WindowsEmulator) (MacInstall, bool) {
	if install, ok := d.fromConfig(mac, emu); ok {
		return install, true
	}
	for _, dir := range d.env.AppDirs {
		if app := d.bundleIn(mac, dir); app != "" {
			if exe := BundleExecutable(d.env.FS, app); exe != "" {
				return MacInstall{Exe: exe, App: app, Source: "applications"}, true
			}
		}
	}
	for _, dir := range d.env.BinDirs {
		for _, bin := range mac.Bins {
			path := filepath.Join(dir, bin)
			if d.isExecutable(path) {
				return MacInstall{Exe: path, Source: "path"}, true
			}
		}
	}
	return MacInstall{}, false
}

func (d *macDiscovery) fromConfig(mac *MacEmulator, emu *WindowsEmulator) (MacInstall, bool) {
	if d.env.Configured == nil {
		return MacInstall{}, false
	}
	ids := make([]string, 0, len(emu.Systems)+1)
	for i := range emu.Systems {
		ids = append(ids, emu.Systems[i].ID)
	}
	ids = append(ids, mac.Name)
	for _, id := range ids {
		configured := d.env.Configured(id)
		if configured == "" {
			continue
		}
		info, err := d.env.FS.Stat(configured)
		if err != nil {
			log.Warn().Err(err).Str("launcher", id).Str("installDir", configured).
				Msg("cannot read configured install_dir, searching for the emulator instead")
			continue
		}
		switch {
		case info.Mode().IsRegular() && d.isExecutable(configured):
			return MacInstall{Exe: configured, Source: "install_dir"}, true
		case info.IsDir() && strings.EqualFold(filepath.Ext(configured), ".app"):
			if exe := BundleExecutable(d.env.FS, configured); exe != "" {
				return MacInstall{Exe: exe, App: configured, Source: "install_dir"}, true
			}
		case info.IsDir():
			if app := d.bundleIn(mac, configured); app != "" {
				if exe := BundleExecutable(d.env.FS, app); exe != "" {
					return MacInstall{Exe: exe, App: app, Source: "install_dir"}, true
				}
			}
		}
		log.Warn().Str("launcher", id).Str("installDir", configured).
			Msg("configured install_dir has no emulator app, searching for the emulator instead")
	}
	return MacInstall{}, false
}

// bundleIn returns the first app bundle in dir matching the emulator.
func (d *macDiscovery) bundleIn(mac *MacEmulator, dir string) string {
	entries := d.list(dir)
	for _, pattern := range mac.Bundles {
		for _, entry := range entries {
			name := entry.Name()
			if !strings.EqualFold(filepath.Ext(name), ".app") {
				continue
			}
			if bundlePatternMatches(pattern, strings.TrimSuffix(name, filepath.Ext(name))) {
				return filepath.Join(dir, name)
			}
		}
	}
	return ""
}

// bundlePatternMatches matches a bundle name without its .app extension.
func bundlePatternMatches(pattern, name string) bool {
	name = strings.ToLower(name)
	pattern = strings.ToLower(pattern)
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(name, prefix)
	}
	return name == pattern
}

func (d *macDiscovery) list(dir string) []os.FileInfo {
	key := filepath.Clean(dir)
	if entries, ok := d.listings[key]; ok {
		return entries
	}
	entries, err := afero.ReadDir(d.env.FS, dir)
	if err != nil {
		entries = nil
	}
	d.listings[key] = entries
	return entries
}

func (d *macDiscovery) isExecutable(path string) bool {
	info, err := d.env.FS.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// BundleExecutable returns the main executable of an app bundle: the
// CFBundleExecutable named in its Info.plist, or the only file in
// Contents/MacOS when the plist can't be read. It returns "" when neither
// gives an executable file.
func BundleExecutable(fs afero.Fs, app string) string {
	macOSDir := filepath.Join(app, "Contents", "MacOS")
	isExe := func(path string) bool {
		info, err := fs.Stat(path)
		return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
	}
	if name, err := readBundleExecutableName(fs, filepath.Join(app, "Contents", "Info.plist")); err == nil {
		if name != filepath.Base(name) || name == "." || name == ".." {
			log.Warn().Str("app", app).Str("executable", name).Msg("app bundle names an executable outside the bundle")
			return ""
		}
		if path := filepath.Join(macOSDir, name); isExe(path) {
			return path
		}
	}
	entries, err := afero.ReadDir(fs, macOSDir)
	if err != nil {
		return ""
	}
	var found string
	for _, entry := range entries {
		path := filepath.Join(macOSDir, entry.Name())
		if !isExe(path) {
			continue
		}
		if found != "" {
			return ""
		}
		found = path
	}
	return found
}

var errNoBundleExecutable = errors.New("bundle Info.plist has no CFBundleExecutable")

// readBundleExecutableName reads CFBundleExecutable from an XML property
// list. Binary property lists are reported as an error so the caller falls
// back to listing the bundle.
func readBundleExecutableName(fs afero.Fs, path string) (string, error) {
	f, err := fs.Open(path)
	if err != nil {
		return "", fmt.Errorf("open Info.plist: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxInfoPlistSize+1))
	if err != nil {
		return "", fmt.Errorf("read Info.plist: %w", err)
	}
	if len(data) > maxInfoPlistSize {
		return "", errors.New("bundle Info.plist too large")
	}
	return parseBundleExecutable(data)
}

// parseBundleExecutable returns the string value of CFBundleExecutable in the
// top-level dict of an XML property list.
func parseBundleExecutable(data []byte) (string, error) {
	if bytes.HasPrefix(data, []byte("bplist")) {
		return "", errors.New("binary Info.plist")
	}
	// plist > dict > key|value: top-level entries are at depth 3.
	const entryDepth = 3
	dec := xml.NewDecoder(bytes.NewReader(data))
	depth := 0
	element := ""
	wantValue := false
	var text strings.Builder
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return "", errNoBundleExecutable
		}
		if err != nil {
			return "", fmt.Errorf("parse Info.plist: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == entryDepth {
				element = t.Name.Local
				text.Reset()
			}
		case xml.CharData:
			if depth == entryDepth {
				text.Write(t)
			}
		case xml.EndElement:
			if depth == entryDepth {
				value := strings.TrimSpace(text.String())
				switch {
				case element == "key":
					wantValue = value == "CFBundleExecutable"
				case wantValue:
					if element != "string" || value == "" {
						return "", errNoBundleExecutable
					}
					return value, nil
				}
			}
			depth--
		}
	}
}
