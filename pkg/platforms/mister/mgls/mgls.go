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

package mgls

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	s "strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/cores"
	mglgen "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/mgl"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/tracker/activegame"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// Option sets one OSD option on a launched core.
type Option = mglgen.Option

// Reset holds the core's reset button after the media is loaded.
type Reset = mglgen.Reset

// Setting is an element added to a generated MGL after the media.
type Setting = mglgen.Setting

// missingRequestedFileError preserves the diagnostic and filesystem cause while
// marking a missing user-selected file as an expected launch failure.
type missingRequestedFileError struct {
	error
}

func (missingRequestedFileError) Is(target error) bool {
	return target == zapscript.ErrFileNotFound
}

func (e missingRequestedFileError) Unwrap() error {
	return e.error
}

type commandInterfaceWriter struct {
	open func() (io.WriteCloser, error)
	sent *atomic.Uint64
}

// loadsSent counts launch commands written to Main's command interface.
var loadsSent atomic.Uint64

// LoadsSent returns how many launch commands have reached Main's command
// interface. A launch that fails with the count unchanged never asked Main
// to load anything.
func LoadsSent() uint64 {
	return loadsSent.Load()
}

// lastLoadAt is when a load_core command was last written to Main's command
// interface, in Unix nanoseconds.
var lastLoadAt atomic.Int64

// NoteLoadSent records that a load_core command has just been written to
// Main's command interface.
func NoteLoadSent() {
	lastLoadAt.Store(time.Now().UnixNano())
}

// LastLoadSent returns when a load_core command was last written to Main's
// command interface, or the zero time if none has been.
func LastLoadSent() time.Time {
	at := lastLoadAt.Load()
	if at == 0 {
		return time.Time{}
	}
	return time.Unix(0, at)
}

// MRA represents the structure of a MiSTer Arcade ROM file.
type MRA struct {
	XMLName xml.Name `xml:"misterromdescription"`
	SetName string   `xml:"setname"`
	// Parents holds every <parent> element, so a caller can tell one
	// parent from a repeated, ambiguous one.
	Parents []string `xml:"parent"`
	Name    string   `xml:"name"`
	Rbf     string   `xml:"rbf"`
	Roms    []MRARom `xml:"rom"`
}

// MRARom is a <rom> element of an MRA. Zip names the archives the ROM data
// comes from, separated by | when there are alternatives.
type MRARom struct {
	Zip string `xml:"zip,attr"`
}

func newCommandInterfaceWriter(fs afero.Fs) commandInterfaceWriter {
	return commandInterfaceWriter{
		open: func() (io.WriteCloser, error) {
			return fs.OpenFile(misterconfig.CmdInterface, os.O_RDWR, 0)
		},
		sent: &loadsSent,
	}
}

func (w commandInterfaceWriter) Write(p []byte) (int, error) {
	cmd, err := w.open()
	if err != nil {
		return 0, fmt.Errorf("failed to open command interface: %w", err)
	}
	defer func() {
		if closeErr := cmd.Close(); closeErr != nil {
			log.Error().Err(closeErr).Msg("failed to close command interface")
		}
	}()

	n, err := cmd.Write(p)
	if err != nil {
		return n, fmt.Errorf("write command interface: %w", err)
	}
	NoteLoadSent()
	if w.sent != nil {
		w.sent.Add(1)
	}
	return n, nil
}

// ReadMRA parses an MRA file and returns the MRA struct with extracted metadata.
func ReadMRA(path string) (MRA, error) {
	var mra MRA

	// Check if file exists
	if _, err := os.Stat(path); err != nil {
		return mra, fmt.Errorf("failed to stat MRA file: %w", err)
	}

	// Read the file
	data, err := os.ReadFile(path) //nolint:gosec // Path is validated MRA file from user's media directory
	if err != nil {
		return mra, fmt.Errorf("failed to read MRA file: %w", err)
	}

	// Parse XML
	err = xml.Unmarshal(data, &mra)
	if err != nil {
		return mra, fmt.Errorf("failed to parse MRA XML: %w", err)
	}

	return mra, nil
}

// GenerateMgl is retained for compatibility. New dependency-light callers
// should use mgl.Generate directly.
func GenerateMgl(core *cores.Core, rbfPath, path, override string, options ...Setting) (string, error) {
	//nolint:wrapcheck // Compatibility wrapper preserves the dependency-light package error.
	return mglgen.Generate(core, rbfPath, path, override, options...)
}

