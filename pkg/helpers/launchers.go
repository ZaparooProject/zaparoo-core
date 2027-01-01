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

package helpers

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/command"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// These are post-failure observations, not proof of the state at exec time.
// In particular, existing files do not rule out a missing interpreter or loader.
func launcherStartDiagnostics(fs afero.Fs, cmd *exec.Cmd, err error) map[string]string {
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, exec.ErrNotFound) {
		return nil
	}
	status := func(path string, directory bool) string {
		info, statErr := fs.Stat(path)
		if errors.Is(statErr, os.ErrNotExist) {
			return "missing"
		}
		if statErr != nil {
			return "inspection_failed"
		}
		if info.IsDir() != directory {
			return "wrong_type"
		}
		return "present"
	}
	dir := cmd.Dir
	if dir == "" {
		dir = "."
	}
	fields := map[string]string{
		"executable_lookup": "resolved",
		"executable_file":   "not_checked",
		"working_directory": status(dir, true),
		"launch_cause":      "unresolved",
	}
	if cmd.Err != nil {
		fields["executable_lookup"] = "failed"
		return fields
	}
	path := cmd.Path
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	fields["executable_file"] = status(path, false)
	return fields
}

func formatExtensions(exts []string) []string {
	newExts := make([]string, 0)
	for _, v := range exts {
		newExt := strings.TrimSpace(v)
		if newExt == "" {
			continue
		}
		if newExt[0] != '.' {
			newExt = "." + newExt
		}
		newExt = strings.ToLower(newExt)
		newExts = append(newExts, newExt)
	}
	return newExts
}

func parseLifecycle(lifecycle string) platforms.LauncherLifecycle {
	if strings.EqualFold(lifecycle, "background") {
		return platforms.LifecycleFireAndForget
	}
	return platforms.LifecycleBlocking
}

// parseCustomControls builds a Controls map from TOML control definitions.
// Values are zapscript strings (e.g., "**input.keyboard:{f2}").
// Scripts are validated at load time; entries with invalid syntax are skipped.
func parseCustomControls(commands map[string]string) map[string]platforms.Control {
	if len(commands) == 0 {
		return nil
	}
	controls := make(map[string]platforms.Control, len(commands))
	for action, script := range commands {
		parser := zapscript.NewParser(script)
		_, err := parser.ParseScript()
		if err != nil {
			log.Warn().Err(err).Str("action", action).Str("script", script).
				Msg("skipping custom control: invalid zapscript syntax")
			continue
		}
		controls[action] = platforms.Control{Script: script}
	}
	if len(controls) == 0 {
		return nil
	}
	return controls
}

