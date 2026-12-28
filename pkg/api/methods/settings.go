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

package methods

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/permissions"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/arcadedb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/hasheous"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/launchbox"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/libretrothumbs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/retroachievements"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/screenscraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/steamgriddb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/vps"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/rs/zerolog/log"
)

func HandleSettings(env requests.RequestEnv) (any, error) { //nolint:gocritic // single-use parameter in API handler
	log.Info().Msg("received settings request")

	connectCfg := env.Config.Readers().Connect
	readersConnect := make([]models.ReaderConnection, 0, len(connectCfg))
	for _, rc := range connectCfg {
		readersConnect = append(readersConnect, models.ReaderConnection{
			Enabled:  rc.Enabled,
			Driver:   rc.Driver,
			Path:     rc.Path,
			IDSource: rc.IDSource,
			ScanMode: rc.ScanMode,
			Features: knownReaderFeatures(rc.Features),
			Name:     readerConnectionName(rc.Name),

			ReceiverGain: readerConnectionGain(rc.ReceiverGain),
		})
	}

	defaultsCfg := env.Config.SystemDefaults()
	systemDefaults := make([]models.SystemDefault, 0, len(defaultsCfg))
	for _, sd := range defaultsCfg {
		systemDefaults = append(systemDefaults, models.SystemDefault{
			System:        sd.System,
			Launcher:      sd.Launcher,
			BeforeExit:    sd.BeforeExit,
			PauseOnLaunch: sd.PauseOnLaunch,
		})
	}

	resp := models.SettingsResponse{
		UpdateChannel:             env.Config.UpdateChannel(),
		UpdateCheck:               env.Config.UpdateCheck(),
		UpdateInstall:             env.Config.UpdateInstall(),
		RunZapScript:              env.State.RunZapScriptSetting(),
		DebugLogging:              env.Config.DebugLogging(),
		AudioScanFeedback:         env.Config.AudioFeedback(),
		AudioVolume:               env.Config.AudioVolume(),
		AudioMusicVolume:          env.Config.AudioMusicVolume(),
		AudioMusicAutoplay:        env.Config.AudioMusicAutoplay(),
		AudioMidiSoundFont:        env.Config.MidiSoundFont(),
		AudioNormalize:            env.Config.AudioNormalize(),
		AudioMusicPauseOnLaunch:   env.Config.AudioPauseOnLaunch(),
		ReadersAutoDetect:         env.Config.Readers().AutoDetect,
		ReadersScanMode:           env.Config.ReadersScan().Mode,
		ReadersScanExitDelay:      env.Config.ReadersScan().ExitDelay,
		ReadersScanIgnoreSystem:   make([]string, 0),
		ReadersConnect:            readersConnect,
		SystemDefaults:            systemDefaults,
		LauncherPreference:        make([]string, 0),
		ErrorReporting:            env.Config.ErrorReporting(),
		Encryption:                env.Config.EncryptionEnabled(),
		BLEEnabled:                env.Config.BLEEnabled(),
		LaunchGuardEnabled:        env.Config.LaunchGuardEnabled(),
		LaunchGuardTimeout:        env.Config.LaunchGuardTimeout(),
		LaunchGuardDelay:          env.Config.LaunchGuardDelay(),
		LaunchGuardRequireConfirm: env.Config.LaunchGuardRequireConfirm(),
		ProfilesRequireForLaunch:  env.Config.ProfilesRequireForLaunch(),
		ProfilesSwapData:          env.Config.ProfilesSwapData(),
		MediaThumbCacheMaxMB:      env.Config.ThumbCacheMaxMB(),
		RestartRequired:           env.Config.RestartRequired(),
		ScraperMedia:              env.Config.ScraperMedia(""),
		ScraperMediaKinds:         slices.Clone(config.ScraperMediaKinds),
		ScraperMaxImageSize:       env.Config.ScraperMaxImageSize(),
	}

	resp.ReadersScanIgnoreSystem = append(resp.ReadersScanIgnoreSystem, env.Config.ReadersScan().IgnoreSystem...)
	resp.LauncherPreference = append(resp.LauncherPreference, env.Config.LauncherPreference()...)
	if isLocalOrAdmin(&env) {
		backupRemoteEnabled := env.Config.BackupRemoteEnabled()
		backupRemoteSchedule := env.Config.BackupRemoteSchedule()
		backupRemoteAutoBackup := env.Config.BackupRemoteAutoBackup()
		playtimeSyncEnabled := env.Config.PlaytimeSyncEnabled()
		librarySyncEnabled := env.Config.LibrarySyncEnabled()
		remoteControlEnabled := env.Config.RemoteControlEnabled()
		onlineBaseURL := env.Config.OnlineBaseURL()
		resp.BackupRemoteEnabled = &backupRemoteEnabled
		resp.BackupRemoteSchedule = &backupRemoteSchedule
		resp.BackupRemoteAutoBackup = &backupRemoteAutoBackup
		resp.PlaytimeSyncEnabled = &playtimeSyncEnabled
		resp.LibrarySyncEnabled = &librarySyncEnabled
		resp.RemoteControlEnabled = &remoteControlEnabled
		resp.OnlineBaseURL = &onlineBaseURL
		imageDir := requestImageDir(&env)
		resp.MediaImageDir = &imageDir
		resp.AdminSettings = adminSettingsResponse(&env)
	}

	return resp, nil
}

