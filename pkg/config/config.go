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

package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/pathutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/google/uuid"
	toml "github.com/pelletier/go-toml/v2"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// Write beside the destination so replacement never exposes a partial TOML file.
// A failed save must not remove the previously valid configuration.
func writeConfigAtomically(fs afero.Fs, path string, data []byte) error {
	if err := pathutil.WriteFileAtomic(fs, path, data, 0o600); err != nil {
		return fmt.Errorf("save config atomically: %w", err)
	}
	return nil
}

const (
	SchemaVersion = 1
	CfgEnv        = "ZAPAROO_CFG"
	AppEnv        = "ZAPAROO_APP"
	ScanModeTap   = "tap"
	ScanModeHold  = "hold"
	// ScanModeTrack is for [[readers.connect]] entries only: a card on the
	// reader is recorded and reported, and nothing runs.
	ScanModeTrack       = "track"
	UpdateChannelStable = "stable"
	UpdateChannelBeta   = "beta"
)

const configHeader = `# Zaparoo Core configuration file.
# https://zaparoo.org/docs/core/config/
#
# This file is managed by the Zaparoo service. Manual edits to values are
# preserved on next save, but comments will be lost.
`

// PreserveRestoreOverrides forces destination-owned values into restored
// config data: the device identity, the encryption requirement and the
// consent to Library sync. Everything else in the restored config wins.
func PreserveRestoreOverrides(data []byte, deviceID string, encryption, librarySync bool) ([]byte, error) {
	values := make(map[string]any)
	if err := toml.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("failed to parse restored config: %w", err)
	}
	service, ok := values["service"].(map[string]any)
	if !ok {
		service = make(map[string]any)
		values["service"] = service
	}
	// An empty destination ID is left unset so Save generates a fresh
	// UUID, exactly as it would for any config without one.
	if deviceID == "" {
		delete(service, "device_id")
	} else {
		service["device_id"] = deviceID
	}
	// The encryption requirement belongs to the destination's paired
	// clients (which restore preserves), so the backup's value must not
	// silently reopen or lock down the device. False remains explicit because
	// some platforms default to true.
	service["encryption"] = encryption
	// Library sync is consent given on this device to this device's link. A
	// backup must neither grant it nor withdraw it: withdrawing would have
	// the account drop this device's library the moment a restore finished.
	library, hasLibrary := values["library"].(map[string]any)
	switch {
	case librarySync:
		if !hasLibrary {
			library = make(map[string]any)
			values["library"] = library
		}
		library["sync"] = true
	case hasLibrary:
		delete(library, "sync")
		if len(library) == 0 {
			delete(values, "library")
		}
	}
	encoded, err := toml.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("failed to apply restore overrides to config: %w", err)
	}
	return append([]byte(configHeader), encoded...), nil
}

type Values struct {
	Groovy         Groovy    `toml:"groovy,omitempty"`
	Input          Input     `toml:"input,omitempty"`
	Updates        Updates   `toml:"updates,omitempty"`
	Audio          Audio     `toml:"audio"`
	Backup         Backup    `toml:"backup,omitempty"`
	Service        Service   `toml:"service,omitempty"`
	Launchers      Launchers `toml:"launchers,omitempty"`
	Playtime       Playtime  `toml:"playtime,omitempty"`
	Library        Library   `toml:"library,omitempty"`
	Profiles       Profiles  `toml:"profiles,omitempty"`
	Media          Media     `toml:"media,omitempty"`
	Scraper        Scraper   `toml:"scraper,omitempty"`
	ZapScript      ZapScript `toml:"zapscript,omitempty"`
	Mappings       Mappings  `toml:"mappings,omitempty"`
	Systems        Systems   `toml:"systems,omitempty"`
	Readers        Readers   `toml:"readers,omitempty"`
	ConfigSchema   int       `toml:"config_schema"`
	DebugLogging   bool      `toml:"debug_logging"`
	ErrorReporting bool      `toml:"error_reporting"`
}

// Updates controls how the device handles new releases. Every field is a
// pointer so an unset key keeps its default rather than reading as false.
type Updates struct {
	Channel *string `toml:"channel,omitempty"`
	Check   *bool   `toml:"check,omitempty"`
	Install *bool   `toml:"install,omitempty"`
}

type Audio struct {
	SuccessSound  *string `toml:"success_sound,omitempty"`
	FailSound     *string `toml:"fail_sound,omitempty"`
	LimitSound    *string `toml:"limit_sound,omitempty"`
	PendingSound  *string `toml:"pending_sound,omitempty"`
	ReadySound    *string `toml:"ready_sound,omitempty"`
	Volume        *int    `toml:"volume,omitempty"`
	MusicVolume   *int    `toml:"music_volume,omitempty"`
	MusicAutoplay *bool   `toml:"music_autoplay,omitempty"`
	MidiSoundFont *string `toml:"midi_soundfont,omitempty"`
	Device        *string `toml:"device,omitempty"`
	Normalize     *bool   `toml:"normalize,omitempty"`
	ScanFeedback  bool    `toml:"scan_feedback"`
}

