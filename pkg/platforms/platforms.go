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

package platforms

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio/radio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/updatepayload"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/cardmemory"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/idle"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/spf13/afero"
)

var ErrNotSupported = errors.New("operation not supported on this platform")

// ErrScannerUnavailable identifies an absent optional scanner source, not a
// configuration or I/O failure. Scanning remains incomplete so existing media
// is preserved. Return this directly, without joining it with another failure.
var ErrScannerUnavailable = errors.New("optional scanner source is unavailable")

// ErrScannerSourceUnreachable marks a configured scanner source, such as a
// media server on the network, that did not answer usefully: it was offline,
// timed out, or replied with something other than its API. That is the
// user's network and setup, not a Core fault. Scanning stays incomplete.
var ErrScannerSourceUnreachable = errors.New("scanner source is unreachable")

// ErrConsoleUnavailable reports that the device would not show its Linux
// console, so a visible script or console program cannot run. On MiSTer this
// is Main ignoring the console key, such as with fb_terminal=0 in MiSTer.ini.
var ErrConsoleUnavailable = errors.New("the console could not be shown")

// ErrScriptAlreadyRunning reports a script launch refused because the platform's
// script runner is occupied. The caller must still receive the refusal.
var ErrScriptAlreadyRunning = errors.New("a script is already running")

// ErrStopFailed reports that a stop was attempted and did not succeed: the
// media is still running. Callers must not treat the media as stopped, and
// platforms returning it must leave active media in place so Core's state
// keeps matching reality.
var ErrStopFailed = errors.New("failed to stop active launcher")

// ErrLauncherUnavailable reports a launch refused because the program or
// service the launcher hands media to is not there: a configured executable
// that is missing, or a frontend API that is not running. It is a condition of
// the host, not a fault in Core.
var ErrLauncherUnavailable = errors.New("launcher is unavailable")

// ScreenshotResult is the result of a platform screenshot capture.
type ScreenshotResult struct {
	// Path is the absolute path where the screenshot was saved on disk.
	Path string
	// Data is the raw image bytes of the screenshot.
	Data []byte
}

// LauncherContextManager manages launcher lifecycle contexts.
// When a new launcher starts, it creates a new context and cancels the old one,
// allowing previous launcher cleanup routines to detect they've been superseded.
type LauncherContextManager interface {
	// GetContext returns the current launcher context
	GetContext() context.Context
	// NewContext cancels the current context and creates a new one
	NewContext() context.Context
}

// ServiceReadyPlatform is optionally implemented by platforms that can report
// when startup-dependent platform features are ready for user hooks.
type ServiceReadyPlatform interface {
	WaitForServiceReady(context.Context, *config.Instance) error
}

// MediaReadyPlatform is optionally implemented by platforms that can report
// when active media is ready for controls or raw input.
type MediaReadyPlatform interface {
	WaitForMediaReady(context.Context, *config.Instance, *models.ActiveMedia) error
}

// LaunchIndicator is optionally implemented by a platform that can show a
// media launch is under way without drawing UI of its own, such as a busy
// pointer. The service calls ShowLaunchIndicator once a launch has run past a
// short delay and HideLaunchIndicator once the launch's media is ready or the
// wait is capped. Implementations should return quickly: the service calls
// both while holding a lock.
type LaunchIndicator interface {
	ShowLaunchIndicator()
	HideLaunchIndicator()
}

// MediaHistoryHooks gives a platform that writes play history itself what
// the service's own active-media tracker uses for its own rows.
type MediaHistoryHooks struct {
	// ActiveProfileID returns the profile a launch is attributed to, or "".
	ActiveProfileID func() string
	// Changed tells API clients to refetch history. It never blocks.
	Changed func()
}

// MediaHistoryRecorder is implemented by a platform whose launchers are
// LifecycleExternal and so write play history themselves - from host
// foreground evidence, or a bounded host-return estimate - instead of
// through the service's active-media tracker. The service sets the hooks
// before StartPost.
type MediaHistoryRecorder interface {
	SetMediaHistoryHooks(MediaHistoryHooks)
}

// MenuReporter is implemented by a platform that can tell whether it is at
// its own menu with nothing running, which a launch that leaves no active
// media, such as a core opened without a game, never reports. The service sets
// the hook before StartPost.
type MenuReporter interface {
	SetOnReturnToMenu(hook func())
	// AtMenu reports whether the platform is at its menu, with no core or
	// program running and none still loading.
	AtMenu() bool
}

// MenuReturn holds the hook of a MenuReporter. A platform embeds it and
// calls ReturnedToMenu when it is back at its menu.
type MenuReturn struct {
	hook atomic.Pointer[func()]
}

// SetOnReturnToMenu sets the hook ReturnedToMenu runs. Pass nil to clear it.
func (m *MenuReturn) SetOnReturnToMenu(hook func()) {
	if hook == nil {
		m.hook.Store(nil)
		return
	}
	m.hook.Store(&hook)
}

// ReturnedToMenu runs the hook, if one is set, in the caller's goroutine.
func (m *MenuReturn) ReturnedToMenu() {
	if hook := m.hook.Load(); hook != nil {
		(*hook)()
	}
}

// GamepadTarget picks where gamepad input goes. A positive value presses
// buttons as that player of the running game, where the platform can do that
// without a device of its own (MiSTer with the Zaparoo Main fork).
type GamepadTarget int

const (
	// GamepadVirtual presses buttons on the virtual gamepad, which the game
	// sees as a controller of its own.
	GamepadVirtual GamepadTarget = -1
	// GamepadAuto presses buttons as player 1 where the platform can, and on
	// the virtual gamepad otherwise or whenever the game cannot take player
	// input, such as with a menu open.
	GamepadAuto GamepadTarget = 0
)

// MaxGamepadPlayer is the highest player a GamepadTarget can name. MiSTer
// Main drives six players.
const MaxGamepadPlayer = 6

// ErrInvalidGamepadPlayer reports a player argument that is neither a player
// number nor "virtual".
var ErrInvalidGamepadPlayer = errors.New("invalid gamepad player")