// reloadConfigBeforeSave reads config.toml back in ahead of a mutation. A file
// that exists but cannot be loaded is left alone and the update refused:
// saving the in-memory values over it would silently discard the user's edits.
func reloadConfigBeforeSave(cfg *config.Instance, action string) error {
	err := cfg.Load()
	if err == nil {
		return nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		log.Warn().Err(err).Str("action", action).Msg("config file missing, saving in-memory values")
		return nil
	}
	if errors.Is(err, config.ErrInvalidConfigFile) {
		log.Warn().Err(err).Str("action", action).
			Msg("config file could not be loaded; refusing to overwrite it")
		return models.ClientErrf(models.ErrorCategoryExecutionFailed, "error loading settings file: %w", err)
	}
	log.Error().Err(err).Str("action", action).
		Msg("config file could not be loaded; refusing to overwrite it")
	return errors.New("error loading settings file")
}

//nolint:gocritic // single-use parameter in API handler
func HandleSettingsReload(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received settings reload request")

	err := env.Config.Load()
	if errors.Is(err, config.ErrInvalidConfigFile) {
		log.Warn().Err(err).Msg("error loading settings")
		return nil, models.ClientErrf(models.ErrorCategoryExecutionFailed, "error loading settings: %w", err)
	}
	if err != nil {
		log.Error().Err(err).Msg("error loading settings")
		return nil, errors.New("error loading settings")
	}

	ReloadMediaThumbCache(env.Config)

	mapDir := filepath.Join(helpers.DataDir(env.Platform), config.MappingsDir)
	err = env.Config.LoadMappings(mapDir)
	if err != nil {
		log.Error().Err(err).Msg("error loading mappings")
		return nil, errors.New("error loading mappings")
	}

	if env.Player != nil {
		env.Player.ClearFileCache()
		env.Player.SetVolume(float64(env.Config.AudioVolume()) / 100.0)
	}
	applyMusicVolume(&env)

	return NoContent{}, nil
}

// applyMusicVolume sets the configured music volume on whatever native audio
// is playing in either slot, so a change is heard at once.
func applyMusicVolume(env *requests.RequestEnv) {
	if env.PlaybackManager == nil {
		return
	}
	gain := platforms.MusicVolumeGain(env.Config)
	for _, slot := range []string{mediaslot.Primary, mediaslot.Background} {
		if err := env.PlaybackManager.SetVolume(slot, gain); err != nil {
			log.Warn().Err(err).Str("slot", slot).Msg("failed to apply music volume")
		}
	}
}

// HandleSettingsZapScriptHold disables ZapScript for as long as the calling
// WebSocket connection stays open, so a client that is killed rather than
// exited cannot leave launches disabled.
//
//nolint:gocritic // single-use parameter in API handler
func HandleSettingsZapScriptHold(env requests.RequestEnv) (any, error) {
	if !env.IsLocal {
		if err := requireCapability(&env, permissions.CapSettingsWrite); err != nil {
			return nil, err
		}
	}
	if env.ZapScriptHold == nil {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
			"holding ZapScript disabled requires a WebSocket connection")
	}
	if env.ZapScriptHold() {
		log.Debug().Msg("ZapScript disabled for the lifetime of the connection")
	}
	return NoContent{}, nil
}

