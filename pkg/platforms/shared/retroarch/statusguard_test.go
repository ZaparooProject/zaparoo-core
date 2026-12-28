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

package retroarch

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// fixedVersion is a RetroArch whose GET_STATUS cannot crash.
	fixedVersion = "1.23.0"
	// crashVersion is the last RetroArch release whose GET_STATUS crashes.
	crashVersion = "1.22.2"
)

// answerVersion reads the guard's VERSION query and replies with version.
func answerVersion(t *testing.T, listener *net.UDPConn, version string) {
	t.Helper()
	buf := make([]byte, 128)
	n, peer, err := listener.ReadFromUDP(buf)
	require.NoError(t, err)
	require.Equal(t, commandVersion, string(buf[:n]))
	_, err = listener.WriteToUDP([]byte(version+"\n"), peer)
	require.NoError(t, err)
}

// fakeRetroArch answers VERSION with version and GET_STATUS with status, and
// records every datagram it receives.
type fakeRetroArch struct {
	addr     string
	received []string
	mu       syncutil.Mutex
}

func serveRetroArch(t *testing.T, version, status string) *fakeRetroArch {
	t.Helper()
	listener, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	fake := &fakeRetroArch{addr: listener.LocalAddr().String()}
	go func() {
		buf := make([]byte, 256)
		for {
			n, peer, err := listener.ReadFromUDP(buf)
			if err != nil {
				return
			}
			message := string(buf[:n])
			fake.mu.Lock()
			fake.received = append(fake.received, message)
			fake.mu.Unlock()
			switch message {
			case commandVersion:
				_, _ = listener.WriteToUDP([]byte(version+"\n"), peer)
			case "GET_STATUS":
				_, _ = listener.WriteToUDP([]byte(status), peer)
			}
		}
	}()
	return fake
}

func (f *fakeRetroArch) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.received...)
}

func closedAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	require.NoError(t, err)
	addr := listener.LocalAddr().String()
	require.NoError(t, listener.Close())
	return addr
}

// encodeRZIP writes data the way RetroArch writes core_info.cache, in chunks
// of chunkSize.
func encodeRZIP(t *testing.T, data []byte, chunkSize int) []byte {
	t.Helper()
	var out bytes.Buffer
	out.WriteString(rzipMagic)
	header := make([]byte, 12)
	binary.LittleEndian.PutUint32(header[0:4], uint32(chunkSize)) //nolint:gosec // Small test value.
	binary.LittleEndian.PutUint64(header[4:12], uint64(len(data)))
	out.Write(header)
	for start := 0; start < len(data); start += chunkSize {
		var chunk bytes.Buffer
		zw := zlib.NewWriter(&chunk)
		_, err := zw.Write(data[start:min(start+chunkSize, len(data))])
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		size := make([]byte, 4)
		binary.LittleEndian.PutUint32(size, uint32(chunk.Len())) //nolint:gosec // Small test value.
		out.Write(size)
		out.Write(chunk.Bytes())
	}
	return out.Bytes()
}

const (
	infoDir     = "/ra/info"
	gwCore      = "/ra/cores/gw_libretro.dylib"
	gambatteSys = `systemid = "game_boy"` + "\n"
)

func guardWith(fs afero.Fs, addr, core string) *StatusGuard {
	return NewStatusGuard(StatusGuardOptions{
		FS:       fs,
		Addr:     addr,
		InfoDirs: []string{infoDir},
		Core:     func() string { return core },
	})
}

func TestStatusCrashes(t *testing.T) {
	t.Parallel()
	for version, crashes := range map[string]bool{
		"1.19.1":     false,
		"1.20.0":     true,
		"1.21.0":     true,
		"1.22.2":     true,
		"1.22.2-git": true,
		"1.22":       true,
		"1.22.3":     false,
		"1.23.0":     false,
		"2.0.0":      false,
		"1.9.0":      false,
		"":           true,
		"garbage":    true,
		"1.x.0":      true,
	} {
		assert.Equal(t, crashes, statusCrashes(version), version)
	}
}

func TestConfigValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		cfg  string
		want string
	}{
		{cfg: `systemid = "nes"`, want: "nes"},
		{cfg: `systemid = ""`, want: ""},
		{cfg: `systemid =`, want: ""},
		{cfg: `systemid = "a # b" # note`, want: "a # b"},
		{cfg: `systemid = nes # note`, want: "nes"},
		{cfg: `systemid = # none`, want: ""},
		{cfg: "systemid = \"x\"\nsystemid = \"y\"", want: "y"},
		{cfg: `# systemid = "nes"`, want: ""},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, configValue(tt.cfg, "systemid"), tt.cfg)
	}
}