// ParseGamepadTarget reads a player argument: empty for GamepadAuto,
// "virtual" for GamepadVirtual, or a player number from 1 to
// MaxGamepadPlayer.
func ParseGamepadTarget(value string) (GamepadTarget, error) {
	value = strings.TrimSpace(value)
	switch {
	case value == "":
		return GamepadAuto, nil
	case strings.EqualFold(value, zapscript.PlayerVirtual):
		return GamepadVirtual, nil
	}
	player, err := strconv.Atoi(value)
	if err != nil || player < 1 || player > MaxGamepadPlayer {
		return GamepadAuto, fmt.Errorf("%w %q: must be 1 to %d or %q",
			ErrInvalidGamepadPlayer, value, MaxGamepadPlayer, zapscript.PlayerVirtual)
	}
	return GamepadTarget(player), nil
}

var (
	// ErrPlayerInputUnsupported reports a press for a player on a platform,
	// or a MiSTer Main, that cannot press buttons as a player.
	ErrPlayerInputUnsupported = errors.New("pressing buttons as a player is not supported here")
	// ErrPlayerInputUnavailable reports a press for a player the running game
	// cannot take right now, such as while a menu is open.
	ErrPlayerInputUnavailable = errors.New("the game cannot take player input right now")
	// ErrPlayerInputMenuOpen reports a press refused because the platform's
	// own menu is open. It is never redirected to the virtual gamepad.
	ErrPlayerInputMenuOpen = errors.New("the menu is open")
	// ErrPlayerInputUnmapped reports a button the running game has no input
	// for.
	ErrPlayerInputUnmapped = errors.New("the running game has no input for this button")
)

// InputSession owns keyboard and gamepad inputs held by one durable client
// connection. Implementations must isolate held input between sessions and
// release all owned input when ReleaseAll is called.
type InputSession interface {
	KeyboardPressSequence(context.Context, []string, time.Duration) error
	GamepadPressSequence(context.Context, GamepadTarget, []string, time.Duration) error
	ReleaseAll() error
}

// InputSessionProvider is optionally implemented by platforms that support
// input held across multiple API requests.
type InputSessionProvider interface {
	NewInputSession() InputSession
}

// LauncherLifecycle determines how a launcher process is managed
type LauncherLifecycle int

const (
	// LifecycleFireAndForget (zero value) launches without tracking
	LifecycleFireAndForget LauncherLifecycle = iota
	// LifecycleTracked launches and keeps process handle for stopping
	LifecycleTracked
	// LifecycleBlocking waits for process to exit naturally
	LifecycleBlocking
	// LifecycleExternal launches without a process handle; platform lifecycle tracking publishes ActiveMedia.
	LifecycleExternal
)

// StopIntent indicates the reason for stopping a launcher
type StopIntent int

const (
	// StopForPreemption (zero value) means a new launcher is starting
	StopForPreemption StopIntent = iota
	// StopForMenu means stopping to return to menu/frontend
	StopForMenu
	// StopForConsoleReset means stopping to reset console state (video mode, etc) before new console launch
	StopForConsoleReset
)

// System identifiers for platform-level targets.
const (
	// SystemMenu identifies the platform's main menu/frontend target.
	SystemMenu = "menu"
)

// Running instance identifiers for launchers that communicate with persistent applications.
// Used in Launcher.UsesRunningInstance to indicate which app instance the launcher targets.
const (
	// InstanceKodi identifies launchers that send commands to a running Kodi instance
	InstanceKodi = "kodi"
	// InstanceJellyfin identifies launchers that drive a player through a
	// Jellyfin server.
	InstanceJellyfin = "jellyfin"
	// InstancePlex identifies launchers that drive a Plex player.
	InstancePlex = "plex"
)

// Control action identifiers for active media control.
const (
	ControlSaveState      = "save_state"
	ControlLoadState      = "load_state"
	ControlSaveRAM        = "save_ram"
	ControlToggleMenu     = "toggle_menu"
	ControlSave           = "save"
	ControlLoad           = "load"
	ControlReset          = "reset"
	ControlTogglePause    = "toggle_pause"
	ControlPause          = "pause"
	ControlResume         = "resume"
	ControlStop           = "stop"
	ControlFastForward    = "fast_forward"
	ControlRewind         = "rewind"
	ControlNext           = "next"
	ControlPrevious       = "previous"
	ControlToggleTray     = "toggle_tray"
	ControlCheat          = "cheat"
	ControlInsertCoin     = "insert_coin"
	ControlMouseEmulation = "mouse_emulation"
)

// ControlParams contains parameters for a control action.
type ControlParams struct {
	Args map[string]string
}

// ControlFunc is a function that executes a control action on active media.
type ControlFunc func(context.Context, *config.Instance, ControlParams) error

// Control represents a single control action. Either Func (native Go for
// built-in launchers) or Script (zapscript string for custom launchers)
// should be set, not both.
type Control struct {
	Func ControlFunc // Native Go implementation
	// Available reports whether the control can be offered right now, for a
	// control that depends on something outside Core that can come and go.
	// A nil Available means always. ControlNames leaves out an unavailable
	// control; Func still checks for itself when it is called.
	Available func() bool
	Script    string // ZapScript string executed via RunControlScript
}

// MediaLaunchAccess is the state publication capability held for one launch.
// Release must be called after LaunchMedia returns.
type MediaLaunchAccess struct {
	SetActiveMedia func(*models.ActiveMedia)
	// RecordMediaStop notes a Core-initiated stop of the current primary media
	// before it is issued. See state.State.RecordMediaStop. The returned
	// function withdraws the note when the stop did not take effect.
	RecordMediaStop func(reason string) (cancel func())
	// MediaFinished reports the natural end of the media this launch
	// publishes. It is bound to that publication and idempotent.
	MediaFinished func()
	// MediaExited reports the media this launch published ended without a
	// natural end. Shares one once with MediaFinished.
	MediaExited func()
	Release     func()
}

// LaunchPathNormalizer resolves platform-specific launch aliases before comparing
// a requested target with active media. It must not start or stop media.
type LaunchPathNormalizer interface {
	NormalizeLaunchPath(string) string
}

