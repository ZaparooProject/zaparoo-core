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

package busycursor

import (
	"errors"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeAPI struct {
	blankErr     error
	setErr       error
	restoreErr   error
	setCalls     int
	restoreCalls int
	mu           syncutil.Mutex
	showing      bool
	blank        bool
}

func (f *fakeAPI) pointerShowing() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.showing
}

func (f *fakeAPI) arrowBlank() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.blank, f.blankErr
}

func (f *fakeAPI) setArrowBusy() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setCalls++
	return f.setErr
}

func (f *fakeAPI) restoreCursors() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restoreCalls++
	return f.restoreErr
}

func (f *fakeAPI) counts() (set, restore int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.setCalls, f.restoreCalls
}

const marker = "/run/busy-cursor"

func newTestCursor(a api, fs afero.Fs) *Cursor {
	return newCursor(a, fs, marker)
}

func markerExists(t *testing.T, fs afero.Fs) bool {
	t.Helper()
	ok, err := afero.Exists(fs, marker)
	require.NoError(t, err)
	return ok
}

func TestShowWritesMarkerAndSwaps(t *testing.T) {
	api := &fakeAPI{showing: true}
	fs := afero.NewMemMapFs()
	c := newTestCursor(api, fs)

	c.Show()

	set, restore := api.counts()
	assert.Equal(t, 1, set)
	assert.Equal(t, 0, restore)
	assert.True(t, markerExists(t, fs))

	c.Hide()

	set, restore = api.counts()
	assert.Equal(t, 1, set)
	assert.Equal(t, 1, restore)
	assert.False(t, markerExists(t, fs))
}

func TestShowTwiceSwapsOnce(t *testing.T) {
	api := &fakeAPI{showing: true}
	c := newTestCursor(api, afero.NewMemMapFs())

	c.Show()
	c.Show()

	set, _ := api.counts()
	assert.Equal(t, 1, set)
}

func TestHideWithoutShowDoesNotRestore(t *testing.T) {
	api := &fakeAPI{showing: true}
	c := newTestCursor(api, afero.NewMemMapFs())

	c.Hide()

	_, restore := api.counts()
	assert.Equal(t, 0, restore)
}

func TestShowWithHiddenPointerDoesNothing(t *testing.T) {
	api := &fakeAPI{showing: false}
	fs := afero.NewMemMapFs()
	c := newTestCursor(api, fs)

	c.Show()

	set, _ := api.counts()
	assert.Equal(t, 0, set)
	assert.False(t, markerExists(t, fs))
}

func TestShowWithBlankArrowDoesNothing(t *testing.T) {
	api := &fakeAPI{showing: true, blank: true}
	fs := afero.NewMemMapFs()
	c := newTestCursor(api, fs)

	c.Show()

	set, _ := api.counts()
	assert.Equal(t, 0, set)
	assert.False(t, markerExists(t, fs))
}

func TestShowWithBlankCheckErrorDoesNothing(t *testing.T) {
	api := &fakeAPI{showing: true, blankErr: errors.New("cannot read the arrow")}
	fs := afero.NewMemMapFs()
	c := newTestCursor(api, fs)

	c.Show()

	set, _ := api.counts()
	assert.Equal(t, 0, set)
	assert.False(t, markerExists(t, fs))
}

func TestShowWithSwapErrorRemovesMarker(t *testing.T) {
	api := &fakeAPI{showing: true, setErr: errors.New("swap failed")}
	fs := afero.NewMemMapFs()
	c := newTestCursor(api, fs)

	c.Show()

	assert.False(t, markerExists(t, fs))

	c.Hide()

	_, restore := api.counts()
	assert.Equal(t, 0, restore)
}

func TestShowWithReadOnlyFsDoesNotSwap(t *testing.T) {
	api := &fakeAPI{showing: true}
	fs := afero.NewReadOnlyFs(afero.NewMemMapFs())
	c := newTestCursor(api, fs)

	c.Show()

	set, _ := api.counts()
	assert.Equal(t, 0, set)
}

func TestHideWithRestoreErrorKeepsMarkerAndBusy(t *testing.T) {
	api := &fakeAPI{showing: true, restoreErr: errors.New("restore failed")}
	fs := afero.NewMemMapFs()
	c := newTestCursor(api, fs)

	c.Show()
	c.Hide()

	assert.True(t, markerExists(t, fs))

	c.Show()

	set, restore := api.counts()
	assert.Equal(t, 1, set)
	assert.Equal(t, 1, restore)

	api.restoreErr = nil
	c.Hide()
	assert.False(t, markerExists(t, fs))
	_, restore = api.counts()
	assert.Equal(t, 2, restore)
}

func TestRecoverStaleRestoreErrorKeepsMarker(t *testing.T) {
	api := &fakeAPI{showing: true, restoreErr: errors.New("restore failed")}
	fs := afero.NewMemMapFs()
	c := newTestCursor(api, fs)

	require.NoError(t, afero.WriteFile(fs, marker, nil, 0o600))
	c.RecoverStale()

	assert.True(t, markerExists(t, fs))
}

func TestRecoverStaleRestoreErrorLetsHideRetry(t *testing.T) {
	api := &fakeAPI{showing: true, restoreErr: errors.New("restore failed")}
	fs := afero.NewMemMapFs()
	c := newTestCursor(api, fs)

	require.NoError(t, afero.WriteFile(fs, marker, nil, 0o600))
	c.RecoverStale()
	c.Show()

	set, _ := api.counts()
	assert.Equal(t, 0, set)
	assert.True(t, markerExists(t, fs))

	api.restoreErr = nil
	c.Hide()

	_, restore := api.counts()
	assert.Equal(t, 2, restore)
	assert.False(t, markerExists(t, fs))
}

func TestCloseRestoresAndBlocksLaterShow(t *testing.T) {
	api := &fakeAPI{showing: true}
	fs := afero.NewMemMapFs()
	c := newTestCursor(api, fs)

	c.Show()
	c.Close()
	c.Show()

	set, restore := api.counts()
	assert.Equal(t, 1, set)
	assert.Equal(t, 1, restore)
	assert.False(t, markerExists(t, fs))
}

func TestRecoverStale(t *testing.T) {
	api := &fakeAPI{showing: true}
	fs := afero.NewMemMapFs()
	c := newTestCursor(api, fs)

	c.RecoverStale()
	_, restore := api.counts()
	assert.Equal(t, 0, restore)

	require.NoError(t, afero.WriteFile(fs, marker, nil, 0o600))
	c.RecoverStale()
	_, restore = api.counts()
	assert.Equal(t, 1, restore)
	assert.False(t, markerExists(t, fs))
}

func TestNilCursorIsSafe(t *testing.T) {
	var c *Cursor
	assert.NotPanics(t, func() {
		c.Show()
		c.Hide()
		c.RecoverStale()
	})
}