type ZapScript struct {
	AllowExecute    []string `toml:"allow_execute,omitempty,multiline"`
	allowExecuteRe  []*regexp.Regexp
	AllowHTTP       []string `toml:"allow_http,omitempty,multiline"`
	allowHTTPRe     []*regexp.Regexp
	BlockCommands   []string `toml:"block_commands,omitempty,multiline"`
	blockCommandSet map[string]struct{}
	Input           InputConfig `toml:"input,omitempty"`
}

const (
	InputModeCombos       = "combos"
	InputModeUnrestricted = "unrestricted"
)

type InputConfig struct {
	Mode  *string  `toml:"mode,omitempty"`
	Allow []string `toml:"allow,omitempty,multiline"`
	Block []string `toml:"block,omitempty,multiline"`
}

type Input struct {
	GamepadEnabled *bool `toml:"gamepad_enabled,omitempty"`
}

var BaseDefaults = Values{
	ConfigSchema: SchemaVersion,
	Audio: Audio{
		ScanFeedback: true,
	},
	Backup: Backup{
		Remote: BackupRemote{
			Schedule: DefaultBackupRemoteSchedule,
		},
	},
	Readers: Readers{
		AutoDetect: true,
		Scan: ReadersScan{
			Mode: ScanModeTap,
		},
	},
}

type Instance struct {
	fs                      afero.Fs
	appPath                 string
	cfgPath                 string
	authPath                string
	customLaunchersExternal []LaunchersCustom
	mappingsExternal        []MappingsEntry
	loaded                  loadedState
	runtime                 runtimeState
	vals                    Values
	defaults                Values
	updateMu                syncutil.Mutex
	mu                      syncutil.RWMutex
}

// loadedState is derived from vals by applyTOML. vals keeps config.toml as
// written so Save writes it back unchanged; loadedState holds the validated
// view, and is rolled back together with vals when a load fails.
type loadedState struct {
	categoryResolver      CategoryResolver
	customLaunchersInline []LaunchersCustom
}

// getFs returns the instance's filesystem, defaulting to the OS filesystem
// if none was set. This allows Instance structs created without NewConfigWithFs
// to still function correctly.
// String keeps fmt from walking the config. Its fields are guarded by mu,
// which fmt does not take, and they include credentials. Mocks hit this: a
// testify call that receives the config formats it while matching, which
// raced with any config change made while the call was in flight.
func (*Instance) String() string {
	return "config.Instance"
}

func (c *Instance) getFs() afero.Fs {
	if c.fs != nil {
		return c.fs
	}
	return afero.NewOsFs()
}

// AcquireUpdateLock serializes one config load-modify-save transaction.
func (c *Instance) AcquireUpdateLock() func() {
	c.updateMu.Lock()
	return c.updateMu.Unlock
}

var (
	authCfg atomic.Value
	apiKeys atomic.Value
)

func GetAuthCfg() map[string]CredentialEntry {
	val := authCfg.Load()
	if val == nil {
		return nil
	}
	creds, ok := val.(map[string]CredentialEntry)
	if !ok {
		return nil
	}
	return creds
}

func GetAPIKeys() []string {
	val := apiKeys.Load()
	if val == nil {
		return nil
	}
	keys, ok := val.([]string)
	if !ok {
		return nil
	}
	return keys
}

//nolint:gocritic // config struct copied for immutability
func NewConfig(configDir string, defaults Values) (*Instance, error) {
	return NewConfigWithFs(configDir, defaults, afero.NewOsFs())
}

// NewConfigWithFs creates a new config instance using the provided filesystem.
// This allows tests to use an in-memory filesystem instead of the real OS filesystem.
//
//nolint:gocritic // config struct copied for immutability
func NewConfigWithFs(configDir string, defaults Values, fs afero.Fs) (*Instance, error) {
	return constructConfig(configDir, defaults, fs, true)
}

// NewHostConfig honors the supplied absolute directory without environment overrides.
// The host, not a desktop executable path, owns the frontend application lifecycle.
//
//nolint:gocritic // Config defaults are copied for immutability.
func NewHostConfig(configDir string, defaults Values) (*Instance, error) {
	if !filepath.IsAbs(configDir) {
		return nil, errors.New("host config directory must be absolute")
	}
	return constructConfig(configDir, defaults, afero.NewOsFs(), false)
}

