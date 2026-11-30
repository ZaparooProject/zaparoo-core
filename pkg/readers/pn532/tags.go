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
	"bytes"
	"context"
	"errors"
	"fmt"

	pn532 "github.com/ZaparooProject/go-pn532"
	"github.com/ZaparooProject/go-pn532/tagops"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/nfctag"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/rs/zerolog/log"
)

func (*Reader) convertTagType(tagType pn532.TagType) string {
	switch tagType {
	case pn532.TagTypeNTAG:
		return tokens.TypeNTAG
	case pn532.TagTypeMIFARE:
		return tokens.TypeMifare
	case pn532.TagTypeFeliCa:
		return tokens.TypeFeliCa
	case pn532.TagTypeUnknown, pn532.TagTypeAny:
		return tokens.TypeUnknown
	default:
		return tokens.TypeUnknown
	}
}

// tagRead is what readTag got from a tag. err is set when the tag could not
// be read, usually because it left the field partway through; the other
// fields are still what could be read. A blank tag is not a failure.
type tagRead struct {
	err error
	// traits describe a toy-to-life figure and are nil for every other tag.
	traits    map[string]any
	tokenType string
	text      string
	data      []byte
}

// readTag returns what a newly detected tag holds, as a token carries it.
//
// go-pn532 reads the NDEF message. The shared tag layer then decides what
// kind of token the tag is and supplies its memory, so a tag gives the same
// token here as on any other reader.
func (r *Reader) readTag(ctx context.Context, detectedTag *pn532.DetectedTag) tagRead {
	tokenType := r.convertTagType(detectedTag.Type)
	if detectedTag.Type == pn532.TagTypeFeliCa {
		// FeliCa cards, such as arcade access cards, are mapped by their IDm.
		// go-pn532 cannot read NDEF from them.
		return tagRead{tokenType: tokenType}
	}
	if r.tagOps == nil {
		log.Debug().Str("uid", detectedTag.UID).Msg("tagOps not available, reporting tag by UID")
		return tagRead{tokenType: tokenType}
	}

	ctx, cancel := context.WithTimeout(ctx, ndefReadTimeout)
	defer cancel()

	msg, readErr := r.readNDEFMessage(ctx, detectedTag)
	text := nfctag.TextFromMessage(msg)
	if msg != nil && len(msg.Records) > 0 && text == "" {
		log.Warn().
			Str("uid", detectedTag.UID).
			Str("tagType", string(detectedTag.Type)).
			Str("recordType", string(msg.Records[0].Type)).
			Msg("NDEF records found but no text/URI could be extracted - unsupported format")
	}

	kind, toyOnly := r.memoryKind(detectedTag, msg)
	if kind == nfctag.KindUnknown {
		return tagRead{tokenType: tokenType, text: text, err: readErr}
	}
	res, err := readMemory(ctx, r.tagOps, kind, detectedTag.UIDBytes, toyOnly)
	if err != nil {
		log.Debug().Err(err).Str("uid", detectedTag.UID).Msg("could not read tag memory")
		// Memory is what tells a toy from a plain tag, so it only counts as
		// a failed read when there is no text to go on either, or the tag is
		// a toy whose figure is still to be identified.
		if readErr == nil && (text == "" || isToyType(res.Type)) {
			readErr = fmt.Errorf("read tag memory: %w", err)
		}
	}
	if len(res.Traits) > 0 {
		// The figure was identified, so nothing is left to read again. A
		// figure locked under its own keys always fails the NDEF read.
		readErr = nil
	}
	if isToyType(res.Type) {
		// A toy's contents are not ZapScript. They stay available in Data.
		return tagRead{tokenType: res.Type, data: res.Data, traits: res.Traits, err: readErr}
	}
	return tagRead{tokenType: tokenType, text: text, data: res.Data, err: readErr}
}

func isToyType(tokenType string) bool {
	switch tokenType {
	case tokens.TypeAmiibo, tokens.TypeLegoDimensions, tokens.TypeSkylanders, tokens.TypeDisneyInfinity:
		return true
	default:
		return false
	}
}

// memoryKind returns the tag kind to read memory as, or KindUnknown to skip.
// toyOnly means the tag is only read to identify a toy-to-life figure.
//
// A MIFARE Classic tag is read for NDEF data only when it holds an NDEF
// message. go-pn532 opens a blank tag with its factory key, and other readers
// report a blank tag with no data at all. Without a message, only a tag that
// answers like a Skylanders or Disney Infinity figure is read, so every other
// card stays a UID-only token without extra authentication attempts.
func (r *Reader) memoryKind(tag *pn532.DetectedTag, msg *pn532.NDEFMessage) (kind nfctag.Kind, toyOnly bool) {
	switch tag.Type {
	case pn532.TagTypeNTAG:
		return nfctag.KindType2, false
	case pn532.TagTypeMIFARE:
		hasNDEF := msg != nil && len(msg.Records) > 0
		switch {
		case tag.SAK == sakMIFAREMini:
			return nfctag.KindClassicMini, true
		case !hasNDEF && !isSkylanderTarget(tag):
			return nfctag.KindUnknown, false
		}
		if info, err := r.tagOps.GetTagInfo(); err == nil && info.Sectors > classic1KSectors {
			return nfctag.KindClassic4K, !hasNDEF
		}
		return nfctag.KindClassic1K, !hasNDEF
	case pn532.TagTypeFeliCa, pn532.TagTypeUnknown, pn532.TagTypeAny:
		return nfctag.KindUnknown, false
	default:
		return nfctag.KindUnknown, false
	}
}

