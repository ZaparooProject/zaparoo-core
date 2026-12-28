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

package systray

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

type fakeLoginToggle struct {
	setErr  error
	readErr error
	on      bool
}

func (f *fakeLoginToggle) Enabled() (bool, error) { return f.on, f.readErr }

func (f *fakeLoginToggle) SetEnabled(enabled bool) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.on = enabled
	return nil
}

type fakeCheck struct{ checked bool }

func (f *fakeCheck) Checked() bool { return f.checked }
func (f *fakeCheck) Check()        { f.checked = true }
func (f *fakeCheck) Uncheck()      { f.checked = false }

func TestToggleLoginItem_FlipsAndChecks(t *testing.T) {
	t.Parallel()

	toggle := &fakeLoginToggle{}
	item := &fakeCheck{}
	shown := 0
	show := func(string, string) { shown++ }

	toggleLoginItem(toggle, item, show)
	assert.True(t, toggle.on)
	assert.True(t, item.checked)

	toggleLoginItem(toggle, item, show)
	assert.False(t, toggle.on)
	assert.False(t, item.checked)
	assert.Zero(t, shown, "a change that worked shows nothing")
}

func TestToggleLoginItem_FailureKeepsTheTrueState(t *testing.T) {
	t.Parallel()

	toggle := &fakeLoginToggle{on: true, setErr: errors.New("read-only home")}
	item := &fakeCheck{checked: true}
	var message string
	toggleLoginItem(toggle, item, func(_, m string) { message = m })

	assert.True(t, toggle.on)
	assert.True(t, item.checked, "the checkmark follows the login item, not the click")
	assert.Contains(t, message, "read-only home")
}

func TestToggleLoginItem_ResyncsAStaleCheckmark(t *testing.T) {
	t.Parallel()

	// The plist was removed behind the menu's back: the menu still shows a
	// check, so the click asks to turn it off, which is already true.
	toggle := &fakeLoginToggle{}
	item := &fakeCheck{checked: true}
	toggleLoginItem(toggle, item, func(string, string) {})
	assert.False(t, item.checked)
}

func TestToggleLoginItem_UnreadableStateLeavesTheCheckmark(t *testing.T) {
	t.Parallel()

	toggle := &fakeLoginToggle{readErr: errors.New("no access")}
	item := &fakeCheck{}
	toggleLoginItem(toggle, item, func(string, string) {})
	assert.False(t, item.checked)
}
