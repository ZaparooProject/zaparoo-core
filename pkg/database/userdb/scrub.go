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

package userdb

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// errScrubUnsupported means the file uses a layout the scrubber does not
// handle. The caller rebuilds the copy instead.
var errScrubUnsupported = errors.New("database layout not supported by the free-space scrub")

// scrubMaxFileSize keeps the file below the lock-byte page at 1 GiB, which
// is neither a b-tree nor a free page.
const scrubMaxFileSize = 1 << 30

// SQLite b-tree page types.
const (
	pageInteriorIndex = 0x02
	pageInteriorTable = 0x05
	pageLeafIndex     = 0x0a
	pageLeafTable     = 0x0d
)

// scrubFreeSpace zeroes every byte of the SQLite file at path that holds no
// live data: free-list pages, the unallocated gap and free blocks inside each
// b-tree page, and the unused tail of each overflow chain. Deleted rows leave
// their bytes in those places until the space is reused, and a page-for-page
// copy would carry them. Live data, page layout and the free-block chains are
// left as they are, so an unchanged page scrubs to the same bytes every time.
//
// roots are the root pages of every table and index other than the schema
// table on page 1. Every page of the file must be reached exactly once from
// the roots or the free list, or the scrub fails without being trusted.
func scrubFreeSpace(ctx context.Context, path string, roots []uint32) (err error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // path is the private transfer copy
	if err != nil {
		return fmt.Errorf("opening copy to scrub: %w", err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("closing scrubbed copy: %w", closeErr))
		}
	}()
	s, err := newPageScrubber(ctx, f)
	if err != nil {
		return err
	}
	if listErr := s.scrubFreeList(); listErr != nil {
		return listErr
	}
	for _, root := range append([]uint32{1}, roots...) {
		if treeErr := s.scrubTree(root); treeErr != nil {
			return treeErr
		}
	}
	for page, seen := range s.seen {
		if !seen {
			return fmt.Errorf("%w: page %d is not reachable", errScrubUnsupported, page+1)
		}
	}
	if err = ctx.Err(); err != nil {
		return fmt.Errorf("scrubbing copy: %w", err)
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("syncing scrubbed copy: %w", err)
	}
	return nil
}

type pageScrubber struct {
	ctx      context.Context
	f        *os.File
	seen     []bool
	header   []byte
	pageSize int
	usable   int
}

func newPageScrubber(ctx context.Context, f *os.File) (*pageScrubber, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("reading copy size: %w", err)
	}
	header := make([]byte, 100)
	if _, err = io.ReadFull(io.NewSectionReader(f, 0, 100), header); err != nil {
		return nil, fmt.Errorf("reading copy header: %w", err)
	}
	if !bytes.Equal(header[:16], []byte("SQLite format 3\x00")) {
		return nil, fmt.Errorf("%w: not an SQLite file", errScrubUnsupported)
	}
	pageSize := int(binary.BigEndian.Uint16(header[16:18]))
	if pageSize == 1 {
		pageSize = 65536
	}
	if pageSize < 512 || pageSize&(pageSize-1) != 0 {
		return nil, fmt.Errorf("%w: page size %d", errScrubUnsupported, pageSize)
	}
	usable := pageSize - int(header[20])
	pageCount := binary.BigEndian.Uint32(header[28:32])
	switch {
	case usable < 480:
		return nil, fmt.Errorf("%w: usable page size %d", errScrubUnsupported, usable)
	case info.Size() > scrubMaxFileSize:
		return nil, fmt.Errorf("%w: file is %d bytes", errScrubUnsupported, info.Size())
	case info.Size() != int64(pageCount)*int64(pageSize):
		return nil, fmt.Errorf("%w: header says %d pages, file is %d bytes",
			errScrubUnsupported, pageCount, info.Size())
	case binary.BigEndian.Uint32(header[52:56]) != 0:
		// Auto-vacuum adds pointer-map pages the scrubber does not walk.
		return nil, fmt.Errorf("%w: auto-vacuum is on", errScrubUnsupported)
	}
	return &pageScrubber{
		ctx: ctx, f: f, header: header, pageSize: pageSize, usable: usable, seen: make([]bool, pageCount),
	}, nil
}