//nolint:gocritic // Config defaults are copied for immutability.
func constructConfig(configDir string, defaults Values, fs afero.Fs, allowEnvironment bool) (*Instance, error) {
	var cfgPath, appPath string
	if allowEnvironment {
		cfgPath = os.Getenv(CfgEnv)
		appPath = os.Getenv(AppEnv)
	}
	if cfgPath != "" {
		log.Debug().Str("path", cfgPath).Msg("using config path from environment")
	} else {
		cfgPath = filepath.Join(configDir, CfgFile)
	}

	cfg := Instance{
		fs:       fs,
		updateMu: syncutil.Mutex{},
		mu:       syncutil.RWMutex{},
		appPath:  appPath,
		cfgPath:  cfgPath,
		vals:     cloneEncryptionValue(defaults),
		defaults: cloneEncryptionValue(defaults),
	}

	if _, err := fs.Stat(cfgPath); os.IsNotExist(err) {
		log.Info().Msg("saving new default config to disk")

		err := fs.MkdirAll(filepath.Dir(cfgPath), 0o750)
		if err != nil {
			return nil, fmt.Errorf("failed to create config directory: %w", err)
		}

		err = cfg.Save()
		if err != nil {
			return nil, err
		}
	}

	cfg.authPath = filepath.Join(filepath.Dir(cfgPath), AuthFile)

	err := cfg.Load()
	if err != nil {
		return nil, err
	}

	return &cfg, nil
}

// ErrInvalidConfigFile is a config.toml that exists but does not parse, such
// as a hand edit with a TOML syntax error. The file is the user's to fix.
var ErrInvalidConfigFile = errors.New("invalid config file")

func (c *Instance) Load() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.cfgPath == "" {
		return errors.New("config path not set")
	}

	fs := c.getFs()

	if _, err := fs.Stat(c.cfgPath); err != nil {
		return fmt.Errorf("failed to stat config file: %w", err)
	}

	data, err := afero.ReadFile(fs, c.cfgPath)
	if err != nil {
		return fmt.Errorf("failed to read config file: %w", err)
	}

	// Start with defaults, then unmarshal file values on top.
	// This ensures fields not present in the file retain their default values.
	// Save old vals so we can restore on error (Load is called at runtime for
	// config reloads — a bad file must not destroy the running config).
	oldVals := c.vals
	oldLoaded := c.loaded
	c.vals = cloneEncryptionValue(c.defaults)

	if err := c.applyTOML(string(data)); err != nil {
		c.vals = oldVals
		c.loaded = oldLoaded
		return fmt.Errorf("%w: %w", ErrInvalidConfigFile, err)
	}

	if c.vals.ConfigSchema != SchemaVersion {
		log.Error().Msgf(
			"schema version mismatch: got %d, expecting %d",
			c.vals.ConfigSchema,
			SchemaVersion,
		)
		c.vals = oldVals
		c.loaded = oldLoaded
		return errors.New("schema version mismatch")
	}

	// load auth file
	c.reloadAuth()

	return nil
}

// LoadTOML unmarshals a TOML string onto the current config values and
// rebuilds derived fields (compiled regexes, lookup maps). Fields not
// present in the TOML are left unchanged.
func (c *Instance) LoadTOML(data string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	oldVals := c.vals
	oldVals.Systems.Category = cloneSystemCategories(c.vals.Systems.Category)
	oldVals.Launchers.Custom = cloneCustomLaunchers(c.vals.Launchers.Custom)
	oldLoaded := c.loaded
	if err := c.applyTOML(data); err != nil {
		c.vals = oldVals
		c.loaded = oldLoaded
		return err
	}
	return nil
}

