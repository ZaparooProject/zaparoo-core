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

package pn532

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"

	pn532 "github.com/ZaparooProject/go-pn532"
	"github.com/ZaparooProject/go-pn532/tagops"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/nfctag"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/nfctag/tagsim"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/toys"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadTag_NoTagOps(t *testing.T) {
	t.Parallel()

	reader := &Reader{tagOps: nil}
	detectedTag := &pn532.DetectedTag{
		UID:        "test-uid",
		Type:       pn532.TagTypeNTAG,
		TargetData: []byte{0x01, 0x02, 0x03},
	}

	got := reader.readTag(context.Background(), detectedTag)
	tokenType, text, data := got.tokenType, got.text, got.data

	assert.Equal(t, tokens.TypeNTAG, tokenType)
	assert.Empty(t, text)
	assert.Empty(t, data, "detection data is not tag memory and is not reported as it")
}

// pagedTag answers go-pn532's block read from an in-memory NTAG, stopping at
// the last page as go-pn532 does.
type pagedTag struct {
	sim *tagsim.Type2
}

func (p *pagedTag) ReadBlocks(_ context.Context, start, end byte) ([]byte, error) {
	pages := len(p.sim.Mem) / 4
	if int(start) >= pages {
		return nil, errors.New("page out of range")
	}
	last := min(int(end), pages-1)
	return append([]byte(nil), p.sim.Mem[int(start)*4:(last+1)*4]...), nil
}

// classicTag answers go-pn532's block read from an in-memory MIFARE Classic
// tag, authenticating each sector with whichever key works.
type classicTag struct {
	sim *tagsim.Classic
}

func (c *classicTag) ReadBlocks(ctx context.Context, start, end byte) ([]byte, error) {
	var out []byte
	for block := int(start); block <= int(end); block++ {
		authErr := c.sim.Authenticate(ctx, block, nfctag.KeyA, nfctag.KeyNDEF)
		if authErr != nil {
			authErr = c.sim.Authenticate(ctx, block, nfctag.KeyA, nfctag.KeyFactory)
		}
		if authErr != nil {
			return nil, fmt.Errorf("authenticate block %d: %w", block, authErr)
		}
		data, err := c.sim.ReadBlock(ctx, block)
		if err != nil {
			return nil, fmt.Errorf("read block %d: %w", block, err)
		}
		out = append(out, data...)
	}
	return out, nil
}

// ReadMIFAREBlockWithKey is go-pn532's read of one block under a given key.
// go-pn532 numbers the key types 0 and 1.
func (c *classicTag) ReadMIFAREBlockWithKey(ctx context.Context, block, keyType byte, key []byte) ([]byte, error) {
	simKeyType := nfctag.KeyA
	switch keyType {
	case pn532.MIFAREKeyA:
	case pn532.MIFAREKeyB:
		simKeyType = nfctag.KeyB
	default:
		return nil, fmt.Errorf("key type %d is not go-pn532's", keyType)
	}
	if err := c.sim.Authenticate(ctx, int(block), simKeyType, nfctag.Key(key)); err != nil {
		return nil, fmt.Errorf("authenticate block %d: %w", block, err)
	}
	data, err := c.sim.ReadBlock(ctx, int(block))
	if err != nil {
		return nil, fmt.Errorf("read block %d: %w", block, err)
	}
	return data, nil
}

// textTLV is the NDEF data a tag holds for a short text record.
//
//nolint:gosec // test text is far shorter than 255 bytes
func textTLV(text string) []byte {
	record := append([]byte{0xD1, 0x01, byte(len(text) + 3), 'T', 0x02, 'e', 'n'}, text...)
	out := append([]byte{0x03, byte(len(record))}, record...)
	return append(out, 0xFE)
}