func TestStatusGuard_FixedVersionSkipsCoreInfo(t *testing.T) {
	t.Parallel()
	fake := serveRetroArch(t, fixedVersion, "")
	guard := guardWith(afero.NewMemMapFs(), fake.addr, gwCore)

	require.NoError(t, guard.Check(t.Context()))
}

func TestStatusGuard_CoreInfoFiles(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		files map[string]string
		name  string
		core  string
		safe  bool
	}{
		{
			name:  "info file names a system",
			files: map[string]string{"gw_libretro.info": gambatteSys},
			core:  gwCore,
			safe:  true,
		},
		{
			name:  "info file has no systemid",
			files: map[string]string{"gw_libretro.info": `corename = "Game & Watch"` + "\n"},
			core:  gwCore,
		},
		{
			name:  "info file has an empty systemid",
			files: map[string]string{"gw_libretro.info": `systemid = ""` + "\n"},
			core:  gwCore,
		},
		{
			name: "no core info at all",
			core: gwCore,
		},
		{
			name:  "running core is unknown",
			files: map[string]string{"gw_libretro.info": gambatteSys},
		},
		{
			name: "cache and info file both name a system",
			files: map[string]string{
				"gw_libretro.info": gambatteSys,
				coreInfoCacheFile: `{"version":"1.2","items":[` +
					`{"core_file_id":{"str":"gw_libretro","hash":1},"system_id":"game_and_watch"}]}`,
			},
			core: gwCore,
			safe: true,
		},
		{
			name: "cache entry has no system id",
			files: map[string]string{
				"gw_libretro.info": gambatteSys,
				coreInfoCacheFile: `{"version":"1.2","items":[` +
					`{"core_file_id":{"str":"gw_libretro","hash":1},"system_id":""}]}`,
			},
			core: gwCore,
		},
		{
			name: "cache entry with a null system id and no info file",
			files: map[string]string{
				coreInfoCacheFile: `{"version":"1.2","items":[` +
					`{"core_file_id":{"str":"gw_libretro","hash":1},"system_id":null}]}`,
			},
			core: gwCore,
		},
		{
			name: "cache of another version is ignored",
			files: map[string]string{
				coreInfoCacheFile: `{"version":"1.1","items":[` +
					`{"core_file_id":{"str":"gw_libretro","hash":1},"system_id":"game_and_watch"}]}`,
			},
			core: gwCore,
		},
		{
			name: "cache without the core leaves the info file to decide",
			files: map[string]string{
				"gw_libretro.info": gambatteSys,
				coreInfoCacheFile: `{"version":"1.2","items":[` +
					`{"core_file_id":{"str":"other_libretro","hash":1},"system_id":""}]}`,
			},
			core: gwCore,
			safe: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fs := afero.NewMemMapFs()
			for name, contents := range tt.files {
				require.NoError(t, afero.WriteFile(fs, filepath.Join(infoDir, name), []byte(contents), 0o600))
			}
			fake := serveRetroArch(t, crashVersion, "")

			err := guardWith(fs, fake.addr, tt.core).Check(t.Context())

			if tt.safe {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrStatusUnsafe)
			}
		})
	}
}

func TestStatusGuard_ReadsRetroArchCache(t *testing.T) {
	t.Parallel()
	// A core_info.cache written by RetroArch 1.22.2 for macOS.
	cache, err := os.ReadFile(filepath.Join("testdata", "core_info_rzip.cache"))
	require.NoError(t, err)
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, filepath.Join(infoDir, coreInfoCacheFile), cache, 0o600))
	fake := serveRetroArch(t, crashVersion, "")

	require.NoError(t, guardWith(fs, fake.addr, "/ra/cores/gambatte_libretro.dylib").Check(t.Context()))
	require.ErrorIs(t, guardWith(fs, fake.addr, gwCore).Check(t.Context()), ErrStatusUnsafe)
}

func TestStatusGuard_ReadsMultiChunkRZIP(t *testing.T) {
	t.Parallel()
	cache := []byte(`{"version":"1.2","items":[` +
		`{"core_file_id":{"str":"gw_libretro","hash":1},"system_id":"game_and_watch"}]}`)
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, filepath.Join(infoDir, coreInfoCacheFile),
		encodeRZIP(t, cache, 16), 0o600))
	fake := serveRetroArch(t, crashVersion, "")

	require.NoError(t, guardWith(fs, fake.addr, gwCore).Check(t.Context()))
}

