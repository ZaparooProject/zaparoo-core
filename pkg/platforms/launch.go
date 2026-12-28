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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/rs/zerolog/log"
)

const activeMediaLookupTimeout = 2 * time.Second

// LaunchParams contains all dependencies required for launching media.
type LaunchParams struct {
	// Context scopes best-effort post-launch metadata lookups.
	Context        context.Context
	Platform       Platform
	Config         *config.Instance
	SetActiveMedia func(*models.ActiveMedia)
	Launcher       *Launcher
	DB             *database.Database
	Options        *LaunchOptions
	Path           string
}

// ResolveAction returns the effective action for a launch, checking:
// 1. Explicit action from LaunchOptions (from advargs)
// 2. Config default for the launcher
// 3. Empty string (default "run" behavior)
func ResolveAction(opts *LaunchOptions, cfg *config.Instance, launcher *Launcher) string {
	log.Debug().
		Str("launcherID", launcher.ID).
		Bool("optsNil", opts == nil).
		Bool("cfgNil", cfg == nil).
		Msg("ResolveAction called")

	if opts != nil && opts.Action != "" {
		log.Debug().
			Str("action", opts.Action).
			Msg("ResolveAction: using explicit action from LaunchOptions")
		return opts.Action
	}
	if cfg != nil && launcher.ID != "" {
		def := cfg.LookupLauncherDefaults(launcher.ID, launcher.Groups)
		if def.Action != "" {
			log.Debug().
				Str("action", def.Action).
				Str("launcherID", launcher.ID).
				Msg("ResolveAction: using config default action")
			return def.Action
		}
		log.Debug().
			Str("launcherID", launcher.ID).
			Msg("ResolveAction: no config default found for launcher")
	}
	log.Debug().Msg("ResolveAction: returning empty (default run behavior)")
	return ""
}

// IsActionDetails returns true if action is "details" (case-insensitive).
func IsActionDetails(action string) bool {
	return strings.EqualFold(action, zapscript.ActionDetails)
}

// nativeLaunchPath converts a forward-slash DB path to OS-native separators
// for passing to launcher executables. URI paths (containing "://") are
// returned unchanged because filepath.FromSlash would corrupt their scheme.
// On non-Windows systems filepath.FromSlash is a no-op.
func nativeLaunchPath(path string) string {
	if strings.Contains(path, "://") {
		return path
	}
	return filepath.FromSlash(path)
}

func activeMediaLookupContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	//nolint:gosec // Caller owns and invokes returned cancel function.
	return context.WithTimeout(parent, activeMediaLookupTimeout)
}

