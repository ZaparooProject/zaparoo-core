//go:build linux && !android

/*
Zaparoo Core
Copyright (c) 2026 The Zaparoo Project Contributors.
SPDX-License-Identifier: GPL-3.0-or-later

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package cores

import (
	"archive/zip"
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	slashpath "path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

type amigaVisionLaunchTarget struct {
	InstallPath string
	ListingName string
	GameName    string
	Virtual     bool
}

// RootDirLister lists the folders games are kept in. The platform provides
// it, so hooks search the same folders the platform indexes.
type RootDirLister interface {
	RootDirs(cfg *config.Instance) []string
}

func copySetnameBios(cfg *config.Instance, roots RootDirLister, origCore, newCore *Core, name string) error {
	// With same_dir, Main keeps the original core's folder, which already
	// holds the BIOS.
	if newCore.SetName == "" || newCore.SetNameSameDir {
		return nil
	}

	var biosPath string

	// The BIOS sits in the original core's games folder, which is not always
	// named after the core: the catalog lists each core's folders.
	folders := origCore.Folders
	if len(folders) == 0 {
		folders = []string{origCore.ID}
	}
search:
	for _, root := range roots.RootDirs(cfg) {
		for _, folder := range folders {
			checkPath := filepath.Join(root, folder, name)
			if _, err := os.Stat(checkPath); err == nil {
				biosPath = checkPath
				break search
			}
		}
	}

	if biosPath == "" {
		return nil
	}

	newFolder, err := filepath.Abs(filepath.Join(filepath.Dir(biosPath), "..", newCore.SetName))
	if err != nil {
		return fmt.Errorf("failed to get absolute path: %w", err)
	}

	if _, err := os.Stat(filepath.Join(newFolder, name)); err == nil {
		return nil
	}

	if err := os.MkdirAll(newFolder, 0o755); err != nil { //nolint:gosec // shared games folders
		return fmt.Errorf("failed to create directory %s: %w", newFolder, err)
	}

	if err := helpers.CopyFile(biosPath, filepath.Join(newFolder, name)); err != nil {
		return fmt.Errorf("failed to copy file %s to %s: %w", biosPath, filepath.Join(newFolder, name), err)
	}
	return nil
}

func hookFDS(cfg *config.Instance, roots RootDirLister, system *Core, _ string) (string, error) {
	nesSystem, err := GetCore("NES")
	if err != nil {
		return "", err
	}

	return "", copySetnameBios(cfg, roots, nesSystem, system, "boot0.rom")
}

func hookWSC(cfg *config.Instance, roots RootDirLister, system *Core, _ string) (string, error) {
	wsSystem, err := GetCore("WonderSwan")
	if err != nil {
		return "", err
	}

	err = copySetnameBios(cfg, roots, wsSystem, system, "boot.rom")
	if err != nil {
		return "", err
	}

	return "", copySetnameBios(cfg, roots, wsSystem, system, "boot1.rom")
}

func hookAo486(_ *config.Instance, _ RootDirLister, system *Core, path string) (string, error) {
	return hookAo486WithFS(afero.NewOsFs(), system, path)
}

func hookAo486WithFS(fs afero.Fs, system *Core, path string) (string, error) {
	mglDef, err := PathToMGLDef(system, path)
	if err != nil {
		return "", err
	}

	var mgl string

	if !strings.HasSuffix(strings.ToLower(path), ".vhd") {
		return "", nil
	}

	dir := filepath.Dir(path)

	// exception for Top 300 pack which uses 2 disks
	if strings.HasSuffix(path, "IDE 0-1 Top 300 DOS Games.vhd") {
		mgl += fmt.Sprintf(
			"\t<file delay=\"%d\" type=%q index=\"%d\" path=%q/>\n",
			mglDef.Delay,
			mglDef.Method,
			mglDef.Index,
			"../../../../.."+filepath.Join(dir, "IDE 0-0 BOOT-DOS98.vhd"),
		)

		mgl += fmt.Sprintf(
			"\t<file delay=\"%d\" type=%q index=\"%d\" path=%q/>\n",
			mglDef.Delay,
			mglDef.Method,
			mglDef.Index+1,
			"../../../../.."+path,
		)

		mgl += "\t<reset delay=\"1\"/>\n"

		return mgl, nil
	}

	// if there's a CD image in the same folder, mount it too
	cdPath, err := ao486SiblingCD(fs, path)
	if err != nil {
		return "", err
	}
	if cdPath != "" {
		mgl += fmt.Sprintf("\t<file delay=\"%d\" type=%q index=\"%d\" path=%q/>\n",
			mglDef.Delay,
			mglDef.Method,
			4,
			"../../../../.."+cdPath)
	}

	mgl += fmt.Sprintf(
		"\t<file delay=\"%d\" type=%q index=\"%d\" path=%q/>\n",
		mglDef.Delay,
		mglDef.Method,
		mglDef.Index,
		"../../../../.."+path,
	)

	mgl += "\t<reset delay=\"1\"/>\n"

	return mgl, nil
}

// ao486SiblingCD returns the first .iso or .chd beside an ao486 disk image,
// or "" when there is none. A disk image inside a zip is looked for among
// the zip's entries, since MiSTer Main mounts images from inside a zip.
func ao486SiblingCD(fs afero.Fs, diskPath string) (string, error) {
	isCD := func(name string) bool {
		ext := strings.ToLower(slashpath.Ext(name))
		return ext == ".iso" || ext == ".chd"
	}

	if zipPath, inner, ok := helpers.SplitZipPath(diskPath); ok {
		names, err := zipEntryNames(fs, zipPath)
		if err != nil {
			return "", err
		}
		innerDir := slashpath.Dir(inner)
		for _, name := range names {
			if slashpath.Dir(name) == innerDir && name != inner && isCD(name) {
				return zipPath + "/" + name, nil
			}
		}
		return "", nil
	}

	dir := filepath.Dir(diskPath)
	files, err := afero.ReadDir(fs, dir)
	if err != nil {
		return "", fmt.Errorf("failed to read directory: %w", err)
	}
	for _, file := range files {
		if !file.IsDir() && file.Name() != filepath.Base(diskPath) && isCD(file.Name()) {
			return filepath.Join(dir, file.Name()), nil
		}
	}
	return "", nil
}

// zipEntryNames returns the names of the files in a zip, sorted.
func zipEntryNames(fs afero.Fs, zipPath string) ([]string, error) {
	file, err := fs.Open(zipPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open zip: %w", err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			log.Debug().Err(closeErr).Str("path", zipPath).Msg("failed to close zip")
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("failed to stat zip: %w", err)
	}
	reader, err := zip.NewReader(file, info.Size())
	if err != nil {
		return nil, fmt.Errorf("failed to read zip: %w", err)
	}
	names := make([]string, 0, len(reader.File))
	for _, f := range reader.File {
		if !f.FileInfo().IsDir() {
			names = append(names, f.Name)
		}
	}
	slices.Sort(names)
	return names, nil
}

func amigaVisionLaunchParts(path string) (amigaVisionLaunchTarget, bool) {
	dir := filepath.Dir(path)
	dirPath := strings.ToLower(filepath.ToSlash(dir))
	if strings.HasSuffix(dirPath, "listings/games.txt") || strings.HasSuffix(dirPath, "listings/demos.txt") {
		return amigaVisionLaunchTarget{
			InstallPath: filepath.Clean(filepath.Join(dir, "..", "..")),
			ListingName: filepath.Base(dir),
			GameName:    filepath.Base(path),
		}, true
	}

	switch strings.ToLower(filepath.Base(dir)) {
	case "games":
		return amigaVisionLaunchTarget{
			InstallPath: filepath.Clean(filepath.Join(dir, "..")),
			ListingName: "games.txt",
			GameName:    filepath.Base(path),
			Virtual:     true,
		}, true
	case "demos":
		return amigaVisionLaunchTarget{
			InstallPath: filepath.Clean(filepath.Join(dir, "..")),
			ListingName: "demos.txt",
			GameName:    filepath.Base(path),
			Virtual:     true,
		}, true
	default:
		return amigaVisionLaunchTarget{}, false
	}
}

func hookAmiga(cfg *config.Instance, roots RootDirLister, _ *Core, path string) (string, error) {
	target, ok := amigaVisionLaunchParts(path)
	if !ok {
		return "", nil
	}
	installPath := target.InstallPath
	listingName := target.ListingName
	gameName := target.GameName
	bootImagePath := amigaVisionBootImagePath(installPath)
	bootImageFound := bootImagePath != ""
	log.Debug().
		Str("path", path).
		Str("game", gameName).
		Str("listing", listingName).
		Str("candidate_install_path", installPath).
		Str("candidate_boot_image", bootImagePath).
		Bool("candidate_has_boot_image", bootImageFound).
		Msg("AmigaVision launch hook detected listing entry")
	if !bootImageFound {
		activeInstallPath := findAmigaVisionInstallPath(cfg, roots, listingName, gameName)
		switch {
		case activeInstallPath != "":
			log.Debug().
				Str("candidate_install_path", installPath).
				Str("active_install_path", activeInstallPath).
				Msg("AmigaVision launch hook using active install path")
			installPath = activeInstallPath
		case target.Virtual && !amigaListingContains(installPath, listingName, gameName):
			log.Debug().
				Str("candidate_install_path", installPath).
				Str("game", gameName).
				Str("listing", listingName).
				Msg("AmigaVision virtual path ignored: no boot image or listing match")
			return "", nil
		default:
			log.Warn().
				Str("candidate_install_path", installPath).
				Str("game", gameName).
				Str("listing", listingName).
				Msg("AmigaVision launch hook could not find install path with boot image")
		}
	}

	sharedPath, err := filepath.Abs(filepath.Join(installPath, "shared"))
	if err != nil {
		return "", fmt.Errorf("failed to get absolute path: %w", err)
	}

	bootFile := filepath.Join(sharedPath, "ags_boot")
	bootContent := []byte(gameName + "\n")
	if fileHolds(afero.NewOsFs(), bootFile, bootContent) {
		log.Debug().Str("boot_file", bootFile).Str("game", gameName).
			Msg("AmigaVision boot file already set")
		return "\t<setname>Amiga</setname>\n", nil
	}
	if err := os.WriteFile(bootFile, bootContent, 0o600); err != nil {
		log.Error().Err(err).
			Str("install_path", installPath).
			Str("shared_path", sharedPath).
			Str("boot_file", bootFile).
			Str("game", gameName).
			Msg("failed to write AmigaVision boot file")
		return "", fmt.Errorf("failed to write boot file: %w", err)
	}
	log.Info().
		Str("install_path", installPath).
		Str("shared_path", sharedPath).
		Str("boot_file", bootFile).
		Str("game", gameName).
		Msg("AmigaVision boot file written")

	return "\t<setname>Amiga</setname>\n", nil
}

// fileHolds reports whether path is a regular file containing exactly want.
// The size is checked first so an unexpected large file is never read.
func fileHolds(fs afero.Fs, path string, want []byte) bool {
	info, err := fs.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(want)) {
		return false
	}
	existing, err := afero.ReadFile(fs, path)
	return err == nil && bytes.Equal(existing, want)
}

func amigaVisionBootImagePath(path string) string {
	for _, image := range []string{"AmigaVision.hdf", "MegaAGS.hdf"} {
		imagePath := filepath.Join(path, image)
		if _, err := os.Stat(imagePath); err == nil {
			return imagePath
		}
	}
	return ""
}

func findAmigaVisionInstallPath(cfg *config.Instance, roots RootDirLister, listingName, gameName string) string {
	if cfg == nil {
		log.Debug().Msg("AmigaVision install search skipped: config is nil")
		return ""
	}

	var preferred []string
	var other []string
	rootDirs := roots.RootDirs(cfg)
	log.Debug().
		Strs("roots", rootDirs).
		Str("listing", listingName).
		Str("game", gameName).
		Msg("searching for AmigaVision install path")
	for _, root := range rootDirs {
		candidate := filepath.Join(root, "Amiga")
		bootImagePath := amigaVisionBootImagePath(candidate)
		hasBootImage := bootImagePath != ""
		listingContainsGame := false
		if hasBootImage {
			listingContainsGame = amigaListingContains(candidate, listingName, gameName)
		}
		log.Debug().
			Str("root", root).
			Str("candidate", candidate).
			Str("boot_image", bootImagePath).
			Bool("has_boot_image", hasBootImage).
			Bool("listing_contains_game", listingContainsGame).
			Msg("checked AmigaVision install candidate")
		if !hasBootImage || !listingContainsGame {
			continue
		}
		if strings.HasSuffix(strings.ToLower(filepath.Clean(candidate)), filepath.Join("games", "amiga")) {
			preferred = append(preferred, candidate)
			continue
		}
		other = append(other, candidate)
	}
	if len(preferred) > 0 {
		log.Debug().Str("install_path", preferred[0]).Msg("selected preferred AmigaVision install path")
		return preferred[0]
	}
	if len(other) > 0 {
		log.Debug().Str("install_path", other[0]).Msg("selected fallback AmigaVision install path")
		return other[0]
	}
	log.Warn().
		Str("listing", listingName).
		Str("game", gameName).
		Msg("no AmigaVision install path matched listing entry")
	return ""
}

func amigaListingContains(installPath, listingName, gameName string) bool {
	listingPath := filepath.Join(installPath, "listings", listingName)
	f, err := os.Open(listingPath) //nolint:gosec // Internal AmigaVision listing path
	if err != nil {
		log.Debug().Err(err).Str("listing_path", listingPath).Msg("failed to open AmigaVision listing")
		return false
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			log.Error().Err(closeErr).Msg("failed to close AmigaVision listing")
		}
	}()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if scanner.Text() == gameName {
			return true
		}
	}
	if err := scanner.Err(); err != nil {
		log.Warn().Err(err).Str("listing_path", listingPath).Msg("failed to scan AmigaVision listing")
	}
	return false
}

func hookNeoGeo(_ *config.Instance, _ RootDirLister, _ *Core, path string) (string, error) {
	// neogeo core allows launching zips and folders
	if strings.HasSuffix(strings.ToLower(path), ".zip") || filepath.Ext(path) == "" {
		return fmt.Sprintf(
			"\t<file delay=\"%d\" type=%q index=\"%d\" path=\"../../../../..%s\"/>\n",
			1,
			"f",
			1,
			path,
		), nil
	}

	return "", nil
}

func hookAmigaCD32(_ *config.Instance, _ RootDirLister, _ *Core, path string) (string, error) {
	return patchAmigaCD32(afero.NewOsFs(), "/media/fat/config/AmigaCD32.cfg", path)
}

func patchAmigaCD32(fs afero.Fs, configPath, path string) (string, error) {
	info, err := fs.Stat(configPath)
	if err != nil {
		return "", fmt.Errorf("failed to stat AmigaCD32.cfg: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("AmigaCD32.cfg is not a regular file")
	}

	// Validate file extension
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".cue" && ext != ".chd" && ext != ".iso" {
		return "", fmt.Errorf("unsupported CD32 file format: %s (supported: .cue, .chd, .iso)", ext)
	}

	// Convert path to format expected by AmigaCD32
	gamePath := path
	// Remove /media prefix if present
	gamePath = strings.TrimPrefix(gamePath, "/media")
	// Ensure no leading double slashes
	gamePath = strings.TrimPrefix(gamePath, "/")
	// Ensure path starts with ../
	if !strings.HasPrefix(gamePath, "../") {
		gamePath = "../" + gamePath
	}

	const pathOffset = 3100
	const maxPathLength = 108
	// Bound reads of a user-supplied binary configuration, including growth
	// after Stat. Normal core configuration files are much smaller than this.
	const maxConfigSize = 16 << 20
	if len(gamePath) > maxPathLength {
		return "", fmt.Errorf("CD32 path too long: %d bytes (max: %d)", len(gamePath), maxPathLength)
	}
	file, err := fs.Open(configPath)
	if err != nil {
		return "", fmt.Errorf("failed to open AmigaCD32.cfg: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxConfigSize+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return "", fmt.Errorf("failed to read AmigaCD32.cfg: %w", err)
	}
	if len(data) < pathOffset+maxPathLength || len(data) > maxConfigSize {
		return "", errors.New("AmigaCD32.cfg has invalid size")
	}
	field := make([]byte, maxPathLength)
	copy(field, gamePath)
	// Relaunching the same disc leaves the config as it is.
	if !bytes.Equal(data[pathOffset:pathOffset+maxPathLength], field) {
		copy(data[pathOffset:pathOffset+maxPathLength], field)
		if err := pathutil.WriteFileAtomic(fs, configPath, data, info.Mode().Perm()); err != nil {
			return "", fmt.Errorf("failed to update AmigaCD32.cfg: %w", err)
		}
	}

	// Return setname override to prevent adding file tag
	return "\t<setname>AmigaCD32</setname>\n", nil
}

var systemHooks = map[string]func(*config.Instance, RootDirLister, *Core, string) (string, error){
	"FDS":             hookFDS,
	"WonderSwanColor": hookWSC,
	"ao486":           hookAo486,
	"Amiga":           hookAmiga,
	"AmigaCD32":       hookAmigaCD32,
	"CommodoreCDTV":   hookCDTV,
	"Intellivision":   hookIntellivision,
	"NeoGeo":          hookNeoGeo,
}

// RunSystemHook runs the launch hook of system, if it has one. roots is
// only asked for its folders by hooks that search them.
func RunSystemHook(cfg *config.Instance, roots RootDirLister, system *Core, path string) (string, error) {
	if hook, ok := systemHooks[system.ID]; ok {
		return hook(cfg, roots, system, path)
	}

	return "", nil
}