// applyTOML is the shared unmarshal + post-processing core.
// Caller must hold c.mu.
func (c *Instance) applyTOML(data string) error {
	if err := toml.Unmarshal([]byte(data), &c.vals); err != nil {
		return fmt.Errorf("failed to unmarshal config: %w", err)
	}

	// The default written out as a value is treated as unset so future saves
	// omit it. The URL only reaches config.toml by hand-editing it, so it is
	// validated here; a bad value falls back to the official host rather than
	// failing the whole config load.
	if IsDefaultOnlineBaseURL(c.vals.Service.OnlineBaseURL) {
		c.vals.Service.OnlineBaseURL = ""
	} else if err := ValidateOnlineBaseURL(c.vals.Service.OnlineBaseURL); err != nil {
		log.Warn().Err(err).Str("value", c.vals.Service.OnlineBaseURL).
			Msg("invalid online base URL in config, falling back to the official host")
		c.vals.Service.OnlineBaseURL = ""
	}

	categoryResolver, categoryProblems := newCategoryResolver(c.vals.Systems.Category)
	for _, problem := range categoryProblems {
		log.Warn().Err(problem).Msg("invalid systems category entry in config.toml")
	}
	c.loaded.categoryResolver = categoryResolver
	warnUnknownReaderFeatures(&c.vals.Readers)
	c.loaded.customLaunchersInline = validateCustomLaunchers(
		c.vals.Launchers.Custom,
		nil,
		"config.toml",
		categoryResolver,
	)
	if err := ValidateLauncherDefaults(c.vals.Launchers.Default); err != nil {
		return fmt.Errorf("invalid launcher defaults: %w", err)
	}

	// prepare allow files regexes
	c.vals.Launchers.allowFileRe = make([]*regexp.Regexp, len(c.vals.Launchers.AllowFile))
	for i, allowFile := range c.vals.Launchers.AllowFile {
		if runtime.GOOS == "windows" {
			// make regex case-insensitive, if not already
			if !strings.HasPrefix(allowFile, "(?i)") {
				allowFile = "(?i)" + allowFile
			}
			// replace forward slashes with backslashes
			allowFile = strings.ReplaceAll(allowFile, "/", "\\\\")
		}

		re, err := regexp.Compile(anchorPattern(allowFile))
		if err != nil {
			log.Warn().Err(err).Msgf("invalid allow file regex: %s", allowFile)
			continue
		}
		c.vals.Launchers.allowFileRe[i] = re
	}

	// prepare allow executes regexes
	c.vals.ZapScript.allowExecuteRe = make([]*regexp.Regexp, len(c.vals.ZapScript.AllowExecute))
	for i, allowExecute := range c.vals.ZapScript.AllowExecute {
		re, err := regexp.Compile(anchorPattern(allowExecute))
		if err != nil {
			log.Warn().Err(err).Msgf("invalid allow execute regex: %s", allowExecute)
			continue
		}
		c.vals.ZapScript.allowExecuteRe[i] = re
	}

	// prepare allow HTTP regexes
	c.vals.ZapScript.allowHTTPRe = make([]*regexp.Regexp, len(c.vals.ZapScript.AllowHTTP))
	for i, allowHTTP := range c.vals.ZapScript.AllowHTTP {
		re, err := regexp.Compile(anchorPattern(allowHTTP))
		if err != nil {
			log.Warn().Err(err).Msgf("invalid allow HTTP regex: %s", allowHTTP)
			continue
		}
		c.vals.ZapScript.allowHTTPRe[i] = re
	}

	// prepare allow runs regexes
	c.vals.Service.allowRunRe = make([]*regexp.Regexp, len(c.vals.Service.AllowRun))
	for i, allowRun := range c.vals.Service.AllowRun {
		re, err := regexp.Compile(anchorPattern(allowRun))
		if err != nil {
			log.Warn().Err(err).Msgf("invalid allow run regex: %s", allowRun)
			continue
		}
		c.vals.Service.allowRunRe[i] = re
	}

	// prepare block commands set
	c.vals.ZapScript.blockCommandSet = make(map[string]struct{}, len(c.vals.ZapScript.BlockCommands))
	for _, cmd := range c.vals.ZapScript.BlockCommands {
		c.vals.ZapScript.blockCommandSet[cmd] = struct{}{}
	}

	return nil
}

func (c *Instance) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.cfgPath == "" {
		return errors.New("config path not set")
	}

	// set current schema version
	c.vals.ConfigSchema = SchemaVersion

	// generate a device id if one doesn't exist
	if c.vals.Service.DeviceID == "" {
		newID := uuid.New().String()
		c.vals.Service.DeviceID = newID
		log.Info().Msgf("generated new device id: %s", newID)
	}

	// Mappings and custom launchers from their own directories are kept outside
	// vals, so everything marshaled here came from config.toml.
	data, err := toml.Marshal(&c.vals)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	output := append([]byte(configHeader), data...)
	if err := writeConfigAtomically(c.getFs(), c.cfgPath, output); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	return nil
}

// reloadAuth reads auth.toml from disk and updates the in-memory auth config.
// Must be called with c.mu held (read or write lock).
func (c *Instance) reloadAuth() {
	fs := c.getFs()
	if _, err := fs.Stat(c.authPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Error().Err(err).Msg("failed to stat auth file")
		}
		return
	}

	log.Info().Msg("loading auth file")
	authData, err := afero.ReadFile(fs, c.authPath)
	if err != nil {
		log.Error().Err(err).Msg("failed to read auth file")
		return
	}
	if validateErr := validateAuthFileData(authData); validateErr != nil {
		log.Error().Err(validateErr).Msg("auth file is invalid; keeping existing credentials")
		return
	}

	authEntries := LoadAuthFromData(authData)
	log.Info().Msgf("loaded %d auth entries", len(authEntries))
	authCfg.Store(authEntries)

	keys := LoadAPIKeysFromData(authData)
	log.Info().Msgf("loaded %d API keys", len(keys))
	apiKeys.Store(keys)
}

