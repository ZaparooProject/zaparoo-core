//go:build linux && !android

// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later

package arkos

import (
	"context"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	sharedretroarch "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/shared/retroarch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseNetworkCommandConfig(t *testing.T) {
	t.Parallel()

	enabled, port := parseNetworkCommandConfig("video_driver = \"gl\"\n")
	assert.False(t, enabled)
	assert.Equal(t, defaultRetroArchPort, port)

	enabled, port = parseNetworkCommandConfig("network_cmd_enable = \"true\"\nnetwork_cmd_port = \"55400\"\n")
	assert.True(t, enabled)
	assert.Equal(t, 55400, port)

	enabled, port = parseNetworkCommandConfig("network_cmd_enable=false\nnetwork_cmd_port = \"99999\"\n")
	assert.False(t, enabled)
	assert.Equal(t, defaultRetroArchPort, port)
}

func TestRetroArchConfigPath(t *testing.T) {
	t.Parallel()

	ra64 := filepath.Join(frontendHome, ".config", "retroarch", "retroarch.cfg")
	ra32 := filepath.Join(frontendHome, ".config", "retroarch32", "retroarch.cfg")
	tests := []struct {
		launch esLaunch
		want   string
	}{
		{launch: esLaunch{emulator: "retroarch"}, want: ra64},
		{launch: esLaunch{emulator: "retroarch32"}, want: ra32},
		{launch: esLaunch{emulator: "x", command: "nice /opt/retroarch/bin/retroarch32 -L c %ROM%"}, want: ra32},
		{launch: esLaunch{emulator: "x", command: "nice /usr/local/bin/retroarch -L c %ROM%"}, want: ra64},
		{launch: esLaunch{emulator: "ppsspp", command: "/opt/ppsspp/PPSSPPSDL %ROM%"}},
	}
	for _, tt := range tests {
		got, ok := retroArchConfigPath(&tt.launch)
		assert.Equal(t, tt.want != "", ok)
		assert.Equal(t, tt.want, got)
	}
}

func TestRetroArchControls_OnlyWhenNetworkCommandsEnabled(t *testing.T) {
	t.Parallel()

	fs := newTestFs(t)
	p := newTestPlatform(t, fs, newMockCmd())
	launch := esLaunch{emulator: "retroarch"}

	assert.Nil(t, p.retroArchControls(&launch), "no config")

	cfgPath := filepath.Join(frontendHome, ".config", "retroarch", "retroarch.cfg")
	writeFile(t, fs, cfgPath, "network_cmd_enable = \"false\"\n")
	assert.Nil(t, p.retroArchControls(&launch))

	writeFile(t, fs, cfgPath, "network_cmd_enable = \"true\"\n")
	controls := p.retroArchControls(&launch)
	require.NotEmpty(t, controls)

	data, err := readLimited(fs, cfgPath)
	require.NoError(t, err)
	assert.Equal(t, "network_cmd_enable = \"true\"\n", string(data), "config is not modified")
}

func TestRetroArchControls_NotRetroArch(t *testing.T) {
	t.Parallel()

	fs := newTestFs(t)
	writeFile(t, fs, filepath.Join(frontendHome, ".config", "retroarch", "retroarch.cfg"),
		"network_cmd_enable = \"true\"\n")
	p := newTestPlatform(t, fs, newMockCmd())
	launch := esLaunch{emulator: "ppsspp", command: "/opt/ppsspp/PPSSPPSDL %ROM%"}
	assert.Nil(t, p.retroArchControls(&launch))
}

func TestRetroArchCore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		launch esLaunch
		want   string
	}{
		{
			launch: esLaunch{
				core:    "gw",
				command: "nice /usr/local/bin/retroarch -L %HOME%/cores/%CORE%_libretro.so %ROM%",
			},
			want: frontendHome + "/cores/gw_libretro.so",
		},
		{
			launch: esLaunch{core: "gw", command: "/usr/local/bin/retroarch -L /c/gw_libretro.so %ROM%"},
			want:   "/c/gw_libretro.so",
		},
		{launch: esLaunch{command: "/usr/local/bin/retroarch -L %CORE% %ROM%"}},
		{launch: esLaunch{command: "/usr/local/bin/retroarch %ROM% -L"}},
		{launch: esLaunch{command: "/opt/ppsspp/PPSSPPSDL %ROM%"}},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, retroArchCore(&tt.launch), tt.launch.command)
	}
}

// fakeRetroArch answers VERSION and GET_STATUS on a UDP port and counts the
// GET_STATUS queries it receives.
type fakeRetroArch struct {
	conn     net.PacketConn
	version  string
	statuses atomic.Int32
}

func newFakeRetroArch(t *testing.T, version string) *fakeRetroArch {
	t.Helper()
	conn, err := (&net.ListenConfig{}).ListenPacket(t.Context(), "udp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ra := &fakeRetroArch{conn: conn, version: version}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			var reply string
			switch strings.TrimSpace(string(buf[:n])) {
			case "VERSION":
				reply = ra.version + "\n"
			case "GET_STATUS":
				ra.statuses.Add(1)
				reply = "GET_STATUS PLAYING game_and_watch,Ball,crc32=00000000\n"
			default:
				continue
			}
			_, _ = conn.WriteTo([]byte(reply), from)
		}
	}()
	return ra
}

func (ra *fakeRetroArch) port() int {
	return ra.conn.LocalAddr().(*net.UDPAddr).Port //nolint:forcetypeassert // Always UDP.
}

func TestRetroArchControls_GuardsStatusByCore(t *testing.T) {
	t.Parallel()

	ra := newFakeRetroArch(t, "1.22.2")
	fs := newTestFs(t)
	cfgDir := filepath.Join(frontendHome, ".config", "retroarch")
	writeFile(t, fs, filepath.Join(cfgDir, "retroarch.cfg"),
		"network_cmd_enable = \"true\"\nnetwork_cmd_port = \""+strconv.Itoa(ra.port())+"\"\n")
	p := newTestPlatform(t, fs, newMockCmd())
	launch := esLaunch{
		emulator: "retroarch",
		core:     "gw",
		command:  "/usr/local/bin/retroarch -L " + filepath.Join(cfgDir, "cores", "%CORE%_libretro.so") + " %ROM%",
	}

	pause := p.retroArchControls(&launch)[platforms.ControlPause].Func
	err := pause(context.Background(), nil, platforms.ControlParams{})
	require.ErrorIs(t, err, sharedretroarch.ErrStatusUnsafe)
	assert.Zero(t, ra.statuses.Load(), "a core without a system ID must not be asked for status")

	writeFile(t, fs, filepath.Join(cfgDir, "cores", "gw_libretro.info"), "systemid = \"game_and_watch\"\n")
	pause = p.retroArchControls(&launch)[platforms.ControlPause].Func
	require.NoError(t, pause(context.Background(), nil, platforms.ControlParams{}))
	assert.Equal(t, int32(1), ra.statuses.Load())
}
