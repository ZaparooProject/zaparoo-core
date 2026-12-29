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

package config

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConnectionStringNormalization(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		expected string
		rc       ReadersConnect
	}{
		{
			name: "simple_serial normalizes to simpleserial",
			rc: ReadersConnect{
				Driver: "simple_serial",
				Path:   "/dev/ttyUSB0",
			},
			expected: "simpleserial:/dev/ttyUSB0",
		},
		{
			name: "acr122_pcsc normalizes to acr122pcsc",
			rc: ReadersConnect{
				Driver: "acr122_pcsc",
				Path:   "/dev/usb1",
			},
			expected: "acr122pcsc:/dev/usb1",
		},
		{
			name: "already normalized stays the same",
			rc: ReadersConnect{
				Driver: "simpleserial",
				Path:   "/dev/ttyUSB0",
			},
			expected: "simpleserial:/dev/ttyUSB0",
		},
		{
			name: "legacy_pn532_uart normalizes",
			rc: ReadersConnect{
				Driver: "legacy_pn532_uart",
				Path:   "/dev/ttyACM0",
			},
			expected: "legacypn532uart:/dev/ttyACM0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result := tt.rc.ConnectionString()
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestIsReaderEnabled(t *testing.T) {
	t.Parallel()

	falseValue := false
	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				AutoDetect: true,
				Connect: []ReadersConnect{
					{Driver: "newdriver"},
					{Driver: "externaldrive"},
					{Driver: "disabledconn", Enabled: &falseValue},
				},
				Drivers: map[string]DriverConfig{
					"externaldrive": {
						Enabled: boolPtr(false),
					},
					"simple_serial": {
						Enabled: boolPtr(true),
					},
					"auto_off": {
						Enabled:    boolPtr(true),
						AutoDetect: boolPtr(false),
					},
				},
			},
		},
	}

	tests := []struct {
		name    string
		context ReaderEnableContext
		driver  DriverInfo
		want    bool
	}{
		{
			name: "candidate includes default enabled driver",
			driver: DriverInfo{
				ID:             "pn532",
				DefaultEnabled: true,
			},
			context: ReaderEnableContextCandidate,
			want:    true,
		},
		{
			name: "candidate normalizes driver config keys",
			driver: DriverInfo{
				ID:             "simpleserial",
				DefaultEnabled: false,
			},
			context: ReaderEnableContextCandidate,
			want:    true,
		},
		{
			name: "candidate skips default disabled driver without connect entry",
			driver: DriverInfo{
				ID:             "unuseddriver",
				DefaultEnabled: false,
			},
			context: ReaderEnableContextCandidate,
			want:    false,
		},
		{
			name: "candidate includes default disabled driver with connect entry",
			driver: DriverInfo{
				ID:             "newdriver",
				DefaultEnabled: false,
			},
			context: ReaderEnableContextCandidate,
			want:    true,
		},
		{
			name: "candidate skips disabled connect entry",
			driver: DriverInfo{
				ID:             "disabledconn",
				DefaultEnabled: false,
			},
			context: ReaderEnableContextCandidate,
			want:    false,
		},
		{
			name: "candidate respects explicit disable even with connect entry",
			driver: DriverInfo{
				ID:             "external_drive",
				DefaultEnabled: false,
			},
			context: ReaderEnableContextCandidate,
			want:    false,
		},
		{
			name: "manual connect allows default disabled driver",
			driver: DriverInfo{
				ID:             "newdriver",
				DefaultEnabled: false,
			},
			context: ReaderEnableContextManualConnect,
			want:    true,
		},
		{
			name: "manual connect respects explicit disable",
			driver: DriverInfo{
				ID:             "externaldrive",
				DefaultEnabled: false,
			},
			context: ReaderEnableContextManualConnect,
			want:    false,
		},
		{
			name: "auto-detect includes default enabled driver",
			driver: DriverInfo{
				ID:                "pn532",
				DefaultEnabled:    true,
				DefaultAutoDetect: true,
			},
			context: ReaderEnableContextAutoDetect,
			want:    true,
		},
		{
			name: "auto-detect ignores manual connect enablement",
			driver: DriverInfo{
				ID:                "newdriver",
				DefaultEnabled:    false,
				DefaultAutoDetect: true,
			},
			context: ReaderEnableContextAutoDetect,
			want:    false,
		},
		{
			name: "auto-detect respects explicit driver enable",
			driver: DriverInfo{
				ID:                "simpleserial",
				DefaultEnabled:    false,
				DefaultAutoDetect: true,
			},
			context: ReaderEnableContextAutoDetect,
			want:    true,
		},
		{
			name: "auto-detect respects explicit auto-detect disable",
			driver: DriverInfo{
				ID:                "autooff",
				DefaultEnabled:    true,
				DefaultAutoDetect: true,
			},
			context: ReaderEnableContextAutoDetect,
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result := cfg.IsReaderEnabled(tt.driver, tt.context)
			assert.Equal(t, tt.want, result)
		})
	}
}

func TestReadersConnect_IsEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		rc       ReadersConnect
		expected bool
	}{
		{
			name:     "nil enabled means enabled (default)",
			rc:       ReadersConnect{Driver: "pn532"},
			expected: true,
		},
		{
			name:     "explicit true means enabled",
			rc:       ReadersConnect{Driver: "pn532", Enabled: boolPtr(true)},
			expected: true,
		},
		{
			name:     "explicit false means disabled",
			rc:       ReadersConnect{Driver: "pn532", Enabled: boolPtr(false)},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expected, tt.rc.IsEnabled())
		})
	}
}

