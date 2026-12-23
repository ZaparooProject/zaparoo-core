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
	"strings"
	"testing"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPreserveRestoreOverrides(t *testing.T) {
	t.Parallel()
	source := []byte(`[service]
device_id = "source-device"
api_port = 7497

[future]
value = "preserved"
`)
	data, err := PreserveRestoreOverrides(source, "destination-device", false, false)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(data), configHeader))
	assert.Contains(t, string(data), `device_id = 'destination-device'`)
	assert.NotContains(t, string(data), "source-device")
	assert.Contains(t, string(data), "[future]")
	assert.Contains(t, string(data), `value = 'preserved'`)
	assert.Contains(t, string(data), "encryption = false")

	data, err = PreserveRestoreOverrides(source, "destination-device", true, false)
	require.NoError(t, err)
	assert.Contains(t, string(data), "encryption = true")

	// A backup made with encryption on must not lock down a destination
	// that has it off. False remains explicit for true-default platforms.
	data, err = PreserveRestoreOverrides([]byte("[service]\nencryption = true\n"), "dest", false, false)
	require.NoError(t, err)
	assert.Contains(t, string(data), "encryption = false")

	// No destination device ID: leave it unset so the next Save
	// generates one, and never keep the source's identity.
	data, err = PreserveRestoreOverrides(source, "", false, false)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "device_id")
	assert.NotContains(t, string(data), "source-device")
}

func TestPreserveRestoreOverrides_LibrarySyncStaysTheDevices(t *testing.T) {
	t.Parallel()

	// A backup taken with Library sync off must not turn it off here.
	data, err := PreserveRestoreOverrides([]byte("[library]\nsync = false\n"), "dest", false, true)
	require.NoError(t, err)
	assert.Contains(t, string(data), "sync = true")

	data, err = PreserveRestoreOverrides([]byte("[service]\napi_port = 7497\n"), "dest", false, true)
	require.NoError(t, err)
	assert.Contains(t, string(data), "[library]")
	assert.Contains(t, string(data), "sync = true")

	// A backup taken with it on must not grant consent this device never gave.
	data, err = PreserveRestoreOverrides([]byte("[library]\nsync = true\n"), "dest", false, false)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "sync")
	assert.NotContains(t, string(data), "[library]")
}

func TestServiceHooks(t *testing.T) {
	t.Parallel()

	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(`[service]
on_boot = "**echo:boot"
on_ready = "**echo:ready"
on_client_connect = "**echo:connect"
on_client_disconnect = "**echo:disconnect"
`))

	assert.Equal(t, "**echo:boot", cfg.ServiceOnBoot())
	assert.Equal(t, "**echo:ready", cfg.ServiceOnReady())
	assert.Equal(t, "**echo:connect", cfg.ServiceOnClientConnect())
	assert.Equal(t, "**echo:disconnect", cfg.ServiceOnClientDisconnect())
}

func TestDiscoveryEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		enabled *bool
		name    string
		want    bool
	}{
		{
			name:    "nil returns true (default enabled)",
			enabled: nil,
			want:    true,
		},
		{
			name:    "true returns true",
			enabled: boolPtr(true),
			want:    true,
		},
		{
			name:    "false returns false",
			enabled: boolPtr(false),
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Service: Service{
						Discovery: Discovery{
							Enabled: tt.enabled,
						},
					},
				},
			}

			got := inst.DiscoveryEnabled()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestBLEEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		enabled *bool
		name    string
		want    bool
	}{
		{name: "nil returns true (default enabled)", enabled: nil, want: true},
		{name: "true returns true", enabled: boolPtr(true), want: true},
		{name: "false returns false", enabled: boolPtr(false), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Service: Service{
						BLE: BLE{Enabled: tt.enabled},
					},
				},
			}

			assert.Equal(t, tt.want, inst.BLEEnabled())
		})
	}
}

func TestSetBLEEnabled(t *testing.T) {
	t.Parallel()

	inst := &Instance{}
	assert.True(t, inst.BLEEnabled(), "on unless turned off")
	inst.SetBLEEnabled(false)
	assert.False(t, inst.BLEEnabled())
	inst.SetBLEEnabled(true)
	assert.True(t, inst.BLEEnabled())
}