// claim marks page as reached, failing on a page outside the file or one
// reached twice. Every page is claimed before it is read, so this is also
// where a canceled scrub stops.
func (s *pageScrubber) claim(page uint32) error {
	if err := s.ctx.Err(); err != nil {
		return fmt.Errorf("scrubbing copy: %w", err)
	}
	if page == 0 || uint64(page) > uint64(len(s.seen)) {
		return fmt.Errorf("%w: page %d is outside the file", errScrubUnsupported, page)
	}
	if s.seen[page-1] {
		return fmt.Errorf("%w: page %d is reached twice", errScrubUnsupported, page)
	}
	s.seen[page-1] = true
	return nil
}

func (s *pageScrubber) read(page uint32) ([]byte, error) {
	buf := make([]byte, s.pageSize)
	if _, err := s.f.ReadAt(buf, int64(page-1)*int64(s.pageSize)); err != nil {
		return nil, fmt.Errorf("reading page %d: %w", page, err)
	}
	return buf, nil
}

// write stores buf as page when it differs from orig.
func (s *pageScrubber) write(page uint32, orig, buf []byte) error {
	if bytes.Equal(orig, buf) {
		return nil
	}
	if _, err := s.f.WriteAt(buf, int64(page-1)*int64(s.pageSize)); err != nil {
		return fmt.Errorf("writing page %d: %w", page, err)
	}
	return nil
}

// scrubFreeList zeroes every free-list leaf page, and each trunk page past
// its list of leaves.
func (s *pageScrubber) scrubFreeList() error {
	trunk := binary.BigEndian.Uint32(s.header[32:36])
	want := binary.BigEndian.Uint32(s.header[36:40])
	var count uint32
	for trunk != 0 {
		if err := s.claim(trunk); err != nil {
			return err
		}
		count++
		buf, err := s.read(trunk)
		if err != nil {
			return err
		}
		orig := bytes.Clone(buf)
		leaves := binary.BigEndian.Uint32(buf[4:8])
		if int64(leaves) > int64(s.usable/4-2) {
			return fmt.Errorf("%w: free-list trunk %d lists %d leaves", errScrubUnsupported, trunk, leaves)
		}
		zero := make([]byte, s.pageSize)
		for i := range leaves {
			leaf := binary.BigEndian.Uint32(buf[8+4*i:])
			if claimErr := s.claim(leaf); claimErr != nil {
				return claimErr
			}
			count++
			if _, err = s.f.WriteAt(zero, int64(leaf-1)*int64(s.pageSize)); err != nil {
				return fmt.Errorf("zeroing free page %d: %w", leaf, err)
			}
		}
		clear(buf[8+4*leaves : s.usable])
		if writeErr := s.write(trunk, orig, buf); writeErr != nil {
			return writeErr
		}
		trunk = binary.BigEndian.Uint32(buf[0:4])
	}
	if count != want {
		return fmt.Errorf("%w: free list has %d pages, header says %d", errScrubUnsupported, count, want)
	}
	return nil
}

// scrubTree scrubs the b-tree rooted at root and every overflow chain it
// points to.
func (s *pageScrubber) scrubTree(root uint32) error {
	pending := []uint32{root}
	for len(pending) > 0 {
		page := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		children, err := s.scrubBTreePage(page)
		if err != nil {
			return err
		}
		pending = append(pending, children...)
	}
	return nil
}

