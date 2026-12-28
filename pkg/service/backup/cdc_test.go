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

package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cdcTestData returns size deterministic pseudo-random bytes from a
// splitmix64 stream, so golden vectors do not depend on math/rand.
func cdcTestData(seed uint64, size int) []byte {
	data := make([]byte, size+8)
	state := seed
	for i := 0; i < size; i += 8 {
		state += 0x9e3779b97f4a7c15
		z := state
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		binary.LittleEndian.PutUint64(data[i:], z^(z>>31))
	}
	return data[:size]
}

func chunkTestBytes(t testing.TB, data []byte) (whole string, parts []remoteManifestPart) {
	t.Helper()
	whole, parts, err := chunkRemoteFile(context.Background(), bytes.NewReader(data), int64(len(data)), nil)
	require.NoError(t, err)
	return whole, parts
}

func partSizes(parts []remoteManifestPart) []int64 {
	sizes := make([]int64, len(parts))
	for i, part := range parts {
		sizes[i] = part.Size
	}
	return sizes
}

// assertPartsCoverData checks that parts concatenate back to data, that each
// part hash matches its bytes, and that the whole hash matches data.
func assertPartsCoverData(t testing.TB, data []byte, whole string, parts []remoteManifestPart) {
	t.Helper()
	sum := sha256.Sum256(data)
	require.Equal(t, hex.EncodeToString(sum[:]), whole)
	var offset int64
	for i, part := range parts {
		require.Positive(t, part.Size, "part %d", i)
		require.LessOrEqual(t, offset+part.Size, int64(len(data)), "part %d", i)
		partSum := sha256.Sum256(data[offset : offset+part.Size])
		require.Equal(t, hex.EncodeToString(partSum[:]), part.SHA256, "part %d", i)
		offset += part.Size
	}
	require.Equal(t, int64(len(data)), offset)
}

func TestCDCGearTableIsPinned(t *testing.T) {
	t.Parallel()
	// The gear table is part of the wire format: these entries must never
	// change, or every chunked file uploads again in full.
	assert.Equal(t, "6839b482d9771ffe", fmt.Sprintf("%016x", cdcGear[0]))
	assert.Equal(t, "39fde6a64e003632", fmt.Sprintf("%016x", cdcGear[255]))
}

func TestChunkRemoteFileGoldenVectors(t *testing.T) {
	t.Parallel()
	data := cdcTestData(1, 1<<20)

	whole, parts := chunkTestBytes(t, data)

	assertPartsCoverData(t, data, whole, parts)
	assert.Equal(t,
		"[37975 76400 69587 93413 92864 69912 28908 70204 67927 92601 94723 70352 132127 51583]",
		fmt.Sprint(partSizes(parts)))
	assert.Equal(t, "43c931b9d673380a3769427e1dbe42b07cb9456f4455baeaf7375477824a9cea", parts[0].SHA256)
	assert.Equal(t, "4e210b9d6aa754f8c81ae4a09fcbd7f096d5fcc966edd65a297dc0e266fddbae", parts[len(parts)-1].SHA256)
}

// sqliteTestData returns size bytes that start with the SQLite header, so
// they chunk with the SQLite profile.
func sqliteTestData(seed uint64, size int) []byte {
	data := cdcTestData(seed, size)
	copy(data, sqliteFileMagic)
	return data
}

// assertPartsWithinProfile checks every part against the profile's maximum
// and every part but the last against its minimum.
func assertPartsWithinProfile(t testing.TB, profile *cdcProfile, parts []remoteManifestPart) {
	t.Helper()
	for i, part := range parts {
		assert.LessOrEqual(t, part.Size, int64(profile.maxSize), "part %d", i)
		if i < len(parts)-1 {
			assert.GreaterOrEqual(t, part.Size, int64(profile.minSize), "part %d", i)
		}
	}
}

