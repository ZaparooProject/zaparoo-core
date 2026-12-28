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

package arcadecard

import (
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func encodeCard(t *testing.T, c *Card) string {
	t.Helper()
	text, err := Encode(c)
	require.NoError(t, err)
	return text
}

func memoryOf(t *testing.T, value any) zapscript.Memory {
	t.Helper()
	var m zapscript.Memory
	require.NoError(t, m.Set(MemoryKey, value))
	return m
}

func parsedMemory(t *testing.T, text string) zapscript.Memory {
	t.Helper()
	script, err := zapscript.NewParser(text).ParseScript()
	require.NoError(t, err)
	return script.Memory
}

func TestHasCards(t *testing.T) {
	t.Parallel()
	assert.True(t, HasCards(parsedMemory(t, `**launch:a.zip||$card=""`)))
	assert.True(t, HasCards(parsedMemory(t, `$card=["",""]`)))
	assert.False(t, HasCards(parsedMemory(t, `**launch:a.zip||$credits=2`)))
	assert.False(t, HasCards(nil))
}

func TestSelectBlankCard(t *testing.T) {
	t.Parallel()
	slot, err := Select(parsedMemory(t, `**launch:a.zip||$card=""`), mustFamily(t, "initiald"))
	require.NoError(t, err)
	assert.True(t, slot.Blank)
	assert.Equal(t, -1, slot.Index)
}

func TestSelectPicksFamilyFromList(t *testing.T) {
	t.Parallel()
	initd := mustFamily(t, "initiald")
	derby := mustFamily(t, "derby")
	derbyText := encodeCard(t, new(NewCard(derby, make([]byte, MagneticSize), 5)))
	initdText := encodeCard(t, new(NewCard(initd, make([]byte, MagneticSize), 9)))
	m := memoryOf(t, []any{derbyText, "", initdText})

	slot, err := Select(m, initd)
	require.NoError(t, err)
	assert.False(t, slot.Blank)
	assert.Equal(t, 2, slot.Index)
	assert.Equal(t, uint64(9), slot.Card.Revision)

	slot, err = Select(m, derby)
	require.NoError(t, err)
	assert.Equal(t, 0, slot.Index)

	slot, err = Select(m, mustFamily(t, "clubkart"))
	require.NoError(t, err)
	assert.True(t, slot.Blank, "a game with no card takes the blank")
	assert.Equal(t, 1, slot.Index)
}

func TestSelectRefusesOtherGame(t *testing.T) {
	t.Parallel()
	text := encodeCard(t, new(NewCard(mustFamily(t, "derby"), make([]byte, MagneticSize), 1)))
	_, err := Select(memoryOf(t, text), mustFamily(t, "initiald"))
	require.ErrorIs(t, err, ErrWrongGame)
}

func TestSelectRefusesWrongType(t *testing.T) {
	t.Parallel()
	family := mustFamily(t, "initiald")
	c := NewCard(family, make([]byte, TrackSize), 1)
	c.Type = TypeMagneticTrack
	_, err := Select(memoryOf(t, encodeCard(t, &c)), family)
	require.ErrorIs(t, err, ErrWrongGame)
}

func TestSelectReportsDamagedCard(t *testing.T) {
	t.Parallel()
	_, err := Select(memoryOf(t, "not-a-card"), mustFamily(t, "initiald"))
	require.ErrorIs(t, err, ErrInvalid)
}

func TestSelectWithoutCards(t *testing.T) {
	t.Parallel()
	_, err := Select(nil, mustFamily(t, "initiald"))
	require.ErrorIs(t, err, ErrNoCard)

	_, err = Select(memoryOf(t, []any{}), mustFamily(t, "initiald"))
	require.ErrorIs(t, err, ErrNoCard)
}

func TestValuesRejectsNonText(t *testing.T) {
	t.Parallel()
	_, _, err := Values(memoryOf(t, int64(4)))
	require.ErrorIs(t, err, ErrInvalid)

	_, list, err := Values(memoryOf(t, []any{"a", int64(1)}))
	require.ErrorIs(t, err, ErrInvalid)
	assert.True(t, list)
}

func TestStoreSingleAndList(t *testing.T) {
	t.Parallel()
	single := memoryOf(t, "")
	out, err := Store(single, &Slot{Index: -1, Blank: true}, "abc")
	require.NoError(t, err)
	v, _ := out.Get(MemoryKey)
	assert.Equal(t, "abc", v)
	orig, _ := single.Get(MemoryKey)
	assert.Empty(t, orig, "the original memory is unchanged")

	list := memoryOf(t, []any{"x", ""})
	out, err = Store(list, &Slot{Index: 1}, "y")
	require.NoError(t, err)
	values, isList, err := Values(out)
	require.NoError(t, err)
	assert.True(t, isList)
	assert.Equal(t, []string{"x", "y"}, values)

	_, err = Store(list, &Slot{Index: 5}, "z")
	require.ErrorIs(t, err, ErrInvalid)
}
