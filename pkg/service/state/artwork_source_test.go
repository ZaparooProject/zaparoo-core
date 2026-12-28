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

package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type stubSource struct{}

func (*stubSource) Details(context.Context, string, string) (*readers.MediaDetails, error) {
	return &readers.MediaDetails{}, nil
}

func (*stubSource) PlayStats(context.Context, string, string, time.Time) (*readers.PlayStats, error) {
	return &readers.PlayStats{}, nil
}

func (*stubSource) RecentMedia(context.Context, int) ([]readers.MediaRef, error) {
	return nil, nil
}

func (*stubSource) Artwork(context.Context, string, string, int) (*readers.MediaArtwork, error) {
	return nil, readers.ErrNoArtwork
}

// displayReader is a mock reader that also accepts an artwork source, standing
// in for a real display driver.
type displayReader struct {
	*mocks.MockReader
	source readers.ArtworkSource
}

func (d *displayReader) SetArtworkSource(source readers.ArtworkSource) {
	d.source = source
}

func newDisplayReader(readerID string) *displayReader {
	m := mocks.NewMockReader()
	m.SetupBasicMock()
	m.ExpectedCalls = nil
	m.On("Close").Return(nil).Maybe()
	m.On("Metadata").Return(readers.DriverMetadata{ID: "zapdisplay"})
	m.On("Path").Return("/dev/ttyACM0")
	m.On("Connected").Return(true)
	m.On("ReaderID").Return(readerID)
	m.On("Capabilities").Return([]readers.Capability{readers.CapabilityDisplay})
	m.On("OnMediaChange", mock.Anything).Return(nil).Maybe()
	return &displayReader{MockReader: m}
}

func TestSetReaderInjectsArtworkSource(t *testing.T) {
	t.Parallel()

	st, _ := state.NewState(nil, "boot")
	source := &stubSource{}
	st.SetArtworkSource(source)

	reader := newDisplayReader("zapdisplay-abc")
	st.SetReader(reader)

	assert.Same(t, source, reader.source, "a display reader should be handed the artwork source on registration")
	assert.Same(t, source, st.ArtworkSource())
}

func TestSetReaderWithoutArtworkSourceIsSafe(t *testing.T) {
	t.Parallel()

	// Readers can connect before the database is open, so no source is set yet.
	st, _ := state.NewState(nil, "boot")
	reader := newDisplayReader("zapdisplay-abc")
	st.SetReader(reader)

	assert.Nil(t, reader.source)
	assert.Nil(t, st.ArtworkSource())
}

func TestSetReaderLeavesNonConsumersAlone(t *testing.T) {
	t.Parallel()

	st, _ := state.NewState(nil, "boot")
	st.SetArtworkSource(&stubSource{})

	// A plain reader does not implement ArtworkConsumer; registering it must
	// not panic or otherwise misbehave.
	m := mocks.NewMockReader()
	m.SetupBasicMock()
	st.SetReader(m)

	require.Len(t, st.ListReaders(), 1)
}

func TestSetReaderPushesCurrentMediaToNewDisplay(t *testing.T) {
	t.Parallel()

	st, _ := state.NewState(nil, "boot")

	media := models.NewActiveMedia("snes", "Super Nintendo", "/games/sm.sfc", "Super Metroid", "retroarch")
	st.SetActiveMedia(media)

	reader := newDisplayReader("zapdisplay-abc")
	st.SetReader(reader)

	// Plugging a display in mid-game produces no media change, so registration
	// has to hand it the current state or it would sit on an idle screen.
	reader.AssertCalled(t, "OnMediaChange", media)
}

func TestSetReaderDoesNotPushWhenNothingIsPlaying(t *testing.T) {
	t.Parallel()

	st, _ := state.NewState(nil, "boot")
	reader := newDisplayReader("zapdisplay-abc")
	st.SetReader(reader)

	reader.AssertNotCalled(t, "OnMediaChange", mock.Anything)
}

func TestSetArtworkSourceReachesReadersAlreadyConnected(t *testing.T) {
	t.Parallel()

	st, _ := state.NewState(nil, "boot")
	reader := newDisplayReader("zapdisplay-abc")
	st.SetReader(reader)

	source := &stubSource{}
	st.SetArtworkSource(source)

	assert.Same(t, source, reader.source)
}

// closingReader is a display whose Close waits for a worker that reads the state,
// as a real one does when it is looking something up.
type closingReader struct {
	*displayReader
	st *state.State
}

func (r *closingReader) Close() error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.st.ActiveProfile()
	}()
	<-done
	return nil
}

func TestClosingAReaderDoesNotHoldTheState(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		act  func(*state.State)
		name string
	}{
		{name: "removed", act: func(st *state.State) { st.RemoveReader("zapdisplay-abc") }},
		{name: "replaced", act: func(st *state.State) { st.SetReader(newDisplayReader("zapdisplay-abc")) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st, _ := state.NewState(nil, "boot")
			st.SetReader(&closingReader{displayReader: newDisplayReader("zapdisplay-abc"), st: st})

			done := make(chan struct{})
			go func() {
				defer close(done)
				tt.act(st)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the reader and the state are waiting for each other")
			}
		})
	}
}

// stoppingReader ends the game while it is being registered, after the state
// decided what to tell it.
type stoppingReader struct {
	*displayReader
	st   *state.State
	told []*models.ActiveMedia
}

func (r *stoppingReader) OnMediaChange(media *models.ActiveMedia) error {
	if len(r.told) == 0 && media != nil {
		r.told = append(r.told, nil)
		r.st.SetActiveMedia(nil)
	}
	r.told = append(r.told, media)
	return nil
}

func TestSetReaderDoesNotLeaveAStoppedGameOnTheDisplay(t *testing.T) {
	t.Parallel()

	st, _ := state.NewState(nil, "boot")
	st.SetActiveMedia(models.NewActiveMedia("snes", "Super Nintendo", "/games/sm.sfc", "Super Metroid", "retroarch"))
	reader := &stoppingReader{displayReader: newDisplayReader("zapdisplay-abc"), st: st}
	st.SetReader(reader)

	require.NotEmpty(t, reader.told)
	assert.Nil(t, reader.told[len(reader.told)-1], "the last thing the display hears is that nothing is playing")
}
