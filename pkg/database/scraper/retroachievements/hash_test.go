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

package retroachievements

import (
	"archive/zip"
	"bytes"
	"crypto/md5" //nolint:gosec // RetroAchievements identifies files by MD5
	"encoding/binary"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/filehash"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sumOf(b []byte) string {
	s := md5.Sum(b) //nolint:gosec // RetroAchievements identifies files by MD5
	return hex.EncodeToString(s[:])
}

// filled is n bytes of a repeating pattern, so a wrong offset changes the
// hash.
func filled(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/251)
	}
	return b
}

func hashBytes(t *testing.T, name string, data []byte, method hashMethod) (string, error) {
	t.Helper()
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, name, data, 0o600))
	return hashFile(fs, name, int64(len(data)), method)
}

func TestArcadeNameVectors(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "game", arcadeName("/roms/arcade/game.zip"))
	assert.Equal(t, "nes_game", arcadeName("/roms/NES/game.zip"))
	assert.Equal(t, "game", arcadeName("game.zip"))
	assert.Equal(t, "sfiii", arcadeName(`C:\roms\fbneo\sfiii`))
	assert.Equal(t, "c8d46d341bea4fd5bff866a65ff8aea9", sumOf([]byte(arcadeName("/roms/arcade/game.zip"))))
	assert.Equal(t, "9b7aad36b365712fc93728088de4c209", sumOf([]byte(arcadeName("/roms/nes/game.zip"))))
}

func TestHashCartridgeHeaders(t *testing.T) {
	t.Parallel()
	body := filled(0x4000)
	for _, tc := range []struct {
		name   string
		header []byte
		method hashMethod
	}{
		{name: "game.nes", method: hashNES, header: append([]byte("NES\x1a"), make([]byte, 12)...)},
		{name: "game.fds", method: hashNES, header: append([]byte("FDS\x1a"), make([]byte, 12)...)},
		{
			name: "game.a78", method: hash7800,
			header: append([]byte{1}, append([]byte("ATARI7800"), make([]byte, 118)...)...),
		},
		{name: "game.lnx", method: hashLynx, header: append([]byte("LYNX\x00"), make([]byte, 59)...)},
		{name: "game.pce", method: hashPCE, header: make([]byte, 512)},
		{name: "game.sfc", method: hashSNES, header: make([]byte, 512)},
		{name: "game.bin", method: hashSCV, header: append([]byte("EmuSCV"), make([]byte, 26)...)},
	} {
		headed := append(append([]byte(nil), tc.header...), body...)
		got, err := hashBytes(t, "/roms/"+tc.name, headed, tc.method)
		require.NoError(t, err, tc.name)
		assert.Equal(t, sumOf(body), got, "%s: the header is skipped", tc.name)

		plain, err := hashBytes(t, "/roms/"+tc.name, body, tc.method)
		require.NoError(t, err, tc.name)
		assert.Equal(t, sumOf(body), plain, "%s: no header, whole file", tc.name)
	}
}

func TestHashWholeKeepsLeadingBytes(t *testing.T) {
	t.Parallel()
	data := append([]byte("NES\x1a"), filled(100)...)
	got, err := hashBytes(t, "/roms/game.gb", data, hashWhole)
	require.NoError(t, err)
	assert.Equal(t, sumOf(data), got)
}

func TestHashN64ByteOrders(t *testing.T) {
	t.Parallel()
	z64 := append([]byte{0x80, 0x37, 0x12, 0x40}, filled(4092)...)
	v64 := append([]byte(nil), z64...)
	swapPairs(v64)
	n64 := append([]byte(nil), z64...)
	reverseWords(n64)
	want := sumOf(z64)
	for name, data := range map[string][]byte{"game.z64": z64, "game.v64": v64, "game.n64": n64} {
		got, err := hashBytes(t, "/roms/"+name, data, hashN64)
		require.NoError(t, err, name)
		assert.Equal(t, want, got, name)
	}
	_, err := hashBytes(t, "/roms/bad.z64", filled(64), hashN64)
	require.ErrorIs(t, err, errNoHash)
}

