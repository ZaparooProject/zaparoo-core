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

package zapscript

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	apimodels "github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio/radio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/filters"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/launchables"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/installer"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/romm"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript/titles"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const randomLaunchSelectionAttempts = 16

func launcherOverridePropertyTypeTag() string {
	return tags.PropertyTypeTag(tags.TagPropertyLauncherOverride)
}

func applyMediaLauncherOverride(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	mediaDBID int64,
	systemID string,
) string {
	return applyMediaLauncherOverrideWithReplace(pl, env, mediaDBID, systemID, false)
}

func applyMediaLauncherOverrideWithReplace(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	mediaDBID int64,
	systemID string,
	replaceCurrent bool,
) string {
	launcherID, _ := mediaLauncherOverride(pl, env, mediaDBID, systemID, replaceCurrent)
	return launcherID
}

// mediaLauncherOverride applies the media's launcher override and reports
// whether it set one.
func mediaLauncherOverride(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	mediaDBID int64,
	systemID string,
	replaceCurrent bool,
) (string, bool) {
	current := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher)
	if (current != "" && !replaceCurrent) || mediaDBID == 0 {
		return current, false
	}
	if env.Database == nil || env.Database.MediaDB == nil {
		return "", false
	}

	ctx, cancel := mediaDBLookupContext(env)
	defer cancel()
	props, err := env.Database.MediaDB.GetMediaPropertyMetadata(ctx, mediaDBID)
	if err != nil {
		log.Warn().Err(err).Int64("mediaDBID", mediaDBID).Msg("failed to read media launcher override")
		return "", false
	}
	for _, prop := range props {
		if prop.TypeTag != launcherOverridePropertyTypeTag() {
			continue
		}
		launcherRef := strings.TrimSpace(prop.Text)
		if launcherRef == "" {
			return "", false
		}
		launcherID, found := resolveLauncherRefForSystem(pl, env, launcherRef, systemID)
		if !found {
			log.Warn().
				Str("system", systemID).
				Str("launcher", launcherRef).
				Int64("mediaDBID", mediaDBID).
				Msg("media launcher override not found")
			return "", false
		}
		selectionLog(env).
			Str("system", systemID).
			Str("launcher", launcherID).
			Int64("mediaDBID", mediaDBID).
			Msg("using media launcher override")
		env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, launcherID)
		return launcherID, true
	}
	return "", false
}

func applyMediaLauncherOverrideForPath(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	path string,
	replaceCurrent bool,
) string {
	launcherID, _ := mediaLauncherOverrideForPath(pl, env, path, replaceCurrent, nil)
	return launcherID
}

// indexedMedia is the media row a launch found for its path before the
// launch was resolved, so it is not looked up a second time.
type indexedMedia struct {
	systemID string
	path     string // as the index stores it
	dbid     int64
}

// mediaLauncherOverrideForPath applies the launcher override of the media
// indexed at path and reports whether it set one. known, when not nil, is the
// row already found for a path, used when it is the one this lookup wants.
func mediaLauncherOverrideForPath(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	path string,
	replaceCurrent bool,
	known *indexedMedia,
) (string, bool) {
	current := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher)
	if current != "" && !replaceCurrent {
		return current, false
	}
	if env.Database == nil || env.Database.MediaDB == nil {
		return current, false
	}
	launcher, found := inferLauncherForPath(pl, env, path)
	if !found {
		// The override may name a launcher that cannot run right now. Its
		// own availability error is the useful one, so the media row is
		// still resolved when nothing that matches the path is available.
		launcher, found = inferLauncherForPathWithAvailability(pl, env, path, false)
	}

	// The index stores forward slashes, and a launch path carries the host's
	// separators.
	path = pathutil.CanonicalMediaPath(path)
	ctx, cancel := mediaDBLookupContext(env)
	defer cancel()
	if found && launcher.SystemID != "" {
		if known != nil && known.systemID == launcher.SystemID && known.path == path {
			return mediaLauncherOverride(pl, env, known.dbid, launcher.SystemID, replaceCurrent)
		}
		if mediaDBID, ok := findMediaInSystem(ctx, env, launcher.SystemID, path); ok {
			return mediaLauncherOverride(pl, env, mediaDBID, launcher.SystemID, replaceCurrent)
		}
	}
	// The launcher inferred from the path can belong to another system than
	// the media row, when a launcher of that system also accepts the path.
	// Look the path up across systems, and use it only when one row has it.
	row, ok := findUniqueMediaByPath(ctx, env, path)
	if !ok {
		return current, false
	}
	return mediaLauncherOverride(pl, env, row.DBID, row.SystemID, replaceCurrent)
}

// findMediaInSystem returns the DBID of the media row for path in systemID.
// indexedPathSpelling returns path the way the index spells it when the two
// differ only in case. A case-insensitive filesystem opens a file under any
// spelling, and a launch that carried the typed one on would start the right
// file while recording a path no indexed media has: no media ID, no artwork,
// and a history entry that names nothing. systemID narrows the lookup and may
// be empty, in which case it is taken from the launcher that claims the path;
// a path no system claims is left alone, since comparing it would mean
// reading every path in the library.
func indexedPathSpelling(pl platforms.Platform, env *platforms.CmdEnv, systemID, path string) string {
	spelled, _ := indexedPathMedia(pl, env, systemID, path)
	return spelled
}

// indexedPathMedia is indexedPathSpelling that also returns the media row
// it found when the index has path spelled as given, for the launch to reuse.
func indexedPathMedia(
	pl platforms.Platform, env *platforms.CmdEnv, systemID, path string,
) (string, *indexedMedia) {
	if env.Database == nil || env.Database.MediaDB == nil || helpers.ReURI.MatchString(path) {
		return path, nil
	}
	if systemID == "" {
		launcher, found := inferLauncherForPath(pl, env, path)
		if !found || launcher.SystemID == "" {
			return path, nil
		}
		systemID = launcher.SystemID
	}
	ctx, cancel := mediaDBLookupContext(env)
	defer cancel()
	system, err := env.Database.MediaDB.FindSystemBySystemID(systemID)
	if err != nil {
		return path, nil
	}
	canonical := pathutil.CanonicalMediaPath(path)
	media, findErr := env.Database.MediaDB.FindMediaBySystemAndPath(ctx, system.DBID, canonical)
	if findErr != nil {
		return path, nil
	}
	if media != nil {
		return path, &indexedMedia{systemID: systemID, path: canonical, dbid: media.DBID}
	}
	spelled, found, err := env.Database.MediaDB.FindMediaPathIgnoringCase(ctx, system.DBID, canonical)
	if err != nil || !found {
		return path, nil
	}
	log.Debug().Str("requested", path).Str("indexed", spelled).Msg("launch path follows the indexed spelling")
	return filepath.FromSlash(spelled), nil
}

// virtualIDPath matches a virtual path that names its media by ID alone, such
// as steam://620, the form a tag is usually written in.
var virtualIDPath = regexp.MustCompile(`^[a-z][a-z0-9+.-]*://[^/?#]+/?$`)

// indexedVirtualPath returns the indexed path of the media a bare-ID virtual
// path names. The index stores such media as scheme://id/name, so a launch
// that carried the bare form on would start the right thing while recording
// a path no indexed media has. Web links are not media paths and are left
// alone, as is an ID the index holds no single entry for.
func indexedVirtualPath(env *platforms.CmdEnv, path string) string {
	if env.Database == nil || env.Database.MediaDB == nil || !virtualIDPath.MatchString(path) ||
		strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	ctx, cancel := mediaDBLookupContext(env)
	defer cancel()
	indexed, found, err := env.Database.MediaDB.FindMediaPathByPrefix(ctx, strings.TrimSuffix(path, "/")+"/")
	if err != nil || !found {
		return path
	}
	log.Debug().Str("requested", path).Str("indexed", indexed).Msg("launch path follows the indexed virtual path")
	return indexed
}

func findMediaInSystem(ctx context.Context, env *platforms.CmdEnv, systemID, path string) (int64, bool) {
	system, err := env.Database.MediaDB.FindSystemBySystemID(systemID)
	if err != nil {
		log.Debug().Err(err).Str("system", systemID).Msg("failed to resolve launch path system")
		return 0, false
	}
	media, err := env.Database.MediaDB.FindMediaBySystemAndPath(ctx, system.DBID, path)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Debug().Err(err).Str("path", path).Msg("failed to resolve launch path media")
		}
		return 0, false
	}
	if media == nil {
		return 0, false
	}
	return media.DBID, true
}

// findUniqueMediaByPath returns the one media row, in any system, whose path
// is exactly path. It reports false when there is none, or when several
// systems index the same path and nothing says which one is meant.
func findUniqueMediaByPath(ctx context.Context, env *platforms.CmdEnv, path string) (database.MediaPathID, bool) {
	rows, err := env.Database.MediaDB.FindMediaIDsByPaths(ctx, []string{path})
	if err != nil {
		log.Debug().Err(err).Str("path", path).Msg("failed to resolve launch path media across systems")
		return database.MediaPathID{}, false
	}
	var match database.MediaPathID
	matches := 0
	for i := range rows {
		if rows[i].Path != path {
			continue
		}
		match = rows[i]
		matches++
	}
	return match, matches == 1
}