func TestReadersConnect_EnabledRoundTrip(t *testing.T) {
	t.Parallel()

	memFs := afero.NewMemMapFs()
	configDir := "/config"
	cfg, err := NewConfigWithFs(configDir, BaseDefaults, memFs)
	require.NoError(t, err)

	// Set connections with mixed enabled states
	cfg.SetReaderConnections([]ReadersConnect{
		{Driver: "pn532", Path: "/dev/ttyUSB0"},
		{Driver: "externaldrive", Enabled: boolPtr(true)},
		{Driver: "libnfc", Enabled: boolPtr(false)},
	})

	err = cfg.Save()
	require.NoError(t, err)

	err = cfg.Load()
	require.NoError(t, err)

	readers := cfg.Readers().Connect
	require.Len(t, readers, 3)

	assert.Nil(t, readers[0].Enabled, "nil should survive round-trip")
	assert.Equal(t, "pn532", readers[0].Driver)

	require.NotNil(t, readers[1].Enabled)
	assert.True(t, *readers[1].Enabled, "explicit true should survive round-trip")
	assert.Equal(t, "externaldrive", readers[1].Driver)

	require.NotNil(t, readers[2].Enabled)
	assert.False(t, *readers[2].Enabled, "explicit false should survive round-trip")
	assert.Equal(t, "libnfc", readers[2].Driver)
}

func TestReadersConnect_EnabledFromTOML(t *testing.T) {
	t.Parallel()

	memFs := afero.NewMemMapFs()
	configDir := "/config"
	cfg, err := NewConfigWithFs(configDir, BaseDefaults, memFs)
	require.NoError(t, err)

	// Write config with enabled = true in [[readers.connect]] (matches docs)
	cfgPath := filepath.Join(configDir, CfgFile)
	content := `config_schema = 1

[readers]
auto_detect = true

[[readers.connect]]
driver = "externaldrive"
enabled = true

[readers.scan]
mode = 'tap'
`
	err = afero.WriteFile(memFs, cfgPath, []byte(content), 0o600)
	require.NoError(t, err)

	err = cfg.Load()
	require.NoError(t, err)

	readers := cfg.Readers().Connect
	require.Len(t, readers, 1)
	assert.Equal(t, "externaldrive", readers[0].Driver)
	require.NotNil(t, readers[0].Enabled, "enabled should be parsed from TOML")
	assert.True(t, *readers[0].Enabled)

	// Save and verify enabled survives
	err = cfg.Save()
	require.NoError(t, err)

	saved, err := afero.ReadFile(memFs, cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(saved), "enabled = true",
		"enabled = true should survive Load/Save round-trip")
}

func boolPtr(b bool) *bool {
	return &b
}

func TestIsHoldModeIgnoredSystemFuzzyMatching(t *testing.T) {
	t.Parallel()

	// Create instance with system IDs using aliases in the ignore list
	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Scan: ReadersScan{
					// Use aliases and different case variations
					IgnoreSystem: []string{
						"megadrive",     // Alias for Genesis (lowercase)
						"N64",           // Alias for Nintendo64
						"playstation",   // Alias for PSX
						"SuperNintendo", // Alias for SNES
					},
				},
			},
		},
	}

	tests := []struct {
		name     string
		systemID string
		expected bool
	}{
		{
			name:     "canonical ID matches alias in config (Genesis via megadrive)",
			systemID: "Genesis",
			expected: true,
		},
		{
			name:     "canonical ID matches alias in config (Nintendo64 via N64)",
			systemID: "Nintendo64",
			expected: true,
		},
		{
			name:     "canonical ID matches alias in config (PSX via playstation)",
			systemID: "PSX",
			expected: true,
		},
		{
			name:     "canonical ID matches alias in config (SNES via SuperNintendo)",
			systemID: "SNES",
			expected: true,
		},
		{
			name:     "system not in ignore list returns false",
			systemID: "NES",
			expected: false,
		},
		{
			name:     "unknown system ID returns false",
			systemID: "UnknownSystem",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result := cfg.IsHoldModeIgnoredSystem(tt.systemID)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestIsHoldModeIgnoredSystemWithInvalidConfig(t *testing.T) {
	t.Parallel()

	// Create instance with invalid system IDs in the ignore list
	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Scan: ReadersScan{
					IgnoreSystem: []string{
						"InvalidSystemID",
						"AnotherBadID",
						"Genesis", // One valid entry
					},
				},
			},
		},
	}

	// Should still match Genesis despite invalid entries
	assert.True(t, cfg.IsHoldModeIgnoredSystem("Genesis"))

	// Invalid entries should not cause matches
	assert.False(t, cfg.IsHoldModeIgnoredSystem("InvalidSystemID"))
}

func TestLaunchGuardTimeout_DefaultWhenZero(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	assert.InDelta(t, DefaultLaunchGuardTimeout, cfg.LaunchGuardTimeout(), 0)
}

func TestLaunchGuardTimeout_CustomValue(t *testing.T) {
	t.Parallel()

	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Scan: ReadersScan{
					LaunchGuard: ScanLaunchGuard{Timeout: 30},
				},
			},
		},
	}
	assert.InDelta(t, 30, cfg.LaunchGuardTimeout(), 0)
}

func TestLaunchGuardTimeout_NegativeDisablesTimeout(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	cfg.SetLaunchGuardTimeout(-1)
	assert.InDelta(t, -1, cfg.LaunchGuardTimeout(), 0)
}