// The expected values are the ones the ccid and libnfc drivers' tests use for
// the same tags: every driver must give the same token.
func TestReadMemory_SameDataAsOtherDrivers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("NTAG", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewType2(tagsim.PagesNTAG215)
		sim.SetUser(textTLV("@NES/Lode Runner"))

		res, err := readMemory(ctx, &pagedTag{sim: sim}, nfctag.KindType2, sim.UID(), false)

		require.NoError(t, err)
		assert.Equal(t, tokens.TypeNTAG, res.Type)
		assert.Equal(t, "@NES/Lode Runner", res.Text)
		assert.Equal(t, "0317d101135402656e404e45532f4c6f64652052756e6e6572fe000000000000",
			hex.EncodeToString(res.Data))
	})

	t.Run("MIFARE Classic", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewClassic(16)
		sim.Format()
		sim.SetData(textTLV("test4"))

		res, err := readMemory(ctx, &classicTag{sim: sim}, nfctag.KindClassic1K, sim.UID(), false)

		require.NoError(t, err)
		assert.Equal(t, tokens.TypeMifare, res.Type)
		assert.Equal(t, "030cd101085402656e7465737434fe00", hex.EncodeToString(res.Data))
	})

	t.Run("Amiibo", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewType2(tagsim.PagesNTAG215)
		copy(sim.Mem[9:16], []byte{0x48, 0x0F, 0xE0, 0xF1, 0x10, 0xFF, 0xEE})
		copy(sim.Mem[21*4:], []byte{1, 2, 3, 4, 5, 6, 7, 8})

		res, err := readMemory(ctx, &pagedTag{sim: sim}, nfctag.KindType2, sim.UID(), false)

		require.NoError(t, err)
		assert.Equal(t, tokens.TypeAmiibo, res.Type)
		assert.Equal(t, []byte{1, 2, 3, 4, 5, 6, 7, 8}, res.Data)
	})

	t.Run("message that fills the tag", func(t *testing.T) {
		t.Parallel()
		// The last read runs past the tag's final page and comes back short.
		sim := tagsim.NewType2(tagsim.PagesNTAG213)
		text := strings.Repeat("z", 144-10)
		_, err := nfctag.Write(ctx, &nfctag.Tag{IO: sim, UID: sim.UID(), Kind: nfctag.KindType2}, text)
		require.NoError(t, err)

		res, err := readMemory(ctx, &pagedTag{sim: sim}, nfctag.KindType2, sim.UID(), false)

		require.NoError(t, err)
		assert.Equal(t, text, res.Text)
	})

	t.Run("read failure", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewClassic(16)
		sim.SetKeys(1, nfctag.Key{1, 2, 3, 4, 5, 6})

		res, err := readMemory(ctx, &classicTag{sim: sim}, nfctag.KindClassic1K, sim.UID(), false)

		require.Error(t, err)
		assert.Equal(t, tokens.TypeMifare, res.Type)
		assert.Empty(t, res.Data)
	})
}

func TestBlockIO_IsReadOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	io := &blockIO{ops: &pagedTag{sim: tagsim.NewType2(tagsim.PagesNTAG213)}, type2: true}

	require.ErrorIs(t, io.WriteBlock(ctx, 4, []byte{1, 2, 3, 4}), errReadOnly)
	require.NoError(t, io.Authenticate(ctx, 4, nfctag.KeyA, nfctag.KeyNDEF))
	_, err := io.ReadBlock(ctx, 256)
	require.Error(t, err)
	_, err = io.ReadBlock(ctx, -1)
	require.Error(t, err)
	_, err = io.ReadBlock(ctx, 200)
	require.Error(t, err, "a page past the end of the tag")
}