func applySystemDefaultLauncher(pl platforms.Platform, env *platforms.CmdEnv, systemID string) string {
	current := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher)
	if current != "" {
		return current
	}

	defaults, ok := env.Cfg.LookupSystemDefaults(systemID)
	if ok && defaults.Launcher != "" {
		launcherID, found := resolveLauncherRefForSystem(pl, env, defaults.Launcher, systemID)
		if found {
			selectionLog(env).
				Str("system", systemID).
				Str("launcher", launcherID).
				Str("ref", defaults.Launcher).
				Msg("using system default launcher")
			env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, launcherID)
			return launcherID
		}
		log.Warn().
			Str("system", systemID).
			Str("launcher", defaults.Launcher).
			Msg("system default launcher not found")
	}

	return applyGlobalLauncherPreference(pl, env, systemID)
}

// dropLauncherForOtherFileType clears a launcher picked for a system's files,
// by a default or the global preference, when it declares the file types it
// plays and the path is not one of them: an Audio default of a CD player must
// not take an mp3. The file's own launcher is then found from the path. A
// launcher that declares no file types, or one named in the script or in the
// media's own override, is never dropped.
func dropLauncherForOtherFileType(pl platforms.Platform, env *platforms.CmdEnv, path string) {
	chosen := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher)
	if chosen == "" || strings.Contains(path, "://") {
		return
	}
	launchers := env.Launchers.Get(pl, env.Cfg)
	for i := range launchers {
		l := &launchers[i]
		if !strings.EqualFold(l.ID, chosen) {
			continue
		}
		if len(l.Extensions) == 0 || launcherPlaysFileType(env.Cfg, l, path) {
			return
		}
		selectionLog(env).Str("launcher", chosen).Str("path", path).
			Msg("preferred launcher cannot play this file type, using the file's own launcher")
		env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, "")
		return
	}
}

// launcherPlaysFileType reports whether path has one of l's extensions, or
// l's test accepts it.
func launcherPlaysFileType(cfg *config.Instance, l *platforms.Launcher, path string) bool {
	lp := strings.ToLower(path)
	for _, ext := range l.Extensions {
		if strings.HasSuffix(lp, strings.ToLower(ext)) {
			return true
		}
	}
	return l.Test != nil && l.Test(cfg, path)
}

// dropLauncherForOtherScheme clears a launcher picked for a system's files, by
// a default or the global preference, when the path is a link that a different
// launcher owns: preferring LaunchBox for PC must not send a steam:// link to
// LaunchBox, which cannot start it. The link's own launcher is then found from
// the path. A launcher named in the script or in the media's own override is
// never dropped.
func dropLauncherForOtherScheme(pl platforms.Platform, env *platforms.CmdEnv, path string) {
	chosen := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher)
	if chosen == "" || !strings.Contains(path, "://") {
		return
	}
	lp := strings.ToLower(path)
	owned := false
	launchers := env.Launchers.Get(pl, env.Cfg)
	for i := range launchers {
		for _, scheme := range launchers[i].Schemes {
			if !strings.HasPrefix(lp, scheme+":") {
				continue
			}
			if strings.EqualFold(launchers[i].ID, chosen) {
				return
			}
			owned = true
		}
	}
	if !owned {
		return
	}
	selectionLog(env).Str("launcher", chosen).Str("path", path).
		Msg("preferred launcher cannot start this link, using the link's own launcher")
	env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, "")
}

// PreferredLauncher returns the launcher the global launcher preference picks
// for a system from launchers, and false when it has none for it.
func PreferredLauncher(cfg *config.Instance, launchers []platforms.Launcher, systemID string) (string, bool) {
	launcherID, _, found := findPreferredLauncher(&platforms.CmdEnv{Cfg: cfg}, launchers, systemID)
	return launcherID, found
}

// findPreferredLauncher also returns the preference entry that picked it.
func findPreferredLauncher(
	env *platforms.CmdEnv, launchers []platforms.Launcher, systemID string,
) (launcherID, ref string, found bool) {
	for _, ref = range env.Cfg.LauncherPreference() {
		if launcherID, found = resolveLauncherRefInList(env, launchers, ref, systemID, true); found {
			return launcherID, ref, true
		}
	}
	return "", "", false
}

func applyGlobalLauncherPreference(pl platforms.Platform, env *platforms.CmdEnv, systemID string) string {
	launcherID, ref, found := findPreferredLauncher(env, env.Launchers.Get(pl, env.Cfg), systemID)
	if !found {
		return ""
	}
	selectionLog(env).
		Str("system", systemID).
		Str("launcher", launcherID).
		Str("ref", ref).
		Msg("using global launcher preference")
	env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, launcherID)
	return launcherID
}

func resolveLauncherRefForSystem(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	ref string,
	systemID string,
) (string, bool) {
	return resolveLauncherRefForSystemWithAvailability(pl, env, ref, systemID, false)
}

func resolveLauncherRefForSystemWithAvailability(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	ref string,
	systemID string,
	requireAvailable bool,
) (string, bool) {
	return resolveLauncherRefInList(env, env.Launchers.Get(pl, env.Cfg), ref, systemID, requireAvailable)
}

func resolveLauncherRefInList(
	env *platforms.CmdEnv,
	launchers []platforms.Launcher,
	ref string,
	systemID string,
	requireAvailable bool,
) (string, bool) {
	// Availability can look at the card, so it is asked only of launchers the
	// ref and system already pick out, never of every launcher.
	isEligible := func(launcher *platforms.Launcher) bool {
		return !requireAvailable || launcher.Availability == nil || launcher.Availability(env.Cfg) == nil
	}
	for i := range launchers {
		if strings.EqualFold(launchers[i].SystemID, systemID) && strings.EqualFold(launchers[i].ID, ref) &&
			isEligible(&launchers[i]) {
			return launchers[i].ID, true
		}
	}

	for i := range launchers {
		if !strings.EqualFold(launchers[i].SystemID, systemID) {
			continue
		}
		for _, group := range launchers[i].Groups {
			if strings.EqualFold(group, ref) && isEligible(&launchers[i]) {
				return launchers[i].ID, true
			}
		}
	}

	for i := range launchers {
		if !strings.EqualFold(launchers[i].ID, ref) || !isEligible(&launchers[i]) {
			continue
		}
		if launchers[i].SystemID == "" || strings.EqualFold(launchers[i].SystemID, systemID) {
			return launchers[i].ID, true
		}
	}

	return "", false
}

// applySystemDefaultLauncherForPath applies the default launcher of the system
// whose available launcher claims path. It reports whether a launcher is set
// or one claims path, so a false result means nothing could be inferred.
func applySystemDefaultLauncherForPath(pl platforms.Platform, env *platforms.CmdEnv, path string) bool {
	if current := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher); current != "" {
		return true
	}

	launcher, found := inferLauncherForPath(pl, env, path)
	if !found || launcher.SystemID == "" {
		log.Debug().Str("path", path).Msg("could not infer system default launcher from path")
		return found
	}
	applySystemDefaultLauncher(pl, env, launcher.SystemID)
	return true
}

func inferLauncherForPath(pl platforms.Platform, env *platforms.CmdEnv, path string) (platforms.Launcher, bool) {
	return inferLauncherForPathWithAvailability(pl, env, path, true)
}

func inferLauncherForPathWithAvailability(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	path string,
	requireAvailable bool,
) (platforms.Launcher, bool) {
	launchers := env.Launchers.Get(pl, env.Cfg)
	matches := env.Launchers.PathMatches(pl, env.Cfg, path, func(l *platforms.Launcher) bool {
		return helpers.PathIsLauncher(env.Cfg, pl, l, path)
	})
	best := -1
	bestScore := -1
	bestMissing := true
	for _, i := range matches {
		if requireAvailable && launchers[i].Availability != nil && launchers[i].Availability(env.Cfg) != nil {
			continue
		}
		// A launcher known to be missing only stands in when
		// every other match is missing too.
		missing := helpers.LauncherKnownMissing(&launchers[i])
		score := helpers.LauncherSpecificity(&launchers[i], path)
		if best == -1 || (bestMissing && !missing) || (bestMissing == missing && score > bestScore) {
			best = i
			bestScore = score
			bestMissing = missing
		}
	}
	if best == -1 {
		return platforms.Launcher{}, false
	}
	return launchers[best], true
}

// guessUnclaimedFileSystem names the system of a file that no launcher's
// folders or schemes claim, such as a game on a removable drive, so it
// launches as though its system had been given with ?system=. A file a
// launcher does claim keeps that launcher, even an unavailable one, so its
// failure still says what to install.
func guessUnclaimedFileSystem(pl platforms.Platform, env *platforms.CmdEnv, path string) (string, bool) {
	if helpers.ReURI.MatchString(path) || pathClaimed(pl, env, path) {
		return "", false
	}
	systemID, ok := helpers.GuessSystemForPath(path, env.Launchers.Get(pl, env.Cfg))
	if ok {
		selectionLog(env).Str("path", path).Str("system", systemID).
			Msg("guessed system for a file outside every launcher folder")
	}
	return systemID, ok
}

func inferLauncherForSystemPath(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	path string,
	systemID string,
) (platforms.Launcher, bool) {
	candidates := systemPathCandidates(pl, env, path, systemID)
	if detected, result := helpers.SelectDetectedLauncher(candidates); result == helpers.LauncherDetectionUnique {
		return detected, true
	} else if result != helpers.LauncherDetectionUnscanned {
		return platforms.Launcher{}, false
	}
	if len(candidates) != 1 {
		return platforms.Launcher{}, false
	}
	return candidates[0], true
}

