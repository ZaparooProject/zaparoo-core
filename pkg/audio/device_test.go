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

package audio

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gen2brain/malgo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testMixSource struct {
	drainedAt   time.Time
	onDrainedCh chan struct{}
	frames      [][2]float64
	active      bool
	drained     bool
}

func (s *testMixSource) mixAdd(buf [][2]float64, n int) (int, bool) {
	written := min(n, len(s.frames))
	for i := range written {
		buf[i][0] += s.frames[i][0]
		buf[i][1] += s.frames[i][1]
	}
	return written, s.drained
}

func (s *testMixSource) isActive() bool {
	return s.active
}

func (s *testMixSource) onDrained() {
	if s.onDrainedCh != nil {
		s.drainedAt = time.Now()
		close(s.onDrainedCh)
	}
}

func setTestSources(d *sharedDevice, sources ...mixSource) {
	d.sources = make([]*mixSourceEntry, len(sources))
	for i, src := range sources {
		d.sources[i] = &mixSourceEntry{source: src}
	}
	d.publishSourcesLocked()
}

func float32At(b []byte, frame, channel int) float32 {
	offset := (frame*2 + channel) * 4
	return math.Float32frombits(binary.LittleEndian.Uint32(b[offset:]))
}

func TestSharedDeviceOnSamplesMixesClampsAndQueuesDrainedSources(t *testing.T) {
	t.Parallel()

	drainedSrc := &testMixSource{
		frames:  [][2]float64{{0.75, -2}, {0.25, 0.5}},
		drained: true,
	}
	activeSrc := &testMixSource{
		frames: [][2]float64{{0.5, 0.25}},
	}
	d := newSharedDevice()
	setTestSources(d, drainedSrc, activeSrc)
	d.mixBuf = make([][2]float64, 2)
	output := []byte("sentinel sentinel sentinel")

	d.onSamples(output, nil, 3)

	assert.InDelta(t, float32(1), float32At(output, 0, 0), 1e-6, "mixed samples clamp high")
	assert.InDelta(t, float32(-1), float32At(output, 0, 1), 1e-6, "mixed samples clamp low")
	assert.InDelta(t, float32(0.25), float32At(output, 1, 0), 1e-6)
	assert.InDelta(t, float32(0.5), float32At(output, 1, 1), 1e-6)
	assert.Equal(t, make([]byte, len(output)-16), output[16:], "trailing output must be zeroed")
	view := d.sourceView.Load()
	require.NotNil(t, view)
	require.Len(t, *view, 2)
	assert.True(t, (*view)[0].drained.Load(), "expected drained source to be marked")
}

func TestSharedDeviceOnSamplesDoesNotAllocate(t *testing.T) {
	d := newSharedDevice()
	setTestSources(d, &testMixSource{frames: [][2]float64{{0.25, 0.25}}})
	d.mixBuf = make([][2]float64, 1)
	output := make([]byte, 8)

	allocs := testing.AllocsPerRun(100, func() {
		d.onSamples(output, nil, 1)
	})
	assert.Zero(t, allocs)
}

func TestSharedDeviceOnSamplesDoesNotWaitForControlLock(t *testing.T) {
	t.Parallel()

	d := newSharedDevice()
	setTestSources(d, &testMixSource{frames: [][2]float64{{0.25, 0.25}}})
	d.mixBuf = make([][2]float64, 1)
	output := make([]byte, 8)

	// Control operations may hold devMu while the realtime callback fires.
	// Callback must use its immutable snapshot rather than wait on that lock.
	// devMu stays held until the test returns, so a callback that waits on it
	// never finishes. The timeout only bounds that failure; it is generous
	// because a slow scheduler under -race must not read as a lock wait.
	d.devMu.Lock()
	defer d.devMu.Unlock()
	done := make(chan struct{})
	go func() {
		d.onSamples(output, nil, 1)
		close(done)
	}()

	select {
	case <-done:
		assert.InDelta(t, float32(0.25), float32At(output, 0, 0), 1e-6)
	case <-time.After(10 * time.Second):
		t.Fatal("realtime callback blocked on device control lock")
	}
}

func TestSharedDeviceOpenIfNeededRequiresActiveSource(t *testing.T) {
	t.Parallel()

	d := newSharedDevice()
	setTestSources(d, &testMixSource{active: false})
	d.openIfNeeded()
	d.devMu.Lock()
	opening := d.opening
	d.devMu.Unlock()
	assert.False(t, opening)

	// open() waits on prevDone before it touches a sound card. Holding it here
	// keeps the background open from clearing opening (failAllSources does that
	// when no sound card is available) before the assertion reads it.
	prevDone := make(chan struct{})
	d.prevDone = prevDone
	setTestSources(d, d.sources[0].source, &testMixSource{active: true})
	d.openIfNeeded()
	d.devMu.Lock()
	opening = d.opening
	d.devMu.Unlock()
	assert.True(t, opening)

	// Remove the sources so open() returns without opening a device.
	d.devMu.Lock()
	d.sources = nil
	d.publishSourcesLocked()
	d.devMu.Unlock()
	close(prevDone)
	require.Eventually(t, func() bool {
		d.devMu.Lock()
		defer d.devMu.Unlock()
		return !d.opening
	}, 5*time.Second, time.Millisecond)
}

