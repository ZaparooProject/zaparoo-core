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
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	platformshared "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	// TeknoParrotName is TeknoParrot's emulator and launcher name.
	TeknoParrotName = "TeknoParrot"

	teknoParrotUserProfiles = "UserProfiles"
	teknoParrotGameProfiles = "GameProfiles"
	teknoParrotProfileExt   = ".xml"
	maxTeknoParrotProfile   = 4 << 20
	maxTeknoParrotProfiles  = 10_000
	maxTeknoParrotField     = 1024
)

// TeknoParrotEmulator is TeknoParrot's discovery entry. Its games are the
// profiles the user set up in it rather than files in a ROM folder, so it has
// no systems and gets its own launcher.
func TeknoParrotEmulator() WindowsEmulator {
	return WindowsEmulator{
		Name:     TeknoParrotName,
		Exes:     []string{"teknoparrotui.exe"},
		DirHints: []string{"teknoparrot"},
	}
}

// teknoParrotProfile is the part of a TeknoParrot user profile Core reads.
type teknoParrotProfile struct {
	GameName string `xml:"GameName"`
	GamePath string `xml:"GamePath"`
}

// NewTeknoParrotLauncher returns the launcher for the TeknoParrot install.
// Its media are the user's game profiles that point at a game, and each
// launches through TeknoParrot's own --profile option.
func NewTeknoParrotLauncher(fs afero.Fs, install WindowsInstall, prepare func(*exec.Cmd)) platforms.Launcher {
	if fs == nil {
		fs = afero.NewOsFs()
	}
	build := func(path string) (*platforms.LaunchCommand, error) {
		return buildTeknoParrotCommand(fs, install, path)
	}
	return platforms.Launcher{
		ID:        TeknoParrotName,
		SystemID:  systemdefs.SystemArcade,
		Runs:      platforms.StaticRuns(TeknoParrotName),
		Groups:    []string{platformshared.LauncherGroupNative},
		Schemes:   []string{platformshared.SchemeTeknoParrot},
		Test:      platformshared.SchemeIDTest(platformshared.SchemeTeknoParrot),
		Lifecycle: platforms.LifecycleBlocking,
		Availability: func(*config.Instance) error {
			info, err := fs.Stat(install.Exe)
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("%s is no longer at %s", TeknoParrotName, install.Exe)
			}
			return nil
		},
		// Preflight refuses a profile TeknoParrot cannot open before the
		// running game is stopped.
		Preflight: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) error {
			_, err := build(path)
			return err
		},
		BuildLaunchCommand: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) (
			*platforms.LaunchCommand, error,
		) {
			return build(path)
		},
		Scanner: func(
			_ context.Context, _ *config.Instance, _ string, results []platforms.ScanResult,
		) ([]platforms.ScanResult, error) {
			games, err := ScanTeknoParrotProfiles(fs, install.Dir)
			if err != nil {
				log.Warn().Err(err).Str("dir", install.Dir).Msg("failed to scan TeknoParrot profiles")
				return results, nil //nolint:nilerr // Unreadable optional profiles must not abort indexing.
			}
			return append(results, games...), nil
		},
		Launch: func(_ *config.Instance, path string, _ *platforms.LaunchOptions) (*os.Process, error) {
			spec, err := build(path)
			if err != nil {
				return nil, err
			}
			//nolint:gosec // Executable comes from discovery and the profile name is validated.
			cmd := exec.CommandContext(context.Background(), spec.Executable, spec.Args...)
			cmd.Dir = spec.Dir
			if prepare != nil {
				prepare(cmd)
			}
			if err := cmd.Start(); err != nil {
				return nil, fmt.Errorf("launch %s: %w", TeknoParrotName, err)
			}
			return cmd.Process, nil
		},
	}
}