func TestClassifyWriteError(t *testing.T) {
	t.Parallel()
	errFault := errors.New("transport fault")

	noTag := classifyWriteError(errors.New("timeout waiting for tag"))
	require.ErrorIs(t, noTag, readers.ErrTagNotDetected)

	midPoll := classifyWriteError(fmt.Errorf("tag detection failed: %w", context.DeadlineExceeded))
	require.ErrorIs(t, midPoll, readers.ErrTagNotDetected, "the wait can run out during a poll")

	unsupported := classifyWriteError(fmt.Errorf("failed to create tag: %w", pn532.ErrInvalidTag))
	require.ErrorIs(t, unsupported, readers.ErrUnsupportedTagType)
	require.ErrorIs(t, unsupported, pn532.ErrInvalidTag)

	tooLarge := classifyWriteError(fmt.Errorf("failed to write NDEF to tag: %w",
		fmt.Errorf("%w: NDEF message too large", pn532.ErrDataTooLarge)))
	require.ErrorIs(t, tooLarge, nfctag.ErrTooLarge, "a text too big for the card is not a write fault")
	require.ErrorIs(t, tooLarge, pn532.ErrDataTooLarge)

	other := classifyWriteError(errFault)
	require.ErrorIs(t, other, errFault)
	require.NotErrorIs(t, other, readers.ErrTagNotDetected)
	require.NotErrorIs(t, other, readers.ErrUnsupportedTagType)

	require.ErrorIs(t, classifyWriteError(context.Canceled), context.Canceled)

	// A tag pulled away part-way through a write: the chip reports that the
	// tag stopped answering, wrapped through the retry and block write layers.
	for _, code := range []byte{0x01, 0x2B} {
		pulled := classifyWriteError(fmt.Errorf(
			"failed to write NTAG NDEF data after 3 retries: %w",
			fmt.Errorf("tag write failed (block 4): %w",
				&pn532.PN532Error{Command: "InDataExchange", ErrorCode: code, BytesSent: 6, Target: 1})))
		require.ErrorIs(t, pulled, readers.ErrTagRemoved)
	}
	authFailure := classifyWriteError(&pn532.PN532Error{Command: "InDataExchange", ErrorCode: 0x14})
	require.NotErrorIs(t, authFailure, readers.ErrTagRemoved)

	// A chip timeout from anything but a tag command is not a removed tag.
	notATagCommand := classifyWriteError(&pn532.PN532Error{Command: "InListPassiveTarget", ErrorCode: 0x01})
	require.NotErrorIs(t, notATagCommand, readers.ErrTagRemoved)
	// The wait for a tag running out stays "no tag", even with a chip
	// timeout in the chain.
	waitedOut := classifyWriteError(fmt.Errorf("%w: %w", context.DeadlineExceeded,
		&pn532.PN532Error{Command: "InDataExchange", ErrorCode: 0x01}))
	require.ErrorIs(t, waitedOut, readers.ErrTagNotDetected)
	require.NotErrorIs(t, waitedOut, readers.ErrTagRemoved)
}

// fakeTagOps stands in for go-pn532's tag operations: it returns a set NDEF
// message and serves block reads from an in-memory tag.
type fakeTagOps struct {
	blockReader
	initErr    error
	ndefErr    error
	infoErr    error
	msg        *pn532.NDEFMessage
	info       *tagops.TagInfo
	blockReads int
	keyedReads int
}

func (f *fakeTagOps) InitFromDetectedTag(context.Context, *pn532.DetectedTag) error {
	return f.initErr
}

func (f *fakeTagOps) ReadNDEF(context.Context) (*pn532.NDEFMessage, error) {
	return f.msg, f.ndefErr
}

func (f *fakeTagOps) GetTagInfo() (*tagops.TagInfo, error) {
	if f.infoErr != nil {
		return nil, f.infoErr
	}
	if f.info == nil {
		return &tagops.TagInfo{}, nil
	}
	return f.info, nil
}

func (f *fakeTagOps) ReadBlocks(ctx context.Context, start, end byte) ([]byte, error) {
	f.blockReads++
	if f.blockReader == nil {
		return nil, errors.New("no tag memory")
	}
	data, err := f.blockReader.ReadBlocks(ctx, start, end)
	if err != nil {
		return nil, fmt.Errorf("read blocks: %w", err)
	}
	return data, nil
}

func (f *fakeTagOps) ReadMIFAREBlockWithKey(ctx context.Context, block, keyType byte, key []byte) ([]byte, error) {
	f.keyedReads++
	keyed, ok := f.blockReader.(keyedBlockReader)
	if !ok {
		return nil, errors.New("no keyed reads")
	}
	data, err := keyed.ReadMIFAREBlockWithKey(ctx, block, keyType, key)
	if err != nil {
		return nil, fmt.Errorf("read block with key: %w", err)
	}
	return data, nil
}