//nolint:gocritic // single-use parameter in API handler
func HandleSettingsUpdate(env requests.RequestEnv) (any, error) {
	log.Debug().Msg("received settings update request")

	var params models.UpdateSettingsParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}
	// Encryption policy can only be changed from the device itself. Remote
	// settings changes otherwise require an admin client.
	if params.Encryption != nil && !env.IsLocal {
		return nil, models.ClientErrf(models.ErrorCategoryForbidden, "encryption setting: %w", ErrLocalhostOnly)
	}
	// Local profile PIN prompts are enforced by the UI before sensitive
	// settings requests.
	if !env.IsLocal {
		if err := requireCapability(&env, permissions.CapSettingsWrite); err != nil {
			return nil, err
		}
	}

	if params.BackupRemoteEnabled != nil || params.BackupRemoteSchedule != nil ||
		params.BackupRemoteAutoBackup != nil || params.PlaytimeSyncEnabled != nil || params.LibrarySyncEnabled != nil ||
		params.RemoteControlEnabled != nil {
		if !isLocalOrAdmin(&env) {
			return nil, models.ClientErrf(models.ErrorCategoryForbidden,
				"online settings require a local or admin client")
		}
	}
	// The image folder decides where Core writes downloads and which folder's
	// thumbs/ it empties, so it is held to the same bar.
	if params.MediaImageDir != nil && !isLocalOrAdmin(&env) {
		return nil, models.ClientErrf(models.ErrorCategoryForbidden,
			"the image folder can only be changed by a local or admin client")
	}
	adminSet := params.Set()
	if adminSet && !isLocalOrAdmin(&env) {
		return nil, models.ClientErrf(models.ErrorCategoryForbidden,
			"these settings require a local or admin client: %w", ErrForbidden)
	}
	if err := validateScraperMediaParams(&params); err != nil {
		return nil, err
	}
	if params.MediaImageDir != nil {
		if err := validateMediaImageDir(*params.MediaImageDir, helpers.DataDir(env.Platform)); err != nil {
			return nil, err
		}
		// A run reads the folder as it downloads but records paths relative
		// to it, so a change mid-run leaves covers recorded against a folder
		// their files are not in. Sending the current value changes nothing.
		if *params.MediaImageDir != env.Config.ImageDirSetting() &&
			(scrapingStatusInstance.isRunningScraper(libretrothumbs.ScraperID) ||
				scrapingStatusInstance.isRunningScraper(screenscraper.ScraperID) ||
				scrapingStatusInstance.isRunningScraper(hasheous.ScraperID) ||
				scrapingStatusInstance.isRunningScraper(arcadedb.ScraperID) ||
				scrapingStatusInstance.isRunningScraper(launchbox.ScraperID) ||
				scrapingStatusInstance.isRunningScraper(retroachievements.ScraperID) ||
				scrapingStatusInstance.isRunningScraper(steamgriddb.ScraperID) ||
				scrapingStatusInstance.isRunningScraper(vps.ScraperID)) {
			return nil, mediaBusyError("the image folder cannot be changed while images are downloading", nil)
		}
	}

	// Released early on success, so the services a change restarts can read
	// the config without waiting on this request.
	releaseConfig := sync.OnceFunc(env.Config.AcquireUpdateLock())
	defer releaseConfig()

	// Pre-flight validation of inputs that depend on runtime state. Run before
	// any mutations are applied so a validation failure here does not leave
	// the in-memory config partially updated.
	var systemDefaults []config.SystemsDefault
	if params.SystemDefaults != nil {
		var err error
		systemDefaults, err = buildSystemDefaults(env.LauncherCache, *params.SystemDefaults)
		if err != nil {
			return nil, err
		}
	}

	if params.LauncherPreference != nil {
		if err := validateLauncherPreference(
			env.LauncherCache, *params.LauncherPreference, env.Config.LauncherPreference(),
		); err != nil {
			return nil, err
		}
	}

	var adminPlan *adminSettingsPlan
	if adminSet {
		var err error
		adminPlan, err = prepareAdminSettings(&env, &params.AdminSettingsParams)
		if err != nil {
			return nil, err
		}
	}

	// Reload config from disk before applying mutations so that external
	// edits (e.g. user hand-editing config.toml) are not lost on save or
	// validated against stale in-memory values.
	if err := reloadConfigBeforeSave(env.Config, "settings update"); err != nil {
		return nil, err
	}
	// The thumbnail cache follows the config however this request ends: the
	// reload above can change its values as well as the request. Reloading
	// is a no-op when neither value changed, so this is cheap.
	defer ReloadMediaThumbCache(env.Config)

	// Reader connections are built after the reload: a connection the request
	// sends without a name keeps the one the file gives it now.
	var readerConnections []config.ReadersConnect
	gainPending := false
	if params.ReadersConnect != nil {
		var err error
		readerConnections, err = buildReaderConnections(*params.ReadersConnect, env.Config.Readers().Connect)
		if err != nil {
			return nil, err
		}
	}

	// Installing updates without checking for them is not a state the device
	// can be in, so the combination is refused rather than stored and quietly
	// ignored. A client asking for both at once is fine.
	if err := checkSettingsHooks(&env, &params); err != nil {
		return nil, err
	}
	if adminSet {
		if err := checkAdminSettingsAgainstConfig(&env, &params.AdminSettingsParams, adminPlan); err != nil {
			return nil, err
		}
	}

	if params.UpdateInstall != nil && *params.UpdateInstall {
		checking := env.Config.UpdateCheck()
		if params.UpdateCheck != nil {
			checking = *params.UpdateCheck
		}
		if !checking {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
				"installing updates automatically needs automatic update checking turned on",
			)
		}
	}

	if params.RunZapScript != nil {
		log.Debug().Bool("runZapScript", *params.RunZapScript).Msg("updating setting")
		env.State.SetRunZapScript(*params.RunZapScript)
	}

	if params.UpdateChannel != nil {
		log.Debug().Str("updateChannel", *params.UpdateChannel).Msg("updating setting")
		env.Config.SetUpdateChannel(*params.UpdateChannel)
	}

	if params.UpdateCheck != nil {
		log.Debug().Bool("updateCheck", *params.UpdateCheck).Msg("updating setting")
		env.Config.SetUpdateCheck(*params.UpdateCheck)
	}

	if params.UpdateInstall != nil {
		log.Debug().Bool("updateInstall", *params.UpdateInstall).Msg("updating setting")
		env.Config.SetUpdateInstall(*params.UpdateInstall)
	}

	if params.DebugLogging != nil {
		log.Debug().Bool("debugLogging", *params.DebugLogging).Msg("updating setting")
		env.Config.SetDebugLogging(*params.DebugLogging)
	}

	if params.AudioScanFeedback != nil {
		log.Debug().Bool("audioScanFeedback", *params.AudioScanFeedback).Msg("updating setting")
		env.Config.SetAudioFeedback(*params.AudioScanFeedback)
	}

	if params.AudioVolume != nil {
		log.Debug().Int("audioVolume", *params.AudioVolume).Msg("updating setting")
		env.Config.SetAudioVolume(*params.AudioVolume)
		if env.Player != nil {
			env.Player.SetVolume(float64(*params.AudioVolume) / 100.0)
		}
	}

	if params.AudioMusicVolume != nil {
		log.Debug().Int("audioMusicVolume", *params.AudioMusicVolume).Msg("updating setting")
		env.Config.SetAudioMusicVolume(*params.AudioMusicVolume)
	}

	if params.AudioNormalize != nil {
		log.Debug().Bool("audioNormalize", *params.AudioNormalize).Msg("updating setting")
		env.Config.SetAudioNormalize(*params.AudioNormalize)
	}

	if params.AudioMusicAutoplay != nil {
		log.Debug().Bool("audioMusicAutoplay", *params.AudioMusicAutoplay).Msg("updating setting")
		env.Config.SetAudioMusicAutoplay(*params.AudioMusicAutoplay)
	}

	if params.ReadersAutoDetect != nil {
		log.Debug().Bool("readersAutoDetect", *params.ReadersAutoDetect).Msg("updating setting")
		env.Config.SetAutoDetect(*params.ReadersAutoDetect)
	}

	if params.ErrorReporting != nil {
		log.Debug().Bool("errorReporting", *params.ErrorReporting).Msg("updating setting")
		env.Config.SetErrorReporting(*params.ErrorReporting)
	}

	if params.Encryption != nil {
		log.Debug().Bool("encryption", *params.Encryption).Msg("updating setting")
		env.Config.SetEncryptionEnabled(*params.Encryption)
	}

	if params.BLEEnabled != nil {
		log.Debug().Bool("bleEnabled", *params.BLEEnabled).Msg("updating setting")
		env.Config.SetBLEEnabled(*params.BLEEnabled)
	}

	if params.BackupRemoteEnabled != nil {
		log.Debug().Bool("backupRemoteEnabled", *params.BackupRemoteEnabled).Msg("updating setting")
		env.Config.SetBackupRemoteEnabled(*params.BackupRemoteEnabled)
	}

	if params.BackupRemoteSchedule != nil {
		log.Debug().Str("backupRemoteSchedule", *params.BackupRemoteSchedule).Msg("updating setting")
		env.Config.SetBackupRemoteSchedule(*params.BackupRemoteSchedule)
	}

	if params.BackupRemoteAutoBackup != nil {
		log.Debug().Bool("backupRemoteAutoBackup", *params.BackupRemoteAutoBackup).Msg("updating setting")
		env.Config.SetBackupRemoteAutoBackup(*params.BackupRemoteAutoBackup)
	}

	if params.PlaytimeSyncEnabled != nil {
		log.Debug().Bool("playtimeSyncEnabled", *params.PlaytimeSyncEnabled).Msg("updating setting")
		env.Config.SetPlaytimeSync(*params.PlaytimeSyncEnabled)
	}

	if params.LibrarySyncEnabled != nil {
		log.Debug().Bool("librarySyncEnabled", *params.LibrarySyncEnabled).Msg("updating setting")
		env.Config.SetLibrarySync(*params.LibrarySyncEnabled)
	}

	if params.RemoteControlEnabled != nil {
		log.Debug().Bool("remoteControlEnabled", *params.RemoteControlEnabled).Msg("updating setting")
		env.Config.SetRemoteControl(*params.RemoteControlEnabled)
	}

	if params.ReadersScanMode != nil {
		log.Debug().Str("readersScanMode", *params.ReadersScanMode).Msg("updating setting")
		// empty string defaults to tap mode
		if *params.ReadersScanMode == "" {
			env.Config.SetScanMode(config.ScanModeTap)
		} else {
			env.Config.SetScanMode(*params.ReadersScanMode)
		}
	}

	if params.ReadersScanExitDelay != nil {
		log.Debug().Float32("readersScanExitDelay", *params.ReadersScanExitDelay).Msg("updating setting")
		env.Config.SetScanExitDelay(*params.ReadersScanExitDelay)
	}

	if params.ReadersScanIgnoreSystem != nil {
		log.Debug().Strs("readersScanIgnoreSystem", *params.ReadersScanIgnoreSystem).Msg("updating setting")
		env.Config.SetScanIgnoreSystem(*params.ReadersScanIgnoreSystem)
	}

	if params.LaunchGuardEnabled != nil {
		log.Debug().Bool("launchGuardEnabled", *params.LaunchGuardEnabled).Msg("updating setting")
		env.Config.SetLaunchGuard(*params.LaunchGuardEnabled)
	}

	if params.LaunchGuardTimeout != nil {
		log.Debug().Float32("launchGuardTimeout", *params.LaunchGuardTimeout).Msg("updating setting")
		env.Config.SetLaunchGuardTimeout(*params.LaunchGuardTimeout)
	}

	if params.LaunchGuardDelay != nil {
		log.Debug().Float32("launchGuardDelay", *params.LaunchGuardDelay).Msg("updating setting")
		env.Config.SetLaunchGuardDelay(*params.LaunchGuardDelay)
	}

	if params.LaunchGuardRequireConfirm != nil {
		log.Debug().Bool("launchGuardRequireConfirm", *params.LaunchGuardRequireConfirm).Msg("updating setting")
		env.Config.SetLaunchGuardRequireConfirm(*params.LaunchGuardRequireConfirm)
	}

	if params.ProfilesRequireForLaunch != nil {
		log.Debug().Bool("profilesRequireForLaunch", *params.ProfilesRequireForLaunch).Msg("updating setting")
		env.Config.SetProfilesRequireForLaunch(*params.ProfilesRequireForLaunch)
	}

	if params.ProfilesSwapData != nil {
		log.Debug().Bool("profilesSwapData", *params.ProfilesSwapData).Msg("updating setting")
		env.Config.SetProfilesSwapData(*params.ProfilesSwapData)
		// Converge mounts immediately: turning swapping off restores the
		// shared data state rather than waiting for the next switch.
		if env.Profiles != nil {
			env.Profiles.ReconcileData()
		}
	}

	if params.ReadersConnect != nil {
		log.Debug().Int("count", len(*params.ReadersConnect)).Msg("updating readers.connect")
		before := connectedReaderGains(&env)
		env.Config.SetReaderConnections(readerConnections)
		// A reader takes its gain when it is opened, and stays open.
		gainPending = !maps.Equal(before, connectedReaderGains(&env))
	}

	if params.SystemDefaults != nil {
		log.Debug().Int("count", len(*params.SystemDefaults)).Msg("updating systems.default")
		// Merged after the reload above so the entries carry the values on
		// disk for the fields no client can send.
		env.Config.SetSystemDefaults(
			carryUnmodelledSystemDefaults(env.Config.SystemDefaults(), systemDefaults),
		)
	}

	// After the system defaults, which hold where this is stored, so a
	// request carrying both ends with the value it asked for.
	if params.AudioMusicPauseOnLaunch != nil {
		log.Debug().Bool("audioMusicPauseOnLaunch", *params.AudioMusicPauseOnLaunch).Msg("updating setting")
		env.Config.SetAudioPauseOnLaunch(*params.AudioMusicPauseOnLaunch)
	}

	if params.LauncherPreference != nil {
		log.Debug().Int("count", len(*params.LauncherPreference)).Msg("updating launchers.preference")
		env.Config.SetLauncherPreference(*params.LauncherPreference)
	}

	adminChanges := &adminSettingsChanges{needs: make(map[string][]string)}
	if adminSet {
		log.Debug().Msg("updating admin settings")
		var err error
		adminChanges, err = applyAdminSettings(&env, &params.AdminSettingsParams, adminPlan)
		if err != nil {
			return nil, err
		}
	}

	// The image folder, cache cap and MIDI SoundFont take effect as soon as
	// they are set, so a failed save puts them back rather than leaving the
	// running Core on values the file does not hold.
	prevImageDir := env.Config.ImageDirSetting()
	prevThumbCacheMaxMB := env.Config.ThumbCacheMaxMBSetting()
	prevMidiSoundFont := env.Config.MidiSoundFont()
	if params.AudioMidiSoundFont != nil {
		log.Debug().Str("audioMidiSoundFont", *params.AudioMidiSoundFont).Msg("updating setting")
		env.Config.SetMidiSoundFont(*params.AudioMidiSoundFont)
	}

	if params.MediaImageDir != nil {
		log.Debug().Str("mediaImageDir", *params.MediaImageDir).Msg("updating setting")
		env.Config.SetImageDir(*params.MediaImageDir)
	}

	if params.MediaThumbCacheMaxMB != nil {
		log.Debug().Int("mediaThumbCacheMaxMb", *params.MediaThumbCacheMaxMB).Msg("updating setting")
		env.Config.SetThumbCacheMaxMB(*params.MediaThumbCacheMaxMB)
	}

	prevScraper := snapshotScraperSettings(env.Config)
	applyScraperSettings(env.Config, &params)

	err := env.Config.Save()
	if err != nil {
		env.Config.SetImageDir(prevImageDir)
		env.Config.SetThumbCacheMaxMB(prevThumbCacheMaxMB)
		env.Config.SetMidiSoundFont(prevMidiSoundFont)
		prevScraper.restore(env.Config)
		return nil, fmt.Errorf("failed to save config: %w", err)
	}
	// Music follows audioVolume until it has a volume of its own. Applied
	// only once the save succeeded, so a failed save leaves playback alone.
	if params.AudioMusicVolume != nil || params.AudioVolume != nil {
		applyMusicVolume(&env)
	}
	if params.LibrarySyncEnabled != nil {
		env.State.RequestLibrarySync()
	}
	if adminChanges.soundsChanged && env.Player != nil {
		env.Player.ClearFileCache()
	}
	if adminChanges.launchersChanged && env.LauncherCache != nil {
		if err := refreshLauncherDependencies(env.Platform); err != nil {
			log.Error().Err(err).Msg("error refreshing launcher dependencies after launcher defaults change")
		}
		env.LauncherCache.Refresh(env.Platform, env.Config)
	}
	if gainPending {
		adminChanges.need("readersConnect", models.SettingNeedsRestart)
	}
	result := settingsUpdateResult(&params, env.Config.RestartRequired(), adminChanges.needs)
	releaseConfig()
	env.Config.NotifyChanged(adminChanges.kinds...)
	return result, nil
}

