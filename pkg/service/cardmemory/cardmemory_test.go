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

package cardmemory

import (
	"fmt"
	"math"
	"testing"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parse(t *testing.T, text string) *Memory {
	t.Helper()
	script, err := zapscript.NewParser(text).ParseScript()
	require.NoError(t, err)
	return New(text, script.Memory, nil)
}

func TestTakeCreditWritesTheNewCount(t *testing.T) {
	t.Parallel()
	m := parse(t, `**input.coinp1?credits||$credits=2 $owner="Ann"`)

	require.NoError(t, m.TakeCredit(false))
	assert.True(t, m.Pending())
	text, err := m.Text()
	require.NoError(t, err)
	assert.Equal(t, `**input.coinp1?credits||$credits=1 $owner="Ann"`, text)

	m.Written(text)
	assert.False(t, m.Pending())
	require.NoError(t, m.TakeCredit(false))
	require.ErrorIs(t, m.TakeCredit(false), ErrNoCredits)
}

func TestTakeCreditNeedsAWholePositiveNumber(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"**echo:x",
		"**echo:x||$credits=0",
		"**echo:x||$credits=-1",
		"**echo:x||$credits=1.5",
		`**echo:x||$credits="3"`,
		"**echo:x||$credits=true",
	} {
		m := parse(t, text)
		require.ErrorIs(t, m.TakeCredit(false), ErrNoCredits, text)
		assert.False(t, m.Pending(), text)
	}
}

func TestAdd(t *testing.T) {
	t.Parallel()
	m := parse(t, "**echo:x||$n=1 $f=0.5 $s=\"a\"")

	require.NoError(t, m.Add("n", int64(2), false))
	require.NoError(t, m.Add("n", int64(-5), false))
	v, _ := m.Values().Get("n")
	assert.Equal(t, int64(-2), v)

	require.NoError(t, m.Add("f", int64(1), false))
	v, _ = m.Values().Get("f")
	assert.InDelta(t, 1.5, v, 0)

	require.ErrorIs(t, m.Add("missing", int64(1), false), ErrMissingKey)
	require.ErrorIs(t, m.Add("s", int64(1), false), ErrNotNumber)
}

func TestAddOverflowFails(t *testing.T) {
	t.Parallel()
	m := New("**echo:x", nil, nil)
	require.NoError(t, m.Set("n", int64(math.MaxInt64), false))
	require.ErrorIs(t, m.Add("n", int64(1), false), ErrNotNumber)
	require.NoError(t, m.Set("n", int64(math.MinInt64), false))
	require.ErrorIs(t, m.Add("n", int64(-1), false), ErrNotNumber)
}

func TestClearOnlyMarksARealChange(t *testing.T) {
	t.Parallel()
	m := parse(t, "**echo:x||$a=1 $b=2")
	require.NoError(t, m.Clear("missing", false))
	assert.False(t, m.Pending())
	require.NoError(t, m.Clear("a", false))
	assert.True(t, m.Pending())
	text, err := m.Text()
	require.NoError(t, err)
	assert.Equal(t, "**echo:x||$b=2", text)
}

func TestSetAddsMemoryToACardWithNone(t *testing.T) {
	t.Parallel()
	m := New("**echo:x", nil, nil)
	require.NoError(t, m.Set("seen", int64(1), false))
	text, err := m.Text()
	require.NoError(t, err)
	assert.Equal(t, "**echo:x||$seen=1", text)
}

func TestLockedAndUntrustedMemoryCannotChange(t *testing.T) {
	t.Parallel()
	locked := fmt.Errorf("%w: a hook script", ErrNotWritable)
	m := New("**echo:x||$credits=3", zapscript.Memory{{Key: "credits", Value: int64(3)}}, locked)

	require.ErrorIs(t, m.TakeCredit(false), ErrNotWritable)
	require.ErrorIs(t, m.Set("a", int64(1), false), ErrNotWritable)
	require.ErrorIs(t, m.Clear("credits", false), ErrNotWritable)
	assert.False(t, m.Pending())
	// A locked card's memory can still be read.
	assert.Equal(t, map[string]any{"credits": int64(3)}, m.Map())

	open := New("**echo:x||$credits=3", zapscript.Memory{{Key: "credits", Value: int64(3)}}, nil)
	require.ErrorIs(t, open.TakeCredit(true), ErrUntrusted)
	require.ErrorIs(t, open.Add("credits", int64(1), true), ErrUntrusted)
	assert.False(t, open.Pending())
}

func TestNilMemory(t *testing.T) {
	t.Parallel()
	var m *Memory
	assert.False(t, m.Pending())
	assert.Empty(t, m.Map())
	assert.Nil(t, m.Values())
	err := m.TakeCredit(false)
	require.ErrorIs(t, err, ErrNotWritable)
	assert.NotErrorIs(t, err, ErrNoCredits)
}

func TestMapIsACopy(t *testing.T) {
	t.Parallel()
	m := parse(t, "**echo:x||$l=[1,2]")
	values := m.Map()
	list, ok := values["l"].([]any)
	require.True(t, ok)
	list[0] = "changed"
	values["l"] = nil
	v, _ := m.Values().Get("l")
	assert.Equal(t, []any{int64(1), int64(2)}, v)
}