func textMessage(text string) *pn532.NDEFMessage {
	return &pn532.NDEFMessage{Records: []pn532.NDEFRecord{{Type: pn532.NDEFTypeText, Text: text}}}
}

func ntagDetected(sim *tagsim.Type2) *pn532.DetectedTag {
	return &pn532.DetectedTag{UID: hex.EncodeToString(sim.UID()), UIDBytes: sim.UID(), Type: pn532.TagTypeNTAG}
}

func classicDetected(sim *tagsim.Classic) *pn532.DetectedTag {
	return &pn532.DetectedTag{UID: hex.EncodeToString(sim.UID()), UIDBytes: sim.UID(), Type: pn532.TagTypeMIFARE}
}

func TestReadTag_NTAG(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG215)
	sim.SetUser(textTLV("@NES/Lode Runner"))
	ops := &fakeTagOps{
		blockReader: &pagedTag{sim: sim},
		msg:         textMessage("@NES/Lode Runner"),
		info:        &tagops.TagInfo{Type: pn532.TagTypeNTAG, NTAGType: "NTAG215", TotalPages: 135, UserMemory: 504},
	}
	reader := &Reader{tagOps: ops}

	got := reader.readTag(context.Background(), ntagDetected(sim))
	tokenType, text, data := got.tokenType, got.text, got.data

	assert.Equal(t, tokens.TypeNTAG, tokenType)
	assert.Equal(t, "@NES/Lode Runner", text)
	assert.Equal(t, "0317d101135402656e404e45532f4c6f64652052756e6e6572fe000000000000", hex.EncodeToString(data),
		"the data is tag memory, as the other drivers report it")
}

// go-pn532 parses a Lego Dimensions tag's text record like any other. The
// toy's text must not reach the token as something to run.
func TestReadTag_LegoDimensionsTextIsNotReturned(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG213)
	user := make([]byte, 0, 27)
	user = append(user, 0x01, 0x03, 0xA0, 0x0C, 0x34, 0x03, 0x13, 0xD1, 0x01, 0x0F, 0x54, 0x02, 0x65, 0x6E)
	user = append(user, "ABCDEFGHIJKL"...)
	user = append(user, 0xFE)
	sim.SetUser(user)
	reader := &Reader{tagOps: &fakeTagOps{blockReader: &pagedTag{sim: sim}, msg: textMessage("ABCDEFGHIJKL")}}

	got := reader.readTag(context.Background(), ntagDetected(sim))
	tokenType, text, data := got.tokenType, got.text, got.data

	assert.Equal(t, tokens.TypeLegoDimensions, tokenType)
	assert.Empty(t, text)
	assert.Contains(t, string(data), "ABCDEFGHIJKL", "the payload stays available in the data")
}

func TestReadTag_Amiibo(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG215)
	copy(sim.Mem[9:16], []byte{0x48, 0x0F, 0xE0, 0xF1, 0x10, 0xFF, 0xEE})
	copy(sim.Mem[21*4:], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	// go-pn532 finds no NDEF on an Amiibo.
	reader := &Reader{tagOps: &fakeTagOps{blockReader: &pagedTag{sim: sim}, msg: &pn532.NDEFMessage{}}}

	got := reader.readTag(context.Background(), ntagDetected(sim))
	tokenType, text, data := got.tokenType, got.text, got.data

	assert.Equal(t, tokens.TypeAmiibo, tokenType)
	assert.Empty(t, text)
	assert.Equal(t, []byte{1, 2, 3, 4, 5, 6, 7, 8}, data)
}