// scrubBTreePage zeroes the parts of one b-tree page that hold no cell, keeping
// the four-byte header of each free block so the free-block chain stays
// intact. It returns the page's child pages.
func (s *pageScrubber) scrubBTreePage(page uint32) ([]uint32, error) {
	if err := s.claim(page); err != nil {
		return nil, err
	}
	buf, err := s.read(page)
	if err != nil {
		return nil, err
	}
	orig := bytes.Clone(buf)
	base := 0
	if page == 1 {
		base = 100
	}
	kind := buf[base]
	headerSize := 8
	switch kind {
	case pageInteriorIndex, pageInteriorTable:
		headerSize = 12
	case pageLeafIndex, pageLeafTable:
	default:
		return nil, fmt.Errorf("%w: page %d has type %#x", errScrubUnsupported, page, kind)
	}
	cellCount := int(binary.BigEndian.Uint16(buf[base+3:]))
	pointersEnd := base + headerSize + 2*cellCount
	if pointersEnd > s.usable {
		return nil, fmt.Errorf("%w: page %d has %d cells", errScrubUnsupported, page, cellCount)
	}

	keep := make([]bool, s.usable)
	for i := range pointersEnd {
		keep[i] = true
	}
	var children []uint32
	if headerSize == 12 {
		children = append(children, binary.BigEndian.Uint32(buf[base+8:]))
	}
	for i := range cellCount {
		offset := int(binary.BigEndian.Uint16(buf[base+headerSize+2*i:]))
		if offset < pointersEnd {
			return nil, fmt.Errorf("%w: page %d cell %d overlaps the header", errScrubUnsupported, page, i)
		}
		cell, cellErr := s.parseCell(buf, kind, offset)
		if cellErr != nil {
			return nil, fmt.Errorf("page %d cell %d: %w", page, i, cellErr)
		}
		for j := offset; j < offset+cell.size; j++ {
			keep[j] = true
		}
		if cell.child != 0 {
			children = append(children, cell.child)
		}
		if cell.overflow != 0 {
			if overflowErr := s.scrubOverflow(cell.overflow, cell.overflowBytes); overflowErr != nil {
				return nil, overflowErr
			}
		}
	}
	// Free blocks: keep the next-pointer and size, zero the rest.
	for block, hops := int(binary.BigEndian.Uint16(buf[base+1:])), 0; block != 0; hops++ {
		if block < pointersEnd || block+4 > s.usable || hops > s.usable/4 {
			return nil, fmt.Errorf("%w: page %d has a bad free block at %d", errScrubUnsupported, page, block)
		}
		for j := block; j < block+4; j++ {
			if keep[j] {
				return nil, fmt.Errorf("%w: page %d free block %d overlaps a cell", errScrubUnsupported, page, block)
			}
			keep[j] = true
		}
		block = int(binary.BigEndian.Uint16(buf[block:]))
	}
	for j := range keep {
		if !keep[j] {
			buf[j] = 0
		}
	}
	return children, s.write(page, orig, buf)
}

type btreeCell struct {
	child         uint32
	overflow      uint32
	overflowBytes int
	size          int
}

// parseCell reads the cell at offset on a page of the given kind.
func (s *pageScrubber) parseCell(buf []byte, kind byte, offset int) (btreeCell, error) {
	var cell btreeCell
	if offset < 4 || offset >= s.usable {
		return cell, fmt.Errorf("%w: cell offset %d", errScrubUnsupported, offset)
	}
	pos := offset
	if kind == pageInteriorIndex || kind == pageInteriorTable {
		if pos+4 > s.usable {
			return cell, fmt.Errorf("%w: truncated cell", errScrubUnsupported)
		}
		cell.child = binary.BigEndian.Uint32(buf[pos:])
		pos += 4
	}
	if kind == pageInteriorTable {
		_, n := readSQLiteVarint(buf[pos:s.usable])
		if n == 0 {
			return cell, fmt.Errorf("%w: bad rowid", errScrubUnsupported)
		}
		cell.size = pos + n - offset
		return cell, nil
	}
	rawPayload, n := readSQLiteVarint(buf[pos:s.usable])
	if n == 0 || rawPayload > scrubMaxFileSize {
		return cell, fmt.Errorf("%w: bad payload size", errScrubUnsupported)
	}
	payload := int(rawPayload) //nolint:gosec // bounded by scrubMaxFileSize above
	pos += n
	if kind == pageLeafTable {
		_, n = readSQLiteVarint(buf[pos:s.usable])
		if n == 0 {
			return cell, fmt.Errorf("%w: bad rowid", errScrubUnsupported)
		}
		pos += n
	}
	local := s.localPayload(kind, payload)
	pos += local
	if local < payload {
		if pos+4 > s.usable {
			return cell, fmt.Errorf("%w: truncated overflow pointer", errScrubUnsupported)
		}
		cell.overflow = binary.BigEndian.Uint32(buf[pos:])
		cell.overflowBytes = payload - local
		pos += 4
	}
	if pos > s.usable {
		return cell, fmt.Errorf("%w: cell runs past the page", errScrubUnsupported)
	}
	// SQLite never stores a cell in fewer than four bytes.
	cell.size = max(pos-offset, 4)
	if offset+cell.size > s.usable {
		return cell, fmt.Errorf("%w: cell runs past the page", errScrubUnsupported)
	}
	return cell, nil
}