// systemPathCandidates returns the available launchers of systemID that can
// start path, judged by its extension.
func systemPathCandidates(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	path string,
	systemID string,
) []platforms.Launcher {
	ext := filepath.Ext(path)
	if ext == "" {
		return nil
	}

	launchers := env.Launchers.Get(pl, env.Cfg)
	candidates := make([]platforms.Launcher, 0, len(launchers))
	for i := range launchers {
		if launchers[i].ScanOnly || launchers[i].ExplicitOnly ||
			!strings.EqualFold(launchers[i].SystemID, systemID) {
			continue
		}
		if launchers[i].Availability != nil && launchers[i].Availability(env.Cfg) != nil {
			continue
		}
		for _, supported := range launchers[i].Extensions {
			if strings.EqualFold(ext, supported) {
				candidates = append(candidates, launchers[i])
				break
			}
		}
	}
	return candidates
}

// unclaimedFileSystemLauncher picks a launcher of systemID for a file no
// launcher claims, when inferLauncherForSystemPath could not single one out.
// Nothing else would launch such a file, so rather than fail, it ranks the
// candidates the way a path a launcher does claim is ranked: a launcher found
// installed first, then by specificity and registration order.
func unclaimedFileSystemLauncher(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	path string,
	systemID string,
) (platforms.Launcher, bool) {
	candidates := systemPathCandidates(pl, env, path, systemID)
	best := -1
	bestRank := -1
	for i := range candidates {
		rank := helpers.LauncherSpecificity(&candidates[i], path)
		switch {
		case candidates[i].Detected != nil && *candidates[i].Detected:
			rank += 20000
		case !helpers.LauncherKnownMissing(&candidates[i]):
			rank += 10000
		}
		if rank > bestRank {
			best, bestRank = i, rank
		}
	}
	if best == -1 {
		return platforms.Launcher{}, false
	}
	return candidates[best], true
}

// pathClaimed reports whether any launcher, available or not, claims path
// through its folders, schemes or tests.
func pathClaimed(pl platforms.Platform, env *platforms.CmdEnv, path string) bool {
	_, claimed := inferLauncherForPathWithAvailability(pl, env, path, false)
	return claimed
}

//nolint:gocritic // single-use parameter in command handler
func cmdSystem(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	if len(env.Cmd.Args) != 1 {
		return platforms.CmdResult{}, ErrArgCount
	}

	systemID := env.Cmd.Args[0]

	// For menu, use ReturnToMenu() instead of LaunchSystem.
	// This ensures proper handling across all platforms (stops active launcher and returns to main menu).
	if strings.EqualFold(systemID, platforms.SystemMenu) {
		cancelStop := env.RecordStop(apimodels.MediaStopReasonStopped)
		if err := pl.ReturnToMenu(); err != nil {
			cancelStop()
			return platforms.CmdResult{
				MediaChanged: true,
			}, fmt.Errorf("failed to return to menu: %w", err)
		}
		return platforms.CmdResult{
			MediaChanged: true,
		}, nil
	}

	if err := WaitForLaunchReady(pl, &env); err != nil {
		return platforms.CmdResult{}, err
	}

	if env.AdmitLaunch != nil {
		if admitErr := env.AdmitLaunch(platforms.ResolvedLaunch{SystemID: systemID}, true); admitErr != nil {
			return platforms.CmdResult{}, fmt.Errorf("%w: %w", ErrLaunchNotAdmitted, admitErr)
		}
	}

	if launcherID := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher); launcherID != "" {
		return cmdSystemWithLauncher(pl, &env, systemID, launcherID)
	}

	if err := pl.LaunchSystem(env.Cfg, systemID); err != nil {
		return platforms.CmdResult{
			MediaChanged: true,
		}, fmt.Errorf("failed to launch system '%s': %w", systemID, err)
	}
	return platforms.CmdResult{
		MediaChanged: true,
	}, nil
}

// cmdSystemWithLauncher launches systemID via a specific launcher (e.g. a
// MiSTer alt core) instead of the platform's default resolution for that
// system, with no media loaded.
func cmdSystemWithLauncher(
	pl platforms.Platform, env *platforms.CmdEnv, systemID, launcherID string,
) (platforms.CmdResult, error) {
	launcher := findLauncher(pl, env, launcherID)
	if launcher == nil {
		return platforms.CmdResult{}, fmt.Errorf("launcher not found: %s", launcherID)
	}
	if !strings.EqualFold(launcher.SystemID, systemID) {
		return platforms.CmdResult{}, fmt.Errorf(
			"launcher '%s' does not belong to system '%s'", launcherID, systemID,
		)
	}
	selector, ok := pl.(platforms.SystemLauncherSelector)
	if !ok {
		return platforms.CmdResult{}, fmt.Errorf("launcher selection not supported on %s", pl.ID())
	}
	if err := selector.LaunchSystemLauncher(env.Cfg, systemID, launcher); err != nil {
		return platforms.CmdResult{
			MediaChanged: true,
		}, fmt.Errorf("failed to launch system '%s' with launcher '%s': %w", systemID, launcherID, err)
	}
	return platforms.CmdResult{
		MediaChanged: true,
	}, nil
}

//nolint:gocritic // single-use parameter in command handler
func cmdRandom(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	return cmdRandomWithFS(afero.NewOsFs(), pl, &env)
}

