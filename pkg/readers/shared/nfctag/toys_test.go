/*
Zaparoo Core
Copyright (c) 2026 The Zaparoo Project Contributors.
SPDX-License-Identifier: GPL-3.0-or-later

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package nfctag_test

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/nfctag"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/nfctag/tagsim"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/toys"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	toyUID       = []byte{0x04, 0x62, 0xB6, 0x8A, 0xB4, 0x42, 0x80}
	skylanderKey = nfctag.Key(toys.SkylandersKeyA)
	otherKey     = nfctag.Key{0x01, 0x02, 0x03, 0x04, 0x05, 0x06}
)

func TestReadType2_AmiiboTraits(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG215)
	copy(sim.Mem[9:16], []byte{0x48, 0x0F, 0xE0, 0xF1, 0x10, 0xFF, 0xEE})
	copy(sim.Mem[21*4:], []byte{0, 0, 0, 0, 0, 0, 0, 2})

	res, err := nfctag.Read(context.Background(), type2Tag(sim))

	require.NoError(t, err)
	assert.Equal(t, tokens.TypeAmiibo, res.Type)
	assert.Equal(t, toys.ToyAmiibo, res.Traits[toys.TraitToy])
	assert.Equal(t, "0000000000000002", res.Traits[toys.TraitAmiiboID])
	assert.Equal(t, "Mario", res.Traits[toys.TraitName])
}

func legoTag(t *testing.T, idPages []byte) *tagsim.Type2 {
	t.Helper()
	sim := tagsim.NewType2(tagsim.PagesNTAG213)
	copy(sim.Mem[0:3], toyUID[:3])
	copy(sim.Mem[4:8], toyUID[3:])
	sim.SetUser([]byte{0x01, 0x03, 0xA0, 0x0C, 0x34, 0x03, 0x13, 0xD1, 0x01, 0x0F, 0x54, 0x02, 0x65, 0x6E, 0xFE})
	copy(sim.Mem[toys.DimensionsIDPage*4:], idPages)
	return sim
}

func TestReadType2_LegoDimensionsVehicle(t *testing.T) {
	t.Parallel()
	sim := legoTag(t, []byte{0xE8, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})

	res, err := nfctag.Read(context.Background(), type2Tag(sim))

	require.NoError(t, err)
	assert.Equal(t, tokens.TypeLegoDimensions, res.Type)
	assert.Empty(t, res.Text)
	assert.Equal(t, map[string]any{
		toys.TraitToy: toys.ToyLegoDimensions, toys.TraitDimensionsID: int64(1000),
		toys.TraitType: "Vehicle", toys.TraitName: "Police Car",
	}, res.Traits)
}

func TestReadType2_PlainTagHasNoTraits(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewType2(tagsim.PagesNTAG213)
	sim.SetUser(textTLV("**launch.random:snes"))

	res, err := nfctag.Read(context.Background(), type2Tag(sim))

	require.NoError(t, err)
	assert.Nil(t, res.Traits)
}

// skylanderTag is a Skylander: sector 0 under the public key, the rest under
// keys derived from the UID, which the NDEF read does not know.
func skylanderTag(id, variant uint16) *tagsim.Classic {
	sim := tagsim.NewClassic(16)
	sim.SetAllKeys(otherKey)
	sim.SetKeys(0, skylanderKey)
	binary.LittleEndian.PutUint16(sim.Blocks[1][0:], id)
	binary.LittleEndian.PutUint16(sim.Blocks[1][12:], variant)
	return sim
}

func TestReadClassic_Skylander(t *testing.T) {
	t.Parallel()
	sim := skylanderTag(0, 0x1C02)

	res, err := nfctag.Read(context.Background(), classicTag(sim, nfctag.KindClassic1K))

	require.NoError(t, err)
	assert.Equal(t, tokens.TypeSkylanders, res.Type)
	assert.Empty(t, res.Text)
	assert.Equal(t, sim.Blocks[1], res.Data)
	assert.Equal(t, "Whirlwind (Polar)", res.Traits[toys.TraitName])
	assert.Equal(t, int64(0), res.Traits[toys.TraitSkylanderID])
}

// failingRead is a tag whose block reads fail after authentication succeeds.
type failingRead struct {
	*tagsim.Classic
}

var errReadFailed = errors.New("read failed")

func (failingRead) ReadBlock(context.Context, int) ([]byte, error) {
	return nil, errReadFailed
}

func TestReadClassic_SkylanderReadFails(t *testing.T) {
	t.Parallel()
	sim := skylanderTag(0, 0x1C02)
	tag := &nfctag.Tag{IO: failingRead{sim}, UID: sim.UID(), Kind: nfctag.KindClassic1K}

	res, err := nfctag.Read(context.Background(), tag)
	require.ErrorIs(t, err, errReadFailed)
	assert.Equal(t, nfctag.Result{Type: tokens.TypeSkylanders}, res)

	res, err = nfctag.ReadToy(context.Background(), tag)
	require.ErrorIs(t, err, errReadFailed)
	assert.Equal(t, nfctag.Result{Type: tokens.TypeSkylanders}, res)
}

func TestReadClassic_NDEFTagIsNotProbed(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewClassic(16)
	sim.Format()
	sim.SetKeys(0, skylanderKey)
	sim.SetData(textTLV("hello"))

	res, err := nfctag.Read(context.Background(), classicTag(sim, nfctag.KindClassic1K))

	require.NoError(t, err)
	assert.Equal(t, tokens.TypeMifare, res.Type)
	assert.Equal(t, "hello", res.Text)
	assert.Nil(t, res.Traits)
}

func TestReadClassic_SkylanderCannotBeWritten(t *testing.T) {
	t.Parallel()
	sim := skylanderTag(0, 0x1C02)

	_, err := nfctag.Write(context.Background(), classicTag(sim, nfctag.KindClassic1K), "hello")

	require.ErrorIs(t, err, nfctag.ErrUnsupported)
	assert.Zero(t, sim.Writes)
}

func TestReadToy(t *testing.T) {
	t.Parallel()

	t.Run("finds a Skylander", func(t *testing.T) {
		t.Parallel()
		res, err := nfctag.ReadToy(context.Background(), classicTag(skylanderTag(0, 0x1C02), nfctag.KindClassic1K))
		require.NoError(t, err)
		assert.Equal(t, tokens.TypeSkylanders, res.Type)
	})

	t.Run("skips NDEF on other Classic tags", func(t *testing.T) {
		t.Parallel()
		sim := tagsim.NewClassic(16)
		sim.Format()
		sim.SetData(textTLV("hello"))
		res, err := nfctag.ReadToy(context.Background(), classicTag(sim, nfctag.KindClassic1K))
		require.NoError(t, err)
		assert.Equal(t, nfctag.Result{Type: tokens.TypeMifare}, res)
	})
}

func infinityTag(t *testing.T) *tagsim.Classic {
	t.Helper()
	key, ok := toys.InfinityKey(toyUID)
	require.True(t, ok)
	sim := tagsim.NewClassic(5)
	sim.SetUID(toyUID)
	sim.SetAllKeys(key)
	copy(sim.Blocks[1], []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80})
	return sim
}

func TestReadClassicMini_DisneyInfinity(t *testing.T) {
	t.Parallel()
	sim := infinityTag(t)

	res, err := nfctag.Read(context.Background(), classicTag(sim, nfctag.KindClassicMini))

	require.NoError(t, err)
	assert.Equal(t, tokens.TypeDisneyInfinity, res.Type)
	assert.Equal(t, sim.Blocks[1], res.Data)
	assert.Equal(t, toys.ToyDisneyInfinity, res.Traits[toys.TraitToy])
	assert.Contains(t, res.Traits, toys.TraitInfinityID)
}

func TestReadClassicMini_OtherMiniIsUIDOnly(t *testing.T) {
	t.Parallel()
	sim := tagsim.NewClassic(5)
	sim.SetUID(toyUID)

	res, err := nfctag.Read(context.Background(), classicTag(sim, nfctag.KindClassicMini))

	require.NoError(t, err)
	assert.Equal(t, nfctag.Result{Type: tokens.TypeMifare}, res)
}

func TestWriteClassicMini_Unsupported(t *testing.T) {
	t.Parallel()
	sim := infinityTag(t)

	_, err := nfctag.Write(context.Background(), classicTag(sim, nfctag.KindClassicMini), "hello")

	require.ErrorIs(t, err, nfctag.ErrUnsupported)
	assert.Zero(t, sim.Writes)
}