// SaveAuthEntry writes or updates a credential entry in auth.toml for the
// given domain. Creates the file with 0600 permissions if it doesn't exist.
// Preserves existing entries and reloads the in-memory auth config.
func (c *Instance) SaveAuthEntry(domain string, entry CredentialEntry) error {
	return c.SaveAuthEntries(map[string]CredentialEntry{domain: entry})
}

// SaveAuthEntries writes or updates several credential entries in one
// auth.toml write, so either all of them change or none do.
func (c *Instance) SaveAuthEntries(entries map[string]CredentialEntry) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	fs := c.getFs()

	// Read existing auth file once, parse both credentials and API keys.
	// Never overwrite unreadable or malformed credentials as though the file
	// were empty.
	existing := make(map[string]CredentialEntry)
	var existingKeys []string
	data, readErr := afero.ReadFile(fs, c.authPath)
	switch {
	case readErr == nil:
		if validateErr := validateAuthFileData(data); validateErr != nil {
			return validateErr
		}
		existing = LoadAuthFromData(data)
		existingKeys = LoadAPIKeysFromData(data)
	case errors.Is(readErr, os.ErrNotExist):
		// First credential creates the file.
	default:
		return fmt.Errorf("failed to read auth file: %w", readErr)
	}

	for domain, entry := range entries {
		existing[domain] = entry
	}

	// Build the output: API keys first, then credential entries
	data, err := marshalAuthFile(existing, existingKeys)
	if err != nil {
		return err
	}

	if err := writeConfigAtomically(fs, c.authPath, data); err != nil {
		return fmt.Errorf("failed to write auth file: %w", err)
	}

	c.reloadAuth()
	return nil
}

// DeleteAuthEntries removes the credential entries for the given domains from
// auth.toml, matching stored keys case-insensitively. API keys and entries
// for other domains are preserved. Missing domains are a no-op; the in-memory
// auth config is reloaded when anything was removed.
func (c *Instance) DeleteAuthEntries(domains []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	fs := c.getFs()

	data, err := afero.ReadFile(fs, c.authPath)
	if errors.Is(err, os.ErrNotExist) {
		// No auth file means there is nothing to delete.
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to read auth file: %w", err)
	}
	if validateErr := validateAuthFileData(data); validateErr != nil {
		return validateErr
	}
	existing := LoadAuthFromData(data)
	existingKeys := LoadAPIKeysFromData(data)

	removed := false
	for stored := range existing {
		for _, domain := range domains {
			if strings.EqualFold(stored, domain) {
				delete(existing, stored)
				removed = true
				break
			}
		}
	}
	if !removed {
		return nil
	}

	out, err := marshalAuthFile(existing, existingKeys)
	if err != nil {
		return err
	}
	if err := writeConfigAtomically(fs, c.authPath, out); err != nil {
		return fmt.Errorf("failed to write auth file: %w", err)
	}

	c.reloadAuth()
	return nil
}

func (c *Instance) AudioFeedback() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Audio.ScanFeedback
}

func (c *Instance) SetAudioFeedback(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Audio.ScanFeedback = enabled
}

// AudioVolume returns the configured volume level (0-200). Defaults to 100 if unset.
// Values above 100 amplify the audio. Clamped to [0, 200].
func (c *Instance) AudioVolume() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.Audio.Volume == nil {
		return 100
	}
	return max(0, min(200, *c.vals.Audio.Volume))
}

// SetAudioVolume sets the audio volume level (0-200, default 100).
func (c *Instance) SetAudioVolume(v int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Audio.Volume = &v
}

// AudioMusicVolume returns the volume level (0-200) of music and other
// long-form audio played in-process. When it is unset, music follows
// AudioVolume. Clamped to [0, 200].
func (c *Instance) AudioMusicVolume() int {
	c.mu.RLock()
	set := c.vals.Audio.MusicVolume
	c.mu.RUnlock()
	if set == nil {
		return c.AudioVolume()
	}
	return max(0, min(200, *set))
}

// AudioMusicVolumeSet reports whether the music volume has its own value
// rather than following AudioVolume.
func (c *Instance) AudioMusicVolumeSet() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Audio.MusicVolume != nil
}

// SetAudioMusicVolume sets the music volume level (0-200).
func (c *Instance) SetAudioMusicVolume(v int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Audio.MusicVolume = &v
}

// AudioMusicAutoplay reports whether the background playlist that was open
// when Core last stopped starts playing on the first start of each boot.
// Defaults to true: with nothing remembered there is nothing to start, and
// music someone left playing comes back with the device.
func (c *Instance) AudioMusicAutoplay() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Audio.MusicAutoplay == nil || *c.vals.Audio.MusicAutoplay
}