func TestReadTag_Classic(t *testing.T) {
	t.Parallel()

	sizes := map[string]int{"1K": 16, "4K": 40}
	for name, sectors := range sizes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sim := tagsim.NewClassic(sectors)
			sim.Format()
			sim.SetData(textTLV("test4"))
			ops := &fakeTagOps{
				blockReader: &classicTag{sim: sim},
				msg:         textMessage("test4"),
				info:        &tagops.TagInfo{Type: pn532.TagTypeMIFARE, MIFAREType: name, Sectors: sectors},
			}
			reader := &Reader{tagOps: ops}

			got := reader.readTag(context.Background(), classicDetected(sim))
			tokenType, text, data := got.tokenType, got.text, got.data

			assert.Equal(t, tokens.TypeMifare, tokenType)
			assert.Equal(t, "test4", text)
			assert.Equal(t, "030cd101085402656e7465737434fe00", hex.EncodeToString(data))
		})
	}

	// go-pn532 opens a blank tag with its factory key. Other readers report a
	// blank tag with no data, so its memory is not read here either.
	t.Run("blank", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewClassic(16)
		ops := &fakeTagOps{blockReader: &classicTag{sim: sim}, msg: &pn532.NDEFMessage{}}
		reader := &Reader{tagOps: ops}

		got := reader.readTag(context.Background(), classicDetected(sim))
		tokenType, text, data := got.tokenType, got.text, got.data

		assert.Equal(t, tokens.TypeMifare, tokenType)
		assert.Empty(t, text)
		assert.Empty(t, data)
		assert.Zero(t, ops.blockReads)
	})

	// An arcade access card, such as a Banapass or Aime, has its own keys on
	// every sector, so go-pn532 cannot open it. Its UID is still reported so
	// it can be used through a mapping.
	t.Run("arcade card with its own keys", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewClassic(16)
		sim.SetAllKeys(nfctag.Key{0x57, 0x43, 0x43, 0x46, 0x76, 0x32})
		ops := &fakeTagOps{
			blockReader: &classicTag{sim: sim},
			ndefErr:     errors.New("authentication failed for sector 1"),
		}
		reader := &Reader{tagOps: ops}

		got := reader.readTag(context.Background(), classicDetected(sim))
		tokenType, text, data := got.tokenType, got.text, got.data

		assert.Equal(t, tokens.TypeMifare, tokenType)
		assert.Empty(t, text)
		assert.Empty(t, data)
	})

	t.Run("tag info unavailable is read as 1K", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewClassic(16)
		sim.Format()
		sim.SetData(textTLV("test4"))
		ops := &fakeTagOps{
			blockReader: &classicTag{sim: sim}, msg: textMessage("test4"), infoErr: errors.New("no info"),
		}
		reader := &Reader{tagOps: ops}

		got := reader.readTag(context.Background(), classicDetected(sim))
		text, data := got.text, got.data

		assert.Equal(t, "test4", text)
		assert.NotEmpty(t, data)
	})
}

func TestReadTag_Failures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("tag cannot be initialised", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewType2(tagsim.PagesNTAG215)
		sim.SetUser(textTLV("hello"))
		ops := &fakeTagOps{blockReader: &pagedTag{sim: sim}, initErr: errors.New("tag left the field")}
		reader := &Reader{tagOps: ops}

		got := reader.readTag(ctx, ntagDetected(sim))
		tokenType, text, err := got.tokenType, got.text, got.err

		require.Error(t, err, "the failed read is reported so the tag can be read again")
		assert.Equal(t, tokens.TypeNTAG, tokenType, "the tag is still reported")
		assert.Empty(t, text)
	})

	t.Run("NDEF read fails", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewType2(tagsim.PagesNTAG215)
		ops := &fakeTagOps{blockReader: &pagedTag{sim: sim}, ndefErr: errors.New("read failed")}
		reader := &Reader{tagOps: ops}

		got := reader.readTag(ctx, ntagDetected(sim))
		tokenType, text, err := got.tokenType, got.text, got.err

		require.Error(t, err)

		assert.Equal(t, tokens.TypeNTAG, tokenType)
		assert.Empty(t, text)
	})

	t.Run("memory read fails", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewType2(tagsim.PagesNTAG215)
		ops := &fakeTagOps{msg: textMessage("hello")}
		reader := &Reader{tagOps: ops}

		got := reader.readTag(ctx, ntagDetected(sim))
		tokenType, text, data, err := got.tokenType, got.text, got.data, got.err

		require.NoError(t, err, "the text is enough to go on")
		assert.Equal(t, tokens.TypeNTAG, tokenType)
		assert.Equal(t, "hello", text, "the text go-pn532 read is kept")
		assert.Empty(t, data)
	})

	t.Run("record with nothing usable in it", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewType2(tagsim.PagesNTAG215)
		msg := &pn532.NDEFMessage{Records: []pn532.NDEFRecord{
			{Type: pn532.NDEFTypeText, Payload: []byte{0x02, 'e', 'n'}},
		}}
		reader := &Reader{tagOps: &fakeTagOps{blockReader: &pagedTag{sim: sim}, msg: msg}}

		got := reader.readTag(ctx, ntagDetected(sim))
		text := got.text

		assert.Empty(t, text, "an empty text record is not turned into a description of its bytes")
	})

	t.Run("tag kind the shared layer does not read", func(t *testing.T) {
		t.Parallel()
		ops := &fakeTagOps{msg: &pn532.NDEFMessage{}}
		reader := &Reader{tagOps: ops}

		for _, tagType := range []pn532.TagType{pn532.TagTypeFeliCa, pn532.TagTypeUnknown, pn532.TagTypeAny, "other"} {
			got := reader.readTag(ctx, &pn532.DetectedTag{UID: "0102", Type: tagType})
			text, data := got.text, got.data
			assert.Empty(t, text)
			assert.Empty(t, data)
		}
		assert.Zero(t, ops.blockReads)
	})
}

