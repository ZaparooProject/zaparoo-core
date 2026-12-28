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

package zapscript

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	apimodels "github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/boolutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/virtualpath"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/cardmemory"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript/advargs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript/titles"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// RunCommandOptions groups optional services used by specific command types.
type RunCommandOptions struct {
	WaitForMediaReady  func(context.Context) error
	AcquireMediaLaunch func() (platforms.MediaLaunchAccess, error)
	RecordMediaStop    func(reason string) (cancel func())
	StopSeq            func() uint64
	SkipMediaLaunch    func(platforms.ResolvedLaunch) bool
	// AdmitLaunch and AdmitMediaInstall carry the device's content policy
	// to the launch path. See platforms.CmdEnv.
	AdmitLaunch       func(target platforms.ResolvedLaunch, final bool) error
	AdmitMediaInstall func() error
	SystemPermitted   func(systemID string) bool
	// GuardPermits is asked, for a guarded token, whether the device
	// currently lets it run a command. Nil permits everything.
	GuardPermits       func(command string) bool
	PrepareMediaLaunch func(platforms.ResolvedLaunch) (bool, error)
	BeforeExit         func()
	RefreshOwnedDeck   func(ctx context.Context, deckID string)
	BackgroundMedia    func() *apimodels.ActiveMedia
	ActiveMedia        func() *apimodels.ActiveMedia
	ReaderCardText     func(reader string) (string, bool)
	Library            platforms.MediaLibrary
	PlaylistMemory     platforms.PlaylistMemory
	// ScanCtx ends when a newer scan supersedes the one running this
	// command. Nil when the command did not come from a scanned token.
	ScanCtx context.Context
	// InstallCtx ends when a download this command starts should stop. Nil
	// when the command did not come from a scanned token.
	InstallCtx      context.Context
	PlaybackManager audio.PlaybackManager
	UI              *uievents.Service
	LauncherManager *state.LauncherManager
	// Expansions is the budget the whole run shares for includes and
	// ZapLinks. Nil gives this one command a budget of its own.
	Expansions *ExpansionBudget
	// CardMemory is the memory of the card the run was scanned from. Nil
	// when the run has none.
	CardMemory *cardmemory.Memory
	// WriteCardMemory writes pending card memory to the card. A command
	// marked ?credits calls it once the credit is taken, before it runs.
	WriteCardMemory func() error
	// PrepareArcadeCard places the arcade card the run's card holds before
	// a launch starts. Nil when the card holds none.
	PrepareArcadeCard func(launcher *platforms.Launcher, path string) (undo func(), err error)
	// BeforeCommand is called once the command is admitted and its credit
	// taken, before it runs. An error from it is returned as it is.
	BeforeCommand func() error
	// CheckPlaytimeGrant reports whether a playtime extension would be
	// granted right now, without granting it. A card paying for one with a
	// credit is checked first, so a refused grant keeps its credit. Nil
	// skips the check.
	CheckPlaytimeGrant func(req *platforms.PlaytimeExtensionRequest) error
}

var (
	ErrArgCount     = errors.New("invalid number of arguments")
	ErrRequiredArgs = errors.New("arguments are required")
	ErrRemoteSource = errors.New("cannot run from remote source")
	ErrFileNotFound = errors.New("file not found")
	ErrNoHistory    = errors.New("no play history available")
	// ErrInvalidScript wraps a ZapScript parse failure.
	ErrInvalidScript = errors.New("invalid ZapScript")
	// ErrInvalidArguments identifies user-supplied advanced-argument failures.
	ErrInvalidArguments = advargs.ErrInvalidArguments
	// ErrUnknownCommand is returned for a command name with no handler.
	ErrUnknownCommand = errors.New("unknown command")
	// ErrCommandBlocked is returned for a command denied by configuration.
	ErrCommandBlocked = errors.New("command blocked")
	// ErrExecuteNotAllowed is returned when a command line is denied by the
	// allow_execute config.
	ErrExecuteNotAllowed = errors.New("execute not allowed")
	// ErrCommandNotPermitted is returned for a command outside the bound its
	// token carries. Unlike ErrCommandBlocked it is not a configuration
	// choice: it is the channel the token came from refusing to widen.
	ErrCommandNotPermitted = errors.New("command not permitted for this token")
	// ErrLaunchNotAdmitted is returned when the device's content policy
	// refuses a launch or a media download. The policy's own error is
	// wrapped alongside it and says why.
	ErrLaunchNotAdmitted = errors.New("launch not admitted")
	// ErrWriteNotAlone is returned when a write shares a script with other
	// commands. A write arms the next card scanned, which only works when it
	// is the token's whole script.
	ErrWriteNotAlone = errors.New("write must be the only command on a token")
	// ErrWriteUnsupported is returned when a write that is a script's only
	// command reaches the runner anyway, as it does from a control script.
	// Only a scanned token or a run request arms writes.
	ErrWriteUnsupported = errors.New("write can only run from a scanned token or run request")
	errAmbiguousPath    = errors.New("ambiguous case-insensitive path")
)