func TestDecodeRZIP_RejectsBadInput(t *testing.T) {
	t.Parallel()
	good := encodeRZIP(t, []byte(`{"version":"1.2"}`), 8)

	_, err := decodeRZIP(good[:rzipHeaderSize-1], maxCoreInfoCacheJSON)
	require.Error(t, err, "short header")
	_, err = decodeRZIP(good[:len(good)-3], maxCoreInfoCacheJSON)
	require.Error(t, err, "truncated chunk")
	_, err = decodeRZIP(good, 4)
	require.Error(t, err, "larger than the limit")

	lying := append([]byte(nil), good...)
	binary.LittleEndian.PutUint64(lying[12:20], 4)
	_, err = decodeRZIP(lying, maxCoreInfoCacheJSON)
	require.Error(t, err, "more data than the header says")
}

func TestStatusGuard_RereadsChangedInfo(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	path := filepath.Join(infoDir, "gw_libretro.info")
	require.NoError(t, afero.WriteFile(fs, path, []byte(gambatteSys), 0o600))
	fake := serveRetroArch(t, crashVersion, "")
	guard := guardWith(fs, fake.addr, gwCore)
	require.NoError(t, guard.Check(t.Context()))

	require.NoError(t, afero.WriteFile(fs, path, []byte(`systemid = ""`+"\n"), 0o600))
	require.NoError(t, fs.Chtimes(path, time.Now(), time.Now().Add(time.Hour)))

	require.ErrorIs(t, guard.Check(t.Context()), ErrStatusUnsafe)
}

func TestStatusGuard_ConfigInfoPathWins(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	// The candidate directory says the core is safe, but RetroArch is
	// configured to read core info elsewhere, where it is not.
	require.NoError(t, afero.WriteFile(fs, filepath.Join(infoDir, "gw_libretro.info"), []byte(gambatteSys), 0o600))
	require.NoError(t, afero.WriteFile(fs, "/home/zap/info/gw_libretro.info", []byte("corename = \"gw\"\n"), 0o600))
	require.NoError(t, afero.WriteFile(fs, "/ra/retroarch.cfg",
		[]byte("libretro_info_path = \"~/info\"\nnetwork_cmd_enable = \"true\"\n"), 0o600))
	fake := serveRetroArch(t, crashVersion, "")
	guard := NewStatusGuard(StatusGuardOptions{
		FS: fs, Addr: fake.addr, ConfigPath: "/ra/retroarch.cfg", Home: "/home/zap",
		InfoDirs: []string{infoDir}, Core: func() string { return gwCore },
	})

	require.ErrorIs(t, guard.Check(t.Context()), ErrStatusUnsafe)
}

func TestStatusGuard_ConfigWithoutInfoPathUsesCandidates(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, filepath.Join(infoDir, "gw_libretro.info"), []byte(gambatteSys), 0o600))
	require.NoError(t, afero.WriteFile(fs, "/ra/retroarch.cfg", []byte("libretro_info_path = \"default\"\n"), 0o600))
	fake := serveRetroArch(t, crashVersion, "")
	guard := NewStatusGuard(StatusGuardOptions{
		FS: fs, Addr: fake.addr, ConfigPath: "/ra/retroarch.cfg",
		InfoDirs: []string{infoDir}, Core: func() string { return gwCore },
	})

	require.NoError(t, guard.Check(t.Context()))
}

func TestStatusGuard_Unreachable(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, filepath.Join(infoDir, "gw_libretro.info"), []byte(gambatteSys), 0o600))
	addr := closedAddr(t)

	require.NoError(t, guardWith(fs, addr, gwCore).Check(t.Context()),
		"core info that names a system is safe on every version")

	err := guardWith(afero.NewMemMapFs(), addr, gwCore).Check(t.Context())
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrStatusUnsafe, "an unreachable RetroArch is not known to crash")
}

func TestWaitForContent_UnsafeStatusIsUnavailableAtOnce(t *testing.T) {
	t.Parallel()
	fake := serveRetroArch(t, crashVersion, "GET_STATUS PLAYING game_and_watch,Game,crc32=1")
	guard := guardWith(afero.NewMemMapFs(), fake.addr, gwCore)

	err := waitForContent(fake.addr, guard, clockwork.NewFakeClock())(t.Context(), nil, nil)

	require.ErrorIs(t, err, platforms.ErrReadinessUnavailable)
	require.ErrorIs(t, err, ErrStatusUnsafe)
	assert.Equal(t, []string{commandVersion}, fake.commands())
}