func TestSharedDeviceManageRemovesDrainedSourceAndNotifies(t *testing.T) {
	t.Parallel()

	keepSrc := &testMixSource{active: true}
	drainedSrc := &testMixSource{onDrainedCh: make(chan struct{})}
	d := newSharedDevice()
	setTestSources(d, keepSrc, drainedSrc)
	d.sources[1].drained.Store(true)
	d.drainPending.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go d.manage(ctx, nil, nil, done)

	select {
	case <-drainedSrc.onDrainedCh:
	case <-time.After(time.Second):
		t.Fatal("expected drained source callback")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("expected manager cleanup after cancellation")
	}

	require.Len(t, d.sources, 1)
	assert.Same(t, keepSrc, d.sources[0].source)
	view := d.sourceView.Load()
	require.NotNil(t, view)
	require.Len(t, *view, 1)
	assert.Same(t, keepSrc, (*view)[0].source)
}

// TestSharedDeviceOpenRequestsRealtimeThreadPriority verifies open passes
// realtime thread priority to the malgo context, so the audio callback runs
// under SCHED_FIFO on Linux instead of competing with normal process threads.
func TestSharedDeviceOpenRequestsRealtimeThreadPriority(t *testing.T) {
	t.Parallel()

	var got malgo.ContextConfig
	stubInit := func(_ []malgo.Backend, cfg malgo.ContextConfig, _ malgo.LogProc) (*malgo.AllocatedContext, error) {
		got = cfg
		return nil, errors.New("stub: no real audio context in tests")
	}
	d := newSharedDevice()
	d.initContext = stubInit
	setTestSources(d, &testMixSource{active: true})

	d.open()

	assert.Equal(t, malgo.ThreadPriorityRealtime, got.ThreadPriority)
	assert.Empty(t, d.sources, "init failure must clear all sources")
}

func TestClampF64(t *testing.T) {
	t.Parallel()

	assert.InDelta(t, -1.0, clampF64(-2, -1, 1), 1e-9)
	assert.InDelta(t, 0.25, clampF64(0.25, -1, 1), 1e-9)
	assert.InDelta(t, 1.0, clampF64(2, -1, 1), 1e-9)
}

// TestSharedDeviceManagePlaysOutQueuedAudio checks the device is not closed on
// the last samples it was handed: they are still queued, and closing drops them.
func TestSharedDeviceManagePlaysOutQueuedAudio(t *testing.T) {
	t.Parallel()

	drainedSrc := &testMixSource{onDrainedCh: make(chan struct{})}
	d := newSharedDevice()
	setTestSources(d, drainedSrc)
	d.sources[0].drained.Store(true)
	d.drainPending.Store(true)
	done := make(chan struct{})
	go d.manage(t.Context(), nil, nil, done)

	select {
	case <-drainedSrc.onDrainedCh:
	case <-time.After(time.Second):
		t.Fatal("expected drained source callback")
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected the device to close once its queue has played")
	}
	assert.GreaterOrEqual(t, time.Since(drainedSrc.drainedAt), queuedAudio-50*time.Millisecond)
}

// TestSharedDeviceManageReleasesForPausedMusic checks music paused for a game
// does not keep the device from it once the scan sound has ended.
func TestSharedDeviceManageReleasesForPausedMusic(t *testing.T) {
	t.Parallel()

	paused := &testMixSource{active: false}
	beep := &testMixSource{onDrainedCh: make(chan struct{})}
	d := newSharedDevice()
	setTestSources(d, paused, beep)
	d.sources[1].drained.Store(true)
	d.drainPending.Store(true)
	done := make(chan struct{})
	go d.manage(t.Context(), nil, nil, done)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected the device to be released")
	}
	require.Len(t, d.sources, 1)
	assert.Same(t, paused, d.sources[0].source, "music stays registered to resume")
}

func TestSharedDeviceOpenWaitsForBusyOutput(t *testing.T) {
	t.Parallel()

	d := newSharedDevice()
	d.initContext = nullContext
	attempts := 0
	d.startDevice = func(malgo.Context, malgo.DeviceConfig, malgo.DeviceCallbacks) (*malgo.Device, error) {
		attempts++
		if attempts < 3 {
			return nil, fmt.Errorf("init audio device: %w", malgo.ErrBusy)
		}
		return nil, malgo.ErrNoDevice
	}
	setTestSources(d, &testMixSource{active: true})
	d.opening = true

	d.open()

	assert.Equal(t, 3, attempts, "a busy output is tried again, another failure is not")
	assert.Empty(t, d.sources)
}