// LaunchSettler is a platform whose launch returns before the media it
// started has settled. A script that runs more commands after a launch waits
// on it first, so they act on the media that was launched.
type LaunchSettler interface {
	// WaitForLaunchSettle returns once the last launch has settled, or when
	// ctx ends.
	WaitForLaunchSettle(ctx context.Context) error
}

// LaunchReadyWaiter is a platform that can be asked for a launch before it is
// able to start one, such as while the device is still starting up. A script
// waits on it before each launch.
type LaunchReadyWaiter interface {
	// WaitForLaunchReady returns once a launch can be sent or the platform has
	// given up waiting, or with an error when ctx ends first.
	WaitForLaunchReady(ctx context.Context) error
}

// ResolvedLaunch identifies the target after script and launcher resolution.
// A nil Launcher leaves launcher selection to the platform.
type ResolvedLaunch struct {
	Launcher *Launcher
	Options  *LaunchOptions
	Path     string
	SystemID string
}

// LauncherSnapshot holds one Platform.Launchers result for the duration of a
// command, so resolving a launch asks the platform once however many lookups
// it makes. It is fresh per command: a host whose launcher list changes is
// asked again on the next command. The zero value is ready to use; a nil
// snapshot calls Platform.Launchers every time.
type LauncherSnapshot struct {
	// pathMatches remembers which launchers match a path, by index into
	// launchers. Choosing a launcher for one launch asks this of the same
	// path several times.
	pathMatches map[string][]int
	launchers   []Launcher
	mu          syncutil.Mutex
	loaded      bool
}

// PathMatches returns the indexes, in order, of the launchers Get returns
// that match reports true for. match must answer for path alone; its answers
// are remembered for the life of the snapshot.
func (s *LauncherSnapshot) PathMatches(
	pl Platform, cfg *config.Instance, path string, match func(*Launcher) bool,
) []int {
	launchers := s.Get(pl, cfg)
	if s != nil {
		s.mu.Lock()
		cached, ok := s.pathMatches[path]
		s.mu.Unlock()
		if ok {
			return cached
		}
	}
	var matches []int
	for i := range launchers {
		if match(&launchers[i]) {
			matches = append(matches, i)
		}
	}
	if s != nil {
		s.mu.Lock()
		if s.pathMatches == nil {
			s.pathMatches = make(map[string][]int)
		}
		s.pathMatches[path] = matches
		s.mu.Unlock()
	}
	return matches
}