func TestLaunchGuardSettersAndGetters(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}

	assert.False(t, cfg.LaunchGuardEnabled())
	assert.False(t, cfg.LaunchGuardRequireConfirm())

	cfg.SetLaunchGuard(true)
	cfg.SetLaunchGuardRequireConfirm(true)

	assert.True(t, cfg.LaunchGuardEnabled())
	assert.True(t, cfg.LaunchGuardRequireConfirm())

	cfg.SetLaunchGuard(false)
	assert.False(t, cfg.LaunchGuardEnabled())
}

func TestLaunchGuardDelay_DefaultZero(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	assert.InDelta(t, 0, cfg.LaunchGuardDelay(), 0)
}

func TestLaunchGuardDelay_CustomValue(t *testing.T) {
	t.Parallel()

	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Scan: ReadersScan{
					LaunchGuard: ScanLaunchGuard{
						Timeout: 15,
						Delay:   5,
					},
				},
			},
		},
	}
	assert.InDelta(t, 5, cfg.LaunchGuardDelay(), 0)
}

func TestLaunchGuardDelay_ClampedWhenExceedsTimeout(t *testing.T) {
	t.Parallel()

	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Scan: ReadersScan{
					LaunchGuard: ScanLaunchGuard{
						Timeout: 10,
						Delay:   10,
					},
				},
			},
		},
	}
	assert.InDelta(t, 5, cfg.LaunchGuardDelay(), 0)
}

func TestLaunchGuardDelay_ClampedWithDefaultTimeout(t *testing.T) {
	t.Parallel()

	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Scan: ReadersScan{
					LaunchGuard: ScanLaunchGuard{
						Delay: 20,
					},
				},
			},
		},
	}
	// timeout defaults to 15, delay 20 >= 15, so clamped to 15/2 = 7.5
	assert.InDelta(t, 7.5, cfg.LaunchGuardDelay(), 0)
}

func TestLaunchGuardDelay_NegativeTimeoutReturnsZero(t *testing.T) {
	t.Parallel()

	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Scan: ReadersScan{
					LaunchGuard: ScanLaunchGuard{
						Timeout: -1,
						Delay:   5,
					},
				},
			},
		},
	}
	assert.InDelta(t, 0, cfg.LaunchGuardDelay(), 0)
}

func TestLaunchGuardDelay_SetterAndGetter(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	cfg.SetLaunchGuardTimeout(20)
	cfg.SetLaunchGuardDelay(8)
	assert.InDelta(t, 8, cfg.LaunchGuardDelay(), 0)
}

func TestScanModeForReader(t *testing.T) {
	t.Parallel()

	newCfg := func(globalMode string) *Instance {
		return &Instance{
			vals: Values{
				Readers: Readers{
					Scan: ReadersScan{Mode: globalMode},
					Connect: []ReadersConnect{
						{Driver: "pn532", Path: "/dev/ttyUSB0"},
						{Driver: "pn532", Path: "/dev/ttyUSB1", ScanMode: ScanModeHold},
						{Driver: "simple_serial", Path: "/dev/ttyACM0", ScanMode: ScanModeTap},
						{Driver: "opticaldrive", Path: "/dev/sr0", ScanMode: "sideways"},
						{Driver: "pn532_uart", Path: "/dev/ttyUSB2", ScanMode: ScanModeHold},
					},
					Drivers: map[string]DriverConfig{
						"pn532":         {ScanMode: ScanModeTap},
						"opticaldrive":  {ScanMode: ScanModeHold},
						"simpleserial":  {ScanMode: ScanModeHold},
						"acr122pcsc":    {ScanMode: ""},
						"externaldrive": {ScanMode: "HOLD"},
						"libnfcacr122":  {ScanMode: ScanModeHold},
					},
				},
			},
		}
	}

	tests := []struct {
		name       string
		globalMode string
		path       string
		want       string
		driverIDs  []string
	}{
		{
			name:       "connect entry overrides driver and global",
			globalMode: ScanModeTap,
			driverIDs:  []string{"pn532"},
			path:       "/dev/ttyUSB1",
			want:       ScanModeHold,
		},
		{
			name:       "driver applies when connect entry sets nothing",
			globalMode: ScanModeHold,
			driverIDs:  []string{"pn532"},
			path:       "/dev/ttyUSB0",
			want:       ScanModeTap,
		},
		{
			name:       "connect entry matches underscored driver key",
			globalMode: ScanModeHold,
			driverIDs:  []string{"simpleserial"},
			path:       "/dev/ttyACM0",
			want:       ScanModeTap,
		},
		{
			name:       "driver key normalizes against underscored config key",
			globalMode: ScanModeTap,
			driverIDs:  []string{"simple_serial"},
			path:       "/dev/ttyACM9",
			want:       ScanModeHold,
		},
		{
			name:       "unmatched path falls through to driver",
			globalMode: ScanModeTap,
			driverIDs:  []string{"opticaldrive"},
			path:       "/dev/sr9",
			want:       ScanModeHold,
		},
		{
			name:       "unrecognised connect value falls through to driver",
			globalMode: ScanModeTap,
			driverIDs:  []string{"opticaldrive"},
			path:       "/dev/sr0",
			want:       ScanModeHold,
		},
		{
			name:       "empty driver value falls through to global",
			globalMode: ScanModeHold,
			driverIDs:  []string{"acr122pcsc"},
			path:       "/dev/acr",
			want:       ScanModeHold,
		},
		{
			name:       "driver value is case insensitive",
			globalMode: ScanModeTap,
			driverIDs:  []string{"externaldrive"},
			path:       "/mnt/usb",
			want:       ScanModeHold,
		},
		{
			name:       "unknown driver falls through to global",
			globalMode: ScanModeHold,
			driverIDs:  []string{"mqtt"},
			path:       "broker:1883",
			want:       ScanModeHold,
		},
		{
			name:       "empty global mode defaults to tap",
			globalMode: "",
			driverIDs:  []string{"mqtt"},
			path:       "broker:1883",
			want:       ScanModeTap,
		},
		{
			name:       "unrecognised global mode defaults to tap",
			globalMode: "sideways",
			driverIDs:  []string{"mqtt"},
			path:       "broker:1883",
			want:       ScanModeTap,
		},
		{
			// A reader opens under whichever spelling the config used, so an
			// entry written with an alias has to reach it too.
			name:       "connect entry written with a driver alias",
			globalMode: ScanModeTap,
			driverIDs:  []string{"pn532", "pn532uart", "pn532_uart", "pn532i2c"},
			path:       "/dev/ttyUSB2",
			want:       ScanModeHold,
		},
		{
			// libnfc in ACR122 mode reports a canonical ID its own alias list
			// does not contain, so matching on the alias list alone loses it.
			name:       "driver entry written with the canonical ID",
			globalMode: ScanModeTap,
			driverIDs:  []string{"libnfcacr122", "acr122usb", "acr122_usb"},
			path:       "/dev/acr122",
			want:       ScanModeHold,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := newCfg(tt.globalMode)
			assert.Equal(t, tt.want, cfg.ScanModeForReader(tt.driverIDs, tt.path))
			assert.Equal(t, tt.want == ScanModeHold,
				cfg.HoldModeEnabledForReader(tt.driverIDs, tt.path))
		})
	}
}