func TestBLEName(t *testing.T) {
	t.Parallel()

	inst := &Instance{}
	assert.Empty(t, inst.BLEName(), "unset name falls back to the discovery name")

	inst = &Instance{vals: Values{Service: Service{BLE: BLE{Name: "Lounge MiSTer"}}}}
	assert.Equal(t, "Lounge MiSTer", inst.BLEName())

	inst.SetBLEName("Den")
	assert.Equal(t, "Den", inst.BLEName())
}

func TestDiscoveryInstanceName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		instanceName string
		name         string
		want         string
	}{
		{
			name:         "empty string returns empty",
			instanceName: "",
			want:         "",
		},
		{
			name:         "custom name is returned",
			instanceName: "Living Room MiSTer",
			want:         "Living Room MiSTer",
		},
		{
			name:         "simple hostname",
			instanceName: "my-device",
			want:         "my-device",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Service: Service{
						Discovery: Discovery{
							InstanceName: tt.instanceName,
						},
					},
				},
			}

			got := inst.DiscoveryInstanceName()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDeviceID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		deviceID string
		name     string
		want     string
	}{
		{
			name:     "empty string returns empty",
			deviceID: "",
			want:     "",
		},
		{
			name:     "uuid is returned",
			deviceID: "550e8400-e29b-41d4-a716-446655440000",
			want:     "550e8400-e29b-41d4-a716-446655440000",
		},
		{
			name:     "short id is returned",
			deviceID: "abc123",
			want:     "abc123",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Service: Service{
						DeviceID: tt.deviceID,
					},
				},
			}

			got := inst.DeviceID()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestIsValidAPIPort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		port int
		want bool
	}{
		{"min valid", MinAPIPort, true},
		{"max valid", MaxAPIPort, true},
		{"typical high port", 8080, true},
		{"default port", DefaultAPIPort, true},
		{"below min", MinAPIPort - 1, false},
		{"privileged port 80", 80, false},
		{"privileged port 443", 443, false},
		{"zero", 0, false},
		{"negative", -1, false},
		{"above max", MaxAPIPort + 1, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := isValidAPIPort(tt.port)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAPIPort_Validation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		apiPort *int
		name    string
		want    int
	}{
		{
			name:    "nil returns default",
			apiPort: nil,
			want:    DefaultAPIPort,
		},
		{
			name:    "valid port 8080",
			apiPort: intPtr(8080),
			want:    8080,
		},
		{
			name:    "minimum valid port",
			apiPort: intPtr(MinAPIPort),
			want:    MinAPIPort,
		},
		{
			name:    "maximum valid port",
			apiPort: intPtr(MaxAPIPort),
			want:    MaxAPIPort,
		},
		{
			name:    "privileged port 80 returns default",
			apiPort: intPtr(80),
			want:    DefaultAPIPort,
		},
		{
			name:    "privileged port 443 returns default",
			apiPort: intPtr(443),
			want:    DefaultAPIPort,
		},
		{
			name:    "negative port returns default",
			apiPort: intPtr(-1),
			want:    DefaultAPIPort,
		},
		{
			name:    "port over max returns default",
			apiPort: intPtr(MaxAPIPort + 1),
			want:    DefaultAPIPort,
		},
		{
			name:    "zero port (random, programmatic only)",
			apiPort: intPtr(0),
			want:    0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Service: Service{
						APIPort: tt.apiPort,
					},
				},
			}

			got := inst.APIPort()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSetAPIPort_Validation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		port      int
		wantErr   bool
		wantValue int
	}{
		{
			name:      "valid port 8080",
			port:      8080,
			wantErr:   false,
			wantValue: 8080,
		},
		{
			name:      "minimum valid port",
			port:      MinAPIPort,
			wantErr:   false,
			wantValue: MinAPIPort,
		},
		{
			name:      "maximum valid port",
			port:      MaxAPIPort,
			wantErr:   false,
			wantValue: MaxAPIPort,
		},
		{
			name:    "privileged port 80 rejected",
			port:    80,
			wantErr: true,
		},
		{
			name:    "negative port rejected",
			port:    -1,
			wantErr: true,
		},
		{
			name:    "port over max rejected",
			port:    MaxAPIPort + 1,
			wantErr: true,
		},
		{
			name:    "zero port rejected",
			port:    0,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{},
			}

			err := inst.SetAPIPort(tt.port)

			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, inst.vals.Service.APIPort)
			} else {
				require.NoError(t, err)
				require.NotNil(t, inst.vals.Service.APIPort)
				assert.Equal(t, tt.wantValue, *inst.vals.Service.APIPort)
			}
		})
	}
}