// sakMIFAREMini and atqSkylander identify the chips toy-to-life figures use:
// Disney Infinity figures are MIFARE Minis, and Skylanders figures answer
// with an ATQA of their own.
const sakMIFAREMini = 0x09

var atqSkylander = []byte{0x0F, 0x01}

func isSkylanderTarget(tag *pn532.DetectedTag) bool {
	return bytes.Equal(tag.ATQ, atqSkylander)
}

// readNDEFMessage reads the tag's NDEF message through go-pn532. A tag with
// no message gives an empty one or nil, with no error.
func (r *Reader) readNDEFMessage(ctx context.Context, detectedTag *pn532.DetectedTag) (*pn532.NDEFMessage, error) {
	// Initialize tagops from the already-detected tag.
	// We use InitFromDetectedTag instead of DetectTag because the polling loop
	// already detected the tag via InListPassiveTarget. Calling DetectTag would
	// perform a redundant detection with InRelease(0) which can corrupt tag state.
	if err := r.tagOps.InitFromDetectedTag(ctx, detectedTag); err != nil {
		// go-pn532 reports an unsupported tag and one that left the field
		// before it could be initialised the same way. Both are the user's
		// doing, not the reader's, so only the warning below is logged.
		if !errors.Is(err, tagops.ErrUnsupportedTag) {
			logTraceableError(err, "init tag for NDEF")
		}
		withTrace(log.Warn().Err(err), err).
			Str("uid", detectedTag.UID).
			Str("tagType", string(detectedTag.Type)).
			Msg("failed to initialize tag for NDEF reading")
		return nil, fmt.Errorf("init tag: %w", err)
	}

	r.logTagInfo(detectedTag)

	ndefMessage, err := r.tagOps.ReadNDEF(ctx)
	if err != nil {
		log.Warn().Err(err).
			Str("uid", detectedTag.UID).
			Str("tagType", string(detectedTag.Type)).
			Msg("failed to read NDEF data from tag")
		return nil, fmt.Errorf("read NDEF: %w", err)
	}

	if ndefMessage == nil || len(ndefMessage.Records) == 0 {
		log.Warn().
			Str("uid", detectedTag.UID).
			Str("tagType", string(detectedTag.Type)).
			Bool("messageNil", ndefMessage == nil).
			Msg("tag has no NDEF records - may be blank or incompatible format")
	}
	return ndefMessage, nil
}

const classic1KSectors = 16

// keyedBlockReader is go-pn532's read of one MIFARE Classic block under a
// given key.
type keyedBlockReader interface {
	ReadMIFAREBlockWithKey(ctx context.Context, block, keyType byte, key []byte) ([]byte, error)
}

// blockReader is go-pn532's block read. On a MIFARE Classic tag it
// authenticates each sector itself.
type blockReader interface {
	ReadBlocks(ctx context.Context, startBlock, endBlock byte) ([]byte, error)
}

// tagReader is the part of go-pn532's tag operations the driver reads a tag
// through.
type tagReader interface {
	blockReader
	keyedBlockReader
	InitFromDetectedTag(ctx context.Context, tag *pn532.DetectedTag) error
	ReadNDEF(ctx context.Context) (*pn532.NDEFMessage, error)
	GetTagInfo() (*tagops.TagInfo, error)
}

var _ tagReader = (*tagops.TagOperations)(nil)

// blockIO gives the shared tag layer read access to a tag through go-pn532.
// Writes stay with go-pn532, so it does not offer them.
type blockIO struct {
	ops blockReader
	// key is set while a sector is open under a key other than the NDEF one,
	// which go-pn532's own reads do not try.
	key   *sectorKey
	type2 bool
}

type sectorKey struct {
	key     nfctag.Key
	keyType nfctag.KeyType
}

var (
	_ nfctag.BlockIO       = (*blockIO)(nil)
	_ nfctag.Authenticator = (*blockIO)(nil)
)

var (
	errReadOnly    = errors.New("tag writes go through go-pn532")
	errNoKeyedRead = errors.New("tag reads under other keys are not supported")
)