// A reader answers to several driver IDs, so more than one [readers.drivers.<id>]
// entry can name it. The driver table is a map, so resolving by iterating it
// picked a winner at random: the same config answered hold on some calls and tap
// on others. Resolution follows the reader's own ID order instead.
func TestScanModeForReaderResolvesConflictingDriverEntriesDeterministically(t *testing.T) {
	t.Parallel()

	// Every ID a PN532 answers to, canonical first, as readers.DriverIDs orders them.
	pn532IDs := []string{"pn532", "pn532uart", "pn532i2c", "pn532spi"}

	t.Run("the canonical entry wins over an alias entry", func(t *testing.T) {
		t.Parallel()

		cfg := &Instance{
			vals: Values{
				Readers: Readers{
					Scan: ReadersScan{Mode: ScanModeTap},
					Drivers: map[string]DriverConfig{
						"pn532":      {ScanMode: ScanModeTap},
						"pn532_uart": {ScanMode: ScanModeHold},
						"pn532i2c":   {ScanMode: ScanModeHold},
					},
				},
			},
		}

		for range 100 {
			assert.Equal(t, ScanModeTap, cfg.ScanModeForReader(pn532IDs, "/dev/ttyUSB0"))
			assert.False(t, cfg.HoldModeEnabledForReader(pn532IDs, "/dev/ttyUSB0"))
		}
	})

	t.Run("an alias entry applies when the canonical entry sets nothing", func(t *testing.T) {
		t.Parallel()

		cfg := &Instance{
			vals: Values{
				Readers: Readers{
					Scan: ReadersScan{Mode: ScanModeTap},
					Drivers: map[string]DriverConfig{
						"pn532":      {ScanMode: ""},
						"pn532_uart": {ScanMode: ScanModeHold},
					},
				},
			},
		}

		for range 100 {
			assert.Equal(t, ScanModeHold, cfg.ScanModeForReader(pn532IDs, "/dev/ttyUSB0"))
			assert.True(t, cfg.HoldModeEnabledForReader(pn532IDs, "/dev/ttyUSB0"))
		}
	})

	t.Run("two keys that normalize alike answer the same way every call", func(t *testing.T) {
		t.Parallel()

		cfg := &Instance{
			vals: Values{
				Readers: Readers{
					Scan: ReadersScan{Mode: ScanModeTap},
					Drivers: map[string]DriverConfig{
						"pn532":   {ScanMode: ScanModeTap},
						"PN532":   {ScanMode: ScanModeHold},
						"pn_5_32": {ScanMode: ScanModeHold},
					},
				},
			},
		}

		first := cfg.ScanModeForReader(pn532IDs, "/dev/ttyUSB0")
		for range 100 {
			assert.Equal(t, first, cfg.ScanModeForReader(pn532IDs, "/dev/ttyUSB0"))
			assert.Equal(t, first == ScanModeHold, cfg.HoldModeEnabledForReader(pn532IDs, "/dev/ttyUSB0"))
		}
	})
}

// Resolving a per-reader override must never write back to the global setting,
// which stays the single value the settings API reads and writes.
func TestScanModeForReaderLeavesGlobalUntouched(t *testing.T) {
	t.Parallel()

	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Scan:    ReadersScan{Mode: ScanModeTap},
				Connect: []ReadersConnect{{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: ScanModeHold}},
				Drivers: map[string]DriverConfig{"opticaldrive": {ScanMode: ScanModeHold}},
			},
		},
	}

	for range 5 {
		cfg.ScanModeForReader([]string{"pn532"}, "/dev/ttyUSB0")
		cfg.ScanModeForReader([]string{"opticaldrive"}, "/dev/sr0")
		cfg.HoldModeEnabledForReader([]string{"pn532"}, "/dev/ttyUSB0")
	}

	assert.Equal(t, ScanModeTap, cfg.ReadersScan().Mode)
	assert.False(t, cfg.HoldModeEnabled())
	assert.True(t, cfg.TapModeEnabled())
}