func writeTempFile(content string) (string, error) {
	tmpFile, err := os.Create(misterconfig.LastLaunchFile)
	if err != nil {
		return "", fmt.Errorf("failed to create temp file: %w", err)
	}
	defer func() {
		if closeErr := tmpFile.Close(); closeErr != nil {
			log.Error().Err(closeErr).Msg("failed to close temp MGL file")
		}
	}()

	_, err = tmpFile.WriteString(content)
	if err != nil {
		return "", fmt.Errorf("failed to write to temp file: %w", err)
	}
	return tmpFile.Name(), nil
}

func validateLoadCorePath(path string) error {
	for _, r := range path {
		if unicode.IsControl(r) {
			return fmt.Errorf("load_core path contains control character: %q", path)
		}
	}
	return nil
}

// ErrLaunchFileInZip is returned for an MGL, MRA or RBF path inside a zip.
// MiSTer Main loads these from disk and cannot reach inside an archive, so
// no launcher can run one.
var ErrLaunchFileInZip = fmt.Errorf("%w: MiSTer cannot load this file from inside a zip", helpers.ErrNoLauncher)

// inZip reports whether a lowercased path names an entry inside a zip.
func inZip(lowerPath string) bool {
	return s.Contains(filepath.ToSlash(lowerPath), ".zip/")
}

func launchFileWithDefaults(path string) error {
	fs := afero.NewOsFs()
	return launchFile(fs, newCommandInterfaceWriter(fs), path, true)
}

func launchGeneratedFile(path string) error {
	fs := afero.NewOsFs()
	return launchFile(fs, newCommandInterfaceWriter(fs), path, false)
}

func launchFile(fs afero.Fs, commandWriter io.Writer, path string, requested bool) error {
	validationErr := validateLoadCorePath(path)
	if validationErr != nil {
		return validationErr
	}

	lowerPath := s.ToLower(path)
	if !s.HasSuffix(lowerPath, ".mgl") && !s.HasSuffix(lowerPath, ".mra") && !s.HasSuffix(lowerPath, ".rbf") {
		return fmt.Errorf("not a valid launch file: %s", path)
	}

	if _, err := fs.Stat(path); err != nil {
		// Only ENOTDIR shows the path runs through a file; a real directory
		// named like a zip can still fail for any other reason.
		if inZip(lowerPath) && errors.Is(err, syscall.ENOTDIR) {
			return fmt.Errorf("%w: %s", ErrLaunchFileInZip, path)
		}
		wrapped := fmt.Errorf("launch file not accessible: %w", err)
		// A generated MGL disappearing is an internal failure, not missing media.
		if requested && errors.Is(err, os.ErrNotExist) {
			return missingRequestedFileError{wrapped}
		}
		return wrapped
	}

	log.Debug().Str("file", path).Msg("sending to command interface")
	command := "load_core " + path
	if _, err := fmt.Fprintln(commandWriter, command); err != nil {
		return fmt.Errorf("failed to write to command interface: %w", err)
	}
	log.Info().Str("command", command).Msg("command interface launch request sent")

	return nil
}

func launchTempMgl(
	cfg *config.Instance, roots cores.RootDirLister, system *cores.Core, path string, options []Setting,
) error {
	mgl, err := buildLaunchMgl(cfg, roots, cores.GlobalRBFCache, system, path, options)
	if err != nil {
		return err
	}

	tmpFile, err := writeTempFile(mgl)
	if err != nil {
		return fmt.Errorf("failed to write temp file: %w", err)
	}

	return launchGeneratedFile(tmpFile)
}