// TestSharedDeviceOpenKeepsMusicPausedWhileWaiting checks that music paused for
// the game holding the output is still there to resume.
func TestSharedDeviceOpenKeepsMusicPausedWhileWaiting(t *testing.T) {
	t.Parallel()

	music := &switchableSource{}
	music.active.Store(true)
	d := newSharedDevice()
	d.initContext = nullContext
	attempts := 0
	d.startDevice = func(malgo.Context, malgo.DeviceConfig, malgo.DeviceCallbacks) (*malgo.Device, error) {
		attempts++
		music.active.Store(false)
		return nil, malgo.ErrBusy
	}
	d.sources = []*mixSourceEntry{{source: music}}
	d.opening = true

	d.open()

	assert.Equal(t, 1, attempts, "nothing is started once nothing needs it")
	require.Len(t, d.sources, 1)
	assert.False(t, d.opening, "resuming can open the device again")
}

// TestSharedDeviceAbandonedOpenStartsAgain checks a sound that registered while
// an unwanted open was winding down is not left waiting for it.
func TestSharedDeviceAbandonedOpenStartsAgain(t *testing.T) {
	t.Parallel()

	sound := &switchableSource{}
	sound.active.Store(true)
	started := make(chan struct{})
	d := newSharedDevice()
	d.initContext = nullContext
	d.startDevice = func(malgo.Context, malgo.DeviceConfig, malgo.DeviceCallbacks) (*malgo.Device, error) {
		close(started)
		return nil, malgo.ErrNoDevice
	}
	d.sources = []*mixSourceEntry{{source: sound}}
	d.opening = true

	d.abandonOpen()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("expected the device to be opened for the new sound")
	}
}

// TestSharedDeviceDeregisterReleasesForPausedMusic checks that stopping the only
// playing sound frees the output although paused music is registered.
func TestSharedDeviceDeregisterReleasesForPausedMusic(t *testing.T) {
	t.Parallel()

	paused := &testMixSource{active: false}
	sound := &testMixSource{active: true}
	d := newSharedDevice()
	setTestSources(d, paused, sound)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	d.cancelFn = cancel
	d.devDone = done
	go d.manage(ctx, nil, nil, done)

	d.deregister(sound)

	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.Len(t, d.sources, 1)
	assert.Same(t, paused, d.sources[0].source)
}

type switchableSource struct{ active atomic.Bool }

func (*switchableSource) mixAdd([][2]float64, int) (written int, drained bool) { return 0, false }
func (s *switchableSource) isActive() bool                                     { return s.active.Load() }

func nullContext([]malgo.Backend, malgo.ContextConfig, malgo.LogProc) (*malgo.AllocatedContext, error) {
	//nolint:wrapcheck // Stands in for malgo.InitContext itself.
	return malgo.InitContext([]malgo.Backend{malgo.BackendNull}, malgo.ContextConfig{}, nil)
}

// TestSharedDeviceOpenWaitsForBusyDefaultOutput checks the error ALSA gives for
// a busy default output, which does not say that it is busy.
func TestSharedDeviceOpenWaitsForBusyDefaultOutput(t *testing.T) {
	t.Parallel()

	d := newSharedDevice()
	d.initContext = nullContext
	attempts := 0
	d.startDevice = func(malgo.Context, malgo.DeviceConfig, malgo.DeviceCallbacks) (*malgo.Device, error) {
		attempts++
		if attempts < 3 {
			return nil, fmt.Errorf("init audio device: %w", malgo.ErrFailedToOpenBackendDevice)
		}
		return nil, malgo.ErrNoDevice
	}
	setTestSources(d, &testMixSource{active: true})
	d.opening = true

	d.open()

	assert.Equal(t, 3, attempts)
}

func TestSharedDeviceStartWhenFreeStopsAtDeadline(t *testing.T) {
	t.Parallel()

	d := newSharedDevice()
	setTestSources(d, &testMixSource{active: true})
	attempts := 0

	_, err := d.startWhenFree(t.Context(), time.Now(), func() (*malgo.Device, error) {
		attempts++
		return nil, malgo.ErrBusy
	})

	require.ErrorIs(t, err, malgo.ErrBusy)
	assert.Equal(t, 1, attempts, "a second output gets one try once the time is used up")
}

// TestSharedDeviceStoppingPausedMusicKeepsTail checks that stopping one of two
// paused slots does not cut a sound that is still playing out.
func TestSharedDeviceStoppingPausedMusicKeepsTail(t *testing.T) {
	t.Parallel()

	primary, background := &testMixSource{}, &testMixSource{}
	d := newSharedDevice()
	setTestSources(d, primary, background)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.cancelFn = cancel
	d.playingOut = true

	d.deregister(primary)
	require.NoError(t, ctx.Err())

	d.deregister(background)
	require.ErrorIs(t, ctx.Err(), context.Canceled, "with nothing registered the output closes at once")
}