func TestScanModeTOMLRoundTrip(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	configDir := filepath.Join(t.TempDir(), "zaparoo")
	cfg, err := NewConfigWithFs(configDir, BaseDefaults, fs)
	require.NoError(t, err)

	require.NoError(t, cfg.LoadTOML(`
[readers.scan]
mode = "tap"

[readers.drivers.opticaldrive]
scan_mode = "hold"

[[readers.connect]]
driver = "pn532"
path = "/dev/ttyUSB1"
scan_mode = "hold"
`))

	require.NoError(t, cfg.Save())
	require.NoError(t, cfg.Load())

	assert.Equal(t, ScanModeTap, cfg.ReadersScan().Mode)
	assert.Equal(t, ScanModeHold, cfg.ScanModeForReader([]string{"opticaldrive"}, "/dev/sr0"))
	assert.Equal(t, ScanModeHold, cfg.ScanModeForReader([]string{"pn532"}, "/dev/ttyUSB1"))
	assert.Equal(t, ScanModeTap, cfg.ScanModeForReader([]string{"pn532"}, "/dev/ttyUSB0"))
}

// TapModeEnabled and GlobalScanMode read the same setting and must agree.
// Exact matching made "TAP" report neither tap nor hold, and an unrecognised
// value report hold while GlobalScanMode fell back to tap.
func TestTapModeEnabled_MatchesGlobalScanMode(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"", "tap", "TAP", " tap ", "hold", "HOLD", "sideways"} {
		cfg, err := NewConfig(t.TempDir(), BaseDefaults)
		require.NoError(t, err)
		cfg.SetScanMode(mode)

		assert.Equal(t, cfg.GlobalScanMode() == ScanModeTap, cfg.TapModeEnabled(),
			"TapModeEnabled disagrees with GlobalScanMode for %q", mode)
		assert.Equal(t, cfg.GlobalScanMode() == ScanModeHold, cfg.HoldModeEnabled(),
			"HoldModeEnabled disagrees with GlobalScanMode for %q", mode)
	}
}

// A driver ID is something a user types into a config file, so it is matched
// the way the rest of the file's identifiers are: neither case nor underscores
// are part of the name. Only underscores were folded before, so a
// [readers.drivers.PN532] section, or a connect entry naming "PN532", silently
// matched nothing at all.
func TestDriverIDMatchingIsCaseInsensitive(t *testing.T) {
	t.Parallel()

	newCfg := func(t *testing.T, toml string) *Instance {
		t.Helper()
		fs := afero.NewMemMapFs()
		cfg, err := NewConfigWithFs(filepath.Join(t.TempDir(), "zaparoo"), BaseDefaults, fs)
		require.NoError(t, err)
		require.NoError(t, cfg.LoadTOML(toml))
		return cfg
	}

	t.Run("drivers section key", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[readers.scan]
mode = "tap"

[readers.drivers.PN532]
scan_mode = "hold"
`)
		assert.Equal(t, ScanModeHold, cfg.ScanModeForReader([]string{"pn532"}, "/dev/ttyUSB0"))
	})

	t.Run("drivers section key with case and an underscore", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[readers.scan]
mode = "tap"

[readers.drivers.Simple_Serial]
scan_mode = "hold"
`)
		assert.Equal(t, ScanModeHold, cfg.ScanModeForReader([]string{"simpleserial"}, "/dev/ttyACM0"))
	})

	t.Run("connect entry driver", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[readers.scan]
mode = "tap"

[[readers.connect]]
driver = "PN532"
path = "/dev/ttyUSB0"
scan_mode = "hold"
`)
		assert.Equal(t, ScanModeHold, cfg.ScanModeForReader([]string{"pn532"}, "/dev/ttyUSB0"))
	})

	// The enabled/auto-detect lookups read the same key, so they have to agree
	// with the scan-mode lookup about which section names which driver.
	t.Run("enabled lookup", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[readers.drivers.PN532]
enabled = false
`)
		driver := DriverInfo{ID: "pn532", DefaultEnabled: true}
		assert.False(t, cfg.IsReaderEnabled(driver, ReaderEnableContextCandidate),
			"a mixed-case drivers key must disable the driver it names")
	})

	t.Run("auto-detect lookup", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[readers.drivers.PN532]
auto_detect = false
`)
		driver := DriverInfo{ID: "pn532", DefaultEnabled: true, DefaultAutoDetect: true}
		assert.False(t, cfg.IsReaderEnabled(driver, ReaderEnableContextAutoDetect),
			"a mixed-case drivers key must stop the driver it names auto-detecting")
	})
}

func TestConnectionStringFoldsCase(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "pn532:/dev/ttyUSB0",
		ReadersConnect{Driver: "PN532", Path: "/dev/ttyUSB0"}.ConnectionString())
	assert.Equal(t, "simpleserial:/dev/ttyACM0",
		ReadersConnect{Driver: "Simple_Serial", Path: "/dev/ttyACM0"}.ConnectionString())
}

// The ccid driver replaced acr122pcsc. Config written for the old driver has to
// keep meaning what it meant.
func TestReplacedDriverSettingsApplyToItsSuccessor(t *testing.T) {
	t.Parallel()
	ccid := DriverInfo{ID: "ccid", DefaultEnabled: true, DefaultAutoDetect: true}

	newCfg := func(t *testing.T, toml string) *Instance {
		t.Helper()
		fs := afero.NewMemMapFs()
		cfg, err := NewConfigWithFs(filepath.Join(t.TempDir(), "zaparoo"), BaseDefaults, fs)
		require.NoError(t, err)
		require.NoError(t, cfg.LoadTOML(toml))
		return cfg
	}

	t.Run("no config uses the defaults", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, "")
		assert.True(t, cfg.IsReaderEnabled(ccid, ReaderEnableContextCandidate))
		assert.True(t, cfg.IsReaderEnabled(ccid, ReaderEnableContextAutoDetect))
	})

	t.Run("old driver disabled", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[readers.drivers.acr122pcsc]
enabled = false
`)
		assert.False(t, cfg.IsReaderEnabled(ccid, ReaderEnableContextCandidate),
			"an install that turned the old driver off must not find the new one on")
		assert.False(t, cfg.IsReaderEnabled(ccid, ReaderEnableContextManualConnect))
		assert.False(t, cfg.IsReaderEnabled(ccid, ReaderEnableContextAutoDetect))
	})

	t.Run("old driver auto-detect off, legacy spelling", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[readers.drivers.acr122_pcsc]
auto_detect = false
`)
		assert.True(t, cfg.IsReaderEnabled(ccid, ReaderEnableContextCandidate))
		assert.False(t, cfg.IsReaderEnabled(ccid, ReaderEnableContextAutoDetect))
	})

	t.Run("the new driver's own entry wins", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[readers.drivers.acr122pcsc]
enabled = false
auto_detect = false

[readers.drivers.ccid]
enabled = true
`)
		assert.True(t, cfg.IsReaderEnabled(ccid, ReaderEnableContextCandidate))
		assert.False(t, cfg.IsReaderEnabled(ccid, ReaderEnableContextAutoDetect),
			"a setting the new entry leaves out still comes from the old one")
	})

	t.Run("a connection written for the old driver keeps a default-off driver a candidate", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[[readers.connect]]
driver = "acr122_pcsc"
path = "ACS ACR122 0"
`)
		off := DriverInfo{ID: "ccid"}
		assert.True(t, cfg.IsReaderEnabled(off, ReaderEnableContextCandidate))
	})

	t.Run("other drivers are not affected", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[readers.drivers.acr122pcsc]
enabled = false
`)
		pn532 := DriverInfo{ID: "pn532", DefaultEnabled: true, DefaultAutoDetect: true}
		assert.True(t, cfg.IsReaderEnabled(pn532, ReaderEnableContextAutoDetect))
	})

	t.Run("scan mode set on the old driver reaches the new one", func(t *testing.T) {
		t.Parallel()
		cfg := newCfg(t, `
[readers.drivers.acr122pcsc]
scan_mode = "hold"
`)
		assert.Equal(t, ScanModeHold,
			cfg.ScanModeForReader([]string{"ccid", "acr122pcsc", "acr122_pcsc"}, "ACS ACR122 0"))
	})
}