// buildLaunchMgl generates the MGL for launching path on system, naming the
// exact RBF the cache resolved so Main cannot pick another build of it.
func buildLaunchMgl(
	cfg *config.Instance,
	roots cores.RootDirLister,
	cache *cores.RBFCache,
	system *cores.Core,
	path string,
	options []Setting,
) (string, error) {
	rbfInfo, err := cache.Resolve(cfg, system)
	if err != nil {
		return "", fmt.Errorf("resolving core RBF: %w", err)
	}

	override, err := cores.RunSystemHook(cfg, roots, system, path)
	if err != nil {
		return "", fmt.Errorf("failed to run system hook: %w", err)
	}
	if override != "" {
		log.Debug().Str("system", system.ID).Str("hook_result", override).Msg("system hook executed")
	}

	mgl, err := GenerateMgl(system, rbfInfo.MglExactName(), path, override, options...)
	if err != nil {
		return "", fmt.Errorf("failed to generate MGL: %w", err)
	}
	log.Debug().Str("system", system.ID).Msg("MGL generated successfully")
	log.Debug().Str("mgl_content", mgl).Msg("generated MGL content")
	return mgl, nil
}

// LaunchShortCore attempts to launch a core with a short path, as per what's
// allowed in an MGL file.
func LaunchShortCore(path string) error {
	mgl := fmt.Sprintf(
		"<mistergamedescription>\n\t<rbf>%s</rbf>\n</mistergamedescription>\n",
		path,
	)

	tmpFile, err := writeTempFile(mgl)
	if err != nil {
		return fmt.Errorf("failed to write to command interface: %w", err)
	}

	return launchGeneratedFile(tmpFile)
}

// writeCurrentPath writes the CURRENTPATH, FULLPATH, and FILESELECT files
// to match the format mister_main uses when launching a game from the menu.
// mister_main doesn't write these files when launching .mra files via
// load_core, so we do it here to keep external tools (e.g. marquee displays)
// working correctly.
func writeCurrentPath(path string) {
	writeCurrentPathTo(
		path,
		misterconfig.CurrentPathFile,
		misterconfig.FullPathFile,
		misterconfig.FileSelectFile,
	)
}

func writeCurrentPathTo(
	path, currentPathFile, fullPathFile, fileSelectFile string,
) {
	fname := filepath.Base(path)
	//nolint:gosec // MiSTer system files, need to be readable by other apps
	if err := os.WriteFile(
		currentPathFile, []byte(fname), 0o644,
	); err != nil {
		log.Error().Err(err).Msg("failed to write CURRENTPATH")
	}
	//nolint:gosec // MiSTer system files
	if err := os.WriteFile(
		fullPathFile, []byte(path), 0o644,
	); err != nil {
		log.Error().Err(err).Msg("failed to write FULLPATH")
	}
	//nolint:gosec // MiSTer system files
	if err := os.WriteFile(
		fileSelectFile, []byte("selected"), 0o644,
	); err != nil {
		log.Error().Err(err).Msg("failed to write FILESELECT")
	}
}

// LaunchGame launches path on system. roots is the platform's root dir
// list, which some system hooks search for files the core needs.
func LaunchGame(cfg *config.Instance, roots cores.RootDirLister, system *cores.Core, path string) error {
	return LaunchGameWithOptions(cfg, roots, system, path, nil)
}

// LaunchGameWithOptions launches a game and asks Main to set OSD options on the
// core first. Options only travel in a generated MGL, so media that launches as
// an .mra or .mgl file ignores them.
func LaunchGameWithOptions(
	cfg *config.Instance, roots cores.RootDirLister, system *cores.Core, path string, options []Setting,
) error {
	ext := s.ToLower(filepath.Ext(path))
	log.Info().Str("system", system.ID).Str("path", path).Str("type", ext).Msg("launching game")

	switch ext {
	case ".mra":
		err := launchFileWithDefaults(path)
		if err != nil {
			return fmt.Errorf("failed to write to command interface: %w", err)
		}
		writeCurrentPath(path)
		log.Debug().Str("path", path).Msg("arcade game launched via MRA")
	case ".mgl":
		err := launchFileWithDefaults(path)
		if err != nil {
			return fmt.Errorf("failed to write to command interface: %w", err)
		}
		log.Debug().Str("path", path).Msg("game launched via MGL file")

		if activegame.ActiveGameEnabled() {
			if err := activegame.SetActiveGame(path); err != nil {
				log.Error().Err(err).Str("path", path).Msg("failed to set active game")
			}
		}
	default:
		err := launchTempMgl(cfg, roots, system, path, options)
		if err != nil {
			return fmt.Errorf("failed to write to command interface: %w", err)
		}
		log.Debug().Str("system", system.ID).Str("path", path).Msg("game launched via generated MGL")

		if activegame.ActiveGameEnabled() {
			if err := activegame.SetActiveGame(path); err != nil {
				log.Error().Err(err).Str("path", path).Msg("failed to set active game")
			}
		}
	}

	return nil
}