// DoLaunch launches the given path and updates the active media with it if
// it was successful. The getDisplayName callback extracts a display name from the path.
func DoLaunch(params *LaunchParams, getDisplayName func(string) string) error {
	log.Debug().Msgf("launching with: %v", params.Launcher)

	action := ResolveAction(params.Options, params.Config, params.Launcher)

	// Populate resolved action into Options for launcher to use
	if params.Options == nil {
		params.Options = &LaunchOptions{}
	}
	publishActiveMedia := params.SetActiveMedia
	if params.Options.ActiveMediaPublisher != nil {
		publishActiveMedia = params.Options.ActiveMediaPublisher
	}
	if params.Options.Action == "" {
		params.Options.Action = action
	}
	if params.Config != nil && params.Options.RenderScale == nil && params.Options.RenderResolution == "" {
		defaults := params.Config.LookupLauncherDefaults(params.Launcher.ID, params.Launcher.Groups)
		params.Options.RenderScale = defaults.RenderScale
		params.Options.RenderResolution = defaults.RenderResolution
	}
	if params.Options.RenderScale != nil && params.Options.RenderResolution != "" {
		return errors.New("render_scale and render_resolution are mutually exclusive")
	}
	if params.Options.RenderScale != nil && *params.Options.RenderScale <= 0 {
		return errors.New("render_scale must be positive")
	}
	if params.Options.RenderResolution != "" {
		if _, _, renderErr := config.ValidateRenderResolution(params.Options.RenderResolution); renderErr != nil {
			return fmt.Errorf("validate render_resolution: %w", renderErr)
		}
	}

	slot, slotErr := mediaslot.Normalize(params.Options.Slot)
	if slotErr != nil {
		return fmt.Errorf("normalize slot: %w", slotErr)
	}
	if slot == mediaslot.Background && params.Launcher.ID != NativeAudioLauncherID {
		return fmt.Errorf("background slot only supports %s launcher", NativeAudioLauncherID)
	}

	if params.Launcher.Launch == nil {
		return fmt.Errorf("launcher %q has no launch function configured", params.Launcher.ID)
	}
	if params.Launcher.Availability != nil {
		if err := params.Launcher.Availability(params.Config); err != nil {
			// A repair error already tells the user what to install, so only
			// a plain error is marked unavailable for the generic message.
			var repair *LaunchRepairError
			if errors.As(err, &repair) || errors.Is(err, ErrLauncherUnavailable) {
				return fmt.Errorf("launcher %q is unavailable: %w", params.Launcher.ID, err)
			}
			return fmt.Errorf("launcher %q is unavailable: %w: %w", params.Launcher.ID, ErrLauncherUnavailable, err)
		}
	}
	// Preflight decides whether this request can start anything at all. It
	// runs before the stop below so a request that turns out to be a details
	// redirect never disturbs the media already playing.
	if params.Launcher.Preflight != nil {
		if err := params.Launcher.Preflight(params.Config, params.Path, params.Options); err != nil {
			return fmt.Errorf("launcher %q preflight failed: %w", params.Launcher.ID, err)
		}
	}

	// A launcher that ignores the action would launch the media for a details
	// request and only skip publishing it, which is not what was asked for.
	// Checked after Preflight so an automatic redirect is judged the same way.
	if IsActionDetails(params.Options.Action) && !params.Launcher.SupportsDetails {
		return fmt.Errorf("launcher %q cannot show details for: %s", params.Launcher.ID, params.Path)
	}

	// Stop any currently running launcher only after validating the
	// replacement. A details request opens an information page instead of
	// starting anything, so it must leave the running media alone.
	if slot == mediaslot.Primary && params.Launcher.UsesRunningInstance == "" &&
		!IsActionDetails(params.Options.Action) {
		// Recorded before the stop so a clear that lands late is still
		// labelled as the replacement it is.
		cancelStop := params.Options.RecordStop(models.MediaStopReasonReplaced)
		if stopErr := params.Platform.StopActiveLauncher(StopForPreemption); stopErr != nil {
			// Nothing was stopped, so media still running must not be
			// labelled as replaced if it exits by itself later.
			cancelStop()
			// A confirmed stop failure means the previous media is still
			// running. Launching anyway would leave two games going at once
			// and Core tracking only the second, so abort instead.
			if errors.Is(stopErr, ErrStopFailed) {
				return fmt.Errorf("cannot launch over media that is still running: %w", stopErr)
			}
			log.Debug().Err(stopErr).Msg("no active launcher to stop or error stopping")
		}
	}

	// Convert DB paths (forward slashes) to OS-native format for launcher
	// executables. URI paths are left unchanged. On Linux this is a no-op.
	launchPath := nativeLaunchPath(params.Path)

	undoPrepare := func() {}
	if slot == mediaslot.Primary && params.Options.PrepareStart != nil &&
		!IsActionDetails(params.Options.Action) {
		undo, prepErr := params.Options.PrepareStart(params.Launcher, params.Path)
		if prepErr != nil {
			return fmt.Errorf("prepare launch: %w", prepErr)
		}
		if undo != nil {
			undoPrepare = undo
		}
	}

	switch params.Launcher.Lifecycle {
	case LifecycleTracked:
		proc, err := params.Launcher.Launch(params.Config, launchPath, params.Options)
		if err != nil {
			undoPrepare()
			return fmt.Errorf("failed to launch: %w", err)
		}
		if proc != nil {
			params.Platform.SetTrackedProcess(proc)
		}
		log.Debug().Msgf("launched tracked process for: %s", params.Path)
	case LifecycleBlocking:
		log.Debug().Msgf("launching blocking process for: %s", params.Path)
		proc, err := params.Launcher.Launch(params.Config, launchPath, params.Options)
		if err != nil {
			undoPrepare()
			return fmt.Errorf("failed to launch: %w", err)
		}

		if proc != nil {
			params.Platform.SetTrackedProcess(proc)

			// Start waiting only after DoLaunch has finished publishing ActiveMedia.
			// Otherwise a fast process can clear media before this function sets it,
			// leaving stale active state behind.
			defer func() {
				go waitForBlockingProcess(params.Platform, proc, params.SetActiveMedia, params.Path)
			}()
		}
	case LifecycleFireAndForget, LifecycleExternal:
		_, err := params.Launcher.Launch(params.Config, launchPath, params.Options)
		if err != nil {
			undoPrepare()
			return fmt.Errorf("failed to launch: %w", err)
		}
	}

	if slot == mediaslot.Background {
		return nil
	}

	// Launchers may redirect an automatic launch to details during preflight.
	// Use the effective action, not the default captured before Launch.
	if IsActionDetails(params.Options.Action) {
		log.Debug().Msg("skipping ActiveMedia for details action")
		return nil
	}
	if params.Launcher.NoActiveMedia {
		log.Debug().Msg("skipping ActiveMedia - launcher does not start media")
		return nil
	}
	if params.Launcher.Lifecycle == LifecycleExternal {
		log.Debug().Msg("deferring ActiveMedia to external platform lifecycle tracker")
		return nil
	}

	publishedPath := params.Path
	if params.Options.LaunchedPath != "" {
		publishedPath = params.Options.LaunchedPath
	}

	// Look up the indexed display name from MediaDB. SearchMediaPathExact
	// requires at least one system to search - a launcher without a
	// SystemID has nothing to scope the search to, so displayName stays the
	// filename-parsed fallback in that case, same as before.
	systemID := params.Launcher.SystemID
	mediaType := slugs.MediaTypeGame
	if system, err := systemdefs.GetSystem(systemID); err == nil && system != nil {
		mediaType = system.GetMediaType()
	}
	displayName := filetitle.Parse(getDisplayName(publishedPath), false, mediaType)

	if systemID != "" && params.DB != nil && params.DB.MediaDB != nil {
		ctx, cancel := activeMediaLookupContext(params.Context)
		results, searchErr := params.DB.MediaDB.SearchMediaPathExact(
			ctx, []systemdefs.System{{ID: systemID}}, publishedPath,
		)
		cancel()
		if searchErr == nil && len(results) > 0 && results[0].Name != "" {
			displayName = results[0].Name
		}
	}

	switch {
	case params.Options != nil && params.Options.AudioStream.Name() != "":
		displayName = params.Options.AudioStream.Name()
	case NativeAudioOwnsName(publishedPath):
		// One track of a multi-track file is named for the file, not for
		// its track number, and an audio CD for the disc.
		displayName = audioDisplayName(publishedPath)
	case displayName == "":
		displayName = urlHost(publishedPath)
	}

	if systemID == "" {
		log.Debug().Msg("skipping ActiveMedia - no SystemID available")
		return nil
	}

	systemMeta, err := assets.GetSystemMetadata(systemID)
	if err != nil {
		log.Debug().Err(err).Msgf("no system metadata for: %s", systemID)
	}

	activeMedia := models.NewActiveMedia(
		systemID,
		systemMeta.Name,
		publishedPath,
		displayName,
		params.Launcher.ID,
	)

	activeMedia.LauncherControls = ControlNames(params.Launcher)

	log.Info().Msgf(
		"DoLaunch setting ActiveMedia: SystemID='%s', SystemName='%s', Path='%s', Name='%s', LauncherID='%s'",
		activeMedia.SystemID, activeMedia.SystemName, activeMedia.Path, activeMedia.Name, activeMedia.LauncherID,
	)

	publishActiveMedia(activeMedia)

	return nil
}

func waitForBlockingProcess(
	platform Platform,
	proc *os.Process,
	setActiveMedia func(*models.ActiveMedia),
	path string,
) {
	var waitErr error
	if waiter, ok := platform.(TrackedProcessWaiter); ok {
		waitErr = waiter.WaitTrackedProcess(proc)
	} else {
		_, waitErr = proc.Wait()
	}
	if waitErr != nil {
		log.Debug().Err(waitErr).Msgf("blocking process wait error for: %s", path)
	} else {
		log.Debug().Msgf("blocking process completed for: %s", path)
	}

	if clearer, ok := platform.(TrackedProcessMediaClearer); ok {
		if clearer.ClearTrackedProcessMedia(proc) {
			log.Debug().Msgf("cleared active media after blocking process ended: %s", path)
		} else {
			log.Debug().Msgf("skipped stale active-media clear after blocking process ended: %s", path)
		}
		return
	}

	setActiveMedia(nil)
	log.Debug().Msgf("cleared active media after blocking process ended: %s", path)
}

// urlHost is the host of a URL, which names media whose URL has no path to
// name it by, or "" when path is not a URL.
func urlHost(path string) string {
	if !strings.Contains(path, "://") {
		return ""
	}
	u, err := url.Parse(path)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