func TestReaderFeatures(t *testing.T) {
	t.Parallel()

	none := []string{}
	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Connect: []ReadersConnect{
					{Driver: "pn532", Path: "/dev/ttyUSB0"},
					{Driver: "pn532", Path: "/dev/ttyUSB1", Features: &none},
					{Driver: "pn532_uart", Path: "/dev/ttyUSB2", Features: &[]string{" FeliCa ", "bogus"}},
					{Driver: "pn532", Path: "/dev/ttyUSB3", Features: &[]string{"felica"}},
					{Driver: "pn532", Path: "/dev/ttyUSB3", Features: &none},
				},
				Drivers: map[string]DriverConfig{
					"pn532":         {Features: &[]string{"felica", "FELICA"}},
					"libnfcacr122":  {Features: &[]string{"felica"}},
					"libnfc_acr122": {Features: &none},
				},
			},
		},
	}

	tests := []struct {
		name      string
		path      string
		driverIDs []string
		want      []string
	}{
		{
			name:      "connect entry without features inherits the driver's",
			driverIDs: []string{"pn532"},
			path:      "/dev/ttyUSB0",
			want:      []string{ReaderFeatureFeliCa},
		},
		{
			name:      "empty connect list turns features off",
			driverIDs: []string{"pn532"},
			path:      "/dev/ttyUSB1",
			want:      nil,
		},
		{
			name:      "connect entry under an alias, unknown names dropped",
			driverIDs: []string{"pn532", "pn532_uart"},
			path:      "/dev/ttyUSB2",
			want:      []string{ReaderFeatureFeliCa},
		},
		{
			name:      "first matching connect entry wins",
			driverIDs: []string{"pn532"},
			path:      "/dev/ttyUSB3",
			want:      []string{ReaderFeatureFeliCa},
		},
		{
			name:      "reader with no connect entry uses the driver's",
			driverIDs: []string{"pn532"},
			path:      "/dev/ttyUSB9",
			want:      []string{ReaderFeatureFeliCa},
		},
		{
			// "libnfc_acr122" sorts before "libnfcacr122", so its empty list
			// wins on every call.
			name:      "conflicting driver keys resolve on the key",
			driverIDs: []string{"libnfc_acr122"},
			path:      "",
			want:      nil,
		},
		{
			name:      "no entry at all",
			driverIDs: []string{"simple_serial"},
			path:      "/dev/ttyACM0",
			want:      nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, cfg.ReaderFeatures(tt.driverIDs, tt.path))
			assert.Equal(t, len(tt.want) > 0,
				cfg.HasReaderFeature(tt.driverIDs, tt.path, ReaderFeatureFeliCa))
		})
	}
}