// SetAudioMusicAutoplay sets whether the restored background playlist starts
// playing on the first start of each boot.
func (c *Instance) SetAudioMusicAutoplay(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Audio.MusicAutoplay = &enabled
}

// AudioNormalize reports whether long-form playback is levelled to a
// common loudness. Defaults to true.
func (c *Instance) AudioNormalize() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Audio.Normalize == nil || *c.vals.Audio.Normalize
}

// SetAudioNormalize sets whether long-form playback is levelled to a common
// loudness.
func (c *Instance) SetAudioNormalize(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Audio.Normalize = &enabled
}

// AudioDevice returns the configured playback device: "" for the system
// default, "auto" to prefer a USB sound card, or part of a device name.
func (c *Instance) AudioDevice() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.Audio.Device == nil {
		return ""
	}
	return strings.TrimSpace(*c.vals.Audio.Device)
}

// MidiSoundFontPath returns the SoundFont MIDI files play through, or ""
// when MIDI plays through the built-in FM synthesizer. A relative path
// resolves under dataDir/assets.
func (c *Instance) MidiSoundFontPath(dataDir string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.Audio.MidiSoundFont == nil || *c.vals.Audio.MidiSoundFont == "" {
		return ""
	}
	path := *c.vals.Audio.MidiSoundFont
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dataDir, AssetsDir, path)
}

// MidiSoundFont returns the configured SoundFont setting as written, ""
// when MIDI uses the built-in FM synthesizer.
func (c *Instance) MidiSoundFont() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.Audio.MidiSoundFont == nil {
		return ""
	}
	return *c.vals.Audio.MidiSoundFont
}

// SetMidiSoundFont sets the SoundFont MIDI files play through. An empty
// path goes back to the built-in FM synthesizer.
func (c *Instance) SetMidiSoundFont(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if path == "" {
		c.vals.Audio.MidiSoundFont = nil
		return
	}
	c.vals.Audio.MidiSoundFont = &path
}

// SuccessSoundPath resolves the success sound file path based on config and disk overrides.
// Returns (path, enabled) where:
//   - ("", false) = ScanFeedback disabled or sound explicitly disabled (empty string config)
//   - ("", true) = use embedded default (nil config, no file override on disk)
//   - (path, true) = use file at path (explicit config or auto-detected in dataDir/assets/)
func (c *Instance) SuccessSoundPath(dataDir string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if !c.vals.Audio.ScanFeedback {
		return "", false
	}

	// nil = check for file override on disk, then use embedded default
	if c.vals.Audio.SuccessSound == nil {
		overridePath := filepath.Join(dataDir, AssetsDir, SuccessSoundFilename)
		if _, err := c.getFs().Stat(overridePath); err == nil {
			return overridePath, true
		}
		return "", true
	}

	// empty string = disabled
	if *c.vals.Audio.SuccessSound == "" {
		return "", false
	}

	path := *c.vals.Audio.SuccessSound

	// absolute path = use as-is
	if filepath.IsAbs(path) {
		return path, true
	}

	// relative path = resolve to dataDir/assets/path
	return filepath.Join(dataDir, AssetsDir, path), true
}

// FailSoundPath resolves the fail sound file path. See SuccessSoundPath for return semantics.
func (c *Instance) FailSoundPath(dataDir string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if !c.vals.Audio.ScanFeedback {
		return "", false
	}

	// nil = check for file override on disk, then use embedded default
	if c.vals.Audio.FailSound == nil {
		overridePath := filepath.Join(dataDir, AssetsDir, FailSoundFilename)
		if _, err := c.getFs().Stat(overridePath); err == nil {
			return overridePath, true
		}
		return "", true
	}

	// empty string = disabled
	if *c.vals.Audio.FailSound == "" {
		return "", false
	}

	path := *c.vals.Audio.FailSound

	// absolute path = use as-is
	if filepath.IsAbs(path) {
		return path, true
	}

	// relative path = resolve to dataDir/assets/path
	return filepath.Join(dataDir, AssetsDir, path), true
}

// LimitSoundPath resolves the limit sound file path. See SuccessSoundPath for return semantics.
func (c *Instance) LimitSoundPath(dataDir string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if !c.vals.Audio.ScanFeedback {
		return "", false
	}

	// nil = check for file override on disk, then use embedded default
	if c.vals.Audio.LimitSound == nil {
		overridePath := filepath.Join(dataDir, AssetsDir, LimitSoundFilename)
		if _, err := c.getFs().Stat(overridePath); err == nil {
			return overridePath, true
		}
		return "", true
	}

	// empty string = disabled
	if *c.vals.Audio.LimitSound == "" {
		return "", false
	}

	path := *c.vals.Audio.LimitSound

	// absolute path = use as-is
	if filepath.IsAbs(path) {
		return path, true
	}

	// relative path = resolve to dataDir/assets/path
	return filepath.Join(dataDir, AssetsDir, path), true
}

