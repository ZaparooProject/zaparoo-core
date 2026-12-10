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
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/filehash"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockZip builds the zips rcheevos's tests do: each file is a local header
// with a declared CRC-32 and size over three bytes of data, so only the
// central directory is meaningful.
type mockZip struct {
	buf   []byte
	files []int
	zip64 bool
}

func (z *mockZip) add(name string, crc, size uint32) {
	le := binary.LittleEndian
	z.files = append(z.files, len(z.buf))
	b := []byte{'P', 'K', 0x03, 0x04, 0x14, 0x00, 0x02, 0x00, 0x08, 0x00, 0x00, 0xBC, 0x98, 0x21}
	b = le.AppendUint32(b, crc)
	b = le.AppendUint32(b, size)
	b = le.AppendUint32(b, size)
	b = le.AppendUint16(b, uint16(len(name))) //nolint:gosec // test names are short
	b = le.AppendUint16(b, 0)
	b = append(b, name...)
	b = append(b, 0x73, 0x02, 0x00)
	z.buf = append(z.buf, b...)
}

func (z *mockZip) finalize(comment string) []byte {
	le := binary.LittleEndian
	first := len(z.buf)
	for _, at := range z.files {
		in := z.buf[at:]
		e := []byte{'P', 'K', 0x01, 0x02, 0x14, 0x00}
		e = append(e, in[4:30]...)
		if z.zip64 {
			for i := 20; i < 28; i++ {
				e[i] = 0xFF
			}
			e[30] = 0x14
		}
		e = append(e, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
		e = le.AppendUint32(e, uint32(at)) //nolint:gosec // test zips are small
		nameLen := int(le.Uint16(in[26:]))
		e = append(e, in[30:30+nameLen]...)
		if z.zip64 {
			e = append(e, 0x01, 0x00, 0x10, 0x00)
			e = le.AppendUint64(e, uint64(le.Uint32(in[22:])))
			e = le.AppendUint64(e, uint64(le.Uint32(in[18:])))
		}
		z.buf = append(z.buf, e...)
	}
	dirEnd := len(z.buf)
	n := uint16(len(z.files)) //nolint:gosec // test zips are small
	if z.zip64 {
		e := []byte{'P', 'K', 0x06, 0x06}
		e = le.AppendUint64(e, 0x2C)
		e = append(e, 0x2D, 0x00, 0x2D, 0x00, 0, 0, 0, 0, 0, 0, 0, 0)
		e = le.AppendUint64(e, uint64(n))
		e = le.AppendUint64(e, uint64(n))
		e = le.AppendUint64(e, uint64(dirEnd-first)) //nolint:gosec // test zips are small
		e = le.AppendUint64(e, uint64(first))        //nolint:gosec // test zips are small
		e = append(e, 'P', 'K', 0x06, 0x07, 0, 0, 0, 0)
		e = le.AppendUint64(e, uint64(dirEnd)) //nolint:gosec // test zips are small
		e = le.AppendUint32(e, 1)
		z.buf = append(z.buf, e...)
	}
	e := []byte{'P', 'K', 0x05, 0x06, 0, 0, 0, 0}
	e = le.AppendUint16(e, n)
	e = le.AppendUint16(e, n)
	if z.zip64 {
		e = append(e, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF)
	} else {
		e = le.AppendUint32(e, uint32(dirEnd-first)) //nolint:gosec // test zips are small
		e = le.AppendUint32(e, uint32(first))        //nolint:gosec // test zips are small
	}
	e = le.AppendUint16(e, uint16(len(comment))) //nolint:gosec // test comments are short
	e = append(e, comment...)
	return append(z.buf, e...)
}

// dosGameZip is the zip rcheevos's MS-DOS tests hash.
func dosGameZip() []byte {
	z := &mockZip{}
	z.add("FOLDER/", 0, 0)
	z.add("FOLDER/SUB.TXT", 0x4AD0CF31, 1)
	z.add("ROOT.TXT", 0xD3D99E8B, 1)
	return z.finalize("TORRENTZIPPED-FD07C52C")
}

func memFiles(t *testing.T, files map[string][]byte) afero.Fs {
	t.Helper()
	fs := afero.NewMemMapFs()
	for name, data := range files {
		require.NoError(t, afero.WriteFile(fs, name, data, 0o600))
	}
	return fs
}

func hashIn(t *testing.T, fs afero.Fs, name string, method hashMethod) (string, error) {
	t.Helper()
	st, err := fs.Stat(name)
	require.NoError(t, err)
	return hashFile(fs, name, st.Size(), method)
}

func TestHashMSDOSVectors(t *testing.T) {
	t.Parallel()
	dosz := dosGameZip()

	sum, err := hashIn(t, memFiles(t, map[string][]byte{"/dos/game.dosz": dosz}), "/dos/game.dosz", hashMSDOS)
	require.NoError(t, err)
	assert.Equal(t, "59a255662262f5ada32791b8c36e8ea7", sum)

	z64 := &mockZip{zip64: true}
	z64.add("README", 0x69FFE77E, 36)
	fs := memFiles(t, map[string][]byte{"/dos/game.dosz": z64.finalize("")})
	sum, err = hashIn(t, fs, "/dos/game.dosz", hashMSDOS)
	require.NoError(t, err)
	assert.Equal(t, "927dad0a57a2860267ab7bcdb8bc3f61", sum, "zip64")

	fs = memFiles(t, map[string][]byte{"/dos/game.dosz": dosz, "/dos/game.dosc": dosz})
	sum, err = hashIn(t, fs, "/dos/game.dosz", hashMSDOS)
	require.NoError(t, err)
	assert.Equal(t, "dd0c0b0c170c30722784e5e962764c35", sum, "with a .dosc overlay")
}

func TestHashMSDOSParent(t *testing.T) {
	t.Parallel()
	base := dosGameZip()
	child := &mockZip{}
	child.add("base.dosz.parent", 0, 0)
	child.add("CHILD.TXT", 0x22B35429, 5)
	childZip := child.finalize("")
	fs := memFiles(t, map[string][]byte{"/dos/base.dosz": base, "/dos/child.dosz": childZip})

	sum, err := hashIn(t, fs, "/dos/child.dosz", hashMSDOS)
	require.NoError(t, err)
	assert.Equal(t, "623c759476b8b5adb46362f8f0b60769", sum)

	require.NoError(t, afero.WriteFile(fs, "/dos/base.dosc", base, 0o600))
	sum, err = hashIn(t, fs, "/dos/child.dosz", hashMSDOS)
	require.NoError(t, err)
	assert.Equal(t, "ecd9d776cbaad63094829d7b8dbe5959", sum, "with the parent's overlay")

	require.NoError(t, afero.WriteFile(fs, "/dos/child.dosc", base, 0o600))
	sum, err = hashIn(t, fs, "/dos/child.dosz", hashMSDOS)
	require.NoError(t, err)
	assert.Equal(t, "cb55c123936ad84479032ea6444cb1a1", sum, "with both overlays")

	require.NoError(t, fs.Remove("/dos/base.dosz"))
	_, err = hashIn(t, fs, "/dos/child.dosz", hashMSDOS)
	require.ErrorIs(t, err, errNoHash, "a missing parent")
}

func TestHashMSDOSRejects(t *testing.T) {
	t.Parallel()
	twoParents := &mockZip{}
	twoParents.add("a.dosz.parent", 0, 0)
	twoParents.add("b.dosz.parent", 0, 0)
	nested := &mockZip{}
	nested.add("top.dosz.parent", 0, 0)
	middle := &mockZip{}
	middle.add("base.dosz.parent", 0, 0)
	self := &mockZip{}
	self.add("self.dosz.parent", 0, 0)
	fs := memFiles(t, map[string][]byte{
		"/dos/a.dosz":     dosGameZip(),
		"/dos/b.dosz":     dosGameZip(),
		"/dos/base.dosz":  dosGameZip(),
		"/dos/two.dosz":   twoParents.finalize(""),
		"/dos/top.dosz":   middle.finalize(""),
		"/dos/child.dosz": nested.finalize(""),
		"/dos/self.dosz":  self.finalize(""),
		"/dos/disk.img":   filled(4096),
	})
	for _, p := range []string{"/dos/two.dosz", "/dos/child.dosz", "/dos/self.dosz", "/dos/disk.img"} {
		_, err := hashIn(t, fs, p, hashMSDOS)
		require.ErrorIs(t, err, errNoHash, p)
	}
	// rcheevos computes the same hash for this zip.
	sum, err := hashIn(t, fs, "/dos/top.dosz", hashMSDOS)
	require.NoError(t, err, "one parent is allowed")
	assert.Equal(t, "59a255662262f5ada32791b8c36e8ea7", sum)
}

func TestHashMSDOSRealZip(t *testing.T) {
	t.Parallel()
	data := zipMembers(t,
		zipMember{name: "GAME/", data: nil},
		zipMember{name: "GAME/Play.EXE", data: []byte("program")},
		zipMember{name: "dosbox.conf", data: []byte("[autoexec]"), stored: true},
	)
	// rcheevos computes the same hash for this zip.
	sum, err := hashBytes(t, "/dos/game.zip", data, hashMSDOS)
	require.NoError(t, err)
	assert.Equal(t, "6e2964bdc02d05cb29e9b8deca0dc8ac", sum, "records sorted by lower-cased name, folders left out")
}

const (
	zeeboPetecaMod   = "BREW module: Zeebo Sports Peteca"
	zeeboPetecaMif   = "MIF 279159"
	zeeboPetecaMD5   = "4c1e50dc18e97935172eed419933732d"
	zeeboModCRC      = 0x4A30E325
	zeeboManifestCRC = 0xD5BD13CE
)

func TestHashZeeboZip(t *testing.T) {
	t.Parallel()
	require.Equal(t, uint32(zeeboModCRC), crc32.ChecksumIEEE([]byte(zeeboPetecaMod)))
	require.Equal(t, uint32(zeeboManifestCRC), crc32.ChecksumIEEE([]byte(zeeboPetecaMif)))
	for _, folder := range []string{"", "Zeebo Sports Peteca/"} {
		z := &mockZip{}
		z.add(folder+"mif/279159.mif", zeeboManifestCRC, uint32(len(zeeboPetecaMif)))
		z.add(folder+"mod/279159/peteca.mod", zeeboModCRC, uint32(len(zeeboPetecaMod)))
		z.add(folder+"mod/279159/peteca.sig", 0x8B417052, 40)
		z.add(folder+"mod/279159/peteca.bar", 0x1BBCE29B, 24)
		sum, err := hashBytes(t, "/zeebo/game.zip", z.finalize(""), hashZeebo)
		require.NoError(t, err, folder)
		assert.Equal(t, zeeboPetecaMD5, sum, folder)
	}

	// A zip of only the module and manifest hashes as any directory does.
	z := &mockZip{}
	z.add("mod/279159/peteca.mod", zeeboModCRC, uint32(len(zeeboPetecaMod)))
	z.add("mif/279159.mif", zeeboManifestCRC, uint32(len(zeeboPetecaMif)))
	data := z.finalize("")
	sum, err := hashBytes(t, "/zeebo/game.zip", data, hashZeebo)
	require.NoError(t, err)
	assert.Equal(t, zeeboPetecaMD5, sum)
	sum, err = hashBytes(t, "/dos/game.dosz", data, hashMSDOS)
	require.NoError(t, err)
	assert.Equal(t, zeeboPetecaMD5, sum)
}

func TestHashZeeboZipMainModule(t *testing.T) {
	t.Parallel()
	z := &mockZip{}
	z.add("mif/12875.mif", 0x1D0E5F3A, 64)
	z.add("mif/274259.mif", 0x6C3B1A20, 72)
	z.add("mod/12875/imicro3d.mod", 0x0F1E2D3C, 120)
	z.add("mod/274259/a3d.mod", 0x5A1B2C3D, 96)
	z.add("mod/274259/a3d_sound_bgm_00.mp3", 0x3E8F0C11, 48)
	sum, err := hashBytes(t, "/zeebo/game.zip", z.finalize(""), hashZeebo)
	require.NoError(t, err)
	assert.Equal(t, "dd038771821367785a8b29f768336f6a", sum)

	noManifest := &mockZip{}
	noManifest.add("mif/12875.mif", 0x1D0E5F3A, 64)
	noManifest.add("mod/279159/peteca.mod", zeeboModCRC, uint32(len(zeeboPetecaMod)))
	_, err = hashBytes(t, "/zeebo/game.zip", noManifest.finalize(""), hashZeebo)
	require.ErrorIs(t, err, errNoHash, "no manifest for the module")

	noModule := &mockZip{}
	noModule.add("mif/279159.mif", zeeboManifestCRC, uint32(len(zeeboPetecaMif)))
	noModule.add("peteca.mod", zeeboModCRC, uint32(len(zeeboPetecaMod)))
	_, err = hashBytes(t, "/zeebo/game.zip", noModule.finalize(""), hashZeebo)
	require.ErrorIs(t, err, errNoHash, "a module outside mod/<id>/")
}

func TestHashZeeboExtracted(t *testing.T) {
	t.Parallel()
	for _, paths := range [][2]string{
		{"mod/279159/peteca.mod", "mif/279159.mif"},
		{"/games/Peteca/mod/279159/peteca.mod", "/games/Peteca/mif/279159.mif"},
		{`C:\Games\Peteca\mod\279159\PETECA.MOD`, `C:\Games\Peteca\mif\279159.mif`},
	} {
		fs := memFiles(t, map[string][]byte{paths[0]: []byte(zeeboPetecaMod), paths[1]: []byte(zeeboPetecaMif)})
		sum, err := hashIn(t, fs, paths[0], hashZeebo)
		require.NoError(t, err, paths[0])
		assert.Equal(t, zeeboPetecaMD5, sum, paths[0])
	}

	fs := memFiles(t, map[string][]byte{"/Peteca/mod/279159/peteca.mod": []byte(zeeboPetecaMod)})
	_, err := hashIn(t, fs, "/Peteca/mod/279159/peteca.mod", hashZeebo)
	require.Error(t, err, "no manifest")

	fs = memFiles(t, map[string][]byte{
		"/Peteca/peteca.mod":     []byte(zeeboPetecaMod),
		"/Peteca/mif/279159.mif": []byte(zeeboPetecaMif),
	})
	_, err = hashIn(t, fs, "/Peteca/peteca.mod", hashZeebo)
	require.ErrorIs(t, err, errNoHash, "outside the layout")

	longest := "Peteca/mod/279159/pppppppppppppppppppppppppppppppppppppppppppppppp.mod"
	tooLong := "Peteca/mod/279159/ppppppppppppppppppppppppppppppppppppppppppppppppp.mod"
	fs = memFiles(t, map[string][]byte{
		longest:                 []byte(zeeboPetecaMod),
		tooLong:                 []byte(zeeboPetecaMod),
		"Peteca/mif/279159.mif": []byte(zeeboPetecaMif),
	})
	sum, err := hashIn(t, fs, longest, hashZeebo)
	require.NoError(t, err)
	assert.Equal(t, "71f890379e592837a962ff577ae0de2b", sum)
	_, err = hashIn(t, fs, tooLong, hashZeebo)
	require.ErrorIs(t, err, errNoHash, "too long for a directory record")
}

func TestHashRowRehashesWhenCompanionChanges(t *testing.T) {
	t.Parallel()
	mod := time.Unix(1_700_000_000, 0)
	stored := func(stat string) []database.MediaProperty {
		return []database.MediaProperty{
			prop(tags.TagPropertyHashRetroAchievements, "0123456789abcdef0123456789abcdef"),
			prop(tags.TagPropertyHashRetroAchievementsStat, stat),
		}
	}

	fs := memFiles(t, map[string][]byte{"/dos/game.dosz": dosGameZip()})
	require.NoError(t, fs.Chtimes("/dos/game.dosz", mod, mod))
	r := &run{fs: fs, files: filehash.NewLocator(fs, nil), hashing: true}
	t.Cleanup(r.files.Close)
	con := console{id: 26, hash: hashMSDOS}
	h := r.hashRow(t.Context(), "/dos/game.dosz", nil, con)
	require.Equal(t, "59a255662262f5ada32791b8c36e8ea7", h.md5)
	assert.Equal(t, "0123456789abcdef0123456789abcdef",
		r.hashRow(t.Context(), "/dos/game.dosz", stored(h.stat), con).md5, "nothing changed")
	require.NoError(t, afero.WriteFile(fs, "/dos/game.dosc", dosGameZip(), 0o600))
	again := r.hashRow(t.Context(), "/dos/game.dosz", stored(h.stat), con)
	assert.Equal(t, "dd0c0b0c170c30722784e5e962764c35", again.md5, "an added overlay")

	child := &mockZip{}
	child.add("base.dosz.parent", 0, 0)
	child.add("CHILD.TXT", 0x22B35429, 5)
	require.NoError(t, afero.WriteFile(fs, "/dos/child.dosz", child.finalize(""), 0o600))
	require.NoError(t, afero.WriteFile(fs, "/dos/base.dosz", dosGameZip(), 0o600))
	h = r.hashRow(t.Context(), "/dos/child.dosz", nil, con)
	require.Equal(t, "623c759476b8b5adb46362f8f0b60769", h.md5)
	require.NoError(t, afero.WriteFile(fs, "/dos/base.dosc", dosGameZip(), 0o600))
	again = r.hashRow(t.Context(), "/dos/child.dosz", stored(h.stat), con)
	assert.Equal(t, "ecd9d776cbaad63094829d7b8dbe5959", again.md5, "an overlay added to the parent")

	fs = memFiles(t, map[string][]byte{
		"/zeebo/Peteca/mod/279159/peteca.mod": []byte(zeeboPetecaMod),
		"/zeebo/Peteca/mif/279159.mif":        []byte(zeeboPetecaMif),
	})
	r = &run{fs: fs, files: filehash.NewLocator(fs, nil), hashing: true}
	t.Cleanup(r.files.Close)
	con = console{id: 70, hash: hashZeebo}
	h = r.hashRow(t.Context(), "/zeebo/Peteca/mod/279159/peteca.mod", nil, con)
	require.Equal(t, zeeboPetecaMD5, h.md5)
	later := mod.Add(time.Hour)
	require.NoError(t, fs.Chtimes("/zeebo/Peteca/mif/279159.mif", later, later))
	again = r.hashRow(t.Context(), "/zeebo/Peteca/mod/279159/peteca.mod", stored(h.stat), con)
	assert.Equal(t, zeeboPetecaMD5, again.md5, "a changed manifest is read again")
	assert.True(t, again.fresh)
}

func TestHashRowMSDOSInZipFolder(t *testing.T) {
	t.Parallel()
	archive := zipMembers(t,
		zipMember{name: "games/game.dosz", data: dosGameZip(), stored: true},
		zipMember{name: "games/game.dosc", data: dosGameZip()},
	)
	fs := memFiles(t, map[string][]byte{"/dos/pack.zip": archive})
	r := &run{fs: fs, files: filehash.NewLocator(fs, nil), hashing: true}
	t.Cleanup(r.files.Close)
	h := r.hashRow(t.Context(), "/dos/pack.zip/games/game.dosz", nil, console{id: 26, hash: hashMSDOS})
	assert.Equal(t, "dd0c0b0c170c30722784e5e962764c35", h.md5, "the overlay beside it in the archive")
}

func TestHashRowMSDOSDeflatedLongComment(t *testing.T) {
	t.Parallel()
	z := &mockZip{}
	z.add("FOLDER/", 0, 0)
	z.add("FOLDER/SUB.TXT", 0x4AD0CF31, 1)
	z.add("ROOT.TXT", 0xD3D99E8B, 1)
	dosz := z.finalize(strings.Repeat("c", 10_000))
	fs := memFiles(t, map[string][]byte{"/dos/pack.zip": zipMembers(t, zipMember{name: "game.dosz", data: dosz})})
	r := &run{fs: fs, files: filehash.NewLocator(fs, nil), hashing: true}
	t.Cleanup(r.files.Close)
	h := r.hashRow(t.Context(), "/dos/pack.zip/game.dosz", nil, console{id: 26, hash: hashMSDOS})
	assert.Equal(t, "59a255662262f5ada32791b8c36e8ea7", h.md5, "a compressed member is not read back for its comment")
}

// statErrFs fails to stat one path with an error other than its absence.
type statErrFs struct {
	afero.Fs
	path string
}

func (f statErrFs) Stat(name string) (os.FileInfo, error) {
	if name == f.path {
		return nil, &os.PathError{Op: "stat", Path: name, Err: os.ErrPermission}
	}
	return f.Fs.Stat(name) //nolint:wrapcheck // passes the wrapped file system's error through
}

func TestHashMSDOSOverlayStatError(t *testing.T) {
	t.Parallel()
	fs := statErrFs{Fs: memFiles(t, map[string][]byte{"/dos/game.dosz": dosGameZip()}), path: "/dos/game.dosc"}
	sum, err := hashMSDOSFile(fs, "/dos/game.dosz")
	require.Error(t, err, "an overlay that cannot be checked is not taken for an absent one")
	assert.Empty(t, sum)
}

func TestHashMSDOSParentOnlyFromDOSZOrZip(t *testing.T) {
	t.Parallel()
	child := &mockZip{}
	child.add("base.dosz.parent", 0, 0)
	child.add("CHILD.TXT", 0x22B35429, 5)
	childZip := child.finalize("")
	fs := memFiles(t, map[string][]byte{
		"/dos/base.dosz":  dosGameZip(),
		"/dos/child.zip":  childZip,
		"/dos/child.dos":  childZip,
		"/dos/plain.dos":  dosGameZip(),
		"/dos/child.DOSZ": childZip,
	})
	for _, p := range []string{"/dos/child.zip", "/dos/child.DOSZ"} {
		sum, err := hashIn(t, fs, p, hashMSDOS)
		require.NoError(t, err, p)
		assert.Equal(t, "623c759476b8b5adb46362f8f0b60769", sum, p)
	}
	sum, err := hashIn(t, fs, "/dos/plain.dos", hashMSDOS)
	require.NoError(t, err, "a zip of another name is hashed")
	assert.Equal(t, "59a255662262f5ada32791b8c36e8ea7", sum)
	_, err = hashIn(t, fs, "/dos/child.dos", hashMSDOS)
	require.ErrorIs(t, err, errNoHash, "its parent is not among the files its stored hash is checked against")
}

func TestHashZeeboZipFirstManifest(t *testing.T) {
	t.Parallel()
	z := &mockZip{}
	z.add("a/mif/279159.mif", zeeboManifestCRC, uint32(len(zeeboPetecaMif)))
	z.add("b/mif/279159.mif", 0x11111111, 999)
	z.add("mod/279159/peteca.mod", zeeboModCRC, uint32(len(zeeboPetecaMod)))
	for i := range 2000 {
		z.add(fmt.Sprintf("mod/x%d/m.mod", i), uint32(i), 10) //nolint:gosec // a small test count
		z.add(fmt.Sprintf("mif/y%d.mif", i), uint32(i), 1000)
	}
	sum, err := hashBytes(t, "/zeebo/game.zip", z.finalize(""), hashZeebo)
	require.NoError(t, err)
	assert.Equal(t, zeeboPetecaMD5, sum, "a module pairs with the first manifest of its id")
}

func TestHashRowSourceZipGames(t *testing.T) {
	t.Parallel()
	dosz := dosGameZip()
	z := &mockZip{}
	z.add("mod/279159/peteca.mod", zeeboModCRC, uint32(len(zeeboPetecaMod)))
	z.add("mif/279159.mif", zeeboManifestCRC, uint32(len(zeeboPetecaMif)))
	zeeboZip := z.finalize("")
	dos := sourcePath(t, "DOS", "game.dosz")
	zeebo := sourcePath(t, "Zeebo", "game.zip")
	module := sourcePath(t, "Zeebo", "mod", "279159", "peteca.mod")
	pl := newSourcePlatform(t, map[string][]byte{dos: dosz, zeebo: zeeboZip, module: []byte(zeeboPetecaMod)})
	pl.dirs[sourcePath(t, "DOS")] = []platforms.SourceEntry{{Name: "game.dosz", Size: int64(len(dosz))}}
	pl.dirs[sourcePath(t, "Zeebo")] = []platforms.SourceEntry{{Name: "game.zip", Size: int64(len(zeeboZip))}}
	pl.dirs[sourcePath(t, "Zeebo", "mod", "279159")] = []platforms.SourceEntry{
		{Name: "peteca.mod", Size: int64(len(zeeboPetecaMod))},
	}
	r := &run{fs: afero.NewMemMapFs(), files: filehash.NewLocator(afero.NewMemMapFs(), pl), hashing: true}

	assert.Empty(t, r.hashRow(t.Context(), dos, nil, console{id: 26, hash: hashMSDOS}).md5,
		"the overlay beside a served file cannot be seen")
	assert.Empty(t, r.hashRow(t.Context(), module, nil, console{id: 70, hash: hashZeebo}).md5,
		"nor the manifest beside a served module")
	assert.Zero(t, pl.readCount())
	assert.Equal(t, zeeboPetecaMD5, r.hashRow(t.Context(), zeebo, nil, console{id: 70, hash: hashZeebo}).md5,
		"a served zip holds the whole game")
}

func FuzzZipFiles(f *testing.F) {
	f.Add(dosGameZip())
	z64 := &mockZip{zip64: true}
	z64.add("README", 0x69FFE77E, 36)
	f.Add(z64.finalize(""))
	z := &mockZip{}
	z.add("mod/279159/peteca.mod", zeeboModCRC, uint32(len(zeeboPetecaMod)))
	z.add("mif/279159.mif", zeeboManifestCRC, uint32(len(zeeboPetecaMif)))
	f.Add(z.finalize("comment"))
	f.Fuzz(func(t *testing.T, data []byte) {
		fs := afero.NewMemMapFs()
		if err := afero.WriteFile(fs, "/g/game.dosz", data, 0o600); err != nil {
			t.Skip()
		}
		_ = afero.WriteFile(fs, "/g/game.zip", data, 0o600)
		_, _ = hashMSDOSFile(fs, "/g/game.dosz")
		_, _ = hashZeeboFile(fs, "/g/game.zip")
	})
}

// openErrFs fails to open one path while still stating it.
type openErrFs struct {
	afero.Fs
	path string
}

func (f openErrFs) Open(name string) (afero.File, error) {
	if name == f.path {
		return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrPermission}
	}
	return f.Fs.Open(name) //nolint:wrapcheck // passes the wrapped file system's error through
}

func TestLocateUnreadableCueHasNoStat(t *testing.T) {
	t.Parallel()
	files := memFiles(t, map[string][]byte{"/pce/game.cue": []byte("FILE \"game.bin\" BINARY\n")})
	fs := openErrFs{Fs: files, path: "/pce/game.cue"}
	r := &run{fs: fs, files: filehash.NewLocator(fs, nil), hashing: true}
	t.Cleanup(r.files.Close)
	_, stat, ok := r.locate(t.Context(), "/pce/game.cue", hashPCECD)
	assert.False(t, ok, "a cue sheet that cannot be read has no known tracks to reuse a hash against")
	assert.Empty(t, stat)
}