// IsExpectedRunError reports whether a failed command or token run is an
// expected user, configuration or environment condition that should be logged
// at Warn rather than Error (keeping it out of Sentry). These are not bugs: a
// missing file or title, media no launcher handles, a double-tap during an
// active launch, a user-supplied system, command or argument that isn't valid,
// a launcher whose program or service isn't available, a user script that
// failed, or a run refused by configuration, by a hook, or by the bound the
// token carries. Cancellation is handled separately by callers.
func IsExpectedRunError(err error) bool {
	if err == nil {
		return false
	}
	// A repair error tells the user what to install, such as a missing
	// MiSTer core or emulator, so it is the device's setup and not a bug.
	if _, ok := errors.AsType[*platforms.LaunchRepairError](err); ok {
		return true
	}
	for _, target := range expectedRunErrors {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

var expectedRunErrors = []error{
	ErrFileNotFound,
	ErrScriptUnreadable,
	ErrInvalidScript,
	ErrInvalidArguments,
	ErrExpansionLimit,
	// Nothing running for a command about the running media, and a library
	// edit the library refused, are the script meeting the device's state.
	ErrNoActiveMedia,
	platforms.ErrLibraryRefused,
	ErrDeckNotFound,
	// A command written with the wrong arguments is the script's mistake.
	ErrArgCount,
	ErrRequiredArgs,
	ErrUnknownCommand,
	ErrWriteNotAlone,
	ErrWriteUnsupported,
	// Refusals by configuration are the setting working, not a bug.
	ErrCommandBlocked,
	ErrCommandNotPermitted,
	ErrLaunchNotAdmitted,
	ErrExecuteNotAllowed,
	ErrInputNotAllowed,
	ErrInputBlocked,
	ErrExecuteTimeout,
	ErrExecuteExitStatus,
	ErrHTTPNotAllowed,
	ErrRemoteSource,
	ErrNoHistory,
	ErrNoPlaylistActive,
	ErrNoControlCapabilities,
	ErrUnsupportedControlAction,
	titles.ErrNoMatch,
	titles.ErrLowConfidence,
	systemdefs.ErrUnknownSystem,
	helpers.ErrNoLauncher,
	virtualpath.ErrSchemeMismatch,
	platforms.ErrScriptAlreadyRunning,
	platforms.ErrConsoleUnavailable,
	platforms.ErrLauncherUnavailable,
	// A playlist move refused while another launch runs is busy, the same as
	// a launch the guard refuses.
	state.ErrLaunchInProgress,
	state.ErrLaunchBlockedByHook,
	state.ErrLaunchRequiresProfile,
	state.ErrRunZapScriptDisabled,
	playtime.ErrLimitReached,
	// A card out of credits, lifted mid-write or full is the card, not a bug.
	cardmemory.ErrNoCredits,
	cardmemory.ErrNotWritable,
	cardmemory.ErrUntrusted,
	cardmemory.ErrWrite,
	cardmemory.ErrTooLarge,
	cardmemory.ErrMissingKey,
	cardmemory.ErrNotNumber,
}

// GetLauncherIDs extracts launcher IDs from the platform for validation context.
func GetLauncherIDs(pl platforms.Platform, cfg *config.Instance) []string {
	return launcherIDs(pl.Launchers(cfg))
}

func launcherIDs(launchers []platforms.Launcher) []string {
	ids := make([]string, len(launchers))
	for i := range launchers {
		ids[i] = launchers[i].ID
	}
	return ids
}

// ParseAdvArgs parses and validates advanced arguments for a command.
// Returns an error if parsing or validation fails.
func ParseAdvArgs[T any](pl platforms.Platform, env *platforms.CmdEnv, dest *T) error {
	ctx := advargs.NewParseContext(launcherIDs(env.Launchers.Get(pl, env.Cfg)))
	if err := advargs.Parse(env.Cmd.AdvArgs.Raw(), dest, ctx); err != nil {
		return fmt.Errorf("failed to parse advanced args: %w", err)
	}
	return nil
}

type cmdFunc = func(platforms.Platform, platforms.CmdEnv) (platforms.CmdResult, error)

var (
	cmdMapOnce sync.Once
	cmdMapVal  map[string]cmdFunc
)

func lookupCmd(name string) (cmdFunc, bool) {
	cmdMapOnce.Do(func() {
		cmdMapVal = map[string]cmdFunc{
			zapscript.ZapScriptCmdLaunch:       cmdLaunch,
			zapscript.ZapScriptCmdLaunchSystem: cmdSystem,
			zapscript.ZapScriptCmdLaunchRandom: cmdRandom,
			zapscript.ZapScriptCmdLaunchSearch: cmdSearch,
			zapscript.ZapScriptCmdLaunchTitle:  cmdTitle,
			zapscript.ZapScriptCmdLaunchLast:   cmdLaunchLast,

			zapscript.ZapScriptCmdPlaylistPlay:     cmdPlaylistPlay,
			zapscript.ZapScriptCmdPlaylistStop:     cmdPlaylistStop,
			zapscript.ZapScriptCmdPlaylistNext:     cmdPlaylistNext,
			zapscript.ZapScriptCmdPlaylistPrevious: cmdPlaylistPrevious,
			zapscript.ZapScriptCmdPlaylistGoto:     cmdPlaylistGoto,
			zapscript.ZapScriptCmdPlaylistPause:    cmdPlaylistPause,
			zapscript.ZapScriptCmdPlaylistLoad:     cmdPlaylistLoad,
			zapscript.ZapScriptCmdPlaylistOpen:     cmdPlaylistOpen,

			zapscript.ZapScriptCmdExecute: cmdExecute,
			zapscript.ZapScriptCmdDelay:   cmdDelay,
			zapscript.ZapScriptCmdStop:    cmdStop,
			zapscript.ZapScriptCmdEcho:    cmdEcho,
			zapscript.ZapScriptCmdInclude: cmdInclude,

			zapscript.ZapScriptCmdControl:    cmdControl,
			zapscript.ZapScriptCmdScreenshot: cmdScreenshot,

			zapscript.ZapScriptCmdProfile:      cmdProfile,
			zapscript.ZapScriptCmdProfileClear: cmdProfileClear,

			zapscript.ZapScriptCmdPlaytimeExtend: cmdPlaytimeExtend,

			zapscript.ZapScriptCmdCollectionAdd:    cmdCollectionAdd,
			zapscript.ZapScriptCmdCollectionRemove: cmdCollectionRemove,

			zapscript.ZapScriptCmdWrite: cmdWrite,

			zapscript.ZapScriptCmdMemorySet:   cmdMemorySet,
			zapscript.ZapScriptCmdMemoryAdd:   cmdMemoryAdd,
			zapscript.ZapScriptCmdMemoryClear: cmdMemoryClear,
			zapscript.ZapScriptCmdWhen:        cmdWhen,

			zapscript.ZapScriptCmdMisterINI:       forwardCmd,
			zapscript.ZapScriptCmdMisterCore:      forwardCmd,
			zapscript.ZapScriptCmdMisterScript:    forwardCmd,
			zapscript.ZapScriptCmdMisterMGL:       forwardCmd,
			zapscript.ZapScriptCmdMisterWallpaper: forwardCmd,

			zapscript.ZapScriptCmdHTTPGet:  cmdHTTPGet,
			zapscript.ZapScriptCmdHTTPPost: cmdHTTPPost,

			zapscript.ZapScriptCmdInputKeyboard: cmdKeyboard,
			zapscript.ZapScriptCmdInputGamepad:  cmdGamepad,
			zapscript.ZapScriptCmdInputText:     cmdInputText,
			zapscript.ZapScriptCmdInputCoinP1:   cmdCoinP1,
			zapscript.ZapScriptCmdInputCoinP2:   cmdCoinP2,
			zapscript.ZapScriptCmdInputCoinP3:   cmdCoinP3,
			zapscript.ZapScriptCmdInputCoinP4:   cmdCoinP4,

			zapscript.ZapScriptCmdInputKey: cmdKey,     // DEPRECATED
			zapscript.ZapScriptCmdKey:      cmdKey,     // DEPRECATED
			zapscript.ZapScriptCmdCoinP1:   cmdCoinP1,  // DEPRECATED
			zapscript.ZapScriptCmdCoinP2:   cmdCoinP2,  // DEPRECATED
			zapscript.ZapScriptCmdRandom:   cmdRandom,  // DEPRECATED
			zapscript.ZapScriptCmdShell:    cmdExecute, // DEPRECATED
			zapscript.ZapScriptCmdCommand:  cmdExecute, // DEPRECATED
			zapscript.ZapScriptCmdINI:      forwardCmd, // DEPRECATED
			zapscript.ZapScriptCmdSystem:   cmdSystem,  // DEPRECATED
			zapscript.ZapScriptCmdGet:      cmdHTTPGet, // DEPRECATED
		}
	})
	f, ok := cmdMapVal[name]
	return f, ok
}

// isSensitiveCommand returns true if the command's arguments may contain
// sensitive data (URLs with API keys, keyboard input sequences, etc.) and
// should not be included in log output.
func isSensitiveCommand(cmdName string) bool {
	switch cmdName {
	case zapscript.ZapScriptCmdProfile,
		zapscript.ZapScriptCmdPlaytimeExtend,
		zapscript.ZapScriptCmdWrite,
		zapscript.ZapScriptCmdHTTPGet,
		zapscript.ZapScriptCmdHTTPPost,
		zapscript.ZapScriptCmdInputKeyboard,
		zapscript.ZapScriptCmdInputGamepad,
		zapscript.ZapScriptCmdExecute,
		zapscript.ZapScriptCmdInputKey, // DEPRECATED
		zapscript.ZapScriptCmdKey,      // DEPRECATED
		zapscript.ZapScriptCmdGet,      // DEPRECATED
		zapscript.ZapScriptCmdShell,    // DEPRECATED
		zapscript.ZapScriptCmdCommand:  // DEPRECATED
		return true
	default:
		return false
	}
}

// IsMediaDisruptingCommand returns true if the command would change or stop
// the currently playing media. Used by launch guard to decide whether a token
// should be staged for confirmation.
func IsMediaDisruptingCommand(cmdName string) bool {
	return IsMediaLaunchingCommand(cmdName) || IsPlaylistCommand(cmdName) || cmdName == zapscript.ZapScriptCmdStop
}

// IsMediaLaunchingCommand returns true if the command launches media and should be subject to playtime limits.
func IsMediaLaunchingCommand(cmdName string) bool {
	switch cmdName {
	// Launch commands
	case zapscript.ZapScriptCmdLaunch,
		zapscript.ZapScriptCmdLaunchSystem,
		zapscript.ZapScriptCmdLaunchRandom,
		zapscript.ZapScriptCmdLaunchSearch,
		zapscript.ZapScriptCmdLaunchTitle,
		zapscript.ZapScriptCmdLaunchLast:
		return true

	// MiSTer MGL launches games
	case zapscript.ZapScriptCmdMisterMGL:
		return true

	// Deprecated aliases
	case zapscript.ZapScriptCmdRandom, // alias for launch.random
		zapscript.ZapScriptCmdSystem: // alias for launch.system
		return true

	default:
		return false
	}
}

// IsValidCommand returns true if the command name is a valid ZapScript command.
func IsValidCommand(cmdName string) bool {
	_, ok := lookupCmd(cmdName)
	return ok
}

// cmdWrite handles a write that reached the command runner. A write on its
// own is armed by the token pipeline before any command runs, so one that
// gets here shares its script with other commands or came from a path that
// does not arm writes.
//
//nolint:gocritic // single-use parameter in command handler
func cmdWrite(_ platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	if env.TotalCommands != 1 {
		return platforms.CmdResult{}, ErrWriteNotAlone
	}
	return platforms.CmdResult{}, ErrWriteUnsupported
}

//nolint:gocritic // single-use parameter in command handler
func forwardCmd(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	result, err := pl.ForwardCmd(&env)
	if err != nil {
		return result, fmt.Errorf("failed to forward command: %w", err)
	}
	return result, nil
}

func findPathCaseInsensitive(fs afero.Fs, path string) (string, error) {
	if _, err := fs.Stat(path); err == nil {
		return path, nil
	} else if errors.Is(err, syscall.ENOTDIR) {
		// A path that runs through a file, such as a <file>.nsf/<n> track,
		// does not exist on disk; a launcher may still vouch for it.
		return "", fmt.Errorf("%w: %s", os.ErrNotExist, path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("failed to stat path %s: %w", path, err)
	}

	cleanPath := filepath.Clean(path)
	volume := filepath.VolumeName(cleanPath)
	pathWithoutVolume := strings.TrimPrefix(cleanPath, volume)
	isAbs := filepath.IsAbs(cleanPath)
	parts := strings.Split(pathWithoutVolume, string(filepath.Separator))

	current := volume
	if isAbs {
		current += string(filepath.Separator)
	} else if current == "" {
		current = "."
	}

	currentIsDir := true
	for i, part := range parts {
		if part == "" {
			continue
		}
		if !currentIsDir {
			// The path runs on through a file, such as a <file>.nsf/<n>
			// track. It is not on disk, but the corrected path is what a
			// launcher may vouch for.
			rest := append([]string{current}, parts[i:]...)
			return filepath.Join(rest...), fmt.Errorf("%w: %s", os.ErrNotExist, path)
		}

		// An entry spelled as asked is found with one lstat rather than by
		// reading the whole directory, which for a games folder means
		// thousands of entries. Lstat, as a directory listing reports, so a
		// link is never walked through.
		if part != "." && part != ".." {
			exact := filepath.Join(current, part)
			if info, err := lstatPath(fs, exact); err == nil {
				current = exact
				currentIsDir = info.IsDir()
				continue
			}
		}

		// Where names are looked up without regard to case, the lstat
		// above has already answered for every spelling.
		if dirFoldsCase(fs, current) {
			return "", os.ErrNotExist
		}

		names, err := readDirNames(fs, current)
		if err != nil {
			return "", fmt.Errorf("failed to read directory %s: %w", current, err)
		}

		var foldMatches []string
		for _, name := range names {
			if name == part {
				foldMatches = []string{name}
				break
			}
			if strings.EqualFold(name, part) {
				foldMatches = append(foldMatches, name)
			}
		}
		if len(foldMatches) == 0 {
			return "", os.ErrNotExist
		}
		if len(foldMatches) > 1 {
			slices.Sort(foldMatches)
			return "", fmt.Errorf("%w: component %q in %s matches %s", errAmbiguousPath, part, current,
				strings.Join(foldMatches, ", "))
		}
		next := filepath.Join(current, foldMatches[0])
		info, err := lstatPath(fs, next)
		if err != nil {
			// The entry went away after the directory was read.
			return "", os.ErrNotExist
		}
		current = next
		currentIsDir = info.IsDir()
	}

	return current, nil
}

// lstatPath stats path without following a final symlink when the
// filesystem can tell the difference, as a directory listing does.
func lstatPath(fs afero.Fs, path string) (os.FileInfo, error) {
	if lstater, ok := fs.(afero.Lstater); ok {
		info, _, err := lstater.LstatIfPossible(path)
		if err != nil {
			return nil, fmt.Errorf("lstat %s: %w", path, err)
		}
		return info, nil
	}
	info, err := fs.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	return info, nil
}

// dirNamesReader is a filesystem that answers directory listings itself,
// such as one that remembers them for the length of a launch.
type dirNamesReader interface {
	readDirNames(dir string) ([]string, error)
}

// readDirNames lists the entry names in dir, unsorted, without reading each
// entry's metadata.
func readDirNames(fs afero.Fs, dir string) ([]string, error) {
	if r, ok := fs.(dirNamesReader); ok {
		return r.readDirNames(dir)
	}
	return listDirNames(fs, dir)
}

func listDirNames(fs afero.Fs, dir string) ([]string, error) {
	f, err := fs.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("open directory: %w", err)
	}
	names, err := f.Readdirnames(-1)
	if closeErr := f.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return nil, fmt.Errorf("read directory names: %w", err)
	}
	return names, nil
}

func normalizeVirtualLookupPath(path string) string {
	return filepath.FromSlash(strings.ReplaceAll(path, `\`, "/"))
}

func virtualStatPath(lookupPath string, parts []string, end int) string {
	if filepath.IsAbs(lookupPath) {
		return filepath.Clean(strings.Join(parts[:end], string(filepath.Separator)))
	}

	return filepath.Join(parts[:end]...)
}

func pathLookupRoots(platformRoots []string, pathRoots ...string) []string {
	roots := make([]string, 0, len(platformRoots)+len(pathRoots))
	seen := make(map[string]struct{}, len(platformRoots)+len(pathRoots))

	addRoot := func(root string, requireAbsolute bool) {
		if root == "" {
			return
		}
		cleanRoot := filepath.Clean(root)
		if requireAbsolute && !filepath.IsAbs(cleanRoot) {
			return
		}
		if _, ok := seen[cleanRoot]; ok {
			return
		}
		seen[cleanRoot] = struct{}{}
		roots = append(roots, cleanRoot)
	}

	for _, root := range pathRoots {
		addRoot(root, true)
	}
	for _, root := range platformRoots {
		addRoot(root, false)
	}
	return roots
}

// FindLaunchFile resolves a launch path with the lookup rules a launch uses:
// an absolute path as is, a relative one under the games folders, and a
// virtual entry a launcher vouches for. It returns ErrFileNotFound when
// nothing matches.
func FindLaunchFile(
	fs afero.Fs,
	pl platforms.Platform,
	cfg *config.Instance,
	launchers *platforms.LauncherSnapshot,
	path string,
) (string, error) {
	return findFile(fs, pl, cfg, launchers, path)
}

// Check all games folders for a relative path to a file. A path that is not
// on disk is still found when one of the platform's launchers vouches for it
// as a virtual entry, such as a game named in a listing file.
func findFile(
	fs afero.Fs,
	pl platforms.Platform,
	cfg *config.Instance,
	launchers *platforms.LauncherSnapshot,
	path string,
	pathRoots ...string,
) (string, error) {
	// Cleaned first, so ".." after an archive cannot carry the final path
	// past the root check made on the archive.
	lookupPath := normalizeVirtualLookupPath(path)
	if lookupPath != "" {
		lookupPath = filepath.Clean(lookupPath)
	}
	ps := strings.Split(lookupPath, string(filepath.Separator))
	statPath := lookupPath
	var virtualParts []string

	// If the file is inside an archive, a disk image or a virtual list the
	// platform declares as a container, only the container is checked.
	containerExts := platforms.ContainerExtensions(pl)
	for i, p := range ps {
		ext := filepath.Ext(strings.ToLower(p))
		if slices.Contains(containerExts, ext) {
			statPath = virtualStatPath(lookupPath, ps, i+1)
			virtualParts = ps[i+1:]
			log.Debug().Msgf("found archive/txt, setting stat path: %s", statPath)
			break
		}
	}

	candidates := []string{statPath}
	if !filepath.IsAbs(statPath) {
		rootDirs := pathLookupRoots(pl.RootDirs(cfg), pathRoots...)
		candidates = make([]string, 0, len(rootDirs))
		for _, gf := range rootDirs {
			candidate := filepath.Join(gf, statPath)
			// A relative path names a file below a games folder. One that
			// climbs out of it with ".." is not looked up.
			if !helpers.PathHasPrefix(candidate, gf) {
				continue
			}
			candidates = append(candidates, candidate)
		}
	}

	var firstNonNotExistErr error
	var missing []string
	for _, candidate := range candidates {
		virtual := len(virtualParts) > 0
		resolvedPath, err := findPathCaseInsensitive(fs, candidate)
		if err == nil && virtual {
			full := filepath.Join(append([]string{resolvedPath}, virtualParts...)...)
			info, statErr := fs.Stat(resolvedPath)
			if isFolder := statErr == nil && info.IsDir(); !isFolder {
				log.Debug().Msgf("found file: %s", full)
				return full, nil
			}
			// A folder named like an archive or list is a folder, and the
			// file below it is looked up as any other file is.
			virtual = false
			candidate = full
			resolvedPath, err = findPathCaseInsensitive(fs, full)
		}
		if err == nil {
			log.Debug().Msgf("found file: %s", resolvedPath)
			return resolvedPath, nil
		}
		if errors.Is(err, errAmbiguousPath) {
			return "", err
		}
		if !errors.Is(err, os.ErrNotExist) {
			if firstNonNotExistErr == nil {
				firstNonNotExistErr = err
			}
			continue
		}
		if !virtual {
			// A case-corrected path is what a launcher would know it by.
			if resolvedPath != "" {
				candidate = resolvedPath
			}
			missing = append(missing, candidate)
		}
	}
	if len(missing) > 0 {
		all := vouchingLaunchers(launchers.Get(pl, cfg), helpers.GlobalLauncherCache)
		for _, candidate := range missing {
			for i := range all {
				if all[i].VirtualPathExists != nil && all[i].VirtualPathExists(cfg, candidate) {
					log.Debug().Str("launcher", all[i].ID).Msgf("found virtual entry: %s", candidate)
					return candidate, nil
				}
			}
		}
	}
	if firstNonNotExistErr != nil {
		return "", firstNonNotExistErr
	}

	return path, fmt.Errorf("%w: %s", ErrFileNotFound, path)
}

// vouchingLaunchers is every launcher a missing path may be vouched for by:
// the platform's, plus those only the launcher cache carries, such as native
// audio, which launch selection uses too.
func vouchingLaunchers(platformLaunchers []platforms.Launcher, cache *helpers.LauncherCache) []platforms.Launcher {
	if cache == nil {
		return platformLaunchers
	}
	all := slices.Clone(platformLaunchers)
	cached := cache.GetAllLaunchers()
	// MiSTer has a few hundred launchers on each side, so matching IDs by
	// scanning the list for each one is tens of thousands of comparisons.
	have := make(map[string]struct{}, len(all))
	for i := range all {
		have[all[i].ID] = struct{}{}
	}
	for i := range cached {
		id := cached[i].ID
		if _, ok := have[id]; !ok {
			have[id] = struct{}{}
			all = append(all, cached[i])
		}
	}
	return all
}

// effectiveScanMode returns the scan mode that applies to the token currently
// on a reader, so [[scan_mode]] reflects a per-reader override rather than the
// global setting alone. Falls back to the global mode when nothing is on a
// reader or the reader has since disconnected.
func effectiveScanMode(cfg *config.Instance, st *state.State) string {
	if active := st.GetActiveCard(); active.ReaderID != "" {
		if r, ok := st.GetReader(active.ReaderID); ok && r != nil {
			return strings.ToLower(cfg.ScanModeForReader(readers.DriverIDs(r), r.Path()))
		}
	}
	return strings.ToLower(cfg.ReadersScan().Mode)
}

func GetExprEnv(
	pl platforms.Platform,
	cfg *config.Instance,
	st *state.State,
	scanned *zapscript.ExprEnvScanned,
	launching *zapscript.ExprEnvLaunching,
) zapscript.ArgExprEnv {
	hostname, err := os.Hostname()
	if err != nil {
		log.Debug().Err(err).Msgf("error getting hostname, continuing")
	}

	var lastScanned zapscript.ExprEnvLastScanned
	if last := st.GetLastScanned(); last != nil {
		lastScanned = zapscript.ExprEnvLastScanned{
			ID:     last.UID,
			Value:  last.Text,
			Data:   last.Data,
			Traits: last.ReaderTraits,
		}
	}
	activeMedia := st.ActiveMedia()

	env := zapscript.ArgExprEnv{
		Platform: pl.ID(),
		Version:  config.AppVersion,
		ScanMode: effectiveScanMode(cfg, st),
		Device: zapscript.ExprEnvDevice{
			Hostname: hostname,
			OS:       runtime.GOOS,
			Arch:     runtime.GOARCH,
		},
		LastScanned:  lastScanned,
		MediaPlaying: activeMedia != nil,
		MediaReady:   st.ActiveMediaReady(),
		ActiveMedia:  zapscript.ExprEnvActiveMedia{},
		// A run without a card reads every memory key as missing.
		Memory: map[string]any{},
		Now:    time.Now().Unix(),
	}

	if activeMedia != nil {
		env.ActiveMedia.LauncherID = activeMedia.LauncherID
		env.ActiveMedia.SystemID = activeMedia.SystemID
		env.ActiveMedia.SystemName = activeMedia.SystemName
		env.ActiveMedia.Path = activeMedia.Path
		env.ActiveMedia.Name = activeMedia.Name
	}

	if scanned != nil {
		env.Scanned = *scanned
	}
	if launching != nil {
		env.Launching = *launching
	}

	return env
}

// RunCommand parses and runs a single ZapScript command.
func RunCommand(
	serviceCtx context.Context,
	pl platforms.Platform,
	cfg *config.Instance,
	plsc playlists.PlaylistController,
	token tokens.Token, //nolint:gocritic // single-use parameter in command handler
	cmd zapscript.Command,
	totalCmds int,
	currentIndex int,
	db *database.Database,
	opts *RunCommandOptions,
	exprEnv *zapscript.ArgExprEnv,
) (platforms.CmdResult, error) {
	logCmd := commandLogText(cmd)
	res, err := executeCommand(
		serviceCtx, pl, cfg, plsc, token, cmd, totalCmds, currentIndex, db, opts, exprEnv, &logCmd,
	)
	if err != nil {
		logCommandError(err, logCmd)
	}
	return res, err
}

// supersededLaunchWait is how long a launch waits for a run its scan
// superseded to let go of the launch lock. That run is stopping, a download
// within moments, so this only bounds a run that will not stop.
const supersededLaunchWait = 5 * time.Second

// startLaunch takes the launch lock for a command. A command from a scan
// waits, briefly, for a run its scan superseded to let go of it.
func startLaunch(serviceCtx context.Context, opts *RunCommandOptions) error {
	if opts.ScanCtx == nil {
		return opts.LauncherManager.TryStartLaunch() //nolint:wrapcheck // caller wraps as the launch guard
	}
	if serviceCtx == nil {
		serviceCtx = context.Background()
	}
	timer := time.NewTimer(supersededLaunchWait)
	defer timer.Stop()
	//nolint:wrapcheck // caller wraps as the launch guard
	return opts.LauncherManager.StartScanLaunch(serviceCtx, opts.ScanCtx, timer.C)
}

// commandLogText is how a command appears in the log: its name alone when
// its arguments may hold secrets.
func commandLogText(cmd zapscript.Command) string { //nolint:gocritic // value matches the runner's command type
	if isSensitiveCommand(cmd.Name) {
		return cmd.Name
	}
	return cmd.String()
}

// logCommandError logs a failed command once, at the level its cause
// deserves. Every failure of RunCommand passes through here, so callers that
// learn of the failure from a *runfailure.CommandError marked Logged must not
// report it at Error again.
func logCommandError(err error, logCmd string) {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		log.Debug().Err(err).Msgf("command cancelled: %s", logCmd)
	case errors.Is(err, ErrDelaySuperseded), errors.Is(err, state.ErrLaunchSuperseded):
		// Reported once, at info, by the script runner it ends.
	case IsExpectedRunError(err), IsLoggedRunError(err):
		log.Warn().Err(err).Msgf("error running command: %s", logCmd)
	default:
		log.Error().Err(err).Msgf("error running command: %s", logCmd)
	}
}

// loggedRunError marks a command failure RunCommand has already logged, so a
// caller that returns it on does not report the same failure again.
type loggedRunError struct {
	err error
}

func (e *loggedRunError) Error() string { return e.err.Error() }

func (e *loggedRunError) Unwrap() error { return e.err }

// IsLoggedRunError reports whether err carries a command failure RunCommand
// has already logged.
func IsLoggedRunError(err error) bool {
	_, ok := errors.AsType[*loggedRunError](err)
	return ok
}

// executeCommand is RunCommand without the failure log. logCmd starts as the
// command as given and is replaced by the command that actually ran once a
// zap link has resolved to it.
func executeCommand(
	serviceCtx context.Context,
	pl platforms.Platform,
	cfg *config.Instance,
	plsc playlists.PlaylistController,
	token tokens.Token, //nolint:gocritic // single-use parameter in command handler
	cmd zapscript.Command,
	totalCmds int,
	currentIndex int,
	db *database.Database,
	opts *RunCommandOptions,
	exprEnv *zapscript.ArgExprEnv,
	logCmd *string,
) (platforms.CmdResult, error) {
	if opts == nil {
		opts = &RunCommandOptions{}
	}
	unsafe := token.Unsafe
	newCmds := make([]zapscript.Command, 0)
	expansions := opts.Expansions
	if expansions == nil {
		expansions = &ExpansionBudget{}
	}
	cmd = foldURLQuery(cmd)

	linkValue, linkOwned, linkErr := checkZapLink(cfg, pl, db, cmd)
	if linkErr != nil {
		return platforms.CmdResult{}, fmt.Errorf("zap link error: %w", linkErr)
	}
	if linkValue != "" {
		// The link body is fetched from a remote server, so it is bounded on
		// the same terms as any other untrusted script.
		if lenErr := ValidateScriptLength(linkValue); lenErr != nil {
			return platforms.CmdResult{}, fmt.Errorf("zap link error: %w", lenErr)
		}
		// A playlist the account vouched for as the user's own is played as
		// served: the user's copy of it is the deck they already hold, not a
		// read-only one kept from the link.
		if !linkOwned {
			linkValue = adoptZapLinkDeck(db, cmd.Args[0], linkValue)
		}
		log.Info().Msgf("valid zap link, replacing cmd: %s", linkValue)
		reader := zapscript.NewParser(linkValue)
		script, parseErr := reader.ParseScript()
		switch {
		case parseErr != nil:
			return platforms.CmdResult{}, fmt.Errorf("error parsing zap link: %w", parseErr)
		case len(script.Cmds) == 0:
			return platforms.CmdResult{}, errors.New("zap link is empty")
		}
		// A link body can hold further links, including back to itself, so
		// every one charges the budget the run shares with includes.
		if spendErr := expansions.Spend(len(script.Cmds), len(linkValue)); spendErr != nil {
			return platforms.CmdResult{}, fmt.Errorf("zap link error: %w", spendErr)
		}
		if len(script.Cmds) > 1 {
			log.Warn().Msgf("zap link has multiple commands, queueing rest")
			newCmds = append(newCmds, script.Cmds[1:]...)
		}

		cmd = foldURLQuery(script.Cmds[0])
		// A link the account vouched for as the user's own card or deck runs
		// trusted, the way a card the user wrote does; any other link body
		// runs untrusted. The answer only ever keeps trust, never restores
		// it: whatever made this token untrusted chose to run the link, and
		// owning the script does not make that choice the user's.
		unsafe = token.Unsafe || !linkOwned
	}

	for i, arg := range cmd.Args {
		reader := zapscript.NewParser(arg)
		output, evalErr := reader.EvalExpressions(*exprEnv)
		if evalErr != nil {
			return platforms.CmdResult{}, fmt.Errorf("error evaluating arg expression: %w", evalErr)
		}
		cmd.Args[i] = output
	}

	var advArgEvalErr error
	cmd.AdvArgs.Range(func(k zapscript.Key, arg string) bool {
		reader := zapscript.NewParser(arg)
		output, evalErr := reader.EvalExpressions(*exprEnv)
		if evalErr != nil {
			advArgEvalErr = fmt.Errorf("error evaluating advanced arg expression: %w", evalErr)
			return false
		}
		cmd.AdvArgs = cmd.AdvArgs.With(k, output)
		return true
	})
	if advArgEvalErr != nil {
		return platforms.CmdResult{}, advArgEvalErr
	}

	if when, ok := cmd.AdvArgs.GetWhen(); ok && !boolutil.IsTruthy(when) {
		log.Debug().Msgf("skipping command, does not meet when criteria: %s", cmd.Name)
		return platforms.CmdResult{
			Unsafe:      unsafe,
			NewCommands: newCmds,
		}, nil
	}

	cmdFn, ok := lookupCmd(cmd.Name)
	if !ok {
		return platforms.CmdResult{}, fmt.Errorf("%w: %s", ErrUnknownCommand, cmd.Name)
	}

	if cfg.IsCommandBlocked(cmd.Name) {
		return platforms.CmdResult{}, fmt.Errorf("%w: %s", ErrCommandBlocked, cmd.Name)
	}

	// The token's own bound, checked after ZapLink resolution so it governs
	// what a link actually returned rather than what was asked for. Playlist
	// items and deck items inherit the bound with the token, so this one check
	// covers every level an indirection can reach.
	//
	// The bound is over command names only. A launch value that is a URL is
	// left alone: a card that delivers its own media is a URL and nothing
	// else, whether it arrives as a link body or as one item of a deck, and
	// the installer is what keeps that download inside the media directory.
	if !token.AllowedCommands.Allows(cmd.Name) {
		// A link that resolved to the wrong verb is the common way to see
		// this, and the command alone does not say why it was refused.
		log.Warn().Str("command", cmd.Name).Strs("permitted", token.AllowedCommands.Names()).
			Msg("command is outside the bound this token carries")
		return platforms.CmdResult{}, fmt.Errorf("%w: %s", ErrCommandNotPermitted, cmd.Name)
	}

	// A guarded token also answers to what the device enforces right now,
	// not only to the bound it was given on the way in. A device that
	// locked while this script was running, or waiting to run, stops it at
	// the next command the lock does not allow.
	if token.AllowedCommands.Guarded() && opts.GuardPermits != nil && !opts.GuardPermits(cmd.Name) {
		log.Warn().Str("command", cmd.Name).Msg("command is not permitted while the device is locked")
		return platforms.CmdResult{}, fmt.Errorf("%w: %s", ErrCommandNotPermitted, cmd.Name)
	}

	// A paid command the device would refuse is refused before the card
	// pays for it.
	if HasCredits(&cmd) {
		if checkErr := checkBeforePaying(pl, cfg, &cmd, token.Source, totalCmds+len(newCmds), opts); checkErr != nil {
			return platforms.CmdResult{}, checkErr
		}
	}

	// The credit is taken only for a command that may run, and before
	// anything the command does.
	if creditErr := takeCredit(&cmd, unsafe, opts); creditErr != nil {
		return platforms.CmdResult{}, creditErr
	}
	if opts.BeforeCommand != nil {
		if beforeErr := opts.BeforeCommand(); beforeErr != nil {
			return platforms.CmdResult{}, beforeErr
		}
	}

	env := platforms.CmdEnv{
		Cmd:                cmd,
		Cfg:                cfg,
		ServiceCtx:         serviceCtx,
		ScanCtx:            opts.ScanCtx,
		InstallCtx:         opts.InstallCtx,
		WaitForMediaReady:  opts.WaitForMediaReady,
		AcquireMediaLaunch: opts.AcquireMediaLaunch,
		RecordMediaStop:    opts.RecordMediaStop,
		StopSeq:            opts.StopSeq,
		SkipMediaLaunch:    opts.SkipMediaLaunch,
		AdmitLaunch:        opts.AdmitLaunch,
		AdmitMediaInstall:  opts.AdmitMediaInstall,
		SystemPermitted:    opts.SystemPermitted,
		PrepareMediaLaunch: opts.PrepareMediaLaunch,
		BeforeExit:         opts.BeforeExit,
		RefreshOwnedDeck:   opts.RefreshOwnedDeck,
		BackgroundMedia:    opts.BackgroundMedia,
		ActiveMedia:        opts.ActiveMedia,
		ReaderCardText:     opts.ReaderCardText,
		Library:            opts.Library,
		PlaylistMemory:     opts.PlaylistMemory,
		CardMemory:         opts.CardMemory,
		PrepareArcadeCard:  opts.PrepareArcadeCard,
		PlaybackManager:    opts.PlaybackManager,
		LauncherCache:      helpers.GlobalLauncherCache,
		Launchers:          &platforms.LauncherSnapshot{},
		UI:                 opts.UI,
		Playlist:           plsc,
		Source:             token.Source,
		ScanTime:           token.ScanTime,
		PathRoot:           token.PathRoot,
		// A ZapLink resolves one card command into a whole script, so the
		// count on the card understates what this token runs. Commands that
		// insist on running alone have to see the expanded total.
		TotalCommands:   totalCmds + len(newCmds),
		CurrentIndex:    currentIndex,
		Unsafe:          unsafe,
		AllowedCommands: token.AllowedCommands,
		Database:        db,
		ExprEnv:         exprEnv,
		SpendExpansion:  expansions.Spend,
	}

	if opts.LauncherManager != nil {
		env.LauncherCtx = opts.LauncherManager.GetContext()
		env.LaunchInProgress = opts.LauncherManager.Launching
		if token.Source == tokens.SourcePlaylist {
			env.LaunchInProgress = opts.LauncherManager.LockHeld
		}
	}

	// A ZapLink may replace a deferred launch with a different command kind.
	// Such commands have no resolved-target callback, but still need the
	// preparation that the service deferred for the original launch command.
	if opts.PrepareMediaLaunch != nil && !HasResolvedLaunchTarget(cmd.Name) {
		proceed, prepareErr := opts.PrepareMediaLaunch(platforms.ResolvedLaunch{})
		if prepareErr != nil {
			return platforms.CmdResult{}, prepareErr
		}
		if !proceed {
			return platforms.CmdResult{Unsafe: unsafe, NewCommands: newCmds}, nil
		}
	}

	// Acquire launch guard for media-launching commands to prevent concurrent launches
	// launch.random with a rotation, or on a deck, only queues a playlist, the
	// way playlist.play does, and each item takes the guard when it launches.
	// Holding it here would make the command's own playlist update look like a
	// second launch and be refused.
	releaseGuard := func() {}
	if IsMediaLaunchingCommand(cmd.Name) && !isQueuedRandom(&cmd) {
		if opts.LauncherManager == nil {
			return platforms.CmdResult{}, errors.New("launcher manager required for media-launching commands")
		}
		if opts.PrepareMediaLaunch != nil && HasResolvedLaunchTarget(cmd.Name) {
			// Preparation may wait for confirmation or run a hook that launches
			// its own media. Neither may hold the exclusive launch guard.
			env.AcquireLaunch = func() (func(), error) {
				if err := startLaunch(env.ServiceCtx, opts); err != nil {
					return nil, fmt.Errorf("launch guard: %w", err)
				}
				return opts.LauncherManager.EndLaunch, nil
			}
		} else {
			if guardErr := startLaunch(env.ServiceCtx, opts); guardErr != nil {
				return platforms.CmdResult{}, fmt.Errorf("launch guard: %w", guardErr)
			}
			releaseGuard = sync.OnceFunc(opts.LauncherManager.EndLaunch)
			defer releaseGuard()
		}
		env.LauncherCtx = opts.LauncherManager.GetContext()
	}

	*logCmd = commandLogText(cmd)
	log.Info().Msgf("running command: %s", *logCmd)
	res, err := cmdFn(pl, env)
	if playlistFile, ok := errors.AsType[*playlistFileLaunchError](err); ok {
		// The playlist's first item launches from the playlist queue and
		// takes the launch guard itself, so this command lets it go first.
		releaseGuard()
		log.Info().Str("path", playlistFile.path).Msg("playing playlist file")
		res, err = startPlaylistFile(pl, &env, playlistFile.path)
	}
	if errors.Is(err, errMediaLaunchSkipped) {
		// A resolved no-op is successful, including when wrapped by random
		// or last-played launch handlers. Preserve metadata and chained commands.
		log.Debug().Str("command", cmd.Name).Msg("resolved media launch skipped")
		res.MediaChanged = false
		err = nil
	}
	if err != nil {
		return platforms.CmdResult{}, err
	}

	res.Unsafe = unsafe
	// What the command expanded into runs first, then the rest of the link
	// body the command came from.
	res.NewCommands = append(res.NewCommands, newCmds...)
	return res, nil
}