// LaunchCore Launch a core given a possibly partial path, as per MGL files.
func LaunchCore(cfg *config.Instance, pl platforms.Platform, system *cores.Core) error {
	if system.SetName != "" {
		return LaunchGame(cfg, pl, system, "")
	}

	rbfInfo, err := cores.GlobalRBFCache.Resolve(cfg, system)
	if err != nil {
		return fmt.Errorf("resolving core RBF: %w", err)
	}
	return loadCoreAtPath(rbfInfo.Path)
}

// LaunchCoreAtRBF loads an already-resolved RBF directly, bypassing system-ID
// based resolution. Used when a caller has picked a specific launcher/alt core
// rather than the system's default.
func LaunchCoreAtRBF(rbfInfo cores.RBFInfo) error {
	return loadCoreAtPath(rbfInfo.Path)
}

func loadCoreAtPath(path string) error {
	validationErr := validateLoadCorePath(path)
	if validationErr != nil {
		return validationErr
	}

	_, statErr := os.Stat(misterconfig.CmdInterface)
	if statErr != nil {
		return fmt.Errorf("command interface not accessible: %w", statErr)
	}

	cmd, err := os.OpenFile(misterconfig.CmdInterface, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("failed to open command interface: %w", err)
	}
	defer func() {
		if err := cmd.Close(); err != nil {
			log.Error().Err(err).Msg("failed to close command interface")
		}
	}()

	if _, err := fmt.Fprintf(cmd, "load_core %s\n", path); err != nil {
		return fmt.Errorf("failed to write to command interface: %w", err)
	}
	NoteLoadSent()

	return nil
}

func LaunchBasicFile(path string) error {
	var err error
	isGame := false
	ext := s.ToLower(filepath.Ext(path))
	switch ext {
	case ".mra":
		err = launchFileWithDefaults(path)
		if err != nil {
			return fmt.Errorf("failed to write to command interface: %w", err)
		}
		writeCurrentPath(path)
	case ".mgl":
		err = launchFileWithDefaults(path)
		if err != nil {
			return fmt.Errorf("failed to write to command interface: %w", err)
		}
		isGame = true
	case ".rbf":
		err = launchFileWithDefaults(path)
		if err != nil {
			return fmt.Errorf("failed to write to command interface: %w", err)
		}
	default:
		return fmt.Errorf("unknown file type: %s", ext)
	}

	if activegame.ActiveGameEnabled() && isGame {
		err := activegame.SetActiveGame(path)
		if err != nil {
			return fmt.Errorf("failed to set active game: %w", err)
		}
	}

	return nil
}

type MGLFile struct {
	XMLName xml.Name `xml:"file"`
	Type    string   `xml:"type,attr"`
	Path    string   `xml:"path,attr"`
	Delay   int      `xml:"delay,attr"`
	Index   int      `xml:"index,attr"`
}

type MGL struct {
	XMLName xml.Name `xml:"mistergamedescription"`
	Rbf     string   `xml:"rbf"`
	SetName string   `xml:"setname"`
	File    MGLFile  `xml:"file"`
}

// ErrMalformedMGL reports an MGL file that exists but does not decode as an
// MGL. MGLs are written by MiSTer and third-party scripts, so a truncated or
// foreign file is an expected input rather than a fault.
var ErrMalformedMGL = errors.New("malformed MGL")

func ReadMgl(path string) (MGL, error) {
	var mgl MGL

	cleanPath := filepath.Clean(path)
	if _, err := os.Stat(cleanPath); err != nil {
		return mgl, fmt.Errorf("failed to stat file: %w", err)
	}

	file, err := os.ReadFile(cleanPath) // #nosec G304 -- Reading trusted MGL configuration files
	if err != nil {
		return mgl, fmt.Errorf("failed to read file: %w", err)
	}

	decoder := xml.NewDecoder(bytes.NewReader(file))
	decoder.Strict = false

	err = decoder.Decode(&mgl)
	if err != nil {
		return mgl, fmt.Errorf("%w: %w", ErrMalformedMGL, err)
	}

	return mgl, nil
}