func TestControls_UnsafeStatus(t *testing.T) {
	t.Parallel()

	t.Run("pause is refused without asking for status", func(t *testing.T) {
		t.Parallel()
		fake := serveRetroArch(t, crashVersion, "GET_STATUS PLAYING game_and_watch,Game,crc32=1")
		controls := GuardedControls(fake.addr, guardWith(afero.NewMemMapFs(), fake.addr, gwCore))

		err := controls[platforms.ControlPause].Func(t.Context(), nil, platforms.ControlParams{})

		require.ErrorIs(t, err, ErrStatusUnsafe)
		assert.Equal(t, []string{commandVersion}, fake.commands())
	})

	t.Run("disc hotkey is sent without asking for status", func(t *testing.T) {
		t.Parallel()
		fake := serveRetroArch(t, crashVersion, "GET_STATUS PLAYING game_and_watch,Game,crc32=1")
		controls := GuardedControls(fake.addr, guardWith(afero.NewMemMapFs(), fake.addr, gwCore))

		require.NoError(t, controls[platforms.ControlNext].Func(t.Context(), nil, platforms.ControlParams{}))

		assert.Eventually(t, func() bool {
			return assert.ObjectsAreEqual([]string{commandVersion, commandNextDisc}, fake.commands())
		}, time.Second, 5*time.Millisecond)
	})
}

func TestNewLauncher_GuardUsesLaunchedCore(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	executable := "/ra/retroarch"
	coresDir := "/ra/cores"
	require.NoError(t, afero.WriteFile(fs, executable, []byte("binary"), 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(coresDir, "gw_libretro.so"), []byte("core"), 0o600))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(coresDir, "snes9x_libretro.so"), []byte("core"), 0o600))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(infoDir, "snes9x_libretro.info"),
		[]byte(`systemid = "super_nes"`+"\n"), 0o600))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(infoDir, "gw_libretro.info"),
		[]byte(`corename = "gw"`+"\n"), 0o600))
	fake := serveRetroArch(t, crashVersion, "GET_STATUS PAUSED super_nes,Game,crc32=1")
	opts := Options{
		FS: fs, Exec: []string{executable}, CoresDir: coresDir,
		NetworkCmdAddr: fake.addr, InfoDirs: []string{infoDir},
	}
	snes := NewLauncher(opts, CoreLaunch{ID: "RetroArchSNES", SystemID: "SNES", Core: "snes9x"})
	gw := NewLauncher(opts, CoreLaunch{ID: "RetroArchGW", SystemID: "GameAndWatch", Core: "gw"})

	// Before a launch the running core is unknown.
	err := snes.Controls[platforms.ControlResume].Func(t.Context(), nil, platforms.ControlParams{})
	require.ErrorIs(t, err, ErrStatusUnsafe)

	_, err = snes.BuildLaunchCommand(nil, "/roms/snes/Game.sfc", nil)
	require.NoError(t, err)
	require.NoError(t, snes.Controls[platforms.ControlResume].Func(t.Context(), nil, platforms.ControlParams{}))

	_, err = gw.BuildLaunchCommand(nil, "/roms/gw/Game.mgw", nil)
	require.NoError(t, err)
	err = gw.Controls[platforms.ControlResume].Func(t.Context(), nil, platforms.ControlParams{})
	require.ErrorIs(t, err, ErrStatusUnsafe)
	err = snes.Controls[platforms.ControlResume].Func(t.Context(), nil, platforms.ControlParams{})
	require.ErrorIs(t, err, ErrStatusUnsafe, "the RetroArch now runs gw, whichever launcher asks")
}

func TestNewLauncher_GuardSharedAcrossRebuiltLaunchers(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	executable := "/ra/retroarch"
	coresDir := "/ra/cores"
	require.NoError(t, afero.WriteFile(fs, executable, []byte("binary"), 0o750))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(coresDir, "snes9x_libretro.so"), []byte("core"), 0o600))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(infoDir, "snes9x_libretro.info"),
		[]byte(`systemid = "super_nes"`+"\n"), 0o600))
	fake := serveRetroArch(t, crashVersion, "GET_STATUS PAUSED super_nes,Game,crc32=1")
	opts := Options{
		FS: fs, Exec: []string{executable}, CoresDir: coresDir,
		NetworkCmdAddr: fake.addr, InfoDirs: []string{infoDir},
	}
	core := CoreLaunch{ID: "RetroArchSNES", SystemID: "SNES", Core: "snes9x"}

	// The platform launches with one instance; controls come from another
	// built later, such as the launcher cache's.
	_, err := NewLauncher(opts, core).BuildLaunchCommand(nil, "/roms/snes/Game.sfc", nil)
	require.NoError(t, err)
	rebuilt := NewLauncher(opts, core)
	require.NoError(t, rebuilt.Controls[platforms.ControlResume].Func(t.Context(), nil, platforms.ControlParams{}))
}