func TestLogTagInfo(t *testing.T) {
	t.Parallel()

	// A UID starting 04 is NXP; anything else is treated as a clone.
	genuine := &pn532.DetectedTag{UID: "047a7e0ac01c91", UIDBytes: []byte{0x04, 0x7A, 0x7E, 0x0A, 0xC0, 0x1C, 0x91}}
	clone := &pn532.DetectedTag{UID: "99b8a27a", UIDBytes: []byte{0x99, 0xB8, 0xA2, 0x7A}}

	infos := []*tagops.TagInfo{
		{Type: pn532.TagTypeNTAG, NTAGType: "NTAG215"},
		{Type: pn532.TagTypeMIFARE, MIFAREType: "1K", Sectors: 16},
		{Type: pn532.TagTypeFeliCa},
	}
	for _, info := range infos {
		reader := &Reader{tagOps: &fakeTagOps{info: info}}
		assert.NotPanics(t, func() {
			reader.logTagInfo(genuine)
			reader.logTagInfo(clone)
		})
	}

	assert.NotPanics(t, func() {
		(&Reader{tagOps: &fakeTagOps{infoErr: errors.New("no info")}}).logTagInfo(genuine)
		(&Reader{}).logTagInfo(genuine)
	})
}

// An unsupported tag, or one that left the field before it was initialised,
// is the user's doing and is not logged as an error.
func TestReadTag_UnsupportedTagIsNotAnError(t *testing.T) {
	// Not parallel: captures the global logger.
	buf := captureDebugLog(t)
	initErr := &pn532.TraceableError{Err: tagops.ErrUnsupportedTag, Transport: "UART", Port: "/dev/ttyUSB0"}
	reader := &Reader{tagOps: &fakeTagOps{initErr: initErr}}
	sim := tagsim.NewType2(tagsim.PagesNTAG215)

	got := reader.readTag(context.Background(), ntagDetected(sim))
	tokenType := got.tokenType

	assert.Equal(t, tokens.TypeNTAG, tokenType, "the tag is still reported")
	output := buf.String()
	for _, entry := range decodeLogEntries(t, buf) {
		assert.NotEqual(t, "error", entry.Level, entry.Message)
	}
	assert.Contains(t, output, "failed to initialize tag for NDEF reading")
	assert.Contains(t, output, "wire_trace")
}

// initCountingTagOps fails nothing but records whether go-pn532 was asked to
// read the tag.
type initCountingTagOps struct {
	fakeTagOps
	inits int
}

func (c *initCountingTagOps) InitFromDetectedTag(ctx context.Context, tag *pn532.DetectedTag) error {
	c.inits++
	return c.fakeTagOps.InitFromDetectedTag(ctx, tag)
}