func buildTeknoParrotCommand(fs afero.Fs, install WindowsInstall, path string) (*platforms.LaunchCommand, error) {
	name, err := virtualpath.ExtractSchemeID(path, platformshared.SchemeTeknoParrot)
	if err != nil {
		return nil, fmt.Errorf("extract TeknoParrot profile: %w", err)
	}
	if !validTeknoParrotProfileName(name) {
		return nil, fmt.Errorf("invalid TeknoParrot profile: %q", name)
	}
	file := name + teknoParrotProfileExt
	// TeknoParrot looks the profile up in GameProfiles; a name it does not
	// know opens its main window instead of a game.
	info, err := fs.Stat(filepath.Join(install.Dir, teknoParrotGameProfiles, file))
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("TeknoParrot has no game profile %s", file)
	}
	return &platforms.LaunchCommand{
		Executable: install.Exe,
		Args:       []string{"--profile=" + file},
		Dir:        install.Dir,
	}, nil
}

// validTeknoParrotProfileName accepts a profile name that is a plain file
// name, so it cannot reach outside TeknoParrot's profile folders or read as
// another option.
func validTeknoParrotProfileName(name string) bool {
	return name != "" && len(name) <= maxTeknoParrotField &&
		!strings.HasPrefix(name, "-") && !strings.HasPrefix(name, ".") &&
		!strings.ContainsAny(name, `/\:`) && !strings.Contains(name, "..") &&
		!virtualpath.ContainsControlChar(name)
}

// ScanTeknoParrotProfiles returns one entry per user profile in the
// TeknoParrot install at dir that points at a game. A missing profile folder
// means no games have been set up.
func ScanTeknoParrotProfiles(fs afero.Fs, dir string) ([]platforms.ScanResult, error) {
	profileDir := filepath.Join(dir, teknoParrotUserProfiles)
	entries, err := afero.ReadDir(fs, profileDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read TeknoParrot profiles: %w", err)
	}
	if len(entries) > maxTeknoParrotProfiles {
		return nil, errors.New("TeknoParrot profile folder exceeds entry limit")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	results := make([]platforms.ScanResult, 0, len(entries))
	for _, entry := range entries {
		fileName := entry.Name()
		if !entry.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(fileName), teknoParrotProfileExt) {
			continue
		}
		name := strings.TrimSuffix(fileName, filepath.Ext(fileName))
		if !validTeknoParrotProfileName(name) {
			continue
		}
		profile, err := readTeknoParrotProfile(fs, filepath.Join(profileDir, fileName))
		if err != nil {
			log.Debug().Err(err).Str("profile", fileName).Msg("skipping TeknoParrot profile")
			continue
		}
		if strings.TrimSpace(profile.GamePath) == "" {
			continue
		}
		// TeknoParrot opens a game only through its GameProfiles entry.
		info, err := fs.Stat(filepath.Join(dir, teknoParrotGameProfiles, fileName))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		title := strings.TrimSpace(profile.GameName)
		if title == "" || len(title) > maxTeknoParrotField || virtualpath.ContainsControlChar(title) {
			title = name
		}
		results = append(results, platforms.ScanResult{
			Name:  title,
			Path:  virtualpath.CreateVirtualPath(platformshared.SchemeTeknoParrot, name, title),
			NoExt: true,
		})
	}
	return results, nil
}

func readTeknoParrotProfile(fs afero.Fs, path string) (teknoParrotProfile, error) {
	file, err := fs.Open(path)
	if err != nil {
		return teknoParrotProfile{}, fmt.Errorf("open profile: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxTeknoParrotProfile+1))
	if err != nil {
		return teknoParrotProfile{}, fmt.Errorf("read profile: %w", err)
	}
	if len(data) > maxTeknoParrotProfile {
		return teknoParrotProfile{}, errors.New("profile is too large")
	}
	// .NET XML writers can start the file with a byte order mark.
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var profile teknoParrotProfile
	if err := xml.Unmarshal(data, &profile); err != nil {
		return teknoParrotProfile{}, fmt.Errorf("parse profile: %w", err)
	}
	return profile, nil
}