// validateScraperMediaParams refuses unknown media kinds and an image size
// outside the configurable range.
func validateScraperMediaParams(params *models.UpdateSettingsParams) error {
	if params.ScraperMedia != nil {
		for _, kind := range *params.ScraperMedia {
			if !config.IsScraperMediaKind(kind) {
				return models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid media kind %q", kind)
			}
		}
	}
	if params.ScraperMaxImageSize != nil && *params.ScraperMaxImageSize != 0 &&
		*params.ScraperMaxImageSize < config.MinScraperMaxImageSize {
		return models.ClientErrf(models.ErrorCategoryInvalidParams, "scraperMaxImageSize must be 0 or %d-%d",
			config.MinScraperMaxImageSize, config.MaxScraperMaxImageSize)
	}
	return nil
}

type scraperSettings struct {
	media        []string
	maxImageSize int
}

func snapshotScraperSettings(cfg *config.Instance) scraperSettings {
	return scraperSettings{
		media:        cfg.ScraperMediaSetting(),
		maxImageSize: cfg.ScraperMaxImageSizeSetting(),
	}
}

func (s *scraperSettings) restore(cfg *config.Instance) {
	cfg.SetScraperMedia(s.media)
	cfg.SetScraperMaxImageSize(s.maxImageSize)
}