// PendingSoundPath resolves the launch guard sound file path. See SuccessSoundPath for return semantics.
func (c *Instance) PendingSoundPath(dataDir string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if !c.vals.Audio.ScanFeedback {
		return "", false
	}

	// nil = check for file override on disk, then use embedded default
	if c.vals.Audio.PendingSound == nil {
		overridePath := filepath.Join(dataDir, AssetsDir, PendingSoundFilename)
		if _, err := c.getFs().Stat(overridePath); err == nil {
			return overridePath, true
		}
		return "", true
	}

	// empty string = disabled
	if *c.vals.Audio.PendingSound == "" {
		return "", false
	}

	path := *c.vals.Audio.PendingSound

	// absolute path = use as-is
	if filepath.IsAbs(path) {
		return path, true
	}

	// relative path = resolve to dataDir/assets/path
	return filepath.Join(dataDir, AssetsDir, path), true
}

// ReadySoundPath resolves the launch guard ready sound file path. See SuccessSoundPath for return semantics.
func (c *Instance) ReadySoundPath(dataDir string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if !c.vals.Audio.ScanFeedback {
		return "", false
	}

	// nil = check for file override on disk, then use embedded default
	if c.vals.Audio.ReadySound == nil {
		overridePath := filepath.Join(dataDir, AssetsDir, ReadySoundFilename)
		if _, err := c.getFs().Stat(overridePath); err == nil {
			return overridePath, true
		}
		return "", true
	}

	// empty string = disabled
	if *c.vals.Audio.ReadySound == "" {
		return "", false
	}

	path := *c.vals.Audio.ReadySound

	// absolute path = use as-is
	if filepath.IsAbs(path) {
		return path, true
	}

	// relative path = resolve to dataDir/assets/path
	return filepath.Join(dataDir, AssetsDir, path), true
}

func (c *Instance) DebugLogging() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.DebugLogging
}

func (c *Instance) SetDebugLogging(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.DebugLogging = enabled
	switch {
	case os.Getenv("ZAPAROO_TRACE") != "":
		zerolog.SetGlobalLevel(zerolog.TraceLevel)
	case enabled:
		zerolog.SetGlobalLevel(zerolog.DebugLevel)
	default:
		zerolog.SetGlobalLevel(zerolog.InfoLevel)
	}
}

// isWindowsStylePath returns true if the path looks like a Windows path
// (starts with drive letter like "C:" or UNC path like "\\server")
func isWindowsStylePath(path string) bool {
	if path == "" {
		return false
	}

	// Check for UNC path (\\server\share)
	if strings.HasPrefix(path, "\\\\") || strings.HasPrefix(path, "//") {
		return true
	}

	// Check for drive letter (C:, D:, etc.)
	if len(path) >= 2 && path[1] == ':' {
		c := path[0]
		return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	}

	return false
}

// anchorPattern wraps a regex pattern with ^(?:...)$ so it matches the
// entire string rather than a substring. Patterns that need substring
// matching can use .*pattern.* explicitly.
func anchorPattern(pattern string) string {
	return "^(?:" + pattern + ")$"
}

func checkAllow(allow []string, allowRe []*regexp.Regexp, s string) bool {
	if s == "" {
		return false
	}

	// Normalize path separators on Windows to match the regex patterns
	// Only normalize paths that look like Windows paths (drive letter or UNC path)
	normalizedPath := s
	if runtime.GOOS == "windows" && isWindowsStylePath(s) {
		normalizedPath = strings.ReplaceAll(s, "/", "\\")
	}

	for i := range allow {
		if allowRe[i] != nil &&
			allowRe[i].MatchString(normalizedPath) {
			return true
		}
	}

	return false
}

func (c *Instance) IsExecuteAllowed(s string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return checkAllow(c.vals.ZapScript.AllowExecute, c.vals.ZapScript.allowExecuteRe, s)
}

// IsCommandBlocked returns true if the command name is in the block list.
// An empty block list means no commands are blocked.
func (c *Instance) IsCommandBlocked(name string) bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, denied := c.vals.ZapScript.blockCommandSet[name]
	return denied
}

// IsHTTPAllowed returns true if the URL matches the HTTP allow list.
// When the allow list is empty (not configured), all URLs are allowed.
func (c *Instance) IsHTTPAllowed(url string) bool {
	if c == nil {
		return true
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.vals.ZapScript.AllowHTTP) == 0 {
		return true
	}
	return checkAllow(c.vals.ZapScript.AllowHTTP, c.vals.ZapScript.allowHTTPRe, url)
}