// localPayload is how many payload bytes SQLite keeps on the b-tree page,
// from the file format's spill rules.
func (s *pageScrubber) localPayload(kind byte, payload int) int {
	u := s.usable
	maxLocal := (u-12)*64/255 - 23
	if kind == pageLeafTable {
		maxLocal = u - 35
	}
	if payload <= maxLocal {
		return payload
	}
	minLocal := (u-12)*32/255 - 23
	k := minLocal + (payload-minLocal)%(u-4)
	if k <= maxLocal {
		return k
	}
	return minLocal
}

// scrubOverflow claims an overflow chain holding remaining payload bytes and
// zeroes the unused tail of its last page.
func (s *pageScrubber) scrubOverflow(page uint32, remaining int) error {
	perPage := s.usable - 4
	for page != 0 {
		if remaining <= 0 {
			return fmt.Errorf("%w: overflow chain runs past its payload", errScrubUnsupported)
		}
		if err := s.claim(page); err != nil {
			return err
		}
		if remaining > perPage {
			buf := make([]byte, 4)
			if _, err := s.f.ReadAt(buf, int64(page-1)*int64(s.pageSize)); err != nil {
				return fmt.Errorf("reading overflow page %d: %w", page, err)
			}
			remaining -= perPage
			page = binary.BigEndian.Uint32(buf)
			continue
		}
		buf, err := s.read(page)
		if err != nil {
			return err
		}
		if binary.BigEndian.Uint32(buf[0:4]) != 0 {
			return fmt.Errorf("%w: overflow chain runs past its payload", errScrubUnsupported)
		}
		orig := bytes.Clone(buf)
		clear(buf[4+remaining : s.usable])
		return s.write(page, orig, buf)
	}
	return fmt.Errorf("%w: overflow chain ends early", errScrubUnsupported)
}

// readSQLiteVarint decodes an SQLite varint, returning its value and length,
// or a zero length when b is too short.
func readSQLiteVarint(b []byte) (value uint64, n int) {
	for i := range 8 {
		if i >= len(b) {
			return 0, 0
		}
		value = value<<7 | uint64(b[i]&0x7f)
		if b[i]&0x80 == 0 {
			return value, i + 1
		}
	}
	if len(b) < 9 {
		return 0, 0
	}
	return value<<8 | uint64(b[8]), 9
}

// schemaRoots lists the root page of every table and index in the database.
func schemaRoots(ctx context.Context, db *sql.DB) ([]uint32, error) {
	rows, err := db.QueryContext(ctx, "SELECT rootpage FROM sqlite_schema WHERE rootpage > 0")
	if err != nil {
		return nil, fmt.Errorf("listing root pages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var roots []uint32
	for rows.Next() {
		var root int64
		if err = rows.Scan(&root); err != nil {
			return nil, fmt.Errorf("reading root page: %w", err)
		}
		if root <= 0 || root > 1<<31 {
			return nil, fmt.Errorf("%w: root page %d", errScrubUnsupported, root)
		}
		roots = append(roots, uint32(root))
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("listing root pages: %w", err)
	}
	return roots, nil
}