func applyScraperSettings(cfg *config.Instance, params *models.UpdateSettingsParams) {
	if params.ScraperMediaReset != nil && *params.ScraperMediaReset {
		cfg.SetScraperMedia(nil)
	} else if params.ScraperMedia != nil {
		log.Debug().Strs("scraperMedia", *params.ScraperMedia).Msg("updating setting")
		cfg.SetScraperMedia(*params.ScraperMedia)
	}
	if params.ScraperMaxImageSize != nil {
		log.Debug().Int("scraperMaxImageSize", *params.ScraperMaxImageSize).Msg("updating setting")
		cfg.SetScraperMaxImageSize(*params.ScraperMaxImageSize)
	}
}

// validateMediaImageDir refuses an image folder Core could not use: a
// filesystem root, whose thumbs folder Core would claim, a path that exists
// and is not a directory, or one Core cannot check. A folder that does not
// exist yet is fine when it can be created; Core creates it on first use.
func validateMediaImageDir(dir, dataDir string) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	resolved := config.ResolveImageDir(dir, dataDir)
	if filepath.Dir(resolved) == resolved {
		return models.ClientErrf(models.ErrorCategoryInvalidParams, "mediaImageDir cannot be a filesystem root")
	}
	info, err := os.Stat(resolved)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return validateImageDirParent(resolved, dir)
	case err != nil:
		return models.ClientErrf(models.ErrorCategoryInvalidParams, "mediaImageDir cannot be used: %s", dir)
	case !info.IsDir():
		return models.ClientErrf(models.ErrorCategoryInvalidParams, "mediaImageDir is not a folder: %s", dir)
	}
	return nil
}