func TestHashArduboyText(t *testing.T) {
	t.Parallel()
	want := sumOf([]byte(":100000\n:00000001FF\n"))
	for _, data := range []string{":100000\r\n:00000001FF\r\n", ":100000\n:00000001FF", ":100000\r:00000001FF\n"} {
		got, err := hashBytes(t, "/roms/game.hex", []byte(data), hashArduboy)
		require.NoError(t, err)
		assert.Equal(t, want, got, "%q", data)
	}
	_, err := hashBytes(t, "/roms/game.arduboy", []byte("x"), hashArduboy)
	require.ErrorIs(t, err, errNoHash)
}

func zipOf(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func TestHashZippedCartridge(t *testing.T) {
	t.Parallel()
	body := filled(0x2000)
	nes := append(append([]byte("NES\x1a"), make([]byte, 12)...), body...)
	got, err := hashBytes(t, "/roms/game.zip", zipOf(t, map[string][]byte{"game.nes": nes}), hashNES)
	require.NoError(t, err)
	assert.Equal(t, sumOf(body), got)

	_, err = hashBytes(t, "/roms/two.zip", zipOf(t, map[string][]byte{"a.nes": nes, "b.nes": nes}), hashNES)
	require.ErrorIs(t, err, errNoHash)
}

func TestHashFMTownsFloppies(t *testing.T) {
	t.Parallel()
	data := filled(4096)
	for _, name := range []string{"/roms/game.hdm", "/roms/game.d88", "/roms/game.bin"} {
		got, err := hashBytes(t, name, data, hashFMTowns)
		require.NoError(t, err)
		assert.Equal(t, sumOf(data), got, name)
	}
	_, err := hashBytes(t, "/roms/game.cue", data, hashFMTowns)
	require.ErrorIs(t, err, errNoHash, "a CD image that is not one has no hash")
}

func TestHashNeo(t *testing.T) {
	t.Parallel()
	header := append([]byte("NEO\x01"), make([]byte, 4092)...)
	body := filled(8192)
	got, err := hashBytes(t, "/roms/neogeo/game.neo", append(header, body...), hashArcade)
	require.NoError(t, err)
	assert.Equal(t, sumOf(body), got)
	_, err = hashBytes(t, "/roms/neogeo/bad.neo", filled(5000), hashArcade)
	require.ErrorIs(t, err, errNoHash)
}

func TestHashNDS(t *testing.T) {
	t.Parallel()
	img := make([]byte, 0x400)
	le := binary.LittleEndian
	le.PutUint32(img[0x20:], 0x200)
	le.PutUint32(img[0x2C:], 0x10)
	le.PutUint32(img[0x30:], 0x210)
	le.PutUint32(img[0x3C:], 0x20)
	le.PutUint32(img[0x68:], 0x300)
	copy(img[:12], "GAMETITLE   ")
	copy(img[0x200:], filled(0x30))
	copy(img[0x300:], filled(0x100))

	icon := make([]byte, 0xA00)
	copy(icon, img[0x300:])
	want := sumOf(bytes.Join([][]byte{img[:0x160], img[0x200:0x210], img[0x210:0x230], icon}, nil))
	got, err := hashBytes(t, "/roms/game.nds", img, hashNDS)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	le.PutUint32(img[0x2C:], 0x10000)
	_, err = hashBytes(t, "/roms/game.nds", img, hashNDS)
	require.ErrorIs(t, err, errNoHash, "code past the end of the file")
}

func TestHashRowReusesStoredHash(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	data := filled(1024)
	require.NoError(t, afero.WriteFile(fs, "/roms/gb/game.gb", data, 0o600))
	mod := time.Unix(1_700_000_000, 0)
	require.NoError(t, fs.Chtimes("/roms/gb/game.gb", mod, mod))
	r := &run{fs: fs, files: filehash.NewLocator(fs, nil), hashing: true}
	con := console{id: 4, hash: hashWhole}

	h := r.hashRow(t.Context(), "/roms/gb/game.gb", nil, con)
	assert.Equal(t, sumOf(data), h.md5)
	assert.True(t, h.fresh)
	props := h.props()
	require.Len(t, props, 2)

	stored := []database.MediaProperty{
		prop(tags.TagPropertyHashRetroAchievements, "0123456789abcdef0123456789abcdef"),
		prop(tags.TagPropertyHashRetroAchievementsStat, h.stat),
	}
	again := r.hashRow(t.Context(), "/roms/gb/game.gb", stored, con)
	assert.Equal(t, "0123456789abcdef0123456789abcdef", again.md5, "an unchanged file is not read again")
	assert.False(t, again.fresh)
	assert.Empty(t, again.props())

	off := &run{fs: fs, files: filehash.NewLocator(fs, nil), hashing: false}
	assert.Equal(t, "0123456789abcdef0123456789abcdef", off.hashRow(t.Context(), "/roms/gb/game.gb", stored, con).md5)
	assert.Empty(t, off.hashRow(t.Context(), "/roms/gb/game.gb", nil, con).md5, "no hashing on a constrained platform")

	later := mod.Add(time.Hour)
	require.NoError(t, fs.Chtimes("/roms/gb/game.gb", later, later))
	changed := r.hashRow(t.Context(), "/roms/gb/game.gb", stored, con)
	assert.Equal(t, sumOf(data), changed.md5, "a changed file is hashed again")
	assert.True(t, changed.fresh)
}

func TestHashRowArcadeByName(t *testing.T) {
	t.Parallel()
	r := &run{fs: afero.NewMemMapFs(), files: filehash.NewLocator(afero.NewMemMapFs(), nil), hashing: false}
	con := console{id: 27, hash: hashArcade}
	h := r.hashRow(t.Context(), "/roms/arcade/game.zip", nil, con)
	assert.Equal(t, "c8d46d341bea4fd5bff866a65ff8aea9", h.md5,
		"arcade sets are hashed by name even when hashing is off")
	assert.True(t, h.fresh)
	stored := []database.MediaProperty{prop(tags.TagPropertyHashRetroAchievements, h.md5)}
	assert.False(t, r.hashRow(t.Context(), "/roms/arcade/game.zip", stored, con).fresh)
	assert.Empty(t, r.hashRow(t.Context(), "/roms/dc/game.gdi", nil, console{id: 40, hash: hashNone}).md5)
}

func TestHashRowRehashesCueWhenTrackChanges(t *testing.T) {
	t.Parallel()
	img, want := psxDisc(t)
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/roms/psx/game.bin", toRaw(img), 0o600))
	require.NoError(t, afero.WriteFile(fs, "/roms/psx/game.cue",
		[]byte("FILE \"game.bin\" BINARY\r\n  TRACK 01 MODE2/2352\r\n    INDEX 01 00:00:00\r\n"), 0o600))
	mod := time.Unix(1_700_000_000, 0)
	require.NoError(t, fs.Chtimes("/roms/psx/game.cue", mod, mod))
	require.NoError(t, fs.Chtimes("/roms/psx/game.bin", mod, mod))
	r := &run{fs: fs, files: filehash.NewLocator(fs, nil), hashing: true}
	con := console{id: 12, hash: hashPSX}

	h := r.hashRow(t.Context(), "/roms/psx/game.cue", nil, con)
	require.Equal(t, want, h.md5)
	stored := []database.MediaProperty{
		prop(tags.TagPropertyHashRetroAchievements, "0123456789abcdef0123456789abcdef"),
		prop(tags.TagPropertyHashRetroAchievementsStat, h.stat),
	}
	assert.Equal(t, "0123456789abcdef0123456789abcdef", r.hashRow(t.Context(), "/roms/psx/game.cue", stored, con).md5,
		"an unchanged sheet and track are not read again")

	later := mod.Add(time.Hour)
	require.NoError(t, fs.Chtimes("/roms/psx/game.bin", later, later))
	changed := r.hashRow(t.Context(), "/roms/psx/game.cue", stored, con)
	assert.Equal(t, want, changed.md5, "a changed track is hashed again")
	assert.True(t, changed.fresh)
}

func TestHashRowMRAUsesSetName(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fs, "/media/fat/_Arcade/Pac-Man (Midway).mra",
		[]byte(`<misterromdescription><name>Pac-Man</name><setname>pacman</setname></misterromdescription>`), 0o600))
	con := console{id: 27, hash: hashArcade}

	r := &run{fs: fs, files: filehash.NewLocator(fs, nil)}
	h := r.hashRow(t.Context(), "/media/fat/_Arcade/Pac-Man (Midway).mra", nil, con)
	assert.Equal(t, sumOf([]byte("pacman")), h.md5, "the descriptor's set name is hashed, not its file name")

	cached := &run{fs: afero.NewMemMapFs(), setNames: func(string) (string, bool) { return "PuckMan", true }}
	assert.Equal(t, sumOf([]byte("puckman")),
		cached.hashRow(t.Context(), "/media/fat/_Arcade/Pac-Man.mra", nil, con).md5,
		"the platform's cache is used first")

	bad := &run{fs: afero.NewMemMapFs(), setNames: func(string) (string, bool) { return "../x", true }}
	assert.Empty(t, bad.hashRow(t.Context(), "/media/fat/_Arcade/Odd.mra", nil, con).md5, "no valid set name, no hash")
}