// Get returns the snapshot's launchers, asking pl on first use.
func (s *LauncherSnapshot) Get(pl Platform, cfg *config.Instance) []Launcher {
	if s == nil {
		return pl.Launchers(cfg)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.loaded {
		s.launchers = pl.Launchers(cfg)
		s.loaded = true
	}
	return s.launchers
}

// CmdEnv is the local state of a scanned token, as it processes each ZapScript
// command. Every command run has access to and can modify it.
type CmdEnv struct {
	// LauncherCtx is canceled when a new launcher starts and replaces the current one.
	LauncherCtx context.Context
	// ServiceCtx is canceled during full service shutdown or process stop. Use it
	// for work tied to service lifetime rather than the current launcher lifetime.
	ServiceCtx context.Context
	// ScanCtx ends when a newer scan that launches media or works a playlist
	// supersedes the scan running this command. Nil when the command did not
	// come from a scanned token.
	ScanCtx context.Context
	// InstallCtx ends when a download of remote media this command starts
	// should stop: a newer scan superseded this one, or its card was lifted
	// in hold mode. It is a child of ScanCtx. Nil when the command did not
	// come from a scanned token.
	InstallCtx         context.Context
	WaitForMediaReady  func(context.Context) error
	AcquireMediaLaunch func() (MediaLaunchAccess, error)
	// RecordMediaStop notes a Core-initiated stop of the current primary media
	// before it is issued, so the clear that follows is not reported as the
	// media quitting by itself. Nil when no state is attached.
	RecordMediaStop func(reason string) (cancel func())
	// StopSeq returns the count of stops of the primary media Core has been
	// asked to make, so a playlist update can be stamped with it when issued.
	StopSeq         func() uint64
	SkipMediaLaunch func(ResolvedLaunch) bool
	// AdmitLaunch asks the device's content policy whether a resolved
	// launch may go ahead, and returns the refusal when it may not. It is
	// asked twice for a launch that waits on a confirmation: once before
	// anything is shown, and again with final set just before the launch,
	// so a lock that engaged in between still counts. Nil admits everything.
	AdmitLaunch func(target ResolvedLaunch, final bool) error
	// SystemPermitted reports whether the device's content policy leaves a
	// system open, for narrowing a pick across every system before it is
	// made. It is a shortcut only: AdmitLaunch still judges what is picked.
	// Nil permits every system.
	SystemPermitted func(systemID string) bool
	// AdmitMediaInstall asks whether this command may download media onto
	// the device, and returns the refusal when it may not. Nil admits.
	AdmitMediaInstall  func() error
	PrepareMediaLaunch func(ResolvedLaunch) (bool, error)
	AcquireLaunch      func() (func(), error)
	// LaunchInProgress reports whether another launch holds the exclusive
	// launch lock. Nil when there is no launcher manager to ask.
	LaunchInProgress func() bool
	// BeforeExit runs the outgoing media's before_exit script. The launch path
	// calls it once the replacement has been resolved but before it takes the
	// media launch gate, so a launch that never happens cannot fire it and the
	// script is still free to run its own ZapScript. Nil when the hook must not
	// run, such as inside a hook script.
	BeforeExit func()
	// RefreshOwnedDeck asks wherever an owned deck syncs to look for changes
	// in the background as the deck opens. It returns at once and never
	// blocks the open; nil when no sync is configured.
	RefreshOwnedDeck func(ctx context.Context, deckID string)
	// BackgroundMedia returns the media playing in the background slot, nil
	// when there is none. Nil when no state is attached.
	BackgroundMedia func() *models.ActiveMedia
	// ActiveMedia returns the media playing in the primary slot, nil when
	// there is none. Nil when no state is attached.
	ActiveMedia func() *models.ActiveMedia
	// ReaderCardText returns the text of the card resting on a reader, named
	// by its readers.connect name or reader ID, for a readers:// playlist.
	// False when the reader is empty or unknown. Nil when no state is
	// attached.
	ReaderCardText func(reader string) (string, bool)
	// Library reads and edits the lists the API serves. Nil when no API is
	// attached.
	Library         MediaLibrary
	PlaybackManager audio.PlaybackManager
	// LauncherCache resolves the launcher behind the active media. It holds
	// launchers the platform cannot build itself, so it is the only complete
	// source; never resolve a launcher ID from Platform.Launchers alone.
	LauncherCache LauncherResolver
	// Launchers memoises Platform.Launchers for this command. Nil asks the
	// platform each time.
	Launchers *LauncherSnapshot
	UI        *uievents.Service
	Playlist  playlists.PlaylistController
	// PlaylistMemory opens a loaded playlist where it was left last time.
	// Nil remembers nothing.
	PlaylistMemory PlaylistMemory
	// CardMemory is the memory of the card the run was scanned from, shared
	// by every command of the run. Nil when the run has no card memory.
	CardMemory *cardmemory.Memory
	// PrepareArcadeCard puts the arcade card held in the run's card memory
	// where the emulator about to launch path reads it. Nil when the card
	// holds no arcade card.
	PrepareArcadeCard func(launcher *Launcher, path string) (undo func(), err error)
	// AllowedCommands is the bound the running token carries. It is forwarded
	// so a playlist opened by this command keeps the same bound, the way
	// Unsafe does.
	AllowedCommands tokens.CommandPolicy
	Cfg             *config.Instance
	Database        *database.Database
	ExprEnv         *zapscript.ArgExprEnv
	// SpendExpansion charges the run's shared expansion budget for a
	// command that expands into cmds commands read from size bytes of
	// script. It returns an error once the run would exceed the budget.
	SpendExpansion func(cmds, size int) error
	// ScanTime is when the token running this command was scanned or
	// submitted. Zero when the command has no token time.
	ScanTime time.Time
	Source   string
	// PathRoot is an optional per-token root for resolving relative filesystem paths.
	PathRoot      string
	Cmd           zapscript.Command
	TotalCommands int
	CurrentIndex  int
	Unsafe        bool
	// Preview is set when a launcher is only being chosen to be named, not
	// started, so the choice is not logged as a launch.
	Preview bool
}

// PlaylistMemory readies a playlist that was just loaded: it belongs to the
// active profile, and opens on start, counted from 1, or where that profile
// left it when start is 0.
type PlaylistMemory interface {
	Prepare(pls *playlists.Playlist, start int)
}

// RecordStop notes that Core is about to stop the current primary media. It is
// a no-op when the environment carries no recorder. The returned function
// withdraws the note when the stop did not take effect.
func (e *CmdEnv) RecordStop(reason string) (cancel func()) {
	if e != nil && e.RecordMediaStop != nil {
		return e.RecordMediaStop(reason)
	}
	return func() {}
}

// ProfileSwitchRequest asks the script runner to change the device's
// active profile. SwitchID selects a profile by its card switch ID; Clear
// deactivates the current profile instead.
type ProfileSwitchRequest struct {
	SwitchID string
	Clear    bool
}

// PlaytimeExtensionRequest asks the script runner to grant extra time to
// the session currently being limited. AuthorizerSwitchID is the bearer
// credential from the card; the service layer resolves it and checks the
// profile's role, so the command layer never sees a verified identity.
type PlaytimeExtensionRequest struct {
	// Mode is models.PlaytimeExtendModeDuration, ...ModeToday or
	// ...ModeLaunches.
	Mode string
	// AuthorizerSwitchID is the switch ID of the authorizing profile.
	AuthorizerSwitchID string
	// Duration is the time to add, for duration mode only.
	Duration time.Duration
	// Launches is the launches to add for today, carried by a duration
	// grant or making up a launches grant.
	Launches int
	// Paid reports that the card pays for the grant with a credit, so every
	// tap is a grant of its own.
	Paid bool
}

// CmdResult returns a summary of what global side effects may or may not have
// happened as a result of a single ZapScript command running.
type CmdResult struct {
	// Playlist is the result of the playlist change.
	Playlist *playlists.Playlist
	// ProfileSwitch requests the active profile be changed. Commands return
	// the request as intent; the service layer applies it (same pattern as
	// Playlist). The scan path activates without a PIN check — possession
	// of the card is the authorization.
	ProfileSwitch *ProfileSwitchRequest
	// PlaytimeExtension requests extra time for the current playtime
	// session. Like ProfileSwitch this is intent only: the service layer
	// verifies the authorizing credential and applies the grant.
	PlaytimeExtension *PlaytimeExtensionRequest
	// Strategy indicates which matching strategy was used for title-based launches.
	// Empty for non-title commands. Used for testing and debugging title resolution.
	Strategy string
	// NewCommands instructs the script runner to prepend these additional
	// commands to the current script's remaining command list.
	NewCommands []zapscript.Command
	// Confidence is a float from 0.0 to 1.0 indicating how confident the
	// a launch command was in its media resolution.
	Confidence float64
	// MediaChanged is true if a command may have started or stopped running
	// media, and could affect handling of the hold mode feature. This doesn't
	// include playlist changes, which manage running media separately.
	MediaChanged bool
	// PlaylistChanged is true if a command started/changed/stopped a playlist.
	PlaylistChanged bool
	// Unsafe flags that a token has been generate by a remote/untrusted source
	// and can no longer be considered safe. This flag will flow on to any
	// remaining commands.
	Unsafe bool
	// EndRun ends the run after this command without running the rest of
	// it. The run still succeeds.
	EndRun bool
}

type MediaSourceKind string

const (
	MediaSourceFile      MediaSourceKind = "file"
	MediaSourceDirectory MediaSourceKind = "directory"
)

// MediaSource is optional local metadata provenance for virtual media. Path is
// a file or directory anchor beneath Root; Kind makes lookup independent of
// whether the configured target currently exists. Group names the game the
// media belongs to when several media can share one directory: media on the
// same directory with the same non-empty Group are variants of one game, and
// metadata for the directory describes all of them.
type MediaSource struct {
	Path  string
	Root  string
	Kind  MediaSourceKind
	Group string
}

// ScanResult is a result generated from a media database indexing files or
// other media sources.
type ScanResult struct {
	// Source is optional local metadata provenance for a virtual launch URI.
	Source *MediaSource
	// Path is the absolute path or virtual launch URI for this media.
	Path string
	// Name is the display name of the media, shown to the users and used for
	// search queries.
	Name string
	// UnicodeFileName is an optional decoded ZIP filename for title and tag parsing.
	// Path retains the original archive member name for launch and lookup.
	UnicodeFileName string
	// LinkTarget is the absolute path of the media this entry is a symlink
	// alias of, when the launcher indexes its alias trees as links. The index
	// gives such a row its target's scraped data. A pipeline scanner that
	// rebuilds results must carry it over or the link is lost.
	LinkTarget string
	// NoExt indicates this is a virtual path with no file extension.
	// When true, filepath.Ext() extraction is skipped to avoid extracting
	// garbage from paths like "/games/file.txt/Game (v1.0)" or "kodi://123/Dr. Strange".
	NoExt bool
}

// LaunchOptions contains optional parameters that can be passed to launchers.
type LaunchOptions struct {
	// Context ends when the launch is no longer wanted, such as when a newer
	// scan supersedes it. A launcher that takes a while to start should give
	// up then. Core-supplied and may be nil.
	Context context.Context //nolint:containedctx // scoped to one launch
	// ActiveMediaPublisher is the launch-scoped publication callback supplied
	// by Core. Launchers must not retain or invoke it directly.
	ActiveMediaPublisher func(*models.ActiveMedia)
	// LaunchedPath is set by a launcher that started a different file from the
	// one it was given, such as the same arcade set on another root because
	// the requested one has no core beside it. The media is published under
	// it, so history names the file that ran.
	LaunchedPath string
	// MediaFinished is the launch-scoped callback a launcher invokes, at most
	// once and from any goroutine, when the media it launched reached its
	// natural end. It is never called for a stop, a quit or a replacement, and
	// a launcher that cannot tell those apart must not call it. Core ignores
	// the call when the launched media is no longer the active media.
	MediaFinished func()
	// MediaExited is the launch-scoped callback a launcher invokes, at most
	// once and from any goroutine, when the media it launched ended without
	// reaching its natural end and the launcher knows it: the user stopped it
	// from the player's own controls, or the player closed. Core has usually
	// already cleared the media when it asked for the stop, and then the call
	// does nothing. Like MediaFinished it may be nil, and it is ignored when
	// the launched media is no longer the active media.
	MediaExited func()
	// RecordMediaStop notes a Core-initiated stop of the current primary media
	// before the launch preempts it. Core-supplied and may be nil; call it
	// through RecordStop.
	RecordMediaStop func(reason string) (cancel func())
	// PrepareStart runs once the media playing before has been stopped and
	// before the launcher starts anything, for files the new media must find
	// in place, such as an arcade card. Core-supplied and may be nil. When it
	// fails the launch is abandoned; the undo it returns, which may be nil,
	// runs if the launcher then fails to start.
	PrepareStart func(launcher *Launcher, path string) (undo func(), err error)
	// RenderScale is the preferred internal rendering size as a percentage of
	// available output dimensions. It does not change physical display mode.
	RenderScale *int
	// Action specifies the launch action. Common values:
	// - "": Automatic behavior (may open details if media is not installed)
	// - "run": Explicitly launch/play the media
	// - "details": Show media details/info page instead of launching
	// Launchers may update Action to reflect a successful automatic redirect;
	// Core uses the effective action when deciding whether to publish ActiveMedia.
	Action string
	// RenderResolution is the preferred fixed internal rendering size in
	// WIDTHxHEIGHT form. It is mutually exclusive with RenderScale.
	RenderResolution string
	// SetName specifies a platform-defined launch profile/core name override.
	// On MiSTer this maps to the MGL <setname> tag.
	SetName string
	// SetNameSameDir is a raw optional platform-defined flag controlling whether
	// SetName should keep the original game directory. On MiSTer this maps to the
	// MGL setname same_dir attribute. Unsupported platforms may ignore it.
	SetNameSameDir string
	// LoadPath is the implementation file a derived launcher loads in place of
	// its base's own. Core sets it; only launchers with LoadPathAvailability
	// honor it.
	LoadPath string
	// LoadPathSystemID is the system of the launcher LoadPath belongs to. A
	// platform's own core identifier can differ from it.
	LoadPathSystemID string
	// AudioStream is an http(s) stream Core has already probed, handed to
	// the native audio launcher so playing it does not connect twice.
	AudioStream *radio.Probe
	// Slot selects the media slot for launch routing. Empty means primary.
	Slot string
	// PlaylistItem is set by Core when the launch plays a playlist item. A
	// launcher that can stop media from looping on its own uses it to do so,
	// since a playlist that waits for the media to finish never moves on from
	// media that repeats; a launch from a scan keeps the player's own settings.
	PlaylistItem bool
}

// RecordStop notes that Core is about to stop the current primary media.
// It is a no-op when the launch carries no recorder. The returned function
// withdraws the note when the stop did not take effect.
func (o *LaunchOptions) RecordStop(reason string) (cancel func()) {
	if o != nil && o.RecordMediaStop != nil {
		return o.RecordMediaStop(reason)
	}
	return func() {}
}

// LaunchCommand is an executable and argument vector that can be delegated to
// a platform-owned process runtime without invoking a shell.
type LaunchCommand struct {
	Executable string
	Dir        string
	Args       []string
	Env        []string
}

// Launcher defines how a platform launcher can launch media and what media it
// supports launching.
type Launcher struct {
	Controls map[string]Control
	Scanner  func(context.Context, *config.Instance, string, []ScanResult) ([]ScanResult, error)
	Test     func(*config.Instance, string) bool
	// VirtualPathExists reports that a path which is not on disk names media
	// this launcher can play, such as a game in a listing file. Optional. It
	// must confirm the entry exists, not just that the path has its shape: a
	// launch of a path that is neither on disk nor vouched for is refused.
	VirtualPathExists func(*config.Instance, string) bool
	Availability      func(*config.Instance) error
	Preflight         func(*config.Instance, string, *LaunchOptions) error
	Kill              func(*config.Instance) error
	Launch            func(*config.Instance, string, *LaunchOptions) (*os.Process, error)
	// ArcadeCards returns where this launcher's emulator keeps the arcade
	// card of path, and false when the game has no card support. Optional;
	// a platform's ArcadeCardLocator is asked when it is nil.
	ArcadeCards        func(cfg *config.Instance, path string) (ArcadeCardTarget, bool, error)
	Collection         func(context.Context, *config.Instance, string) ([]CollectionItem, error)
	BuildLaunchCommand func(*config.Instance, string, *LaunchOptions) (*LaunchCommand, error)
	WaitForReady       func(context.Context, *config.Instance, *models.ActiveMedia) error
	ReadyTimeout       func(*models.ActiveMedia) time.Duration
	// GameRunning reports whether the frontend that started the media is
	// running a game at all. Optional, and set only where the platform can
	// tell for its own launches: once a launch's readiness wait has ended,
	// media of a launcher that says nothing is running is cleared, so a game
	// that never started is not left playing. Launchers without it, such as
	// custom launchers that run scripts, are never checked.
	GameRunning func(context.Context, *config.Instance, *models.ActiveMedia) (bool, error)
	// LoadPathAvailability reports whether the implementation file at loadPath
	// can be loaded in place of the launcher's own. Setting it declares that
	// the launcher honors LaunchOptions.LoadPath, which is what lets a custom
	// launcher name it as its base.
	LoadPathAvailability func(cfg *config.Instance, loadPath string) error
	// Runs names the core or emulator this launcher runs, and reports false
	// when it cannot tell. l is the launcher itself, which for a custom
	// launcher carries its own ID and LoadPath. path is the media it would
	// start, or empty when asked about the launcher in general; only with a
	// path may it read a file. Read it through DescribeLauncher.
	Runs func(cfg *config.Instance, l *Launcher, path string) (models.LauncherRuns, bool)
	ID   string
	// Name is what a list shows the launcher by, when its ID does not read
	// as a name. Empty uses the ID.
	Name string
	// BaseID and LoadPath are set on a custom launcher derived from another:
	// the launcher it copies, and the implementation file it loads instead.
	BaseID              string
	LoadPath            string
	SystemID            string
	UsesRunningInstance string
	AvailabilityReason  string
	// AvailabilityCode is the machine-readable form of AvailabilityReason,
	// when the failed check reported one.
	AvailabilityCode LaunchRepairReason
	// DownloadURL is the official page to get the launcher's app from, when
	// the user installs it themselves. Empty when there is none to offer.
	DownloadURL           string
	Detected              *bool
	Folders               []string
	Groups                []string
	Extensions            []string
	ScanExcludes          []string
	ScanDirectoryExcludes []string
	// NoArchiveExtensions lists extensions the launcher can only load from a
	// file on disk. With ZipsAsDirs, a matching entry inside an archive is not
	// indexed for this launcher, since launching it could only fail.
	NoArchiveExtensions      []string
	Schemes                  []string
	Lifecycle                LauncherLifecycle
	SupportsDetails          bool
	AllowListOnly            bool
	SkipFilesystemScan       bool
	ScanSkipInternalSymlinks bool
	ScanOnly                 bool
	Available                bool
	// ExplicitOnly marks an alternative launcher that is never picked for a
	// path by matching it. It runs only when named: by ?launcher=, a system
	// default, a launcher preference or a media override.
	ExplicitOnly bool
	// NoActiveMedia marks a launcher that runs an action instead of starting
	// media, so Core publishes no active media for its launches.
	NoActiveMedia bool
	// FixedFolders marks a launcher whose frontend only starts games from the
	// folders it knows, so no other folder name is scanned on its behalf.
	FixedFolders bool
}

// CollectionItem is one piece of media inside a launcher's collection. A
// launcher whose paths name a group of media instead of one item lists it
// through Launcher.Collection, and each item's path is an ordinary launchable
// path.
type CollectionItem struct {
	Name string
	Path string
}

type BackupPattern struct {
	Glob     string
	Contains string
	All      bool
}

type BackupDefinition struct {
	SourceRoot  string
	RestoreRoot string
	// RestoreTargetRoot optionally maps RestoreRoot to a platform-discovered
	// physical category root. It must never be derived from backup contents.
	RestoreTargetRoot  string
	Category           string
	Include            []BackupPattern
	Exclude            []BackupPattern
	SourceTrustedRoots []string
	NonRecursive       bool
}

type BackupWarning struct {
	Category string
	Path     string
	Reason   string
}

type BackupPlan struct {
	Definitions []BackupDefinition
	Warnings    []BackupWarning
}

type BackupProvider interface {
	BackupDefinitions() []BackupDefinition
}

type UpdatePayloadProvider interface {
	UpdatePayload() []updatepayload.File
}

type BackupPlanningProvider interface {
	BackupPlan() BackupPlan
}

type BackupPreparingProvider interface {
	// PrepareBackup returns a non-nil, idempotent cleanup callback on success.
	// When it returns an error, cleanup is nil and must not be called.
	PrepareBackup() (BackupPlan, func() error, error)
}

type BackupRestoreRootProvider interface {
	BackupRestoreRoot() string
}

type BackupRestorePreparer interface {
	PrepareBackupRestore() (func(bool) error, error)
}

// Settings defines all simple settings/configuration values available for a
// platform.
type Settings struct {
	// DataDir returns the root folder where things like databases and
	// downloaded assets are permanently stored. WARNING: This value should be
	// accessed using the DataDir function in the utils package.
	DataDir string
	// ConfigDir returns the directory where the config file is stored.
	// WARNING: This value should be accessed using the ConfigDir function in
	// the utils package.
	ConfigDir string
	// TempDir returns a temporary directory for files used for inter-process
	// communication such as PID files and temporary binaries. Expect it to be
	// deleted.
	TempDir string
	// LogDir returns the directory where persistent log files are stored.
	LogDir string
	// HostManagedPaths makes the supplied directories authoritative instead of probing
	// for a portable user directory next to the current executable.
	HostManagedPaths bool
	// DisableSelfUpdate means the host updates this component as part of its own package.
	// Neither automatic nor manually requested executable updates may run.
	DisableSelfUpdate bool
	// DisableBluetooth keeps Core away from the host's Bluetooth adapter
	// whatever the configuration says, for hosts it must never touch.
	DisableBluetooth bool
	// ZipsAsDir returns true if this platform treats .zip files as if they
	// were directories for the purpose of launching media.
	ZipsAsDirs bool
	// DisableZapScriptInTUI prevents token scans from launching media while
	// the main TUI occupies the platform's primary display. Utility widgets do
	// not apply this policy because their controls can trigger ZapScript.
	DisableZapScriptInTUI bool
	// ResourceConstrained indicates the platform has limited CPU and I/O
	// capacity. Core uses lower-cost audio processing and cooperatively paces
	// expensive background media work on these platforms.
	ResourceConstrained bool
	// ThrottleBackground paces indexing and scraping the same way as
	// ResourceConstrained, so an interactive host keeps CPU time for its UI,
	// without the other ResourceConstrained effects (audio quality, scanner
	// walkers, import limits, thumbnail concurrency).
	ThrottleBackground bool
}

// ContainerExtensionDeclarer is implemented by a platform that declares
// which files a launch path can name an entry inside, such as an archive in
// "Games.zip/game.sfc" or a game list in "list.txt/Game". Platforms that do
// not implement it use DefaultContainerExtensions.
type ContainerExtensionDeclarer interface {
	// ContainerExtensions returns lower-case file extensions with their
	// leading dot. An empty list declares no containers.
	ContainerExtensions() []string
}

// DefaultContainerExtensions returns the container extensions of a platform
// that does not implement ContainerExtensionDeclarer.
func DefaultContainerExtensions() []string {
	return []string{".zip", ".7z", ".txt", ".vhd"}
}

// ContainerExtensions returns the container extensions pl declares, or
// DefaultContainerExtensions if it declares none.
func ContainerExtensions(pl Platform) []string {
	if declarer, ok := pl.(ContainerExtensionDeclarer); ok {
		return declarer.ContainerExtensions()
	}
	return DefaultContainerExtensions()
}

// StartPreFinisher is implemented by platforms whose StartPre leaves slow,
// self-contained setup running so it overlaps the service opening its
// databases. The service calls FinishStartPre once they are open, before
// anything else uses the platform, and fails startup on its error as it does
// on StartPre's.
type StartPreFinisher interface {
	FinishStartPre() error
}

// ServiceBinaryDirProvider is implemented by platforms whose DataDir sits on
// a filesystem that cannot execute files, such as a FAT share mounted without
// exec bits. The background service runs from a copy of the binary in the
// returned directory instead of DataDir.
type ServiceBinaryDirProvider interface {
	ServiceBinaryDir() string
}

// ScraperCustomOption is a single user-configurable option for a scraper.
type ScraperCustomOption struct {
	Name  string
	Value string
}

// ScraperCustomOptions maps option names to their available values per scraper.
type ScraperCustomOptions map[string][]ScraperCustomOption

// Scraper defines a metadata scraper available on a platform.
// Scrapers are returned lazily by Platform.Scrapers and carry their full
// implementation in the Scrape function field.
type Scraper struct {
	CustomOpts ScraperCustomOptions
	Scrape     func(
		ctx context.Context,
		cfg *config.Instance,
		pl Platform,
		fs afero.Fs,
		db *database.Database,
		opts scraper.ScrapeOptions,
		custom ScraperCustomOptions,
		ch chan<- scraper.ScrapeUpdate,
	) error
	ID                 string
	Name               string
	SupportedSystemIDs []string
	// AutoScrapeLaunchers opts successful index contributions into ordinary
	// fill-missing jobs. Empty leaves this scraper manual-only.
	AutoScrapeLaunchers []string
	// AutoScrapeOrder places the scraper among the jobs an index queues:
	// lower runs first, and scrapers with the same order run by ID. Index
	// jobs only fill what is missing, so the scraper that runs first keeps
	// any single-valued field two of them offer. See the scraper.AutoOrder
	// constants.
	AutoScrapeOrder     int
	SupportsFillMissing bool
	// SupportsSkipImages marks a scraper that supplies both metadata and
	// art and can import the metadata alone.
	SupportsSkipImages bool
	// AutoScrapeAllLaunchers opts in the contributions of every launcher, for
	// a scraper that is not tied to particular ones.
	AutoScrapeAllLaunchers bool
}

// LauncherResolver looks up a launcher by its unique ID. Implementations cover
// launchers a platform cannot construct on its own, such as native audio, which
// needs the playback manager injected at service startup.
type LauncherResolver interface {
	GetLauncherByID(id string) *Launcher
}

// LauncherRefreshProvider is optionally implemented by platforms that cache
// runtime launcher dependencies and can force their rediscovery.
type LauncherRefreshProvider interface {
	RefreshLauncherDependencies() error
}

// LauncherRuntimeProvider is optionally implemented by platforms that can
// describe what a launcher actually runs — an FPGA core, a libretro core, an
// executable. Implementations must be read-only and cheap: they are called
// once per launcher per request and must not touch the filesystem or trigger
// a rescan. A zero models.LauncherRuntime means the platform has nothing to
// say about that launcher.
type LauncherRuntimeProvider interface {
	LauncherRuntime(cfg *config.Instance, l *Launcher) models.LauncherRuntime
}

// DescribeLauncher reports what l runs, from the platform and from the
// launcher itself. path is the media it would start, or empty for the
// launcher in general.
func DescribeLauncher(pl Platform, cfg *config.Instance, l *Launcher, path string) models.LauncherRuntime {
	var runtime models.LauncherRuntime
	if provider, ok := pl.(LauncherRuntimeProvider); ok {
		runtime = provider.LauncherRuntime(cfg, l)
	}
	// The launcher's own answer is final, even when it is that it cannot tell.
	if l.Runs != nil {
		runtime.Runs = nil
		if runs, ok := l.Runs(cfg, l, path); ok {
			runtime.Runs = &runs
		}
	}
	return runtime
}

// StaticRuns is a Launcher.Runs for a launcher that always runs the emulator
// called name.
func StaticRuns(name string) func(*config.Instance, *Launcher, string) (models.LauncherRuns, bool) {
	return func(*config.Instance, *Launcher, string) (models.LauncherRuns, bool) {
		return models.LauncherRuns{Name: name}, name != ""
	}
}

// SystemLauncherSelector is optionally implemented by platforms where a
// system can run under more than one launcher (e.g. a MiSTer alt core) and a
// caller needs to pick which one, with no media loaded. Callers must verify
// launcher.SystemID matches systemID before calling; implementations are not
// required to check it themselves.
type SystemLauncherSelector interface {
	LaunchSystemLauncher(cfg *config.Instance, systemID string, launcher *Launcher) error
}

// TrackedProcessWaiter is optionally implemented by platforms that coordinate
// process waiting with StopActiveLauncher. Exactly one caller must reap a process.
type TrackedProcessWaiter interface {
	WaitTrackedProcess(*os.Process) error
}

// TrackedProcessMediaClearer optionally clears active media only when proc
// remains the process that most recently completed for the platform.
type TrackedProcessMediaClearer interface {
	ClearTrackedProcessMedia(*os.Process) bool
}

// Platform is the central interface that defines how Core interacts with a
// supported platform.
type Platform interface {
	// ID returns the unique ID of this platform.
	ID() string
	// StartPre runs any necessary platform setup BEFORE the main service has
	// started running.
	StartPre(*config.Instance) error
	// StartPost runs any necessary platform setup AFTER the main service has
	// started running. The ctx is the service-scoped context: any background
	// work the platform spawns (idle-scheduled tasks, network polls, etc.)
	// should honour it so it exits promptly on shutdown. The scheduler may be
	// nil; platforms that defer work to idle should nil-check before using it.
	StartPost(
		context.Context,
		*config.Instance,
		LauncherContextManager,
		func() *models.ActiveMedia,
		func(*models.ActiveMedia),
		*database.Database,
		*idle.Scheduler,
	) error
	// Stop runs any necessary cleanup tasks before the rest of the service
	// starts shutting down.
	Stop() error
	// Settings returns all simple platform-specific settings such as paths.
	// NOTE: Some values on the Settings struct should be accessed using helper
	// functions in the utils package instead of directly. Check comments.
	Settings() Settings
	// ScanHook is run immediately AFTER a successful scan, but BEFORE it is
	// processed for launching.
	ScanHook(*tokens.Token) error
	// SupportedReaders returns a list of supported reader modules for platform.
	SupportedReaders(*config.Instance) []readers.Reader
	// RootDirs returns root folders to scan for media files, ordered from
	// highest to lowest priority. Consumers resolving duplicate relative names
	// must prefer the first matching root.
	RootDirs(*config.Instance) []string
	// StopActiveLauncher kills/exits the currently running launcher process
	// and clears the active media if it was successful.
	// intent indicates whether this is a preemption (new launcher starting)
	// or a termination (returning to menu).
	// Returns nil when nothing was running or the stop is confirmed, and an
	// error wrapping ErrStopFailed when the media is known to still be
	// running. Active media is only cleared when the stop succeeded.
	StopActiveLauncher(intent StopIntent) error
	// ReturnToMenu returns the platform to its main UI/launcher/frontend.
	// For platforms with a menu system (MiSTer OSD, EmulationStation, Steam Big Picture),
	// this launches the menu/frontend. For platforms without a menu concept, this is a no-op.
	// This is separate from StopActiveLauncher to allow optimized transitions where
	// returning to the menu is not always necessary (e.g., MGL to MGL on MiSTer).
	ReturnToMenu() error
	// SetTrackedProcess stores a process handle for lifecycle management.
	// Used by DoLaunch to track processes that can be killed later.
	SetTrackedProcess(*os.Process)
	// LaunchSystem launches a system by ID. This generally means, if a
	// platform even has the capability, attempt to launch the default or most
	// appropriate launcher for a given system, without any media loaded.
	LaunchSystem(*config.Instance, string) error
	// LaunchMedia launches some media by path and sets the active media if it
	// was successful. Pass nil for launcher to auto-detect, or a specific Launcher.
	// The opts parameter is optional and may be nil.
	LaunchMedia(*config.Instance, string, *Launcher, *database.Database, *LaunchOptions) error
	// KeyboardPress presses and then releases a single keyboard button on a
	// virtual keyboard, using a key name from the ZapScript format.
	KeyboardPress(string) error
	// GamepadPress presses and then releases a single gamepad button on a
	// virtual gamepad, using a button name from the ZapScript format.
	GamepadPress(string) error
	// Screenshot captures a screenshot of the current platform display,
	// saves it to disk, and returns the file path and raw image bytes.
	Screenshot() (*ScreenshotResult, error)
	// ForwardCmd processes a platform-specific ZapScript command.
	ForwardCmd(*CmdEnv) (CmdResult, error)
	// LookupMapping is a platform-specific method of matching a token to a
	// mapping. It takes last precedence when checking mapping sources.
	LookupMapping(*tokens.Token) (string, bool) // DEPRECATED
	// Launchers is the complete list of all launchers available on this
	// platform.
	Launchers(*config.Instance) []Launcher
	// ConsoleManager returns the platform's console manager for TTY/console switching.
	// Platforms without console switching return NoOpConsoleManager.
	ConsoleManager() ConsoleManager
	// ManagedByPackageManager returns true if this install is managed by an
	// external package manager (e.g. MiSTer Downloader, Batocera pacman).
	// Used to default auto-update off for package-managed installs.
	ManagedByPackageManager() bool
	// Scrapers returns the metadata scrapers available on this platform,
	// keyed by scraper ID. The map may be empty if no scrapers are supported.
	Scrapers(*config.Instance) map[string]Scraper
}

// KeyboardControls builds a Controls map from action→key mappings using the
// platform's KeyboardPress method. Key strings use the standard zapscript
// input format (e.g., "a", "{f9}", "{ctrl+q}").
func KeyboardControls(pl Platform, actions map[string]string) map[string]Control {
	controls := make(map[string]Control, len(actions))
	for action, key := range actions {
		controls[action] = Control{
			Func: func(_ context.Context, _ *config.Instance, _ ControlParams) error {
				return pl.KeyboardPress(key)
			},
		}
	}
	return controls
}