// A FeliCa card, such as an arcade access card, is reported by its IDm with
// no attempt to read NDEF from it.
func TestReadTag_FeliCaIsUIDOnly(t *testing.T) {
	t.Parallel()
	ops := &initCountingTagOps{}
	reader := &Reader{tagOps: ops}
	idm := []byte{0x01, 0x2E, 0x4C, 0xD3, 0x8A, 0x1B, 0x66, 0x07}

	got := reader.readTag(context.Background(), &pn532.DetectedTag{
		UID: hex.EncodeToString(idm), UIDBytes: idm, Type: pn532.TagTypeFeliCa,
	})
	tokenType, text, data := got.tokenType, got.text, got.data

	assert.Equal(t, tokens.TypeFeliCa, tokenType)
	assert.Empty(t, text)
	assert.Empty(t, data)
	assert.Zero(t, ops.inits)
	assert.Zero(t, ops.blockReads)
}

func TestReadTag_ToyToLife(t *testing.T) {
	t.Parallel()
	uid := []byte{0x04, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}

	t.Run("Skylander", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewClassic(16)
		sim.SetAllKeys(nfctag.Key{0x01, 0x02, 0x03, 0x04, 0x05, 0x06})
		sim.SetKeys(0, nfctag.Key(toys.SkylandersKeyA))
		binary.LittleEndian.PutUint16(sim.Blocks[1][12:], 0x1C02)
		ops := &fakeTagOps{blockReader: &classicTag{sim: sim}, msg: &pn532.NDEFMessage{}}
		reader := &Reader{tagOps: ops}
		detected := classicDetected(sim)
		detected.ATQ = []byte{0x0F, 0x01}
		detected.SAK = 0x01

		got := reader.readTag(context.Background(), detected)
		tokenType, text, data, traits := got.tokenType, got.text, got.data, got.traits

		assert.Equal(t, tokens.TypeSkylanders, tokenType)
		assert.Empty(t, text)
		assert.Equal(t, sim.Blocks[1], data)
		assert.Equal(t, "Whirlwind (Polar)", traits[toys.TraitName])
		assert.Zero(t, ops.blockReads)
	})

	t.Run("Disney Infinity", func(t *testing.T) {
		t.Parallel()
		key, ok := toys.InfinityKey(uid)
		require.True(t, ok)
		sim := tagsim.NewClassic(5)
		sim.SetUID(uid)
		sim.SetAllKeys(key)
		ops := &fakeTagOps{blockReader: &classicTag{sim: sim}, msg: &pn532.NDEFMessage{}}
		reader := &Reader{tagOps: ops}
		detected := classicDetected(sim)
		detected.ATQ = []byte{0x00, 0x44}
		detected.SAK = 0x09

		got := reader.readTag(context.Background(), detected)
		tokenType, text, traits := got.tokenType, got.text, got.traits

		assert.Equal(t, tokens.TypeDisneyInfinity, tokenType)
		assert.Empty(t, text)
		assert.Equal(t, toys.ToyDisneyInfinity, traits[toys.TraitToy])
	})

	// A card that does not answer like a figure gets no extra
	// authentication attempts.
	t.Run("other Classic card is not probed", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewClassic(16)
		sim.SetAllKeys(nfctag.Key{0x57, 0x43, 0x43, 0x46, 0x76, 0x32})
		ops := &fakeTagOps{blockReader: &classicTag{sim: sim}, msg: &pn532.NDEFMessage{}}
		reader := &Reader{tagOps: ops}
		detected := classicDetected(sim)
		detected.ATQ = []byte{0x00, 0x04}
		detected.SAK = 0x08

		got := reader.readTag(context.Background(), detected)
		tokenType, data, traits := got.tokenType, got.data, got.traits

		assert.Equal(t, tokens.TypeMifare, tokenType)
		assert.Empty(t, data)
		assert.Nil(t, traits)
		assert.Zero(t, ops.keyedReads)
	})

	t.Run("figure-like card that is not a Skylander", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewClassic(16)
		sim.SetAllKeys(nfctag.Key{0x01, 0x02, 0x03, 0x04, 0x05, 0x06})
		ops := &fakeTagOps{blockReader: &classicTag{sim: sim}, msg: &pn532.NDEFMessage{}}
		reader := &Reader{tagOps: ops}
		detected := classicDetected(sim)
		detected.ATQ = []byte{0x0F, 0x01}
		detected.SAK = 0x01

		got := reader.readTag(context.Background(), detected)
		tokenType, data, traits := got.tokenType, got.data, got.traits

		assert.Equal(t, tokens.TypeMifare, tokenType)
		assert.Empty(t, data)
		assert.Nil(t, traits)
	})
}