func TestChunkRemoteFileSQLiteGoldenVectors(t *testing.T) {
	t.Parallel()
	data := sqliteTestData(1, 256<<10)

	whole, parts := chunkTestBytes(t, data)

	assertPartsCoverData(t, data, whole, parts)
	assert.Equal(t,
		"[13300 9191 9764 3061 2659 9779 10281 2226 10530 8916 10280 9744 8289 11789 6632 "+
			"8726 9588 8683 10777 8428 10531 9815 10600 9162 9583 9520 8903 11407 8241 1739]",
		fmt.Sprint(partSizes(parts)))
	assert.Equal(t, "10b9dc2647c23d9a4e1d5673f758b2001a41cf3a4eccef9735ed84af58ab91dc", parts[0].SHA256)
	assert.Equal(t, "4da6a8faba5b66a203cd39c16af0542463d5c4e52023501e7878081a70b9f53b", parts[len(parts)-1].SHA256)
}

func TestChunkRemoteFileBounds(t *testing.T) {
	t.Parallel()
	profiles := []struct {
		profile *cdcProfile
		data    func(seed uint64, size int) []byte
		name    string
	}{
		{name: "default", profile: &cdcDefaultProfile, data: cdcTestData},
		{name: "sqlite", profile: &cdcSQLiteProfile, data: sqliteTestData},
	}
	for _, p := range profiles {
		minSize, maxSize := p.profile.minSize, p.profile.maxSize
		for _, size := range []int{16, minSize, minSize + 1, maxSize, maxSize + 1, 3 << 20} {
			t.Run(p.name+"/"+strconv.Itoa(size), func(t *testing.T) {
				t.Parallel()
				data := p.data(7, size)

				whole, parts := chunkTestBytes(t, data)

				assertPartsCoverData(t, data, whole, parts)
				assertPartsWithinProfile(t, p.profile, parts)
			})
		}
	}
}

func TestChunkRemoteFileEmptyAndTinyInputs(t *testing.T) {
	t.Parallel()
	for _, size := range []int{0, 1, 15} {
		data := cdcTestData(7, size)

		whole, parts := chunkTestBytes(t, data)

		assertPartsCoverData(t, data, whole, parts)
	}
}

func TestCDCProfileFor(t *testing.T) {
	t.Parallel()
	assert.Same(t, &cdcSQLiteProfile, cdcProfileFor([]byte(sqliteFileMagic+"rest")))
	assert.Same(t, &cdcSQLiteProfile, cdcProfileFor([]byte(sqliteFileMagic)))
	assert.Same(t, &cdcDefaultProfile, cdcProfileFor([]byte("SQLite format 3")))
	assert.Same(t, &cdcDefaultProfile, cdcProfileFor([]byte("SQLite format 3\x01")))
	assert.Same(t, &cdcDefaultProfile, cdcProfileFor(nil))
}

func TestChunkRemoteFileUniformInputCutsAtMax(t *testing.T) {
	t.Parallel()
	// A run of one byte value never matches the mask, so every part but
	// the tail is the maximum size.
	maxSize := int64(cdcDefaultProfile.maxSize)
	data := make([]byte, 2*maxSize+100)

	whole, parts := chunkTestBytes(t, data)

	assertPartsCoverData(t, data, whole, parts)
	assert.Equal(t, []int64{maxSize, maxSize, 100}, partSizes(parts))
}

func TestChunkRemoteFileSQLiteUniformInputCutsAtSQLiteMax(t *testing.T) {
	t.Parallel()
	maxSize := int64(cdcSQLiteProfile.maxSize)
	data := make([]byte, 2*maxSize+100)
	copy(data, sqliteFileMagic)

	whole, parts := chunkTestBytes(t, data)

	assertPartsCoverData(t, data, whole, parts)
	assert.Equal(t, []int64{maxSize, maxSize, 100}, partSizes(parts))
}

func TestChunkRemoteFileSmallReadsMatchOneRead(t *testing.T) {
	t.Parallel()
	data := cdcTestData(3, 900<<10)
	whole, parts := chunkTestBytes(t, data)

	gotWhole, gotParts, err := chunkRemoteFile(
		context.Background(), iotest.OneByteReader(bytes.NewReader(data)), int64(len(data)), nil,
	)

	require.NoError(t, err)
	assert.Equal(t, whole, gotWhole)
	assert.Equal(t, parts, gotParts)
}