func TestAPIListen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		apiListen string
		apiPort   *int
		want      string
	}{
		{
			name:      "empty uses all interfaces with default port",
			apiListen: "",
			apiPort:   nil,
			want:      ":7497",
		},
		{
			name:      "empty with custom port",
			apiListen: "",
			apiPort:   intPtr(8080),
			want:      ":8080",
		},
		{
			name:      "IPv4 host combines with default port",
			apiListen: "127.0.0.1",
			apiPort:   nil,
			want:      "127.0.0.1:7497",
		},
		{
			name:      "IPv4 host combines with custom port",
			apiListen: "127.0.0.1",
			apiPort:   intPtr(9000),
			want:      "127.0.0.1:9000",
		},
		{
			name:      "IPv6 host combines with port",
			apiListen: "::1",
			apiPort:   intPtr(8080),
			want:      "[::1]:8080",
		},
		{
			name:      "bind all IPv4 interfaces",
			apiListen: "0.0.0.0",
			apiPort:   intPtr(9000),
			want:      "0.0.0.0:9000",
		},
		{
			name:      "bind all IPv6 interfaces",
			apiListen: "::",
			apiPort:   intPtr(9000),
			want:      "[::]:9000",
		},
		{
			name:      "localhost hostname",
			apiListen: "localhost",
			apiPort:   nil,
			want:      "localhost:7497",
		},
		{
			name:      "localhost with custom port",
			apiListen: "localhost",
			apiPort:   intPtr(9000),
			want:      "localhost:9000",
		},
		{
			name:      "custom hostname",
			apiListen: "myserver.local",
			apiPort:   intPtr(8080),
			want:      "myserver.local:8080",
		},
		{
			name:      "host:port format is rejected, falls back",
			apiListen: "127.0.0.1:9000",
			apiPort:   nil,
			want:      ":7497",
		},
		{
			name:      "port only format is rejected, falls back",
			apiListen: ":8888",
			apiPort:   nil,
			want:      ":7497",
		},
		{
			name:      "host:port with custom api_port falls back using custom port",
			apiListen: "127.0.0.1:9000",
			apiPort:   intPtr(8080),
			want:      ":8080",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &Instance{
				vals: Values{
					Service: Service{
						APIListen: tt.apiListen,
						APIPort:   tt.apiPort,
					},
				},
			}

			got := inst.APIListen()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestRemoteControlDefaultsDisabled(t *testing.T) {
	t.Parallel()
	cfg := &Instance{}
	assert.False(t, cfg.RemoteControlEnabled())
}

// TestResetOnlineConsentClearsEveryFlag pins that ResetOnlineConsent
// covers every Online feature's consent flag, not just remote control.
func TestResetOnlineConsentClearsEveryFlag(t *testing.T) {
	t.Parallel()
	cfg := &Instance{}
	cfg.SetRemoteControl(true)
	cfg.SetBackupRemoteEnabled(true)
	cfg.SetPlaytimeSync(true)
	cfg.SetLibrarySync(true)
	require.True(t, cfg.RemoteControlEnabled())
	require.True(t, cfg.BackupRemoteEnabled())
	require.True(t, cfg.PlaytimeSyncEnabled())
	require.True(t, cfg.LibrarySyncEnabled())

	cfg.ResetOnlineConsent()

	assert.False(t, cfg.RemoteControlEnabled())
	assert.False(t, cfg.BackupRemoteEnabled())
	assert.False(t, cfg.PlaytimeSyncEnabled())
	assert.False(t, cfg.LibrarySyncEnabled())
}

func TestRemoteControlPersistsInServiceConfig(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	cfg, err := NewConfigWithFs(t.TempDir(), BaseDefaults, fs)
	require.NoError(t, err)
	cfg.SetRemoteControl(true)
	require.NoError(t, cfg.Save())
	cfg.SetRemoteControl(false)
	require.NoError(t, cfg.Load())
	assert.True(t, cfg.RemoteControlEnabled())

	data, err := afero.ReadFile(fs, cfg.cfgPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "[service.remote_control]")
	assert.NotContains(t, string(data), "[online]")
}

func TestOnlineBaseURL(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	cfg, err := NewConfigWithFs(t.TempDir(), BaseDefaults, fs)
	require.NoError(t, err)
	assert.Equal(t, DefaultOnlineBaseURL, cfg.OnlineBaseURL())

	require.NoError(t, cfg.SetOnlineBaseURL("https://online.example.com/api/"))
	assert.Equal(t, "https://online.example.com/api", cfg.OnlineBaseURL())
	require.Error(t, cfg.SetOnlineBaseURL("http://example.com"))
	assert.Equal(t, "https://online.example.com/api", cfg.OnlineBaseURL())

	require.NoError(t, cfg.Save())
	require.NoError(t, cfg.SetOnlineBaseURL("https://other.example.com"))
	require.NoError(t, cfg.Load())
	assert.Equal(t, "https://online.example.com/api", cfg.OnlineBaseURL())

	data, err := afero.ReadFile(fs, cfg.cfgPath)
	require.NoError(t, err)
	var persisted map[string]any
	require.NoError(t, toml.Unmarshal(data, &persisted))
	service, ok := persisted["service"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "https://online.example.com/api", service["online_base_url"])
}

// TestOnlineBaseURLDefaultIsNeverWritten pins that the official host is
// never persisted as a value: an unset URL stays unset across a save, and a
// config that spells the default out explicitly loads as unset.
func TestOnlineBaseURLDefaultIsNeverWritten(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	cfg, err := NewConfigWithFs(t.TempDir(), BaseDefaults, fs)
	require.NoError(t, err)
	require.NoError(t, cfg.Save())
	data, err := afero.ReadFile(fs, cfg.cfgPath)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "online_base_url")

	cfg = &Instance{}
	require.NoError(t, cfg.LoadTOML(`[service]
online_base_url = "`+DefaultOnlineBaseURL+`"
`))
	assert.Empty(t, cfg.vals.Service.OnlineBaseURL)
	assert.Equal(t, DefaultOnlineBaseURL, cfg.OnlineBaseURL())
}

// TestOnlineBaseURLValidatedOnLoad pins that a hand-edited config.toml
// containing an invalid online base URL (the only way one gets there in
// practice) falls back to the official host rather than loading
// unvalidated, and does not fail the whole config load.
func TestOnlineBaseURLValidatedOnLoad(t *testing.T) {
	t.Parallel()
	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(`
[service]
online_base_url = "http://evil.example.com"
`))
	assert.Equal(t, DefaultOnlineBaseURL, cfg.OnlineBaseURL())

	require.NoError(t, cfg.LoadTOML(`
[service]
online_base_url = "https://custom.example.com"
`))
	assert.Equal(t, "https://custom.example.com", cfg.OnlineBaseURL())

	require.NoError(t, cfg.LoadTOML(`
[service]
online_base_url = "http://127.0.0.1:8787"
`))
	assert.Equal(t, "http://127.0.0.1:8787", cfg.OnlineBaseURL())
}