func TestReaderFeatures_LoadAndSaveKeepEmptyList(t *testing.T) {
	t.Parallel()

	memFs := afero.NewMemMapFs()
	cfg, err := NewConfigWithFs("/config", BaseDefaults, memFs)
	require.NoError(t, err)
	require.NoError(t, cfg.LoadTOML(`
[readers.drivers.pn532]
features = ["felica", "nonsense"]

[[readers.connect]]
driver = "pn532"
path = "/dev/ttyUSB0"
features = []

[[readers.connect]]
driver = "pn532"
path = "/dev/ttyUSB1"
`))

	check := func() {
		t.Helper()
		assert.Empty(t, cfg.ReaderFeatures([]string{"pn532"}, "/dev/ttyUSB0"))
		assert.Equal(t, []string{ReaderFeatureFeliCa}, cfg.ReaderFeatures([]string{"pn532"}, "/dev/ttyUSB1"))
	}
	check()

	require.NoError(t, cfg.Save())
	require.NoError(t, cfg.Load())
	check()
}

func TestReaderReceiverGain(t *testing.T) {
	t.Parallel()

	memFs := afero.NewMemMapFs()
	cfg, err := NewConfigWithFs("/config", BaseDefaults, memFs)
	require.NoError(t, err)
	pn532 := []string{"pn532", "pn532i2c"}
	assert.Zero(t, cfg.ReaderReceiverGain(pn532, "/dev/i2c-1"))

	require.NoError(t, cfg.LoadTOML(`
[readers.drivers.pn532]
receiver_gain = 33

[[readers.connect]]
driver = "pn532_i2c"
path = "/dev/i2c-1"
receiver_gain = 23

[[readers.connect]]
driver = "pn532"
path = "/dev/ttyUSB0"
`))

	check := func() {
		t.Helper()
		assert.Equal(t, 23, cfg.ReaderReceiverGain(pn532, "/dev/i2c-1"), "the reader's own value")
		assert.Equal(t, 33, cfg.ReaderReceiverGain(pn532, "/dev/ttyUSB0"), "inherits the driver's")
		assert.Equal(t, 33, cfg.ReaderReceiverGain(pn532, "/dev/ttyUSB9"), "found by auto-detect")
		assert.Zero(t, cfg.ReaderReceiverGain([]string{"acr122pcsc"}, "/dev/i2c-1"))
	}
	check()

	require.NoError(t, cfg.Save())
	require.NoError(t, cfg.Load())
	check()
}

func TestReaderReceiverGain_FollowsTheEntryInUse(t *testing.T) {
	t.Parallel()

	cfg, err := NewConfigWithFs("/config", BaseDefaults, afero.NewMemMapFs())
	require.NoError(t, err)
	require.NoError(t, cfg.LoadTOML(`
[readers.drivers.pn532]
receiver_gain = 33

[[readers.connect]]
driver = "pn532"
path = "/dev/a"
enabled = false
receiver_gain = 23

[[readers.connect]]
driver = "pn532"
path = "/dev/b"

[[readers.connect]]
driver = "pn532"
path = "/dev/b"
receiver_gain = 48
`))

	assert.Equal(t, 33, cfg.ReaderReceiverGain([]string{"pn532"}, "/dev/a"), "a disabled entry opens nothing")
	assert.Equal(t, 33, cfg.ReaderReceiverGain([]string{"pn532"}, "/dev/b"), "a second entry for a path is ignored")
}

func TestNormalizeReaderFeature(t *testing.T) {
	t.Parallel()
	assert.Equal(t, ReaderFeatureFeliCa, NormalizeReaderFeature(" FeliCa "))
	assert.Empty(t, NormalizeReaderFeature("felicia"))
	assert.Empty(t, NormalizeReaderFeature(""))
}

func TestReaderFeatures_EmptyDriverListSurvivesSave(t *testing.T) {
	t.Parallel()

	configDir := t.TempDir()
	cfg, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	require.NoError(t, cfg.LoadTOML(
		"[readers.drivers.libnfc_acr122]\nfeatures = []\n\n"+
			"[readers.drivers.libnfcacr122]\nfeatures = [\"felica\"]\n\n"+
			"[readers.drivers.pn532]\nauto_detect = true\n",
	))
	require.Empty(t, cfg.ReaderFeatures([]string{"libnfc_acr122"}, ""))
	require.NoError(t, cfg.Save())

	reloaded, err := NewConfig(configDir, BaseDefaults)
	require.NoError(t, err)
	assert.Empty(t, reloaded.ReaderFeatures([]string{"libnfc_acr122"}, ""))

	drivers := reloaded.Readers().Drivers
	require.NotNil(t, drivers["libnfc_acr122"].Features)
	assert.Empty(t, *drivers["libnfc_acr122"].Features)
	assert.Nil(t, drivers["pn532"].Features, "an unset list stays unset")
}