// customLauncherSchemes drops schemes a custom launcher may not claim. The
// source scheme names media in folders a host application granted to Core;
// a custom launcher declaring it would take over those launches.
func customLauncherSchemes(launcherID string, schemes []string) []string {
	kept := make([]string, 0, len(schemes))
	for _, scheme := range schemes {
		if strings.EqualFold(scheme, platforms.SourceScheme) {
			log.Warn().Str("launcherID", launcherID).Str("scheme", scheme).
				Msg("ignoring reserved scheme on custom launcher")
			continue
		}
		kept = append(kept, scheme)
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// ParseCustomLauncher converts common custom-launcher fields into a platform
// launcher. Native backends can add their own availability and launch functions.
func ParseCustomLauncher(pl platforms.Platform, v *config.LaunchersCustom) (platforms.Launcher, bool) {
	systemID := ""
	if v.System != "" {
		system, err := systemdefs.LookupSystem(v.System)
		if err != nil {
			log.Warn().Err(err).Str("launcherID", v.ID).Str("system", v.System).
				Msg("skipping custom launcher: system not found")
			return platforms.Launcher{}, false
		}
		systemID = system.ID
	}

	// A derived launcher is only a reference until CombineParsedLaunchers
	// copies it from the platform's built-in launchers.
	if v.Base != "" {
		return platforms.Launcher{
			ID:       v.ID,
			Name:     v.Name,
			BaseID:   v.Base,
			LoadPath: v.LoadPath,
			Groups:   v.Groups,
		}, true
	}

	lifecycle := parseLifecycle(v.Lifecycle)
	launcherID := v.ID
	launcherGroups := v.Groups
	executeCmd := v.Execute
	exts := formatExtensions(v.FileExts)
	resolvedDirs := make([]string, len(v.MediaDirs))
	for i, dir := range v.MediaDirs {
		resolvedDirs[i] = ResolveRelativePath(dir)
	}

	launcher := platforms.Launcher{
		ID:            launcherID,
		Name:          v.Name,
		SystemID:      systemID,
		Folders:       resolvedDirs,
		Extensions:    exts,
		Groups:        launcherGroups,
		Schemes:       customLauncherSchemes(v.ID, v.Schemes),
		AllowListOnly: v.Restricted,
		Lifecycle:     lifecycle,
		Controls:      parseCustomControls(v.Controls),
		// An entry with no backend has nothing to run. Validation only lets
		// one through when it names a system and media dirs, so it exists to
		// widen that system's media and defers launching to a real launcher.
		ScanOnly: executeCmd == "" && v.Backend == "" && systemID != "",
	}

	if executeCmd != "" {
		// The user's command can run anything, whatever its system usually
		// runs on this platform.
		launcher.Runs = platforms.StaticRuns("")
		build := customLauncherCommand(pl, launcherID, launcherGroups, systemID, executeCmd)
		// BuildLaunchCommand lets a platform start the command somewhere other
		// than as a child of Core, such as SteamOS Game Mode handing it to the
		// Zaparoo Runtime shortcut so Steam shows the window.
		launcher.BuildLaunchCommand = build
		launcher.Launch = func(
			cfg *config.Instance, path string, opts *platforms.LaunchOptions,
		) (*os.Process, error) {
			spec, err := build(cfg, path, opts)
			if err != nil {
				return nil, err
			}
			//nolint:gosec,noctx // User-configured launcher commands, managed via lifecycle
			cmd := exec.Command(spec.Executable, spec.Args...)
			cmd.Dir = spec.Dir
			cmd.Env = MergeEnviron(os.Environ(), spec.Env)
			if startErr := command.Start(cmd); startErr != nil {
				output := strings.Join(append([]string{spec.Executable}, spec.Args...), " ")
				// A configured program that is not installed is the user's
				// setup, not a fault in Core.
				missing := errors.Is(startErr, exec.ErrNotFound) || errors.Is(startErr, os.ErrNotExist)
				event := log.Error().Err(startErr)
				if missing {
					event = log.Warn().Err(startErr)
				}
				for key, value := range launcherStartDiagnostics(afero.NewOsFs(), cmd, startErr) {
					event = event.Str(key, value)
				}
				event.Msgf("error running custom launcher: %s", output)
				if missing {
					return nil, fmt.Errorf("failed to start custom launcher command: %w: %w",
						platforms.ErrLauncherUnavailable, startErr)
				}
				return nil, fmt.Errorf("failed to start custom launcher command: %w", startErr)
			}
			return cmd.Process, nil
		}
	}

	log.Info().Str("launcherID", launcher.ID).Str("systemID", launcher.SystemID).
		Strs("folders", launcher.Folders).Strs("extensions", launcher.Extensions).
		Int("lifecycle", int(launcher.Lifecycle)).Msg("registered custom launcher")
	return launcher, true
}

// customLauncherCommand evaluates a custom launcher's execute expression into
// the command to run. Env holds only the variables added to the caller's
// environment.
// mediaPathPlaceholder stands in for the media path while a custom launcher
// command is split into arguments.
// Control characters keep it from matching anything written in a command.
const mediaPathPlaceholder = "\x1fzaparoo-media-path\x1f"

// mediaPathExpr matches a plain media path expression and any ^ before it.
var mediaPathExpr = regexp.MustCompile(`(\^*)\[\[\s*media_path\s*\]\]`)

// protectMediaPath swaps each plain [[media_path]] for the placeholder. An odd
// number of ^ before one escapes it, so it stays literal text.
func protectMediaPath(cmd string) string {
	return mediaPathExpr.ReplaceAllStringFunc(cmd, func(match string) string {
		carets := len(match) - len(strings.TrimLeft(match, "^"))
		if carets%2 == 1 {
			return match
		}
		return match[:carets] + mediaPathPlaceholder
	})
}

func customLauncherCommand(
	pl platforms.Platform,
	launcherID string,
	launcherGroups []string,
	systemID string,
	executeCmd string,
) func(*config.Instance, string, *platforms.LaunchOptions) (*platforms.LaunchCommand, error) {
	return func(
		cfg *config.Instance, path string, opts *platforms.LaunchOptions,
	) (*platforms.LaunchCommand, error) {
		hostname, err := os.Hostname()
		if err != nil {
			log.Debug().Err(err).Msgf("error getting hostname, continuing")
		}
		defaults := cfg.LookupLauncherDefaults(launcherID, launcherGroups)
		action := ""
		if opts != nil && opts.Action != "" {
			action = opts.Action
		} else {
			action = defaults.Action
		}

		exprEnv := zapscript.CustomLauncherExprEnv{
			Platform: pl.ID(),
			Version:  config.AppVersion,
			Device: zapscript.ExprEnvDevice{
				Hostname: hostname,
				OS:       runtime.GOOS,
				Arch:     runtime.GOARCH,
			},
			MediaPath:  path,
			Action:     action,
			InstallDir: defaults.InstallDir,
			ServerURL:  defaults.ServerURL,
			SystemID:   systemID,
			LauncherID: launcherID,
		}

		// A plain [[media_path]] is filled in after the command is split, so
		// quotes and spaces in a file name cannot break the argument apart.
		template := protectMediaPath(executeCmd)
		parseReader := zapscript.NewParser(template)
		parsed, parseErr := parseReader.ParseExpressions()
		if parseErr != nil {
			return nil, fmt.Errorf("error parsing expressions: %w", parseErr)
		}
		evalReader := zapscript.NewParser(parsed)
		output, evalErr := evalReader.EvalExpressions(exprEnv)
		if evalErr != nil {
			return nil, fmt.Errorf("error evaluating execute expression: %w", evalErr)
		}
		parts, splitErr := SplitCommand(output)
		if splitErr != nil {
			return nil, fmt.Errorf("failed to parse execute command: %w", splitErr)
		}
		if len(parts) == 0 {
			return nil, errors.New("execute command is empty after parsing")
		}
		for i := range parts {
			parts[i] = strings.ReplaceAll(parts[i], mediaPathPlaceholder, path)
		}

		log.Debug().Str("launcherID", launcherID).Strs("argv", parts).
			Msg("executing custom launcher")
		spec := &platforms.LaunchCommand{
			Executable: resolveCustomLauncherExecutable(parts[0]),
			Args:       parts[1:],
			Dir:        ExeDir(),
		}
		envJSON, jsonErr := json.Marshal(exprEnv)
		if jsonErr != nil {
			log.Debug().Err(jsonErr).Msg("failed to marshal ZAPAROO_ENVIRONMENT")
		} else {
			spec.Env = []string{"ZAPAROO_ENVIRONMENT=" + string(envJSON)}
		}
		return spec, nil
	}
}

// resolveCustomLauncherExecutable looks a bare command name up in Core's PATH,
// so a platform that starts the command from another process, with another
// PATH, runs the same file a direct launch would. Paths and names that are not
// found are left as written; starting them reports the error.
func resolveCustomLauncherExecutable(name string) string {
	if strings.ContainsRune(name, '/') || strings.ContainsRune(name, filepath.Separator) {
		return name
	}
	resolved, err := exec.LookPath(name)
	if err != nil {
		return name
	}
	return resolved
}

// ParseCustomLaunchers converts legacy and command-backed custom launchers.
// Native backends and virtual systems are compiled by their owning platform.
func ParseCustomLaunchers(
	pl platforms.Platform,
	customLaunchers []config.LaunchersCustom,
) []platforms.Launcher {
	launchers := make([]platforms.Launcher, 0, len(customLaunchers))
	skipped := 0
	for i := range customLaunchers {
		entry := &customLaunchers[i]
		if entry.Backend == config.CustomLauncherBackendMisterCore {
			continue
		}
		launcher, ok := ParseCustomLauncher(pl, entry)
		if !ok {
			skipped++
			continue
		}
		launchers = append(launchers, launcher)
	}
	if skipped > 0 {
		log.Warn().Int("skipped", skipped).Int("parsed", len(launchers)).
			Msg("some custom launchers were skipped due to errors")
	}
	return launchers
}

// CombineLaunchers assembles the launcher list a platform reports from its
// built-in launchers and the user's custom ones. Every platform returns through
// this, so the launcher cache and the code reading pl.Launchers directly never
// see different lists.
func CombineLaunchers(
	cfg *config.Instance,
	pl platforms.Platform,
	builtIn []platforms.Launcher,
) []platforms.Launcher {
	return CombineParsedLaunchers(ParseCustomLaunchers(pl, cfg.CustomLaunchers()), builtIn)
}

// CombineParsedLaunchers is CombineLaunchers for platforms that already parsed
// their custom launchers, because they feed them to the emulator integrations
// as the set of IDs those must not redefine.
func CombineParsedLaunchers(custom, builtIn []platforms.Launcher) []platforms.Launcher {
	custom = FilterConflictingLaunchers(custom, builtIn)
	combined := make([]platforms.Launcher, 0, len(custom)+len(builtIn))
	var derived []platforms.Launcher
	for i := range custom {
		if custom[i].BaseID == "" {
			combined = append(combined, custom[i])
			continue
		}
		if launcher, ok := deriveLauncher(&custom[i], builtIn); ok {
			derived = append(derived, launcher)
		}
	}
	combined = append(combined, builtIn...)
	// Last, so a group preference reaches a built-in launcher first.
	return append(combined, derived...)
}

// warnedDerived keeps each rejected derived launcher to one warning: launcher
// lists are built on hot paths.
var warnedDerived sync.Map

func warnDerived(ref *platforms.Launcher, reason string) {
	if _, seen := warnedDerived.LoadOrStore(ref.ID+"\x00"+ref.BaseID+"\x00"+reason, struct{}{}); seen {
		return
	}
	log.Warn().Str("launcherID", ref.ID).Str("base", ref.BaseID).Msg("skipping custom launcher: " + reason)
}

// deriveLauncher copies the built-in launcher ref names, changing only its ID
// and the implementation file it loads. The copy never indexes media and is
// never picked by matching a path: it runs only when named.
func deriveLauncher(ref *platforms.Launcher, builtIn []platforms.Launcher) (platforms.Launcher, bool) {
	i := slices.IndexFunc(builtIn, func(l platforms.Launcher) bool {
		return strings.EqualFold(l.ID, ref.BaseID)
	})
	if i < 0 {
		warnDerived(ref, "base is not a built-in launcher on this platform")
		return platforms.Launcher{}, false
	}
	base := builtIn[i]
	if base.LoadPathAvailability == nil {
		warnDerived(ref, "base launcher cannot load a different core")
		return platforms.Launcher{}, false
	}

	launcher := base
	launcher.ID = ref.ID
	launcher.Name = ref.Name
	launcher.BaseID = base.ID
	launcher.LoadPath = ref.LoadPath
	launcher.Groups = append(slices.Clone(base.Groups), ref.Groups...)
	launcher.ExplicitOnly = true
	launcher.SkipFilesystemScan = true
	launcher.Scanner = nil
	// Availability is the replacement file's, not the base's.
	launcher.Available = false
	launcher.AvailabilityReason = ""
	launcher.AvailabilityCode = ""
	launcher.Detected = nil

	loadPath := ref.LoadPath
	available := base.LoadPathAvailability
	launcher.Availability = func(cfg *config.Instance) error {
		return available(cfg, loadPath)
	}

	withLoadPath := func(opts *platforms.LaunchOptions) *platforms.LaunchOptions {
		var next platforms.LaunchOptions
		if opts != nil {
			next = *opts
		}
		next.LoadPath = loadPath
		next.LoadPathSystemID = base.SystemID
		return &next
	}
	if launch := base.Launch; launch != nil {
		launcher.Launch = func(
			cfg *config.Instance, path string, opts *platforms.LaunchOptions,
		) (*os.Process, error) {
			return launch(cfg, path, withLoadPath(opts))
		}
	}
	if build := base.BuildLaunchCommand; build != nil {
		launcher.BuildLaunchCommand = func(
			cfg *config.Instance, path string, opts *platforms.LaunchOptions,
		) (*platforms.LaunchCommand, error) {
			return build(cfg, path, withLoadPath(opts))
		}
	}
	if preflight := base.Preflight; preflight != nil {
		launcher.Preflight = func(cfg *config.Instance, path string, opts *platforms.LaunchOptions) error {
			return preflight(cfg, path, withLoadPath(opts))
		}
	}
	return launcher, true
}

// FilterConflictingLaunchers drops custom launchers whose ID matches a built-in
// one. Launcher IDs are the handle for launch overrides, controls and the
// launcher advanced argument, so a duplicate makes those resolve to whichever
// entry happens to come first, and shadows a launcher that can actually launch
// with one that usually cannot.
func FilterConflictingLaunchers(custom, builtIn []platforms.Launcher) []platforms.Launcher {
	if len(custom) == 0 || len(builtIn) == 0 {
		return custom
	}

	taken := make(map[string]string, len(builtIn))
	for i := range builtIn {
		taken[strings.ToLower(builtIn[i].ID)] = builtIn[i].ID
	}

	kept := make([]platforms.Launcher, 0, len(custom))
	for i := range custom {
		if existing, conflict := taken[strings.ToLower(custom[i].ID)]; conflict {
			log.Error().Str("id", custom[i].ID).Str("existingLauncher", existing).
				Msg("ignoring custom launcher: id is already used by a built-in launcher")
			continue
		}
		kept = append(kept, custom[i])
	}
	return kept
}