func TestBlockIO_AuthenticateWithOtherKey(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewClassic(16)
	key := nfctag.Key{0x01, 0x02, 0x03, 0x04, 0x05, 0x06}
	sim.SetKeys(0, key)
	sim.Blocks[1][0] = 0xAB

	io := &blockIO{ops: &classicTag{sim: sim}}
	ctx := context.Background()

	require.Error(t, io.Authenticate(ctx, 1, nfctag.KeyA, nfctag.KeyFactory))
	require.NoError(t, io.Authenticate(ctx, 1, nfctag.KeyA, key))
	block, err := io.ReadBlock(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, byte(0xAB), block[0])

	// The NDEF key goes back to go-pn532's own authentication.
	require.NoError(t, io.Authenticate(ctx, 4, nfctag.KeyA, nfctag.KeyNDEF))
	assert.Nil(t, io.key)

	noKeys := &blockIO{ops: &pagedTag{sim: tagsim.NewType2(tagsim.PagesNTAG213)}}
	require.ErrorIs(t, noKeys.Authenticate(ctx, 1, nfctag.KeyA, key), errNoKeyedRead)
}

// lostIDPage fails the read that starts at the LEGO Dimensions ID page, as a
// figure lifted partway through a read does.
type lostIDPage struct{ blockReader }

func (l lostIDPage) ReadBlocks(ctx context.Context, start, end byte) ([]byte, error) {
	if int(start) == toys.DimensionsIDPage {
		return nil, errors.New("tag left the field")
	}
	return l.blockReader.ReadBlocks(ctx, start, end) //nolint:wrapcheck // Pass-through
}

// A figure locked under its own keys fails go-pn532's NDEF read. Once it is
// identified there is nothing to read again.
func TestReadTag_IdentifiedFigureIsNotReadAgain(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewClassic(16)
	sim.SetAllKeys(nfctag.Key{0x01, 0x02, 0x03, 0x04, 0x05, 0x06})
	sim.SetKeys(0, nfctag.Key(toys.SkylandersKeyA))
	reader := &Reader{tagOps: &fakeTagOps{blockReader: &classicTag{sim: sim}, ndefErr: errors.New("auth failed")}}
	detected := classicDetected(sim)
	detected.ATQ = []byte{0x0F, 0x01}
	detected.SAK = 0x01

	got := reader.readTag(context.Background(), detected)

	require.NoError(t, got.err)
	assert.Equal(t, tokens.TypeSkylanders, got.tokenType)
}

// A toy whose figure could not be read is read again, even though the tag also
// holds text.
func TestReadTag_UnidentifiedFigureIsReadAgain(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG213)
	user := make([]byte, 0, 27)
	user = append(user, 0x01, 0x03, 0xA0, 0x0C, 0x34, 0x03, 0x13, 0xD1, 0x01, 0x0F, 0x54, 0x02, 0x65, 0x6E)
	user = append(user, "ABCDEFGHIJKL"...)
	user = append(user, 0xFE)
	sim.SetUser(user)
	reader := &Reader{tagOps: &fakeTagOps{
		blockReader: lostIDPage{&pagedTag{sim: sim}},
		msg:         textMessage("ABCDEFGHIJKL"),
	}}

	got := reader.readTag(context.Background(), ntagDetected(sim))

	require.Error(t, got.err)
	assert.Equal(t, tokens.TypeLegoDimensions, got.tokenType)
	assert.Nil(t, got.traits)
}