// openRecorder records every file opened through it.
type openRecorder struct {
	afero.Fs
	opened []string
}

func (o *openRecorder) Open(name string) (afero.File, error) {
	o.opened = append(o.opened, name)
	return o.Fs.Open(name) //nolint:wrapcheck // a test wrapper
}

func (o *openRecorder) OpenFile(name string, flag int, perm os.FileMode) (afero.File, error) {
	o.opened = append(o.opened, name)
	return o.Fs.OpenFile(name, flag, perm) //nolint:wrapcheck // a test wrapper
}

// A resource-constrained platform never reads a game image to hash it.
func TestHashRowConstrainedNeverOpensImages(t *testing.T) {
	t.Parallel()
	mem := afero.NewMemMapFs()
	image := filled(64 << 10)
	files := map[string]string{
		"/roms/pce/game.cue":  "FILE \"game.bin\" BINARY\n  TRACK 01 MODE1/2048\n    INDEX 01 00:00:00\n",
		"/roms/pce/game.bin":  "",
		"/roms/3do/game.iso":  "",
		"/roms/dc/game.gdi":   "1\n1 0 4 2048 game.bin 0\n",
		"/roms/dc/game.bin":   "",
		"/roms/wii/game.iso":  "",
		"/roms/ps3/game.iso":  "",
		"/roms/dos/game.dosz": "",
		"/roms/3ds/game.3ds":  "",
	}
	for p, body := range files {
		data := []byte(body)
		if body == "" {
			data = image
		}
		require.NoError(t, afero.WriteFile(mem, p, data, 0o600))
	}
	rec := &openRecorder{Fs: mem}
	r := &run{fs: rec, files: filehash.NewLocator(rec, nil), hashing: false}
	for p, method := range map[string]hashMethod{
		"/roms/pce/game.cue": hashPCECD, "/roms/3do/game.iso": hash3DO, "/roms/dc/game.gdi": hashDreamcast,
		"/roms/wii/game.iso": hashWii, "/roms/ps3/game.iso": hashPS3, "/roms/dos/game.dosz": hashMSDOS,
		"/roms/3ds/game.3ds": hash3DS,
	} {
		h := r.hashRow(t.Context(), p, nil, console{id: 1, hash: method})
		assert.Empty(t, h.md5, p)
	}
	assert.Empty(t, rec.opened, "nothing is read for a game with no stored hash")
}