// validateImageDirParent checks the nearest existing path above a folder that
// does not exist yet, which must be a folder for the image folder to be
// created. A path below a file reports not a directory on Unix but not found
// on Windows, so the ancestor is what refuses it on both. A broken link on
// the way, or no existing ancestor at all, such as a missing drive or share,
// cannot be created through.
func validateImageDirParent(resolved, dir string) error {
	for parent := filepath.Dir(resolved); ; parent = filepath.Dir(parent) {
		info, err := os.Stat(parent)
		if err == nil {
			if !info.IsDir() {
				return models.ClientErrf(models.ErrorCategoryInvalidParams, "mediaImageDir is not a folder: %s", dir)
			}
			return nil
		}
		if _, lerr := os.Lstat(parent); lerr == nil {
			return models.ClientErrf(models.ErrorCategoryInvalidParams, "mediaImageDir cannot be used: %s", dir)
		}
		if filepath.Dir(parent) == parent {
			return models.ClientErrf(models.ErrorCategoryInvalidParams, "mediaImageDir cannot be used: %s", dir)
		}
	}
}

//nolint:gocritic // single-use parameter in API handler
func HandlePlaytimeLimits(env requests.RequestEnv) (any, error) {
	log.Debug().Msg("received playtime limits request")

	enabled := env.Config.PlaytimeLimitsEnabled()
	daily := env.Config.DailyLimit()
	session := env.Config.SessionLimit()
	sessionReset := env.Config.SessionResetTimeout()
	warnings := env.Config.WarningIntervals()
	retention := env.Config.PlaytimeRetention()

	resp := models.PlaytimeLimitsResponse{
		Enabled:  enabled,
		Warnings: make([]string, 0, len(warnings)),
	}

	if daily > 0 {
		dailyStr := daily.String()
		resp.Daily = &dailyStr
	}

	if session > 0 {
		sessionStr := session.String()
		resp.Session = &sessionStr
	}

	resetStr := sessionReset.String()
	resp.SessionReset = &resetStr

	for _, w := range warnings {
		resp.Warnings = append(resp.Warnings, w.String())
	}

	if retention > 0 {
		resp.Retention = &retention
	}

	resp.Bank = env.Config.PlaytimeBankEnabled()
	if deposit := env.Config.BankDeposit(); deposit > 0 {
		depositStr := deposit.String()
		resp.BankDeposit = &depositStr
	}
	if bankMax := env.Config.BankMax(); bankMax > 0 {
		bankMaxStr := bankMax.String()
		resp.BankMax = &bankMaxStr
	}
	if launches := env.Config.LaunchLimit(); launches > 0 {
		resp.Launches = &launches
	}

	return resp, nil
}

// buildReaderConnections validates the API reader-connection payload and
// converts it to config types.
//
// A config file tolerates an unrecognised scan_mode, because one typo must not
// stop the whole file loading, and the value simply falls through to the next
// level of the override chain. An API caller is told instead: it would
// otherwise read its own bad value back from `settings` and see no sign that
// the reader was ignoring it. Accepted values are stored canonically, so any
// spelling a hand-edited config file holds survives a round trip through a
// client that echoes the field back.
func buildReaderConnections(
	in []models.ReaderConnection,
	existing []config.ReadersConnect,
) ([]config.ReadersConnect, error) {
	out := make([]config.ReadersConnect, 0, len(in))
	names := make(map[string]string, len(in))
	for _, rc := range in {
		scanMode := config.NormalizeConnectScanMode(rc.ScanMode)
		if rc.ScanMode != "" && scanMode == "" {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
				"invalid params: scanMode %q for reader %q must be %q, %q or %q",
				rc.ScanMode, rc.ConnectionLabel(),
				config.ScanModeTap, config.ScanModeHold, config.ScanModeTrack,
			)
		}
		features, err := buildReaderFeatures(&rc)
		if err != nil {
			return nil, err
		}
		name := existingReaderName(existing, rc.Driver, rc.Path)
		if rc.Name != nil {
			name = strings.TrimSpace(*rc.Name)
		}
		if name != "" {
			if !config.ValidReaderName(name) {
				return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
					"invalid params: name %q for reader %q may only hold letters, digits, '-', '_' and '.'",
					name, rc.ConnectionLabel(),
				)
			}
			key := strings.ToLower(name)
			if other, taken := names[key]; taken {
				return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
					"invalid params: name %q is used by readers %q and %q",
					name, other, rc.ConnectionLabel(),
				)
			}
			names[key] = rc.ConnectionLabel()
		}
		receiverGain := existingReaderGain(existing, rc.Driver, rc.Path)
		if rc.ReceiverGain != nil {
			receiverGain = *rc.ReceiverGain
		}
		out = append(out, config.ReadersConnect{
			Enabled:  rc.Enabled,
			Driver:   rc.Driver,
			Path:     rc.Path,
			IDSource: rc.IDSource,
			ScanMode: scanMode,
			Features: features,
			Name:     name,

			ReceiverGain: receiverGain,
		})
	}
	return out, nil
}

// existingReaderName returns the name the config already gives the
// connection for driver and path, so a settings.update from a client that
// does not send names keeps them.
func existingReaderName(existing []config.ReadersConnect, driver, path string) string {
	for i := range existing {
		if readers.NormalizeDriverID(existing[i].Driver) == readers.NormalizeDriverID(driver) &&
			existing[i].Path == path {
			return strings.TrimSpace(existing[i].Name)
		}
	}
	return ""
}