func (b *blockIO) ReadBlock(ctx context.Context, addr int) ([]byte, error) {
	if b.key != nil {
		return b.readWithKey(ctx, addr, b.key)
	}
	end := addr
	if b.type2 {
		// One native read returns four pages.
		end = addr + nfctag.BlockSize/4 - 1
	}
	if addr < 0 || addr > 0xFF {
		return nil, fmt.Errorf("block %d out of range", addr)
	}
	end = min(end, 0xFF)

	data, err := b.ops.ReadBlocks(ctx, byte(addr), byte(end))
	if err != nil {
		return nil, fmt.Errorf("read blocks %d-%d: %w", addr, end, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("read blocks %d-%d: no data", addr, end)
	}
	// go-pn532 stops at the tag's last page, so the final read of a tag
	// comes back short.
	block := make([]byte, nfctag.BlockSize)
	copy(block, data)
	return block, nil
}

func (*blockIO) WriteBlock(context.Context, int, []byte) error {
	return errReadOnly
}

// Authenticate has nothing to do for the NDEF key: go-pn532 authenticates
// inside its reads. Any other key is checked by reading the block under it,
// and later reads use it until the NDEF key is asked for again.
func (b *blockIO) Authenticate(ctx context.Context, block int, keyType nfctag.KeyType, key nfctag.Key) error {
	if key == nfctag.KeyNDEF {
		b.key = nil
		return nil
	}
	sk := &sectorKey{key: key, keyType: keyType}
	if _, err := b.readWithKey(ctx, block, sk); err != nil {
		b.key = nil
		return err
	}
	b.key = sk
	return nil
}

func (b *blockIO) readWithKey(ctx context.Context, addr int, sk *sectorKey) ([]byte, error) {
	keyed, ok := b.ops.(keyedBlockReader)
	if !ok {
		return nil, errNoKeyedRead
	}
	if addr < 0 || addr > 0xFF {
		return nil, fmt.Errorf("block %d out of range", addr)
	}
	keyType := byte(pn532.MIFAREKeyA)
	if sk.keyType == nfctag.KeyB {
		keyType = pn532.MIFAREKeyB
	}
	data, err := keyed.ReadMIFAREBlockWithKey(ctx, byte(addr), keyType, sk.key[:])
	if err != nil {
		return nil, fmt.Errorf("read block %d with key: %w", addr, err)
	}
	return data, nil
}

// readMemory reads the tag through the shared tag layer. toyOnly reads a
// MIFARE Classic tag only to identify a toy-to-life figure.
func readMemory(
	ctx context.Context, ops blockReader, kind nfctag.Kind, uid []byte, toyOnly bool,
) (nfctag.Result, error) {
	tag := &nfctag.Tag{
		IO:   &blockIO{ops: ops, type2: kind == nfctag.KindType2},
		UID:  uid,
		Kind: kind,
	}
	read := nfctag.Read
	if toyOnly {
		read = nfctag.ReadToy
	}
	res, err := read(ctx, tag)
	if err != nil {
		return res, fmt.Errorf("read tag memory: %w", err)
	}
	return res, nil
}

// logTagInfo logs detailed tag information including manufacturer and type details.
// This helps identify clone tags and provides useful debugging information.
func (r *Reader) logTagInfo(detectedTag *pn532.DetectedTag) {
	mfr := detectedTag.Manufacturer()
	displayName := tagops.TagTypeDisplayName(detectedTag.Type)

	if !detectedTag.IsGenuine() {
		log.Warn().
			Str("uid", detectedTag.UID).
			Str("manufacturer", string(mfr)).
			Msg("tag appears to be a clone (unknown manufacturer)")
	} else {
		log.Debug().
			Str("uid", detectedTag.UID).
			Str("manufacturer", string(mfr)).
			Msg("tag manufacturer identified")
	}

	if r.tagOps == nil {
		return
	}

	info, err := r.tagOps.GetTagInfo()
	if err != nil {
		log.Debug().Err(err).Str("uid", detectedTag.UID).Msg("failed to get detailed tag info")
		return
	}

	switch info.Type {
	case pn532.TagTypeNTAG:
		log.Info().
			Str("uid", detectedTag.UID).
			Str("type", displayName).
			Str("variant", info.NTAGType).
			Int("totalPages", info.TotalPages).
			Int("userMemory", info.UserMemory).
			Str("manufacturer", string(mfr)).
			Msg("NTAG tag details")
	case pn532.TagTypeMIFARE:
		log.Info().
			Str("uid", detectedTag.UID).
			Str("type", displayName).
			Str("variant", info.MIFAREType).
			Int("sectors", info.Sectors).
			Int("totalMemory", info.TotalMemory).
			Str("manufacturer", string(mfr)).
			Msg("MIFARE tag details")
	default:
		log.Info().
			Str("uid", detectedTag.UID).
			Str("type", displayName).
			Str("manufacturer", string(mfr)).
			Msg("tag details")
	}
}