// InputMode returns the configured input restriction mode.
// defaultMode is the platform-provided default (e.g., "hotkeys" for desktop,
// "unrestricted" for embedded).
func (c *Instance) InputMode(defaultMode string) string {
	if c == nil {
		return defaultMode
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.ZapScript.Input.Mode == nil {
		return defaultMode
	}
	return *c.vals.ZapScript.Input.Mode
}

// InputAllowList returns the input allow list for "allow" mode.
func (c *Instance) InputAllowList() []string {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.ZapScript.Input.Allow
}

// InputBlockList returns the input block list for "unrestricted" mode.
func (c *Instance) InputBlockList() []string {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.ZapScript.Input.Block
}

// authTestMu serializes the testing helpers' read-modify-write updates of
// authCfg so parallel tests adding their own entries do not lose each other's.
var authTestMu syncutil.Mutex

// SetAuthCfgForTesting replaces the whole global auth config. Only sequential
// tests may use it; parallel tests use AddAuthEntryForTesting.
func SetAuthCfgForTesting(creds map[string]CredentialEntry) {
	authTestMu.Lock()
	defer authTestMu.Unlock()
	authCfg.Store(creds)
}

// ClearAuthCfgForTesting empties the global auth config. Only sequential tests
// may use it; parallel tests use AddAuthEntryForTesting.
func ClearAuthCfgForTesting() {
	authTestMu.Lock()
	defer authTestMu.Unlock()
	authCfg.Store(map[string]CredentialEntry{})
}

// AddAuthEntryForTesting adds one credential to the global auth config and
// returns a function that removes only that entry, leaving entries added by
// other tests in place. Safe for parallel tests that each use their own URL.
func AddAuthEntryForTesting(lookupURL string, entry CredentialEntry) (remove func()) {
	updateAuthCfgForTesting(func(creds map[string]CredentialEntry) {
		creds[lookupURL] = entry
	})
	return func() {
		updateAuthCfgForTesting(func(creds map[string]CredentialEntry) {
			delete(creds, lookupURL)
		})
	}
}

func updateAuthCfgForTesting(apply func(map[string]CredentialEntry)) {
	authTestMu.Lock()
	defer authTestMu.Unlock()
	current := GetAuthCfg()
	next := make(map[string]CredentialEntry, len(current)+1)
	maps.Copy(next, current)
	apply(next)
	authCfg.Store(next)
}

// VirtualGamepadEnabled returns whether virtual gamepad emulation is enabled.
// The defaultEnabled parameter allows platforms to specify their own default.
func (c *Instance) VirtualGamepadEnabled(defaultEnabled bool) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.Input.GamepadEnabled == nil {
		return defaultEnabled
	}
	return *c.vals.Input.GamepadEnabled
}

// SetVirtualGamepadEnabled sets whether virtual gamepad emulation is enabled.
func (c *Instance) SetVirtualGamepadEnabled(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Input.GamepadEnabled = &enabled
}

// ErrorReporting returns whether error reporting is enabled.
// Defaults to false (opt-in).
func (c *Instance) ErrorReporting() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.ErrorReporting
}

// SetErrorReporting sets whether error reporting is enabled.
func (c *Instance) SetErrorReporting(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.ErrorReporting = enabled
}

// UpdateCheck returns whether the device looks for new releases.
//
// It is on unless it has been turned off, on every platform. A check reads a
// signed metadata file and sends nothing that identifies the device, so there
// is no reason for a package-managed install to skip it: knowing a newer
// release exists is useful even when the package manager is the thing that
// installs it.
func (c *Instance) UpdateCheck() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Updates.Check == nil || *c.vals.Updates.Check
}

// SetUpdateCheck sets whether the device looks for new releases.
func (c *Instance) SetUpdateCheck(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Updates.Check = &enabled
}

// UpdateInstall returns whether the device may download and install updates on
// its own. It is off unless it has been turned on, and it is off whenever
// checking is off: a device that is not allowed to look for updates cannot be
// installing them.
func (c *Instance) UpdateInstall() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	checking := c.vals.Updates.Check == nil || *c.vals.Updates.Check
	return checking && c.vals.Updates.Install != nil && *c.vals.Updates.Install
}

// SetUpdateInstall sets whether the device may install updates on its own.
func (c *Instance) SetUpdateInstall(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Updates.Install = &enabled
}

// UpdateChannel returns the configured update channel.
// Defaults to "stable" when not explicitly set.
func (c *Instance) UpdateChannel() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.Updates.Channel == nil {
		return UpdateChannelStable
	}
	return *c.vals.Updates.Channel
}

// SetUpdateChannel sets the update channel. Valid values are "stable" and "beta".
func (c *Instance) SetUpdateChannel(channel string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Updates.Channel = &channel
}