// connectedReaderGains returns the receiver gain the config gives each
// connected reader.
func connectedReaderGains(env *requests.RequestEnv) map[string]int {
	gains := make(map[string]int)
	if env.State == nil {
		return gains
	}
	for _, r := range env.State.ListReaders() {
		gains[r.ReaderID()] = env.Config.ReaderReceiverGain(readers.DriverIDs(r), r.Path())
	}
	return gains
}

// existingReaderGain returns the receiver gain the config already gives the
// connection for driver and path, so a client that does not know the field
// keeps it.
func existingReaderGain(existing []config.ReadersConnect, driver, path string) int {
	for i := range existing {
		if readers.NormalizeDriverID(existing[i].Driver) == readers.NormalizeDriverID(driver) &&
			existing[i].Path == path {
			return existing[i].ReceiverGain
		}
	}
	return 0
}

// readerConnectionGain reports a configured receiver gain to a client, leaving
// the field out when the entry has none.
func readerConnectionGain(gain int) *int {
	if gain == 0 {
		return nil
	}
	return &gain
}

// readerConnectionName reports a configured name to a client, leaving the
// field out when the entry has none.
func readerConnectionName(name string) *string {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	return &name
}

// buildReaderFeatures validates a reader connection's features the way
// buildReaderConnections does its scan mode: an unknown name is an error, and
// accepted names are stored canonically.
// knownReaderFeatures returns a connection's features as settings.update
// accepts them: canonical names only, unknown ones dropped. An unset list
// stays unset and an empty one stays empty, since they mean different things.
func knownReaderFeatures(features *[]string) *[]string {
	if features == nil {
		return nil
	}
	known := config.NormalizeReaderFeatures(*features)
	if known == nil {
		known = []string{}
	}
	return &known
}

func buildReaderFeatures(rc *models.ReaderConnection) (*[]string, error) {
	if rc.Features == nil {
		return nil, nil //nolint:nilnil // no features keeps the driver's
	}
	features := make([]string, 0, len(*rc.Features))
	for _, feature := range *rc.Features {
		canonical := config.NormalizeReaderFeature(feature)
		if canonical == "" {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams,
				"invalid params: unknown feature %q for reader %q", feature, rc.ConnectionLabel(),
			)
		}
		if !slices.Contains(features, canonical) {
			features = append(features, canonical)
		}
	}
	return &features, nil
}

// buildSystemDefaults validates the API system-defaults payload and converts
// it to config types. The system field is already validated by struct tag;
// here we additionally check that any non-empty launcher reference matches a
// known launcher ID or group from the LauncherCache (case-insensitive).
func buildSystemDefaults(cache *helpers.LauncherCache, in []models.SystemDefault) ([]config.SystemsDefault, error) {
	out := make([]config.SystemsDefault, 0, len(in))
	for _, sd := range in {
		if sd.Launcher != "" {
			if cache == nil {
				return nil, errors.New("launcher cache unavailable, cannot validate launcher reference")
			}
			if !launcherRefExists(cache, sd.Launcher) {
				return nil, models.ClientErrf(models.ErrorCategoryNotFound,
					"unknown launcher %q for system %q", sd.Launcher, sd.System)
			}
		}
		out = append(out, config.SystemsDefault{
			System:        sd.System,
			Launcher:      sd.Launcher,
			BeforeExit:    sd.BeforeExit,
			PauseOnLaunch: sd.PauseOnLaunch,
		})
	}
	return out, nil
}

// validateLauncherPreference checks that every entry of the global launcher
// preference list names a known launcher ID or group. An entry the stored list
// already holds is accepted unchecked: config may name a launcher this platform
// lacks, and a client that reorders the list it read must not be refused for an
// entry it never touched.
func validateLauncherPreference(cache *helpers.LauncherCache, in, existing []string) error {
	for _, ref := range in {
		if slices.ContainsFunc(existing, func(e string) bool { return strings.EqualFold(e, ref) }) {
			continue
		}
		if cache == nil {
			return errors.New("launcher cache unavailable, cannot validate launcher reference")
		}
		if !launcherRefExists(cache, ref) {
			return models.ClientErrf(models.ErrorCategoryNotFound, "unknown launcher %q in launcherPreference", ref)
		}
	}
	return nil
}

// carryUnmodelledSystemDefaults copies forward the system default fields that
// models.SystemDefault does not carry. settings.update replaces the whole list,
// so a client editing a launcher would otherwise delete pause_on_launch from
// the user's config file without ever having been able to see it.
func carryUnmodelledSystemDefaults(existing, updated []config.SystemsDefault) []config.SystemsDefault {
	if len(existing) == 0 {
		return updated
	}

	// Entries are matched on the resolved system, because config and client
	// may name the same system differently, the way LookupSystemDefaults does.
	previous := make(map[string]*config.SystemsDefault, len(existing))
	for i := range existing {
		system, err := systemdefs.LookupSystem(existing[i].System)
		if err != nil {
			continue
		}
		if _, seen := previous[system.ID]; !seen {
			previous[system.ID] = &existing[i]
		}
	}

	carried := make(map[string]bool, len(updated))
	for i := range updated {
		system, err := systemdefs.LookupSystem(updated[i].System)
		if err != nil {
			continue
		}
		if updated[i].PauseOnLaunch != nil {
			carried[system.ID] = true
			continue
		}
		if entry, ok := previous[system.ID]; ok {
			updated[i].PauseOnLaunch = entry.PauseOnLaunch
			carried[system.ID] = true
		}
	}

	// A client that leaves Audio out of the list has not turned pausing for
	// games back on; that lives on the Audio entry, so the entry stays.
	entry, ok := previous[systemdefs.SystemAudio]
	if ok && entry.PauseOnLaunch != nil && !carried[systemdefs.SystemAudio] {
		pause := *entry.PauseOnLaunch
		updated = append(updated, config.SystemsDefault{System: systemdefs.SystemAudio, PauseOnLaunch: &pause})
	}
	return updated
}