func TestChunkRemoteFileLocalEditChangesNearbyPartsOnly(t *testing.T) {
	t.Parallel()
	data := cdcTestData(5, 4<<20)
	_, before := chunkTestBytes(t, data)
	require.Greater(t, len(before), 20)

	// Insert bytes in the middle of the file.
	offset := len(data) / 2
	edited := make([]byte, 0, len(data)+100)
	edited = append(edited, data[:offset]...)
	edited = append(edited, bytes.Repeat([]byte{0xa5}, 100)...)
	edited = append(edited, data[offset:]...)
	_, after := chunkTestBytes(t, edited)

	known := make(map[string]struct{}, len(before))
	for _, part := range before {
		known[part.SHA256] = struct{}{}
	}
	changed := 0
	for _, part := range after {
		if _, ok := known[part.SHA256]; !ok {
			changed++
		}
	}
	assert.Positive(t, changed)
	assert.LessOrEqual(t, changed, 3, "an insert must only change the parts around it")
}

func TestChunkRemoteFileSQLitePageEditChangesNearbyPartsOnly(t *testing.T) {
	t.Parallel()
	data := sqliteTestData(5, 4<<20)
	_, before := chunkTestBytes(t, data)
	require.Greater(t, len(before), 300)

	// Rewrite one 4 KiB page in place, as SQLite does.
	edited := bytes.Clone(data)
	copy(edited[100*4096:], cdcTestData(6, 4096))
	_, after := chunkTestBytes(t, edited)

	known := make(map[string]struct{}, len(before))
	for _, part := range before {
		known[part.SHA256] = struct{}{}
	}
	var changedBytes int64
	for _, part := range after {
		if _, ok := known[part.SHA256]; !ok {
			changedBytes += part.Size
		}
	}
	assert.Positive(t, changedBytes)
	assert.LessOrEqual(t, changedBytes, int64(3*cdcSQLiteProfile.maxSize),
		"a page rewrite must only change the parts around it")
}

func TestChunkRemoteFileRejectsSizeMismatch(t *testing.T) {
	t.Parallel()
	data := cdcTestData(9, 300<<10)
	tests := []struct {
		name string
		size int64
	}{
		{name: "shorter than declared", size: int64(len(data)) + 1},
		{name: "longer than declared", size: int64(len(data)) - 1},
		{name: "negative", size: -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := chunkRemoteFile(context.Background(), bytes.NewReader(data), tt.size, nil)
			require.ErrorIs(t, err, errChunkSourceSize)
		})
	}
}

func TestChunkRemoteFileHonorsCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	data := cdcTestData(11, 300<<10)

	_, _, err := chunkRemoteFile(ctx, bytes.NewReader(data), int64(len(data)), nil)

	require.ErrorIs(t, err, context.Canceled)
}

func TestChunkRemoteFileReturnsReadError(t *testing.T) {
	t.Parallel()
	readErr := errors.New("disk gone")

	_, _, err := chunkRemoteFile(context.Background(), iotest.ErrReader(readErr), 10, nil)

	require.ErrorIs(t, err, readErr)
}

func FuzzChunkRemoteFile(f *testing.F) {
	f.Add([]byte{}, uint64(0), uint32(0))
	f.Add([]byte("zaparoo"), uint64(1), uint32(600<<10))
	f.Add(bytes.Repeat([]byte{0xff}, 64), uint64(2), uint32(remoteMaxPartSize+1))
	f.Add([]byte(sqliteFileMagic), uint64(3), uint32(300<<10))
	f.Fuzz(func(t *testing.T, prefix []byte, seed uint64, extra uint32) {
		// The fuzzed prefix leads a pseudo-random tail of up to 1 MiB, so
		// inputs reach past the maximum part size.
		data := append(bytes.Clone(prefix), cdcTestData(seed, int(extra%(1<<20)))...)

		whole, parts := chunkTestBytes(t, data)

		assertPartsCoverData(t, data, whole, parts)
		profile := cdcProfileFor(data)
		for i, part := range parts {
			if part.Size > int64(profile.maxSize) || (i < len(parts)-1 && part.Size < int64(profile.minSize)) {
				t.Fatalf("part %d has size %d", i, part.Size)
			}
		}
	})
}

func BenchmarkChunkRemoteFile(b *testing.B) {
	data := cdcTestData(13, 16<<20)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		_, _, err := chunkRemoteFile(context.Background(), bytes.NewReader(data), int64(len(data)), nil)
		if err != nil {
			b.Fatal(err)
		}
	}
}