// Track mode belongs to a single connected reader. A driver table or the
// global mode set to track would stop every reader of that kind from running
// cards, so they keep rejecting it.
func TestTrackScanModeIsConnectOnly(t *testing.T) {
	t.Parallel()

	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Scan: ReadersScan{Mode: ScanModeTrack},
				Connect: []ReadersConnect{
					{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: "TRACK", Name: "slot1"},
					{Driver: "pn532", Path: "/dev/ttyUSB1"},
				},
				Drivers: map[string]DriverConfig{"opticaldrive": {ScanMode: ScanModeTrack}},
			},
		},
	}

	assert.Equal(t, ScanModeTrack, cfg.ScanModeForReader([]string{"pn532"}, "/dev/ttyUSB0"))
	assert.True(t, cfg.TrackModeForReader([]string{"pn532"}, "/dev/ttyUSB0"))
	assert.True(t, cfg.HasTrackReaders())

	assert.False(t, cfg.TrackModeForReader([]string{"pn532"}, "/dev/ttyUSB1"))
	assert.False(t, cfg.TrackModeForReader([]string{"opticaldrive"}, "/dev/sr0"))
	assert.NotEqual(t, ScanModeTrack, cfg.ScanModeForReader([]string{"opticaldrive"}, "/dev/sr0"))
	assert.NotEqual(t, ScanModeTrack, cfg.GlobalScanMode())
	assert.Empty(t, NormalizeScanMode(ScanModeTrack))
	assert.Equal(t, ScanModeTrack, NormalizeConnectScanMode(" Track "))
}

func TestHasTrackReadersFalseWithoutTrackEntry(t *testing.T) {
	t.Parallel()

	cfg := &Instance{vals: Values{Readers: Readers{Connect: []ReadersConnect{
		{Driver: "pn532", Path: "/dev/ttyUSB0", ScanMode: ScanModeHold},
	}}}}
	assert.False(t, cfg.HasTrackReaders())
	assert.False(t, cfg.TrackModeForReader([]string{"pn532"}, "/dev/ttyUSB0"))
}

func TestReaderName(t *testing.T) {
	t.Parallel()

	cfg := &Instance{vals: Values{Readers: Readers{Connect: []ReadersConnect{
		{Driver: "pn532_uart", Path: "/dev/ttyUSB0", Name: " slot1 "},
		{Driver: "pn532", Path: "/dev/ttyUSB1"},
	}}}}

	assert.Equal(t, "slot1", cfg.ReaderName([]string{"pn532", "pn532_uart"}, "/dev/ttyUSB0"))
	assert.Empty(t, cfg.ReaderName([]string{"pn532"}, "/dev/ttyUSB1"))
	assert.Empty(t, cfg.ReaderName([]string{"pn532"}, "/dev/ttyUSB9"))
}

func TestValidReaderName(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"slot1", "Slot-2", "cab_a.left", strings.Repeat("a", 64)} {
		assert.True(t, ValidReaderName(name), name)
	}
	for _, name := range []string{"", "slot 1", "slot,2", "slot/3", "slot?x", "é", strings.Repeat("a", 65)} {
		assert.False(t, ValidReaderName(name), name)
	}
}

func TestReaderConnectNameTOMLRoundTrip(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	configDir := filepath.Join(t.TempDir(), "zaparoo")
	cfg, err := NewConfigWithFs(configDir, BaseDefaults, fs)
	require.NoError(t, err)

	require.NoError(t, cfg.LoadTOML(`
[[readers.connect]]
driver = "pn532"
path = "/dev/ttyUSB1"
scan_mode = "track"
name = "slot1"
`))
	require.NoError(t, cfg.Save())
	require.NoError(t, cfg.Load())

	assert.True(t, cfg.TrackModeForReader([]string{"pn532"}, "/dev/ttyUSB1"))
	assert.Equal(t, "slot1", cfg.ReaderName([]string{"pn532"}, "/dev/ttyUSB1"))
}

func TestDriverRotation(t *testing.T) {
	t.Parallel()

	cfg := &Instance{
		vals: Values{
			Readers: Readers{
				Drivers: map[string]DriverConfig{
					"zapdisplay":    {Rotation: RotationHalf},
					"tty2oled":      {Enabled: boolPtr(true)},
					"Simple_Serial": {Rotation: RotationQuarter},
					"nonsense":      {Rotation: 45},
				},
			},
		},
	}

	assert.Equal(t, RotationHalf, cfg.DriverRotation("zapdisplay"))
	assert.Equal(t, RotationNone, cfg.DriverRotation("tty2oled"), "a driver section with no rotation means none")
	assert.Equal(t, RotationNone, cfg.DriverRotation("absent"), "an unconfigured driver means none")

	// Driver IDs are matched the same way the enable rules match them.
	assert.Equal(t, RotationQuarter, cfg.DriverRotation("simpleserial"))

	// Returned as written: only the driver knows which angles its panel can do,
	// so it reports a typo and an impossible angle the same way.
	assert.Equal(t, 45, cfg.DriverRotation("nonsense"))
}

func TestDriverRotationIsStableAcrossSpellings(t *testing.T) {
	t.Parallel()

	cfg := &Instance{vals: Values{Readers: Readers{Drivers: map[string]DriverConfig{
		"tty2oled":  {Rotation: RotationHalf},
		"TTY2OLED":  {Enabled: boolPtr(true)},
		"tty2_oled": {Rotation: RotationQuarter},
	}}}}

	// Map order changes from one range to the next, so one lookup proves nothing.
	for range 50 {
		assert.Equal(t, RotationQuarter, cfg.DriverRotation("tty2oled"))
	}
}

func TestIsValidRotation(t *testing.T) {
	t.Parallel()

	for _, degrees := range []int{RotationNone, RotationQuarter, RotationHalf, RotationThreeQtr} {
		assert.True(t, IsValidRotation(degrees))
	}
	for _, degrees := range []int{-90, 45, 1, 360} {
		assert.False(t, IsValidRotation(degrees))
	}
}