// launcherRefExists reports whether ref matches a launcher ID or any of a
// launcher's Groups (case-insensitive). Mirrors the matching semantics used
// by config.LookupLauncherDefaults so API validation accepts the same values
// the launcher resolution code does.
func launcherRefExists(cache *helpers.LauncherCache, ref string) bool {
	all := cache.GetAllLaunchers()
	for i := range all {
		if strings.EqualFold(all[i].ID, ref) {
			return true
		}
		for _, g := range all[i].Groups {
			if strings.EqualFold(g, ref) {
				return true
			}
		}
	}
	return false
}

// validateBankDurations rejects a negative bank deposit or maximum. The
// params validator accepts any Go duration, negative ones included.
func validateBankDurations(params *models.UpdatePlaytimeLimitsParams) error {
	for field, value := range map[string]*string{"bankDeposit": params.BankDeposit, "bankMax": params.BankMax} {
		if value == nil || *value == "" {
			continue
		}
		d, err := time.ParseDuration(*value)
		if err != nil {
			return models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid %s: %w", field, err)
		}
		if d < 0 {
			return models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid %s: must not be negative", field)
		}
	}
	return nil
}

// applyPlaytimeBankAndLaunches applies the launch limit and time bank
// fields of a playtime limits update.
func applyPlaytimeBankAndLaunches(cfg *config.Instance, params *models.UpdatePlaytimeLimitsParams) error {
	if params.Launches != nil {
		log.Info().Int("launches", *params.Launches).Msg("playtime limits update")
		if err := cfg.SetLaunchLimit(*params.Launches); err != nil {
			return models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid launch limit: %w", err)
		}
	}
	if params.Bank != nil {
		log.Info().Bool("bank", *params.Bank).Msg("playtime limits update")
		cfg.SetPlaytimeBankEnabled(*params.Bank)
	}
	if params.BankDeposit != nil {
		log.Info().Str("bank_deposit", *params.BankDeposit).Msg("playtime limits update")
		if err := cfg.SetBankDeposit(*params.BankDeposit); err != nil {
			return models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid bank deposit: %w", err)
		}
	}
	if params.BankMax != nil {
		log.Info().Str("bank_max", *params.BankMax).Msg("playtime limits update")
		if err := cfg.SetBankMax(*params.BankMax); err != nil {
			return models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid bank max: %w", err)
		}
	}
	return nil
}

//nolint:gocritic // single-use parameter in API handler
func HandlePlaytimeLimitsUpdate(env requests.RequestEnv) (any, error) {
	log.Info().Msg("received playtime limits update request")

	var params models.UpdatePlaytimeLimitsParams
	if err := validation.ValidateAndUnmarshal(env.Params, &params); err != nil {
		log.Warn().Err(err).Msg("invalid params")
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", err)
	}
	if !env.IsLocal {
		if err := requireCapability(&env, permissions.CapSettingsWrite); err != nil {
			return nil, err
		}
	}
	// Checked before anything changes, so a rejected request leaves the
	// running limits and the other fields of the request untouched.
	if err := validateBankDurations(&params); err != nil {
		return nil, err
	}

	releaseConfig := env.Config.AcquireUpdateLock()
	defer releaseConfig()

	// Reload config from disk before applying mutations so that external
	// edits (e.g. user hand-editing config.toml) are not lost on save.
	if err := reloadConfigBeforeSave(env.Config, "playtime limits update"); err != nil {
		return nil, err
	}

	if params.Enabled != nil {
		log.Info().Bool("enabled", *params.Enabled).Msg("playtime limits update")
		env.Config.SetPlaytimeLimitsEnabled(*params.Enabled)

		// Apply immediately to running LimitsManager
		if env.LimitsManager != nil {
			env.LimitsManager.SetEnabled(*params.Enabled)

			// If re-enabling limits while a game is already running,
			// manually trigger session start since no media.started
			// notification will be sent for the already-running game.
			if *params.Enabled && env.State != nil && env.State.ActiveMedia() != nil {
				log.Debug().Msg("playtime: game already running, triggering session start")
				env.LimitsManager.OnMediaStarted()
			}
		}
	}

	if params.Daily != nil {
		log.Info().Str("daily", *params.Daily).Msg("playtime limits update")
		err := env.Config.SetDailyLimit(*params.Daily)
		if err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid daily limit duration: %w", err)
		}
	}

	if params.Session != nil {
		log.Info().Str("session", *params.Session).Msg("playtime limits update")
		err := env.Config.SetSessionLimit(*params.Session)
		if err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid session limit duration: %w", err)
		}
	}

	if params.SessionReset != nil {
		log.Info().Str("session_reset", *params.SessionReset).Msg("playtime limits update")
		err := env.Config.SetSessionResetTimeout(params.SessionReset)
		if err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid session reset duration: %w", err)
		}
	}

	if params.Warnings != nil {
		log.Info().Strs("warnings", *params.Warnings).Msg("playtime limits update")
		err := env.Config.SetWarningIntervals(*params.Warnings)
		if err != nil {
			return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid warning intervals: %w", err)
		}
	}

	if params.Retention != nil {
		log.Info().Int("retention", *params.Retention).Msg("playtime limits update")
		env.Config.SetPlaytimeRetention(*params.Retention)
	}

	if err := applyPlaytimeBankAndLaunches(env.Config, &params); err != nil {
		return nil, err
	}

	err := env.Config.Save()
	if err != nil {
		return nil, fmt.Errorf("failed to save config: %w", err)
	}

	return NoContent{}, nil
}