// TestPerFeatureBaseURLsAreIgnored pins that the retired per-feature base
// URL keys have no effect: only [service] online_base_url is read.
func TestPerFeatureBaseURLsAreIgnored(t *testing.T) {
	t.Parallel()
	cfg := &Instance{}
	require.NoError(t, cfg.LoadTOML(`
[backup.remote]
base_url = "https://custom-backup.example.com"

[playtime]
base_url = "https://custom-playtime.example.com"

[library]
base_url = "https://custom-library.example.com"

[service.remote_control]
base_url = "https://custom-remote.example.com"
`))
	assert.Equal(t, DefaultOnlineBaseURL, cfg.OnlineBaseURL())
}

func TestIsDefaultOnlineBaseURL(t *testing.T) {
	t.Parallel()
	assert.True(t, IsDefaultOnlineBaseURL(""))
	assert.True(t, IsDefaultOnlineBaseURL(DefaultOnlineBaseURL))
	assert.True(t, IsDefaultOnlineBaseURL(strings.ToUpper(DefaultOnlineBaseURL)))
	assert.True(t, IsDefaultOnlineBaseURL(DefaultOnlineBaseURL+"/"))
	assert.False(t, IsDefaultOnlineBaseURL("https://self-hosted.example.com"))
}

func TestInternetCheckEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		check *bool
		name  string
		want  bool
	}{
		{name: "unset means on", want: true},
		{name: "on", check: boolPtr(true), want: true},
		{name: "off", check: boolPtr(false), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inst := &Instance{vals: Values{Service: Service{InternetCheck: tt.check}}}
			assert.Equal(t, tt.want, inst.InternetCheckEnabled())
		})
	}

	loaded := &Instance{}
	require.NoError(t, loaded.LoadTOML("[service]\ninternet_check = false\n"))
	assert.False(t, loaded.InternetCheckEnabled())
}
