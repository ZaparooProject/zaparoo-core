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
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// Content-defined chunking for remote backup uploads. A large file that
// changes in place, such as an SQLite database, is sent as parts whose
// boundaries follow the content, so a local edit only changes the parts
// around it and the next run uploads those parts instead of the whole file.
//
// The chunker is FastCDC with normalized chunking. Every constant here, both
// profiles and the gear table are part of the wire format in effect: changing
// any of them moves every boundary, and every chunked file would upload again
// in full.
const (
	// remoteChunkThreshold is the smallest file sent as parts. Smaller files
	// fit in a few parts at most and gain nothing from being split.
	remoteChunkThreshold = 256 << 10
	// remoteMaxFileParts is the server's limit on the parts of one manifest
	// entry. It is also the client's cap on the parts of one category, which
	// keeps a manifest leaf of up to 512 entries under the server's 3 MiB
	// leaf limit. remoteMaxCommitParts is the server's limit on one commit.
	remoteMaxFileParts   = 16384
	remoteMaxCommitParts = 32768
	// remoteMaxPartSize is the server's limit on one part.
	remoteMaxPartSize = 256 << 10

	cdcGearSeed = 0x5a61706172_6f6f
	// cdcReadBuffer holds two maximum-size parts of the largest profile, so
	// a full candidate window is always buffered after the previous part is
	// consumed.
	cdcReadBuffer = 2 * remoteMaxPartSize
)

// cdcProfile is one set of chunk sizes. The masks select high bits of the
// rolling fingerprint, which mix in the most recent bytes the least.
// Normalized chunking uses a mask two bits harder than the average size
// before the average and one two bits easier after it, which narrows the size
// distribution around the average.
type cdcProfile struct {
	minSize int
	avgSize int
	maxSize int
	maskS   uint64
	maskL   uint64
}

// cdcHighMask returns a mask of the top bits bits of a fingerprint.
func cdcHighMask(bits uint) uint64 {
	return ((1 << bits) - 1) << (64 - bits)
}

var (
	// cdcDefaultProfile chunks every file that is not an SQLite database.
	cdcDefaultProfile = cdcProfile{
		minSize: 16 << 10,
		avgSize: 64 << 10,
		maxSize: 256 << 10,
		maskS:   cdcHighMask(18),
		maskL:   cdcHighMask(14),
	}
	// cdcSQLiteProfile chunks SQLite databases. A database changes a few
	// scattered 4 KiB pages at a time, so small parts keep an upload close
	// to the pages that changed.
	cdcSQLiteProfile = cdcProfile{
		minSize: 2 << 10,
		avgSize: 8 << 10,
		maxSize: 32 << 10,
		maskS:   cdcHighMask(15),
		maskL:   cdcHighMask(11),
	}
)

// sqliteFileMagic is the header every SQLite 3 database file starts with.
const sqliteFileMagic = "SQLite format 3\x00"

// cdcProfileFor chooses the profile from the start of a file's content.
func cdcProfileFor(head []byte) *cdcProfile {
	if bytes.HasPrefix(head, []byte(sqliteFileMagic)) {
		return &cdcSQLiteProfile
	}
	return &cdcDefaultProfile
}

var cdcGear = newCDCGear(cdcGearSeed)

// newCDCGear fills the gear table from splitmix64, so the table is fixed by
// the seed instead of being a 256-entry literal.
func newCDCGear(seed uint64) [256]uint64 {
	var gear [256]uint64
	state := seed
	for i := range gear {
		state += 0x9e3779b97f4a7c15
		z := state
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		gear[i] = z ^ (z >> 31)
	}
	return gear
}

// remoteManifestPart is one content-addressed part of a chunked manifest
// entry. Parts are stored and fetched as ordinary backup objects.
type remoteManifestPart struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// cut returns the length of the next part at the start of data. data holds
// at least maxSize bytes unless it is the tail of the input.
func (p *cdcProfile) cut(data []byte) int {
	n := len(data)
	if n <= p.minSize {
		return n
	}
	if n > p.maxSize {
		n = p.maxSize
	}
	normal := min(p.avgSize, n)
	var fp uint64
	i := p.minSize
	for ; i < normal; i++ {
		fp = (fp << 1) + cdcGear[data[i]]
		if fp&p.maskS == 0 {
			return i + 1
		}
	}
	for ; i < n; i++ {
		fp = (fp << 1) + cdcGear[data[i]]
		if fp&p.maskL == 0 {
			return i + 1
		}
	}
	return n
}

var errChunkSourceSize = errors.New("chunked source size changed")

// chunkRemoteFile reads exactly size bytes from r and returns the SHA-256 of
// the whole content together with its parts, in one pass. The profile comes
// from the content: an SQLite database gets small parts, anything else the
// default ones. It fails with errChunkSourceSize when r holds fewer or more
// than size bytes.
func chunkRemoteFile(
	ctx context.Context, r io.Reader, size int64, pauser *syncutil.Pauser,
) (whole string, parts []remoteManifestPart, err error) {
	if size < 0 {
		return "", nil, fmt.Errorf("%w: negative size", errChunkSourceSize)
	}
	reader := &contextReader{ctx: ctx, reader: r}
	wholeHash := sha256.New()
	partHash := sha256.New()
	buf := make([]byte, cdcReadBuffer)
	start, end := 0, 0
	var read int64
	eof := false
	var profile *cdcProfile
	for {
		for !eof && end-start < remoteMaxPartSize {
			if start > 0 && end == len(buf) {
				end = copy(buf, buf[start:end])
				start = 0
			}
			if waitErr := pauser.Wait(ctx); waitErr != nil {
				return "", nil, fmt.Errorf("chunking backup source: %w", waitErr)
			}
			want := len(buf) - end
			if remaining := size - read; int64(want) > remaining {
				want = int(remaining)
			}
			if want == 0 {
				eof = true
				break
			}
			n, readErr := reader.Read(buf[end : end+want])
			end += n
			read += int64(n)
			if errors.Is(readErr, io.EOF) {
				eof = true
				break
			}
			if readErr != nil {
				return "", nil, readErr
			}
		}
		if start == end {
			break
		}
		if profile == nil {
			// The first fill holds the whole file or a full window, so the
			// header is always there to choose from.
			profile = cdcProfileFor(buf[start:end])
		}
		cut := profile.cut(buf[start:end])
		chunk := buf[start : start+cut]
		partHash.Reset()
		_, _ = partHash.Write(chunk)
		_, _ = wholeHash.Write(chunk)
		parts = append(parts, remoteManifestPart{
			SHA256: hex.EncodeToString(partHash.Sum(nil)),
			Size:   int64(cut),
		})
		start += cut
	}
	if read != size {
		return "", nil, fmt.Errorf("%w: read %d of %d bytes", errChunkSourceSize, read, size)
	}
	var extra [1]byte
	extraSize, extraErr := reader.Read(extra[:])
	if extraErr != nil && !errors.Is(extraErr, io.EOF) {
		return "", nil, extraErr
	}
	if extraSize != 0 {
		return "", nil, fmt.Errorf("%w: more than %d bytes", errChunkSourceSize, size)
	}
	return hex.EncodeToString(wholeHash.Sum(nil)), parts, nil
}