func cmdRandomWithFS(fs afero.Fs, pl platforms.Platform, env *platforms.CmdEnv) (platforms.CmdResult, error) {
	if len(env.Cmd.Args) == 0 {
		return platforms.CmdResult{}, ErrArgCount
	}

	query := collectionSource(env.Cmd.Args)

	if query == "" {
		return platforms.CmdResult{}, ErrRequiredArgs
	}

	var args zapscript.LaunchRandomArgs
	if err := ParseAdvArgs(pl, env, &args); err != nil {
		return platforms.CmdResult{}, fmt.Errorf("invalid advanced arguments: %w", err)
	}

	// With a rotation this is not a launch but a playlist of one random
	// launch that repeats; each item runs this same command without it.
	if rotation := (rotationArgs{
		advance: args.Advance, idle: args.Idle, countdown: args.Countdown,
	}); rotation.any() {
		return playRandomRotation(pl, env, &rotation)
	}

	explicitLauncher := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher) != ""
	launch := getLaunchClosure(pl, env, explicitLauncher)
	tagFilters := args.Tags

	coll, isCollection, collErr := resolveCollection(pl, env, query)
	if collErr != nil {
		return platforms.CmdResult{}, collErr
	}
	if isCollection {
		if len(tagFilters) > 0 {
			if !coll.library {
				return platforms.CmdResult{}, fmt.Errorf("%w: tags do not apply to a collection", ErrInvalidArguments)
			}
			if filterErr := filterCollectionByTags(env, coll, tagFilters); filterErr != nil {
				return platforms.CmdResult{}, filterErr
			}
		}
		return randomFromCollection(env, coll, launch)
	}

	gamesdb := env.Database.MediaDB
	ctx, cancel := randomMediaDBLookupContext(env)
	defer cancel()

	if strings.EqualFold(query, "all") {
		allSystems, openErr := openSystems(env)
		if openErr != nil {
			return platforms.CmdResult{}, openErr
		}
		systemIDs := make([]string, len(allSystems))
		for i, sys := range allSystems {
			systemIDs[i] = sys.ID
		}
		mediaQuery := database.MediaQuery{
			Systems: systemIDs,
			Tags:    tagFilters,
		}
		selectGame := func() (database.SearchResult, error) {
			return gamesdb.RandomGameWithQuery(ctx, &mediaQuery)
		}
		game, gameErr := selectGame()
		if gameErr != nil {
			return platforms.CmdResult{}, fmt.Errorf("failed to get random game: %w", gameErr)
		}

		_, launchErr := launchRandomGameWithRetry(game, selectGame, func(candidate database.SearchResult) error {
			return launch(launchTarget{
				path: candidate.Path, systemID: candidate.SystemID, mediaID: candidate.MediaID,
			})
		})
		if launchErr != nil {
			return platforms.CmdResult{
				MediaChanged: true,
			}, fmt.Errorf("failed to launch random game: %w", launchErr)
		}
		return platforms.CmdResult{
			MediaChanged: true,
		}, nil
	}

	isFilesystemPath := filepath.IsAbs(query)
	virtualMarker := strings.Index(query, "://")
	firstPathSeparator := strings.IndexAny(query, `/\`)
	isVirtualPath := virtualMarker >= 0 &&
		(firstPathSeparator < 0 || virtualMarker < firstPathSeparator)

	// Path queries use the media database so virtual entries and tags compose.
	if isFilesystemPath || isVirtualPath {
		cleanedPath := query
		if isFilesystemPath {
			cleanedPath = filepath.ToSlash(filepath.Clean(query))
		}
		mediaQuery := database.MediaQuery{
			PathPrefix: cleanedPath,
			Tags:       tagFilters,
		}
		selectGame := func() (database.SearchResult, error) {
			return gamesdb.RandomGameWithQuery(ctx, &mediaQuery)
		}
		searchResult, searchErr := selectGame()
		fallbackToFilesystem := isFilesystemPath && len(tagFilters) == 0 &&
			(errors.Is(searchErr, sql.ErrNoRows) || errors.Is(searchErr, context.DeadlineExceeded))
		if fallbackToFilesystem {
			// Slow indexed lookups should not block direct directory launches.
			entries, readErr := afero.ReadDir(fs, cleanedPath)
			if readErr != nil {
				return platforms.CmdResult{}, fmt.Errorf("failed to read path '%s': %w", cleanedPath, readErr)
			}
			var files []string
			for _, e := range entries {
				if !e.IsDir() {
					files = append(files, filepath.Join(cleanedPath, e.Name()))
				}
			}
			if len(files) == 0 {
				return platforms.CmdResult{}, fmt.Errorf("no files found in: %s", cleanedPath)
			}
			selectFile := func() (database.SearchResult, error) {
				file, randomErr := helpers.RandomElem(files)
				if randomErr != nil {
					return database.SearchResult{}, fmt.Errorf("failed to select random file: %w", randomErr)
				}
				return database.SearchResult{Path: file}, nil
			}
			file, randomErr := selectFile()
			if randomErr != nil {
				return platforms.CmdResult{}, randomErr
			}
			file, launchErr := launchRandomGameWithRetry(file, selectFile, func(candidate database.SearchResult) error {
				return launch(launchTarget{path: candidate.Path})
			})
			if launchErr != nil {
				return platforms.CmdResult{
					MediaChanged: true,
				}, fmt.Errorf("failed to launch file '%s': %w", file.Path, launchErr)
			}
			return platforms.CmdResult{
				MediaChanged: true,
			}, nil
		} else if searchErr != nil {
			return platforms.CmdResult{}, fmt.Errorf("failed to find random media for path '%s': %w", query, searchErr)
		}

		searchResult, launchErr := launchRandomGameWithRetry(
			searchResult,
			selectGame,
			func(candidate database.SearchResult) error {
				return launch(launchTarget{
					path: candidate.Path, systemID: candidate.SystemID, mediaID: candidate.MediaID,
				})
			},
		)
		if launchErr != nil {
			return platforms.CmdResult{
				MediaChanged: true,
			}, fmt.Errorf("failed to launch file '%s': %w", searchResult.Path, launchErr)
		}
		return platforms.CmdResult{
			MediaChanged: true,
		}, nil
	}

	// perform a search similar to launch.search and pick randomly
	// looking for <system>/<query> format
	if systemID, searchQuery, ok := helpers.CutSystemPath(query); ok {
		var systemTiers [][]systemdefs.System
		if strings.EqualFold(systemID, "all") {
			allSystems, openErr := openSystems(env)
			if openErr != nil {
				return platforms.CmdResult{}, openErr
			}
			systemTiers = [][]systemdefs.System{allSystems}
		} else {
			system, lookupErr := systemdefs.LookupSystem(systemID)
			if lookupErr != nil {
				return platforms.CmdResult{}, fmt.Errorf("failed to lookup system '%s': %w", systemID, lookupErr)
			} else if system == nil {
				return platforms.CmdResult{}, fmt.Errorf("system not found: %s", systemID)
			}
			systemTiers = orderedSystemTiers([]systemdefs.System{*system})
		}

		mediaQuery := database.MediaQuery{
			PathGlob: searchQuery,
			Tags:     tagFilters,
		}
		if searchQuery == "*" {
			mediaQuery.PathGlob = ""
		}
		selectGame := func() (database.SearchResult, error) {
			return randomGameBySystemTier(ctx, gamesdb, &mediaQuery, systemTiers)
		}
		game, randomErr := selectGame()
		if randomErr != nil {
			return platforms.CmdResult{},
				fmt.Errorf("failed to get random game matching '%s': %w", searchQuery, randomErr)
		}

		game, launchErr := launchRandomGameWithRetry(game, selectGame, func(candidate database.SearchResult) error {
			return launch(launchTarget{
				path: candidate.Path, systemID: candidate.SystemID, mediaID: candidate.MediaID,
			})
		})
		if launchErr != nil {
			return platforms.CmdResult{
				MediaChanged: true,
			}, fmt.Errorf("failed to launch game '%s': %w", game.Path, launchErr)
		}
		return platforms.CmdResult{
			MediaChanged: true,
		}, nil
	}

	// assume given a list of system ids
	systems := make([]systemdefs.System, 0, len(env.Cmd.Args))
	var firstLookupErr error

	for _, id := range env.Cmd.Args {
		system, lookupErr := systemdefs.LookupSystem(id)
		if lookupErr != nil {
			log.Warn().Err(lookupErr).Msgf("error looking up system: %s", id)
			if firstLookupErr == nil {
				firstLookupErr = fmt.Errorf("failed to lookup system %q: %w", id, lookupErr)
			}
			continue
		}

		systems = append(systems, *system)
	}
	if len(systems) == 0 && firstLookupErr != nil {
		return platforms.CmdResult{}, firstLookupErr
	}

	// A card that offers several systems picks among the ones the content
	// policy leaves open. One that names only closed systems is left as it
	// is, so the launch is refused for what the card asked for.
	if len(systems) > 1 {
		if open := permittedSystems(env, systems); len(open) > 0 {
			systems = open
		}
	}

	mediaQuery := database.MediaQuery{Tags: tagFilters}
	systemTiers := orderedSystemTiers(systems)
	selectGame := func() (database.SearchResult, error) {
		return randomGameBySystemTier(ctx, gamesdb, &mediaQuery, systemTiers)
	}
	game, err := selectGame()
	if err != nil {
		return platforms.CmdResult{}, fmt.Errorf("failed to get random game: %w", err)
	}

	game, err = launchRandomGameWithRetry(game, selectGame, func(candidate database.SearchResult) error {
		return launch(launchTarget{
			path: candidate.Path, systemID: candidate.SystemID, mediaID: candidate.MediaID,
		})
	})
	if err != nil {
		return platforms.CmdResult{
			MediaChanged: true,
		}, fmt.Errorf("failed to launch random game '%s': %w", game.Path, err)
	}
	return platforms.CmdResult{
		MediaChanged: true,
	}, nil
}

func launchRandomGameWithRetry(
	game database.SearchResult,
	selectGame func() (database.SearchResult, error),
	launchGame func(database.SearchResult) error,
) (database.SearchResult, error) {
	var launchErr error
	for attempt := range randomLaunchSelectionAttempts {
		launchErr = launchGame(game)
		if launchErr == nil || !errors.Is(launchErr, helpers.ErrNoLauncher) {
			return game, launchErr
		}
		if attempt == randomLaunchSelectionAttempts-1 {
			break
		}

		var selectErr error
		game, selectErr = selectGame()
		if selectErr != nil {
			return game, fmt.Errorf("failed to select another random media entry: %w", selectErr)
		}
	}

	return game, fmt.Errorf(
		"no launchable random media found after %d selections: %w",
		randomLaunchSelectionAttempts,
		launchErr,
	)
}

// permittedSystems drops the systems the device's content policy closes, so
// a pick across every system is made from what could actually launch.
func permittedSystems(env *platforms.CmdEnv, systems []systemdefs.System) []systemdefs.System {
	if env == nil || env.SystemPermitted == nil {
		return systems
	}
	permitted := make([]systemdefs.System, 0, len(systems))
	for i := range systems {
		if env.SystemPermitted(systems[i].ID) {
			permitted = append(permitted, systems[i])
		}
	}
	return permitted
}

// openSystems returns every system a pick across "all" may draw from. An
// empty list would read as every system to the queries that take it, so a
// policy that closes them all is reported as a refusal instead.
func openSystems(env *platforms.CmdEnv) ([]systemdefs.System, error) {
	systems := permittedSystems(env, systemdefs.AllImplicitSystems())
	if len(systems) == 0 {
		return nil, fmt.Errorf("%w: no system is open", ErrLaunchNotAdmitted)
	}
	return systems, nil
}

func orderedSystemTiers(systems []systemdefs.System) [][]systemdefs.System {
	if len(systems) == 0 {
		return nil
	}

	primary := make([]systemdefs.System, 0, len(systems))
	seen := make(map[string]struct{}, len(systems)*2)
	for i := range systems {
		if _, ok := seen[systems[i].ID]; ok {
			continue
		}
		seen[systems[i].ID] = struct{}{}
		primary = append(primary, systems[i])
	}
	tiers := [][]systemdefs.System{primary}
	for i := range primary {
		for _, fallbackID := range primary[i].Fallbacks {
			if _, ok := seen[fallbackID]; ok {
				continue
			}
			fallback, err := systemdefs.GetSystem(fallbackID)
			if err != nil {
				continue
			}
			seen[fallbackID] = struct{}{}
			tiers = append(tiers, []systemdefs.System{*fallback})
		}
	}
	return tiers
}

func systemIDs(systems []systemdefs.System) []string {
	ids := make([]string, len(systems))
	for i := range systems {
		ids[i] = systems[i].ID
	}
	return ids
}

func randomGameBySystemTier(
	ctx context.Context,
	gamesDB database.MediaDBI,
	query *database.MediaQuery,
	tiers [][]systemdefs.System,
) (database.SearchResult, error) {
	for i := range tiers {
		tierQuery := *query
		tierQuery.Systems = systemIDs(tiers[i])
		result, err := gamesDB.RandomGameWithQuery(ctx, &tierQuery)
		if err == nil {
			return result, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return database.SearchResult{}, fmt.Errorf("failed to query random media tier: %w", err)
		}
	}
	return database.SearchResult{}, sql.ErrNoRows
}

func searchMediaBySystemTier(
	ctx context.Context,
	gamesDB database.MediaDBI,
	base *database.SearchFilters,
	tiers [][]systemdefs.System,
) ([]database.SearchResultWithCursor, error) {
	for i := range tiers {
		tierFilters := *base
		tierFilters.Systems = tiers[i]
		results, err := gamesDB.SearchMediaWithFilters(ctx, &tierFilters)
		if err != nil {
			return nil, fmt.Errorf("failed to search media tier: %w", err)
		}
		if len(results) > 0 {
			return results, nil
		}
	}
	return nil, nil
}

func findLauncher(pl platforms.Platform, cfg *platforms.CmdEnv, launcherID string) *platforms.Launcher {
	return findLauncherIn(cfg.Launchers.Get(pl, cfg.Cfg), helpers.GlobalLauncherCache, launcherID)
}

func findLauncherIn(
	launchers []platforms.Launcher,
	cache *helpers.LauncherCache,
	launcherID string,
) *platforms.Launcher {
	if launcherID == "" {
		return nil
	}

	var match *platforms.Launcher
	for i := range launchers {
		candidate := &launchers[i]
		if !strings.EqualFold(candidate.ID, launcherID) {
			continue
		}
		if match != nil {
			if candidate.ID != match.ID {
				log.Error().Str("launcherID", launcherID).Str("firstID", match.ID).
					Str("conflictingID", candidate.ID).Msg("ambiguous case-insensitive launcher ID")
				return nil
			}
			continue
		}
		match = candidate
	}
	if match != nil {
		return match
	}
	return cache.GetLauncherByID(launcherID)
}

// HasResolvedLaunchTarget reports commands that resolve a concrete media target
// before launching. System and platform commands do not share this path.
func HasResolvedLaunchTarget(name string) bool {
	switch name {
	case zapscript.ZapScriptCmdLaunch, zapscript.ZapScriptCmdLaunchTitle,
		zapscript.ZapScriptCmdLaunchSearch, zapscript.ZapScriptCmdLaunchRandom,
		zapscript.ZapScriptCmdLaunchLast, zapscript.ZapScriptCmdRandom:
		return true
	default:
		return false
	}
}

var errMediaLaunchSkipped = errors.New("resolved media launch skipped")

// ErrMediaLaunchSkipped, returned by AcquireMediaLaunch, calls the launch off
// as a successful no-op, the way a launch that resolves to nothing new is.
var ErrMediaLaunchSkipped = errMediaLaunchSkipped

// ErrInvalidLaunchFormat is returned for launch text that is not a path, URI,
// title or <system>/<path> value, such as a bare word or garbled token text.
var ErrInvalidLaunchFormat error = invalidLaunchFormatError{}

// invalidLaunchFormatError keeps the message clients have always shown while
// classing it as invalid arguments.
type invalidLaunchFormatError struct{}

func (invalidLaunchFormatError) Error() string { return "invalid launch format" }

func (invalidLaunchFormatError) Unwrap() error { return ErrInvalidArguments }

type launchTarget struct {
	// audioStream is an http(s) URL already probed as audio, played by
	// native audio with the probe's connection.
	audioStream *radio.Probe
	// indexed is the media row already found for path, if any.
	indexed               *indexedMedia
	path                  string
	systemID              string
	mediaID               int64
	resolveMediaByPath    bool
	guideLauncherBySystem bool
	// unclaimed is set when the system was guessed for a file no launcher
	// claims, so the launcher choice need not ask that again.
	unclaimed bool
}

// chooseMediaLauncher names the launcher for target in env's launcher
// argument, in the order a launch applies: the media's own override, the
// system default, then the global preference. The argument is left empty when
// none of them applies and the path decides. It may fill in target's system.
func chooseMediaLauncher(pl platforms.Platform, env *platforms.CmdEnv, target *launchTarget, rommMediaID int64) {
	overridden := false
	if target.mediaID != 0 && target.systemID != "" {
		_, overridden = mediaLauncherOverride(pl, env, target.mediaID, target.systemID, true)
	} else if target.resolveMediaByPath {
		_, overridden = mediaLauncherOverrideForPath(pl, env, target.path, true, target.indexed)
	}
	if !overridden && rommMediaID != 0 && target.systemID != "" {
		_, overridden = mediaLauncherOverride(pl, env, rommMediaID, target.systemID, true)
	}
	if target.systemID != "" {
		applySystemDefaultLauncher(pl, env, target.systemID)
	} else if !applySystemDefaultLauncherForPath(pl, env, target.path) {
		if systemID, guessed := guessUnclaimedFileSystem(pl, env, target.path); guessed {
			target.systemID = systemID
			target.guideLauncherBySystem = true
			target.unclaimed = true
			applySystemDefaultLauncher(pl, env, systemID)
		}
	}
	if !overridden {
		dropLauncherForOtherScheme(pl, env, target.path)
		dropLauncherForOtherFileType(pl, env, target.path)
	}
}

// namedLauncher returns the launcher launcherID names, able to start path.
func namedLauncher(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	launcherID string,
	path string,
) (platforms.Launcher, error) {
	launcher := findLauncher(pl, env, launcherID)
	if launcher == nil {
		return platforms.Launcher{}, fmt.Errorf("launcher not found: %s", launcherID)
	}
	// Naming a scan-only launcher is asking for the media it
	// contributes, so honour it with the launcher that can start it
	// rather than refusing a launcher the user configured themselves.
	resolved, err := helpers.ResolveLaunchableLauncher(launcher, path)
	if err != nil {
		return platforms.Launcher{}, fmt.Errorf("resolving launcher %s: %w", launcherID, err)
	}
	return resolved, nil
}

// PreviewLauncher returns the launcher a launch of an indexed media row would
// use now, without starting anything. It reports false when the launch would
// find none, or when that is only known once the media is downloaded.
func PreviewLauncher(
	ctx context.Context,
	pl platforms.Platform,
	cfg *config.Instance,
	db *database.Database,
	systemID, path string,
	mediaDBID int64,
) (platforms.Launcher, bool) {
	if romm.IsRomPath(path) {
		return platforms.Launcher{}, false
	}
	env := platforms.CmdEnv{
		Cfg:        cfg,
		Database:   db,
		ServiceCtx: ctx,
		Launchers:  &platforms.LauncherSnapshot{},
		Preview:    true,
	}
	if !launchables.IsURI(path) {
		target := launchTarget{path: path, systemID: systemID, mediaID: mediaDBID}
		chooseMediaLauncher(pl, &env, &target, 0)
	}
	// As in a launch, the choice is made for the indexed path and the launcher
	// is then found for the file it starts, such as the game inside a ZIP.
	if normalizer, ok := pl.(platforms.LaunchPathNormalizer); ok {
		path = normalizer.NormalizeLaunchPath(path)
	}
	if launcherID := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher); launcherID != "" {
		launcher, err := namedLauncher(pl, &env, launcherID, path)
		return launcher, err == nil
	}
	launcher, err := helpers.FindLauncher(cfg, pl, path)
	return launcher, err == nil
}

// selectionLog is the event a launcher choice is logged with.
func selectionLog(env *platforms.CmdEnv) *zerolog.Event {
	if env.Preview {
		return log.Debug()
	}
	return log.Info()
}

func getLaunchClosure(
	pl platforms.Platform,
	env *platforms.CmdEnv,
	explicitLauncher bool,
) func(launchTarget) error {
	return func(target launchTarget) (launchErr error) {
		// A launcher chosen for this target, such as its system's default,
		// must not carry into the next pick when a random launch retries
		// after finding no launcher.
		advArgs := env.Cmd.AdvArgs
		defer func() {
			if errors.Is(launchErr, helpers.ErrNoLauncher) {
				env.Cmd.AdvArgs = advArgs
			}
		}()
		explicit := explicitLauncher
		// rommMediaID is the RomM row the game was launched from. The
		// installed file does not take its identity, but a launcher override
		// set on it still applies when the file has none of its own.
		var rommMediaID int64
		if romm.IsRomPath(target.path) {
			// A RomM game is fetched into its system's game folder and
			// launched from there like any local file, with the launcher
			// chosen for its system rather than the RomM placeholder.
			installCtx, stopInstall := installContext(env)
			localPath, systemID, err := romm.Install(installCtx, env.Cfg, pl, env.UI, target.path)
			// Asking RomM about the game is part of the install, so a stop
			// while it answers is a cancelled download like one during the
			// transfer.
			if err != nil && installCtx.Err() != nil && errors.Is(err, context.Canceled) &&
				!errors.Is(err, installer.ErrCancelled) {
				err = fmt.Errorf("%w: %w", installer.ErrCancelled, err)
			}
			stopInstall()
			if err != nil {
				return fmt.Errorf("failed to install romm game: %w", err)
			}
			rommMediaID = target.mediaID
			target.path = localPath
			target.systemID = systemID
			target.mediaID = 0
			target.indexed = nil
			target.resolveMediaByPath = true
			target.guideLauncherBySystem = true
			if !explicit || strings.EqualFold(env.Cmd.AdvArgs.Get(zapscript.KeyLauncher), romm.LauncherID) {
				env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, "")
				explicit = false
			}
		}
		if isPlaylistFileTarget(pl, env, &target) {
			return &playlistFileLaunchError{path: target.path}
		}
		backgroundSlot := false
		if slot, slotErr := commandSlot(env); slotErr == nil && slot == mediaslot.Background {
			backgroundSlot = true
		}
		switch {
		case explicit:
		case target.audioStream != nil:
			env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, platforms.NativeAudioLauncherID)
		case backgroundSlot:
			// The background slot only plays native audio, so a system
			// default, a preference or a launcher found for the path, such as
			// an Audio core that only runs in the primary slot, would only
			// fail the launch.
			useNativeAudioForBackground(pl, env, target.path)
		case launchables.IsURI(target.path):
			// Only the launchable's own launcher can start a zaparoo:// URI,
			// so a launcher chosen for the system's files (a default, the
			// global preference, or one launch.title applied before it knew
			// the path) would only fail it.
			env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, "")
		default:
			chooseMediaLauncher(pl, env, &target, rommMediaID)
		}

		// Per-media overrides belong to the requested/indexed path. Normalize
		// only afterward so a ZIP's override is not looked up on its child file.
		// The allow list is a user-facing policy written against the requested
		// path, so it keeps that form: normalizing first would test a MiSTer
		// ZIP as game.zip/game.sfc here and as game.zip everywhere else.
		allowListPath := target.path
		if env.SkipMediaLaunch != nil {
			if normalizer, ok := pl.(platforms.LaunchPathNormalizer); ok {
				target.path = normalizer.NormalizeLaunchPath(target.path)
			}
		}

		launcherID := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher)
		action := env.Cmd.AdvArgs.Get(zapscript.KeyAction)
		setName := env.Cmd.AdvArgs.Get(zapscript.KeySetName)
		setNameSameDir := env.Cmd.AdvArgs.Get(zapscript.KeySetNameSameDir)
		normalizedSlot, err := commandSlot(env)
		if err != nil {
			return err
		}

		var opts *platforms.LaunchOptions
		if action != "" || setName != "" || setNameSameDir != "" || normalizedSlot != mediaslot.Primary ||
			target.audioStream != nil {
			opts = &platforms.LaunchOptions{
				Action:         action,
				SetName:        setName,
				SetNameSameDir: setNameSameDir,
				Slot:           normalizedSlot,
				AudioStream:    target.audioStream,
			}
		}

		var launcher *platforms.Launcher
		if launcherID != "" {
			named, namedErr := namedLauncher(pl, env, launcherID, target.path)
			if namedErr != nil {
				return namedErr
			}
			launcher = &named
			log.Info().Msgf("launching with launcher: %s", launcher.ID)
		} else if target.guideLauncherBySystem {
			inferred, found := inferLauncherForSystemPath(pl, env, target.path, target.systemID)
			if !found && (target.unclaimed || !pathClaimed(pl, env, target.path)) {
				inferred, found = unclaimedFileSystemLauncher(pl, env, target.path, target.systemID)
			}
			if found {
				launcher = &inferred
				log.Info().
					Str("system", target.systemID).
					Str("launcher", inferred.ID).
					Msg("selected launcher from system argument")
			}
		}
		if launcher == nil && env.SkipMediaLaunch != nil && env.SkipMediaLaunch(platforms.ResolvedLaunch{
			Path: target.path, SystemID: target.systemID, Options: opts,
		}) {
			// Reuse the platform's normal launcher selection before comparing
			// identity and defaults (notably a configured "details" action).
			if selected, selectErr := helpers.FindLauncher(env.Cfg, pl, target.path); selectErr == nil {
				launcher = &selected
			}
		}
		if launcher != nil && env.SkipMediaLaunch != nil {
			if resolvedAction := platforms.ResolveAction(opts, env.Cfg, launcher); resolvedAction != "" {
				if opts == nil {
					opts = &platforms.LaunchOptions{}
				}
				opts.Action = resolvedAction
			}
		}
		if launcher != nil && launcher.AllowListOnly && !env.Cfg.IsLauncherFileAllowed(allowListPath) {
			return errors.New("file not allowed: " + allowListPath)
		}

		resolved := platforms.ResolvedLaunch{
			Path: target.path, SystemID: target.systemID, Launcher: launcher, Options: opts,
		}
		if env.SkipMediaLaunch != nil && env.SkipMediaLaunch(resolved) {
			return errMediaLaunchSkipped
		}
		// The content policy is written against the path that was asked
		// for, the way the allow list is: a MiSTer ZIP is game.zip in a
		// rule and in the hidden flag, never the file inside it that the
		// launch was normalized to above.
		requested := resolved
		requested.Path = allowListPath

		// Asked before preparation, so a launch that will be refused never
		// shows a confirmation or runs a hook first.
		if env.AdmitLaunch != nil {
			if admitErr := env.AdmitLaunch(requested, false); admitErr != nil {
				return fmt.Errorf("%w: %w", ErrLaunchNotAdmitted, admitErr)
			}
		}
		if env.PrepareMediaLaunch != nil {
			proceed, prepareErr := env.PrepareMediaLaunch(resolved)
			if prepareErr != nil {
				return fmt.Errorf("prepare media launch: %w", prepareErr)
			}
			if !proceed {
				return errMediaLaunchSkipped
			}
		}
		if env.AcquireLaunch != nil {
			release, acquireErr := env.AcquireLaunch()
			if acquireErr != nil {
				return fmt.Errorf("acquire launch: %w", acquireErr)
			}
			defer release()
		}
		// Confirmation and hooks can take time or launch media themselves.
		// Judge against the current game again while holding the launch guard.
		if env.SkipMediaLaunch != nil && env.SkipMediaLaunch(resolved) {
			return errMediaLaunchSkipped
		}

		// Allowlist policy may have changed while waiting for confirmation.
		if launcher != nil && launcher.AllowListOnly && !env.Cfg.IsLauncherFileAllowed(allowListPath) {
			return errors.New("file not allowed: " + allowListPath)
		}
		// So may the content policy: a device can lock while a confirmation
		// is waiting. Asked here so the outgoing media's exit hook below
		// does not run for a launch that is going to be refused.
		if env.AdmitLaunch != nil {
			if admitErr := env.AdmitLaunch(requested, false); admitErr != nil {
				return fmt.Errorf("%w: %w", ErrLaunchNotAdmitted, admitErr)
			}
		}

		// The outgoing media's before_exit hook. Everything that can reject this
		// launch without disturbing what is running has now run, so the hook
		// cannot fire for a launch that never happens. It is still outside the
		// media launch gate below, which the hook's own ZapScript needs to take.
		if env.BeforeExit != nil && normalizedSlot == mediaslot.Primary {
			env.BeforeExit()
		}

		launchAccess := platforms.MediaLaunchAccess{Release: func() {}}
		if env.AcquireMediaLaunch != nil {
			launchAccess, err = env.AcquireMediaLaunch()
			if err != nil {
				return fmt.Errorf("acquiring media launch gate: %w", err)
			}
		}
		defer launchAccess.Release()
		// The last word, with the launch gate held: the exit hook and the
		// wait for the gate can both take time, and the device may have
		// locked or changed profile meanwhile. This is the check that uses
		// up a one-time approval.
		if env.AdmitLaunch != nil {
			if admitErr := env.AdmitLaunch(requested, true); admitErr != nil {
				return fmt.Errorf("%w: %w", ErrLaunchNotAdmitted, admitErr)
			}
		}
		if env.Source == tokens.SourcePlaylist && normalizedSlot == mediaslot.Primary {
			if opts == nil {
				opts = &platforms.LaunchOptions{}
			}
			opts.PlaylistItem = true
		}
		if launchAccess.SetActiveMedia != nil {
			if opts == nil {
				opts = &platforms.LaunchOptions{}
			}
			opts.ActiveMediaPublisher = launchAccess.SetActiveMedia
			opts.RecordMediaStop = launchAccess.RecordMediaStop
			if normalizedSlot == mediaslot.Primary {
				opts.MediaFinished = launchAccess.MediaFinished
				opts.MediaExited = launchAccess.MediaExited
			}
		}
		if env.PrepareArcadeCard != nil && normalizedSlot == mediaslot.Primary {
			if opts == nil {
				opts = &platforms.LaunchOptions{}
			}
			opts.PrepareStart = env.PrepareArcadeCard
		}
		if !env.ScanTime.IsZero() {
			log.Debug().
				Dur("sinceScan", time.Since(env.ScanTime)).
				Str("source", env.Source).
				Msg("scan to launch")
		}
		// LauncherCtx is left out: stopping the media playing before, which
		// is part of this launch, ends it.
		if stop := supersededContext(env); stop != nil {
			if opts == nil {
				opts = &platforms.LaunchOptions{}
			}
			opts.Context = stop
		}
		if err := WaitForLaunchReady(pl, env); err != nil {
			return err
		}
		return pl.LaunchMedia(env.Cfg, target.path, launcher, env.Database, opts)
	}
}

// useNativeAudioForBackground picks the native audio launcher for a
// background slot launch of a file it can play.
func useNativeAudioForBackground(pl platforms.Platform, env *platforms.CmdEnv, path string) {
	native := findLauncher(pl, env, platforms.NativeAudioLauncherID)
	if native == nil {
		return
	}
	lower := strings.ToLower(path)
	for _, ext := range native.Extensions {
		if strings.HasSuffix(lower, strings.ToLower(ext)) {
			env.Cmd.AdvArgs = env.Cmd.AdvArgs.With(zapscript.KeyLauncher, native.ID)
			return
		}
	}
}

func isValidRemoteFileURL(s string) (func(installer.DownloaderArgs) error, bool) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, false
	}

	if u.Scheme == "" || u.Host == "" {
		return nil, false
	}

	if strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https") {
		return installer.DownloadHTTPFile, true
	} else if strings.EqualFold(u.Scheme, "smb") {
		return installer.DownloadSMBFile, true
	}

	return nil, false
}

//nolint:gocritic // single-use parameter in command handler
func cmdLaunch(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	return cmdLaunchWithFS(afero.NewOsFs(), pl, env)
}

//nolint:gocritic // single-use parameter in command handler
func cmdLaunchWithFS(fs afero.Fs, pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	if len(env.Cmd.Args) == 0 {
		return platforms.CmdResult{}, ErrArgCount
	}

	path := env.Cmd.Args[0]
	if path == "" {
		return platforms.CmdResult{}, ErrRequiredArgs
	}

	var args zapscript.LaunchArgs
	if err := ParseAdvArgs(pl, &env, &args); err != nil {
		return platforms.CmdResult{}, err
	}
	explicitLauncher := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher) != ""

	if dler, ok := isValidRemoteFileURL(path); ok && args.System != "" {
		if env.AdmitMediaInstall != nil {
			if admitErr := env.AdmitMediaInstall(); admitErr != nil {
				return platforms.CmdResult{}, fmt.Errorf("%w: %w", ErrLaunchNotAdmitted, admitErr)
			}
		}
		installCtx, stopInstall := installContext(&env)
		installPath, err := installer.InstallRemoteFile(
			installCtx,
			env.Cfg, pl, env.UI,
			path,
			args.System,
			args.PreNotice,
			args.Name,
			dler,
		)
		stopInstall()
		if err != nil {
			return platforms.CmdResult{}, fmt.Errorf("failed to install remote file: %w", err)
		}
		path = installPath
	}

	// The lookups below try the same paths more than once, so they share
	// what they find for the rest of this command.
	fs = newLaunchLookupFs(fs)

	requestedSystemID := ""
	if args.System != "" {
		system, lookupErr := systemdefs.LookupSystem(args.System)
		if lookupErr != nil {
			log.Warn().Err(lookupErr).Str("system", args.System).
				Msg("system arg provided but lookup failed - falling back to auto-detection")
		} else {
			requestedSystemID = system.ID
		}
	}

	launch := getLaunchClosure(pl, &env, explicitLauncher)
	requestedPathTarget := func(resolvedPath string, indexed *indexedMedia) launchTarget {
		return launchTarget{
			path:                  resolvedPath,
			indexed:               indexed,
			systemID:              requestedSystemID,
			resolveMediaByPath:    true,
			guideLauncherBySystem: requestedSystemID != "",
		}
	}

	// An absolute path must exist before anything is launched: a launcher
	// handed a missing file stops what is running, loads its core, and
	// reports success with nothing playing. findFile checks a path inside a
	// zip or virtual list by the archive itself, and resolves case the way a
	// relative lookup does.
	if filepath.IsAbs(path) {
		found, findErr := findFile(fs, pl, env.Cfg, env.Launchers, path, env.PathRoot)
		if findErr != nil {
			return platforms.CmdResult{}, findErr
		}
		found, indexed := indexedPathMedia(pl, &env, requestedSystemID, found)
		log.Debug().Msgf("launching absolute path: %s", found)
		return platforms.CmdResult{
			MediaChanged: true,
		}, launch(requestedPathTarget(found, indexed))
	}

	// A plain http(s) URL is asked what it serves: an audio stream plays
	// through native audio, anything else launches as it always has.
	if !explicitLauncher && audio.IsStreamURL(path) {
		if probe := probeAudioStream(env.LauncherCtx, path); probe != nil {
			log.Info().Str("url", path).Msg("launching audio stream")
			err := launch(launchTarget{path: path, systemID: systemdefs.SystemAudio, audioStream: probe})
			// A launch that did not take the connection, or failed, leaves it open.
			probe.Close()
			return platforms.CmdResult{MediaChanged: true}, err
		}
	}

	// match for uri style launch syntax
	if helpers.ReURI.MatchString(path) {
		path = indexedVirtualPath(&env, path)
		log.Debug().Msgf("launching uri: %s", path)
		return platforms.CmdResult{
			MediaChanged: true,
		}, launch(requestedPathTarget(path, nil))
	}

	// for relative paths, perform a basic check if the file exists in a games folder
	// this always takes precedence over the system/path format (but is not totally cross platform)
	var findErr error
	var p string
	if p, findErr = findFile(fs, pl, env.Cfg, env.Launchers, path, env.PathRoot); findErr == nil {
		spelled, indexed := indexedPathMedia(pl, &env, requestedSystemID, p)
		log.Debug().Msgf("launching found relative path: %s", spelled)
		return platforms.CmdResult{
			MediaChanged: true,
		}, launch(requestedPathTarget(spelled, indexed))
	}
	log.Debug().Err(findErr).Msgf("error finding file: %s", path)

	// A file that exists under the named system's launcher folders is the
	// <system>/<path> format, whatever its name looks like. Checked before the
	// title format so a path with no extension, or one inside a zip, is not
	// mistaken for a title. A directory is left to the title check, where a
	// game's own folder name has always resolved.
	if systemPart, lookupPath, ok := helpers.CutSystemPath(path); ok && lookupPath != "" {
		if system, lookupErr := systemdefs.LookupSystem(systemPart); lookupErr == nil {
			fp, foundSystemID, found := findSystemFile(fs, pl, &env, system, lookupPath)
			if found && !isDirectory(fs, fp) {
				spelled, indexed := indexedPathMedia(pl, &env, foundSystemID, fp)
				log.Debug().Msgf("launching found system path: %s", spelled)
				return platforms.CmdResult{
					MediaChanged: true,
				}, launch(launchTarget{
					path: spelled, systemID: foundSystemID, resolveMediaByPath: true, indexed: indexed,
				})
			}
		}
	}

	// check for title launch format: SystemID/Game Name
	if MightBeTitle(path) {
		log.Debug().Msgf("detected possible title format, forwarding to cmdTitle: %s", path)
		return cmdTitle(pl, env)
	}

	// attempt to parse the <system>/<path> format
	systemID, lookupPath, ok := helpers.CutSystemPath(path)
	if !ok {
		return platforms.CmdResult{}, fmt.Errorf("%w: %s", ErrInvalidLaunchFormat, path)
	}

	system, err := systemdefs.LookupSystem(systemID)
	if err != nil {
		return platforms.CmdResult{}, fmt.Errorf("failed to lookup system '%s': %w", systemID, err)
	}

	log.Info().Msgf("launching system: %s, path: %s", systemID, lookupPath)

	if fp, foundSystemID, found := findSystemFile(fs, pl, &env, system, lookupPath); found && !isDirectory(fs, fp) {
		spelled, indexed := indexedPathMedia(pl, &env, foundSystemID, fp)
		log.Debug().Msgf("launching found system path: %s", spelled)
		return platforms.CmdResult{
			MediaChanged: true,
		}, launch(launchTarget{path: spelled, systemID: foundSystemID, resolveMediaByPath: true, indexed: indexed})
	}

	gamesdb := env.Database.MediaDB

	// search if the path contains no / or file extensions
	if !strings.Contains(lookupPath, "/") && filepath.Ext(lookupPath) == "" {
		if strings.Contains(lookupPath, "*") {
			return cmdSearch(pl, env)
		}
		log.Info().Msgf("searching in %s: %s", system.ID, lookupPath)
		// treat as a direct title launch
		ctx, cancel := mediaDBLookupContext(&env)
		defer cancel()
		res, err := gamesdb.SearchMediaPathExact(
			ctx,
			[]systemdefs.System{*system},
			lookupPath,
		)

		if err != nil {
			return platforms.CmdResult{}, fmt.Errorf("failed to search for exact path '%s': %w", lookupPath, err)
		} else if len(res) == 0 {
			return platforms.CmdResult{}, fmt.Errorf("no results found for: %s: %w", lookupPath, titles.ErrNoMatch)
		}

		log.Info().Msgf("found result: %s", res[0].Path)

		game := res[0]
		return platforms.CmdResult{
			MediaChanged: true,
		}, launch(launchTarget{path: game.Path, systemID: game.SystemID, mediaID: game.MediaID})
	}

	return platforms.CmdResult{}, fmt.Errorf("%w: %s", ErrFileNotFound, path)
}

// findSystemFile looks for lookupPath under the folders of every launcher for
// system and its fallback systems, returning the first file found and the
// system whose launcher folder holds it. A folder shared with a fallback
// system belongs to system.
func findSystemFile(
	fs afero.Fs,
	pl platforms.Platform,
	env *platforms.CmdEnv,
	system *systemdefs.System,
	lookupPath string,
) (path, systemID string, found bool) {
	var launchers []platforms.Launcher
	allLaunchers := env.Launchers.Get(pl, env.Cfg)
	for i := range allLaunchers {
		if allLaunchers[i].SystemID == system.ID {
			launchers = append(launchers, allLaunchers[i])
		}
	}

	// Also collect launchers from fallback systems
	for _, fallbackID := range system.Fallbacks {
		for i := range allLaunchers {
			if allLaunchers[i].SystemID == fallbackID {
				launchers = append(launchers, allLaunchers[i])
			}
		}
	}

	var folders, folderSystemIDs []string
	for i := range launchers {
		for _, folder := range launchers[i].Folders {
			if !helpers.Contains(folders, folder) {
				folders = append(folders, folder)
				folderSystemIDs = append(folderSystemIDs, launchers[i].SystemID)
			}
		}
	}

	for i, f := range folders {
		systemPath := filepath.Join(f, lookupPath)
		// The format names a file below the launcher folder. A path that
		// climbs out of it with ".." is some other file.
		if !helpers.PathHasPrefix(systemPath, f) {
			log.Debug().Msgf("system path leaves its launcher folder: %s", systemPath)
			continue
		}
		log.Debug().Msgf("checking system path: %s", systemPath)
		fp, findErr := findFile(fs, pl, env.Cfg, env.Launchers, systemPath, env.PathRoot)
		if findErr == nil {
			return fp, folderSystemIDs[i], true
		}
		log.Debug().Err(findErr).Msgf("error finding system file: %s", lookupPath)
	}
	return "", "", false
}

// isDirectory reports whether path is an existing directory. A path that
// cannot be read, such as one inside a zip, is not one.
func isDirectory(fs afero.Fs, path string) bool {
	info, err := fs.Stat(path)
	return err == nil && info.IsDir()
}

//nolint:gocritic // single-use parameter in command handler
func cmdSearch(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	if len(env.Cmd.Args) == 0 {
		return platforms.CmdResult{}, ErrArgCount
	}

	query := env.Cmd.Args[0]

	if query == "" {
		return platforms.CmdResult{}, ErrRequiredArgs
	}

	var args zapscript.LaunchSearchArgs
	if err := ParseAdvArgs(pl, &env, &args); err != nil {
		return platforms.CmdResult{}, fmt.Errorf("invalid advanced arguments: %w", err)
	}

	explicitLauncher := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher) != ""
	launch := getLaunchClosure(pl, &env, explicitLauncher)
	tagFilters := args.Tags

	query = strings.ToLower(query)
	query = strings.TrimSpace(query)

	gamesdb := env.Database.MediaDB
	// Hidden media stays out of a search the way it does in the app's,
	// unless the search asks for a user tag such as user:hidden.
	excludeHidden := !filters.IncludesHidden(tagFilters, false)

	systemID, searchQuery, hasSystem := helpers.CutSystemPath(query)
	if !hasSystem {
		// search all systems
		allSystems, openErr := openSystems(&env)
		if openErr != nil {
			return platforms.CmdResult{}, openErr
		}
		searchFilters := database.SearchFilters{
			Systems:       allSystems,
			Query:         query,
			Tags:          tagFilters,
			Limit:         1,
			ExcludeHidden: excludeHidden,
		}
		ctx, cancel := mediaDBLookupContext(&env)
		defer cancel()
		res, searchErr := gamesdb.SearchMediaWithFilters(ctx, &searchFilters)
		if searchErr != nil {
			return platforms.CmdResult{}, fmt.Errorf("failed to search all systems for '%s': %w", query, searchErr)
		}

		if len(res) == 0 {
			return platforms.CmdResult{}, fmt.Errorf("no results found for: %s: %w", query, titles.ErrNoMatch)
		}

		target := launchTarget{path: res[0].Path, systemID: res[0].SystemID, mediaID: res[0].MediaID}
		return platforms.CmdResult{MediaChanged: true}, launch(target)
	}

	if searchQuery == "" {
		return platforms.CmdResult{}, errors.New("no query specified")
	}

	var systemTiers [][]systemdefs.System

	if strings.EqualFold(systemID, "all") {
		allSystems, openErr := openSystems(&env)
		if openErr != nil {
			return platforms.CmdResult{}, openErr
		}
		systemTiers = [][]systemdefs.System{allSystems}
	} else {
		system, lookupErr := systemdefs.LookupSystem(systemID)
		if lookupErr != nil {
			return platforms.CmdResult{}, fmt.Errorf("failed to lookup system '%s': %w", systemID, lookupErr)
		}
		if system == nil {
			return platforms.CmdResult{}, fmt.Errorf("system not found: %s", systemID)
		}

		systemTiers = orderedSystemTiers([]systemdefs.System{*system})
	}

	searchFilters := database.SearchFilters{
		Query:         searchQuery,
		Tags:          tagFilters,
		Limit:         1,
		ExcludeHidden: excludeHidden,
	}
	ctx, cancel := mediaDBLookupContext(&env)
	defer cancel()
	res, searchErr := searchMediaBySystemTier(ctx, gamesdb, &searchFilters, systemTiers)
	if searchErr != nil {
		return platforms.CmdResult{}, fmt.Errorf("failed to search systems for '%s': %w", searchQuery, searchErr)
	}

	if len(res) == 0 {
		return platforms.CmdResult{}, fmt.Errorf("no results found for: %s: %w", searchQuery, titles.ErrNoMatch)
	}

	target := launchTarget{path: res[0].Path, systemID: res[0].SystemID, mediaID: res[0].MediaID}
	return platforms.CmdResult{MediaChanged: true}, launch(target)
}

// getUniqueRecentMedia returns the Nth most recently played unique game from
// media history, deduplicated by MediaPath (1-indexed: offset=1 is most recent).
func getUniqueRecentMedia(
	userDB database.UserDBI, offset int,
) (database.MediaHistoryEntry, error) {
	fetchLimit := min(offset*10, 100)
	entries, err := userDB.GetMediaHistory(nil, 0, fetchLimit)
	if err != nil {
		return database.MediaHistoryEntry{}, fmt.Errorf("failed to query media history: %w", err)
	}

	seen := make(map[string]bool)
	var unique []database.MediaHistoryEntry
	for i := range entries {
		if seen[entries[i].MediaPath] {
			continue
		}
		seen[entries[i].MediaPath] = true
		unique = append(unique, entries[i])
		if len(unique) >= offset {
			break
		}
	}

	if len(unique) < offset {
		return database.MediaHistoryEntry{}, fmt.Errorf(
			"%w: need %d unique games but only found %d",
			ErrNoHistory, offset, len(unique),
		)
	}

	return unique[offset-1], nil
}

//nolint:gocritic // single-use parameter in command handler
func cmdLaunchLast(pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	return cmdLaunchLastWithFS(afero.NewOsFs(), pl, env)
}

//nolint:gocritic // single-use parameter in command handler
func cmdLaunchLastWithFS(fs afero.Fs, pl platforms.Platform, env platforms.CmdEnv) (platforms.CmdResult, error) {
	offset := 1
	if len(env.Cmd.Args) > 0 && env.Cmd.Args[0] != "" {
		n, err := strconv.Atoi(env.Cmd.Args[0])
		if err != nil {
			return platforms.CmdResult{}, fmt.Errorf("invalid offset: %w", err)
		}
		if n <= 0 {
			return platforms.CmdResult{}, fmt.Errorf("offset must be positive, got %d", n)
		}
		offset = n
	}

	var args zapscript.LaunchLastArgs
	if err := ParseAdvArgs(pl, &env, &args); err != nil {
		return platforms.CmdResult{}, err
	}

	entry, err := getUniqueRecentMedia(env.Database.UserDB, offset)
	if err != nil {
		return platforms.CmdResult{}, err
	}

	path, err := findFile(fs, pl, env.Cfg, env.Launchers, entry.MediaPath, env.PathRoot)
	if err != nil {
		return platforms.CmdResult{}, err
	}

	mediaID := mediaIDForHistoryEntry(&env, &entry)
	explicitLauncher := env.Cmd.AdvArgs.Get(zapscript.KeyLauncher) != ""
	launch := getLaunchClosure(pl, &env, explicitLauncher)

	log.Info().
		Str("media", entry.MediaName).
		Str("system", entry.SystemID).
		Int("offset", offset).
		Msgf("launching last played game")

	if err := launch(launchTarget{path: path, systemID: entry.SystemID, mediaID: mediaID}); err != nil {
		return platforms.CmdResult{
			MediaChanged: true,
		}, fmt.Errorf("failed to launch last played game '%s': %w", entry.MediaPath, err)
	}

	return platforms.CmdResult{
		MediaChanged: true,
	}, nil
}

func mediaIDForHistoryEntry(env *platforms.CmdEnv, entry *database.MediaHistoryEntry) int64 {
	if env.Database == nil || env.Database.MediaDB == nil {
		return 0
	}
	ctx, cancel := mediaDBLookupContext(env)
	defer cancel()
	system, err := env.Database.MediaDB.FindSystemBySystemID(entry.SystemID)
	if err != nil {
		log.Debug().Err(err).Str("system", entry.SystemID).Msg("failed to resolve history system for launcher override")
		return 0
	}
	media, err := env.Database.MediaDB.FindMediaBySystemAndPath(ctx, system.DBID, entry.MediaPath)
	if err != nil {
		log.Debug().Err(err).Str("path", entry.MediaPath).Msg("failed to resolve history media for launcher override")
		return 0
	}
	if media == nil {
		return 0
	}
	return media.DBID
}
