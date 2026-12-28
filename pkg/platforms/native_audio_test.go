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

package platforms

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type exclusiveAudioPlatform struct {
	Platform
	exclusive bool
}

func (p exclusiveAudioPlatform) ExclusiveAudio() bool { return p.exclusive }

func TestHasExclusiveAudio(t *testing.T) {
	t.Parallel()

	assert.False(t, HasExclusiveAudio(struct{ Platform }{}), "a platform that does not say")
	assert.False(t, HasExclusiveAudio(exclusiveAudioPlatform{}))
	assert.True(t, HasExclusiveAudio(exclusiveAudioPlatform{exclusive: true}))
}

// fakePlayback is a hand-rolled test double for audio.PlaybackManager.
// It records the last call made and returns configurable errors per method.
type fakePlayback struct {
	playErr   error
	stopErr   error
	pauseErr  error
	resumeErr error
	toggleErr error
	seekErr   error
	skipErr   error

	lastCall   string
	lastSlot   string
	lastPath   string
	lastOpts   audio.PlaybackOptions
	state      audio.PlaybackState
	lastOffset time.Duration
	lastVolume float64
	lastSkip   int
}

func (f *fakePlayback) Play(slot, path string, opts audio.PlaybackOptions) error {
	f.lastCall, f.lastSlot, f.lastPath, f.lastOpts = "play", slot, path, opts
	return f.playErr
}

func (f *fakePlayback) Stop(slot string) error {
	f.lastCall, f.lastSlot = "stop", slot
	return f.stopErr
}

func (f *fakePlayback) Pause(slot string) error {
	f.lastCall, f.lastSlot = "pause", slot
	return f.pauseErr
}

func (f *fakePlayback) Resume(slot string) error {
	f.lastCall, f.lastSlot = "resume", slot
	return f.resumeErr
}

func (f *fakePlayback) TogglePause(slot string) error {
	f.lastCall, f.lastSlot = "toggle", slot
	return f.toggleErr
}

func (f *fakePlayback) SkipTrack(slot string, delta int) error {
	f.lastCall, f.lastSlot, f.lastSkip = "skip", slot, delta
	return f.skipErr
}

func (f *fakePlayback) Seek(slot string, offset time.Duration) error {
	f.lastCall, f.lastSlot, f.lastOffset = "seek", slot, offset
	return f.seekErr
}

func (f *fakePlayback) SetVolume(slot string, volume float64) error {
	f.lastCall, f.lastSlot, f.lastVolume = "volume", slot, volume
	return nil
}

func (f *fakePlayback) State(_ string) audio.PlaybackState {
	return f.state
}

// --- launchNativeAudio ---

func TestLaunchNativeAudio_NilPlayback(t *testing.T) {
	t.Parallel()
	_, err := launchNativeAudio(nil, nil, nil, nil, nil, filepath.Join("Music", "file.mp3"), nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not initialized")
}

func TestLaunchNativeAudio_BadSlot(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	_, err := launchNativeAudio(fp, nil, nil, nil, nil,
		filepath.Join("Music", "file.mp3"),
		&LaunchOptions{Slot: "badvalue"},
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "normalize native audio slot")
}

func TestLaunchNativeAudio_NilOptsDefaultsPrimary(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	proc, err := launchNativeAudio(fp, nil, nil, nil, nil, filepath.Join("Music", "file.mp3"), nil)
	require.NoError(t, err)
	assert.Nil(t, proc)
	assert.Equal(t, "play", fp.lastCall)
	assert.Equal(t, mediaslot.Primary, fp.lastSlot)
}

func TestLaunchNativeAudio_VolumeFromConfig(t *testing.T) {
	t.Parallel()
	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)
	cfg.SetAudioVolume(50)

	fp := &fakePlayback{}
	_, err = launchNativeAudio(fp, nil, nil, nil, cfg, filepath.Join("Music", "file.mp3"), nil)
	require.NoError(t, err)
	assert.InDelta(t, 0.5, fp.lastOpts.Volume, 1e-9)
}

func TestLaunchNativeAudio_VolumeZeroIsSilent(t *testing.T) {
	t.Parallel()
	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)
	cfg.SetAudioVolume(0)

	fp := &fakePlayback{}
	_, err = launchNativeAudio(fp, nil, nil, nil, cfg, filepath.Join("Music", "file.mp3"), nil)
	require.NoError(t, err)
	assert.Zero(t, fp.lastOpts.Volume)
}

func TestLaunchNativeAudio_MusicVolumeOverridesAudioVolume(t *testing.T) {
	t.Parallel()
	cfg, err := config.NewConfig(t.TempDir(), config.BaseDefaults)
	require.NoError(t, err)
	cfg.SetAudioVolume(50)
	cfg.SetAudioMusicVolume(150)

	fp := &fakePlayback{}
	_, err = launchNativeAudio(fp, nil, nil, nil, cfg, filepath.Join("Music", "file.mp3"),
		&LaunchOptions{Slot: mediaslot.Background})
	require.NoError(t, err)
	assert.InDelta(t, 1.5, fp.lastOpts.Volume, 1e-9)

	cfg.SetAudioMusicVolume(0)
	_, err = launchNativeAudio(fp, nil, nil, nil, cfg, filepath.Join("Music", "file.mp3"), nil)
	require.NoError(t, err)
	assert.Zero(t, fp.lastOpts.Volume, "a music volume of 0 is silent in the primary slot too")
}

func TestLaunchNativeAudio_NilCfgVolumeDefaultsTo1(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	_, err := launchNativeAudio(fp, nil, nil, nil, nil, filepath.Join("Music", "file.mp3"), nil)
	require.NoError(t, err)
	assert.InDelta(t, 1.0, fp.lastOpts.Volume, 1e-9)
}

func TestLaunchNativeAudio_PlayError(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{playErr: errors.New("device busy")}
	_, err := launchNativeAudio(fp, nil, nil, nil, nil, filepath.Join("Music", "file.mp3"), nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "play native audio")
	assert.Contains(t, err.Error(), "device busy")
}

func TestLaunchNativeAudio_BackgroundCallsSetter(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	path := filepath.Join("Music", "track.mp3")
	var gotMedia *models.ActiveMedia
	setter := func(m *models.ActiveMedia) { gotMedia = m }

	proc, err := launchNativeAudio(fp, setter, nil, nil, nil, path,
		&LaunchOptions{Slot: mediaslot.Background},
	)
	require.NoError(t, err)
	assert.Nil(t, proc)
	require.NotNil(t, gotMedia)
	assert.Equal(t, "Audio", gotMedia.SystemID)
	assert.Equal(t, NativeAudioLauncherID, gotMedia.LauncherID)
	assert.Equal(t, audioDisplayName(path), gotMedia.Name)
	assert.Equal(t, path, gotMedia.Path)
}

func TestNativeAudioLauncher_BackgroundMediaCarriesControls(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	var gotMedia *models.ActiveMedia
	launcher := NativeAudioLauncher(fp, func(m *models.ActiveMedia) { gotMedia = m }, nil, nil)

	_, err := launcher.Launch(nil, filepath.Join("Music", "track.mp3"), &LaunchOptions{Slot: mediaslot.Background})
	require.NoError(t, err)
	require.NotNil(t, gotMedia)
	assert.Equal(t, ControlNames(&launcher), gotMedia.LauncherControls)
	assert.ElementsMatch(t, []string{
		ControlFastForward, ControlNext, ControlPause, ControlPrevious, ControlResume, ControlRewind,
		ControlStop, ControlTogglePause,
	}, gotMedia.LauncherControls)
}

func TestLaunchNativeAudio_PrimarySlotSkipsSetter(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	called := false
	setter := func(*models.ActiveMedia) { called = true }

	_, err := launchNativeAudio(fp, setter, nil, nil, nil,
		filepath.Join("Music", "track.mp3"),
		&LaunchOptions{Slot: mediaslot.Primary},
	)
	require.NoError(t, err)
	assert.False(t, called)
}

func TestLaunchNativeAudio_ReturnsNilProcess(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	proc, err := launchNativeAudio(fp, nil, nil, nil, nil, filepath.Join("Music", "file.mp3"), nil)
	require.NoError(t, err)
	assert.Nil(t, proc)
}

// --- nativeAudioControl ---

func TestNativeAudioControl_NilPlayback(t *testing.T) {
	t.Parallel()
	fn := nativeAudioControl(nil, nil, nil, ControlTogglePause)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not initialized")
}

func TestNativeAudioControl_BadSlot(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	fn := nativeAudioControl(fp, nil, nil, ControlPause)
	err := fn(context.Background(), nil, ControlParams{
		Args: map[string]string{string(gozapscript.KeySlot): "badslot"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "normalize slot")
}

func TestNativeAudioControl_EmptySlotDefaultsPrimary(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	fn := nativeAudioControl(fp, nil, nil, ControlPause)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.NoError(t, err)
	assert.Equal(t, mediaslot.Primary, fp.lastSlot)
}

func TestNativeAudioControl_TogglePause(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{toggleErr: errors.New("toggle err")}
	fn := nativeAudioControl(fp, nil, nil, ControlTogglePause)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.Error(t, err)
	assert.Equal(t, "toggle", fp.lastCall)
	assert.Equal(t, "toggle err", err.Error())
}

func TestNativeAudioControl_Pause(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{pauseErr: errors.New("pause err")}
	fn := nativeAudioControl(fp, nil, nil, ControlPause)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.Error(t, err)
	assert.Equal(t, "pause", fp.lastCall)
}

func TestNativeAudioControl_Resume(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{resumeErr: errors.New("resume err")}
	fn := nativeAudioControl(fp, nil, nil, ControlResume)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.Error(t, err)
	assert.Equal(t, "resume", fp.lastCall)
}

func TestNativeAudioControl_Stop(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{stopErr: errors.New("stop err")}
	fn := nativeAudioControl(fp, nil, nil, ControlStop)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.Error(t, err)
	assert.Equal(t, "stop", fp.lastCall)
}

func TestNativeAudioControl_StopPrimaryRunsThroughHook(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	hookCalls := 0
	stoppedInsideHook := false
	fn := nativeAudioControl(fp, nil, func(_ context.Context, stop func() error) error {
		hookCalls++
		assert.Empty(t, fp.lastCall, "playback must not be stopped before the hook runs")
		err := stop()
		stoppedInsideHook = fp.lastCall == "stop"
		return err
	}, ControlStop)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.NoError(t, err)
	assert.Equal(t, 1, hookCalls, "a primary stop must run through the hook")
	assert.True(t, stoppedInsideHook, "the hook owns the stop so it can gate it")
	assert.Equal(t, mediaslot.Primary, fp.lastSlot)
}

func TestNativeAudioControl_StopHookReceivesControlContext(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	type ctxKey struct{}
	ctx := context.WithValue(context.Background(), ctxKey{}, "control")
	var seen context.Context
	fn := nativeAudioControl(fp, nil, func(ctx context.Context, stop func() error) error {
		seen = ctx
		return stop()
	}, ControlStop)
	require.NoError(t, fn(ctx, nil, ControlParams{Args: map[string]string{}}))
	require.NotNil(t, seen)
	assert.Equal(t, "control", seen.Value(ctxKey{}))
}

func TestNativeAudioControl_StopBackgroundClearsBackgroundMedia(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	hookCalls := 0
	var published []*models.ActiveMedia
	fn := nativeAudioControl(fp,
		func(m *models.ActiveMedia) { published = append(published, m) },
		func(_ context.Context, stop func() error) error {
			hookCalls++
			return stop()
		}, ControlStop)
	err := fn(context.Background(), nil, ControlParams{
		Args: map[string]string{string(gozapscript.KeySlot): mediaslot.Background},
	})
	require.NoError(t, err)
	assert.Equal(t, "stop", fp.lastCall)
	assert.Equal(t, mediaslot.Background, fp.lastSlot)
	assert.Equal(t, 0, hookCalls, "a background stop must not touch primary media")
	require.Len(t, published, 1, "a background stop clears the background media set on launch")
	assert.Nil(t, published[0])
}

func TestNativeAudioControl_StopBackgroundErrorKeepsBackgroundMedia(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{stopErr: errors.New("stop err")}
	published := 0
	fn := nativeAudioControl(fp, func(*models.ActiveMedia) { published++ }, nil, ControlStop)
	err := fn(context.Background(), nil, ControlParams{
		Args: map[string]string{string(gozapscript.KeySlot): mediaslot.Background},
	})
	require.Error(t, err)
	assert.Equal(t, 0, published, "a failed background stop must not clear background media")
}

func TestNativeAudioControl_StopErrorReachesHook(t *testing.T) {
	t.Parallel()
	stopErr := errors.New("stop err")
	fp := &fakePlayback{stopErr: stopErr}
	var hookErr error
	fn := nativeAudioControl(fp, nil, func(_ context.Context, stop func() error) error {
		hookErr = stop()
		return hookErr
	}, ControlStop)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.ErrorIs(t, err, stopErr)
	require.ErrorIs(t, hookErr, stopErr, "the hook must see the failure so it can leave media alone")
}

func TestNativeAudioControl_StopHookErrorSkipsStop(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	gateErr := errors.New("gate err")
	fn := nativeAudioControl(fp, nil, func(context.Context, func() error) error {
		return gateErr
	}, ControlStop)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.ErrorIs(t, err, gateErr)
	assert.Empty(t, fp.lastCall, "a hook that never runs the stop must leave playback alone")
}

func TestNativeAudioControl_PauseSkipsStopHook(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	hookCalls := 0
	fn := nativeAudioControl(fp, nil, func(_ context.Context, stop func() error) error {
		hookCalls++
		return stop()
	}, ControlPause)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.NoError(t, err)
	assert.Equal(t, 0, hookCalls)
	assert.Equal(t, "pause", fp.lastCall)
}

func TestNativeAudioControl_StopNilHooksAreSafe(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	fn := nativeAudioControl(fp, nil, nil, ControlStop)
	for _, slot := range []string{mediaslot.Primary, mediaslot.Background} {
		err := fn(context.Background(), nil, ControlParams{
			Args: map[string]string{string(gozapscript.KeySlot): slot},
		})
		require.NoError(t, err)
		assert.Equal(t, "stop", fp.lastCall)
		assert.Equal(t, slot, fp.lastSlot)
	}
}

func TestNativeAudioControl_FastForward_Default(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	fn := nativeAudioControl(fp, nil, nil, ControlFastForward)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.NoError(t, err)
	assert.Equal(t, "seek", fp.lastCall)
	assert.Equal(t, 10*time.Second, fp.lastOffset)
}

func TestNativeAudioControl_Rewind_Default(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	fn := nativeAudioControl(fp, nil, nil, ControlRewind)
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.NoError(t, err)
	assert.Equal(t, "seek", fp.lastCall)
	assert.Equal(t, -10*time.Second, fp.lastOffset)
}

func TestNativeAudioControl_FastForward_Custom(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	fn := nativeAudioControl(fp, nil, nil, ControlFastForward)
	err := fn(context.Background(), nil, ControlParams{
		Args: map[string]string{"seconds": "5"},
	})
	require.NoError(t, err)
	assert.Equal(t, 5*time.Second, fp.lastOffset)
}

func TestNativeAudioControl_Rewind_Custom(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	fn := nativeAudioControl(fp, nil, nil, ControlRewind)
	err := fn(context.Background(), nil, ControlParams{
		Args: map[string]string{"seconds": "5"},
	})
	require.NoError(t, err)
	assert.Equal(t, -5*time.Second, fp.lastOffset)
}

func TestNativeAudioControl_Unsupported(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	fn := nativeAudioControl(fp, nil, nil, "fly")
	err := fn(context.Background(), nil, ControlParams{Args: map[string]string{}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported native audio control")
}

// --- controlSeekDuration ---

func TestControlSeekDuration(t *testing.T) {
	t.Parallel()
	const fallback = 10 * time.Second
	tests := []struct {
		args     map[string]string
		name     string
		fallback time.Duration
		want     time.Duration
	}{
		{
			name:     "empty_uses_fallback",
			args:     map[string]string{},
			fallback: fallback,
			want:     fallback,
		},
		{
			name:     "non_numeric_uses_fallback",
			args:     map[string]string{"seconds": "abc"},
			fallback: fallback,
			want:     fallback,
		},
		{
			name:     "fractional_parsed",
			args:     map[string]string{"seconds": "2.5"},
			fallback: fallback,
			want:     2500 * time.Millisecond,
		},
		{
			name:     "integer_parsed",
			args:     map[string]string{"seconds": "3"},
			fallback: fallback,
			want:     3 * time.Second,
		},
		{
			name:     "whitespace_trimmed",
			args:     map[string]string{"seconds": " 3 "},
			fallback: fallback,
			want:     3 * time.Second,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := controlSeekDuration(tt.args, tt.fallback)
			assert.Equal(t, tt.want, got)
		})
	}
}

// --- audioDisplayName ---

// TestAudioDisplayName verifies the helper is self-consistent with filetitle.Parse.
func TestAudioDisplayName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		path string
	}{
		{name: "mp3_file", path: filepath.Join("Music", "01 - Track Name.mp3")},
		{name: "no_extension", path: filepath.Join("Music", "TrackName")},
		{name: "deep_path", path: filepath.Join("a", "b", "c", "Song Title.flac")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			base := filepath.Base(tt.path)
			stem := strings.TrimSuffix(base, filepath.Ext(base))
			want := filetitle.Parse(stem, false, slugs.MediaTypeGame)
			assert.Equal(t, want, audioDisplayName(tt.path))
		})
	}
}

// --- NativeAudioLauncher factory ---

func TestNativeAudioLauncher_Fields(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	l := NativeAudioLauncher(fp, nil, nil, nil)

	assert.Equal(t, NativeAudioLauncherID, l.ID)
	assert.Equal(t, "Audio", l.SystemID)
	assert.Contains(t, l.Extensions, ".wav")
	assert.Contains(t, l.Extensions, ".mp3")
	assert.Contains(t, l.Extensions, ".ogg")
	assert.Contains(t, l.Extensions, ".flac")

	for _, key := range []string{
		ControlTogglePause,
		ControlPause,
		ControlResume,
		ControlStop,
		ControlFastForward,
		ControlRewind,
	} {
		ctrl, ok := l.Controls[key]
		assert.True(t, ok, "missing control: %s", key)
		assert.NotNil(t, ctrl.Func, "nil Func for control: %s", key)
	}
}

// A track of a multi-track file is not on disk, so the launcher must vouch
// for it to the launch lookup, and only for tracks the file has.
func TestNativeAudioLauncher_VouchesForTrackPaths(t *testing.T) {
	t.Parallel()
	nsf := make([]byte, 0x80+1)
	copy(nsf, "NESM\x1a")
	nsf[5], nsf[6], nsf[7] = 1, 3, 1
	nsf[0x09], nsf[0x0B], nsf[0x0D] = 0x80, 0x80, 0x80
	file := filepath.Join(t.TempDir(), "game.nsf")
	require.NoError(t, os.WriteFile(file, nsf, 0o600))

	l := NativeAudioLauncher(&fakePlayback{}, nil, nil, nil)
	require.NotNil(t, l.VirtualPathExists)
	assert.True(t, l.VirtualPathExists(nil, filepath.Join(file, "1")))
	assert.True(t, l.VirtualPathExists(nil, filepath.Join(file, "3")))
	assert.False(t, l.VirtualPathExists(nil, filepath.Join(file, "4")))
	assert.False(t, l.VirtualPathExists(nil, filepath.Join(file, "0")))
	assert.False(t, l.VirtualPathExists(nil, filepath.Join(filepath.Dir(file), "missing.nsf", "1")))
}

// TestNativeAudioLauncher_StopControlRunsThroughHook checks the factory wires the
// stop hook to stop and nothing else. Native audio has no OS process, so without it
// an explicit stop leaves the daemon reporting the track as still playing.
func TestNativeAudioLauncher_StopControlRunsThroughHook(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	hookCalls := 0
	l := NativeAudioLauncher(fp, nil, func(_ context.Context, stop func() error) error {
		hookCalls++
		return stop()
	}, nil)

	err := l.Controls[ControlPause].Func(context.Background(), nil, ControlParams{})
	require.NoError(t, err)
	assert.Equal(t, 0, hookCalls)

	err = l.Controls[ControlStop].Func(context.Background(), nil, ControlParams{})
	require.NoError(t, err)
	assert.Equal(t, 1, hookCalls)
	assert.Equal(t, "stop", fp.lastCall)
}

// TestNativeAudioLauncher_BackgroundStopClearsBackgroundMedia pins the state the
// launcher owns: it publishes background media on launch, so its stop control is
// what clears it, for the API and the ZapScript control paths alike.
func TestNativeAudioLauncher_BackgroundStopClearsBackgroundMedia(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	var current *models.ActiveMedia
	l := NativeAudioLauncher(fp, func(m *models.ActiveMedia) { current = m }, nil, nil)

	_, err := l.Launch(nil, "/music/track.mp3", &LaunchOptions{Slot: mediaslot.Background})
	require.NoError(t, err)
	require.NotNil(t, current)

	err = l.Controls[ControlStop].Func(context.Background(), nil, ControlParams{
		Args: map[string]string{string(gozapscript.KeySlot): mediaslot.Background},
	})
	require.NoError(t, err)
	assert.Nil(t, current)
}

func TestLaunchNativeAudio_PrimaryResumesWherePlaybackGot(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	path := filepath.Join("Music", "book.mp3")
	var asked string
	resumeAt := func(p string) (time.Duration, time.Duration) {
		asked = p
		return 90 * time.Second, time.Hour
	}

	_, err := launchNativeAudio(fp, nil, resumeAt, nil, nil, path, &LaunchOptions{Context: t.Context()})
	require.NoError(t, err)
	assert.Equal(t, t.Context(), fp.lastOpts.Context, "the play ends with the launch that asked for it")
	assert.Equal(t, path, asked)
	assert.Equal(t, 90*time.Second, fp.lastOpts.StartAt)
	assert.Equal(t, time.Hour, fp.lastOpts.StartAtDuration)
}

func TestLaunchNativeAudio_BackgroundNeverResumes(t *testing.T) {
	t.Parallel()
	fp := &fakePlayback{}
	resumeAt := func(string) (time.Duration, time.Duration) {
		t.Fatal("background tracks are never resumed")
		return 0, 0
	}

	_, err := launchNativeAudio(fp, nil, resumeAt, nil, nil, filepath.Join("Music", "track.mp3"),
		&LaunchOptions{Slot: mediaslot.Background})
	require.NoError(t, err)
	assert.Zero(t, fp.lastOpts.StartAt)
}

// A stream is named by the last part of its path, or by its host when the
// path names nothing.
func TestAudioDisplayName_Streams(t *testing.T) {
	t.Parallel()
	soma := filetitle.Parse("groovesalad-128-mp3", false, slugs.MediaTypeGame)
	tests := map[string]string{
		"https://ice1.somafm.com/groovesalad-128-mp3":               soma,
		"https://stream.radiofrance.fr/fip/fip.m3u8?id=radiofrance": "fip",
		"http://uk1.internet-radio.com:8004/":                       "uk1.internet-radio.com",
		"http://uk1.internet-radio.com:8004":                        "uk1.internet-radio.com",
	}
	for location, want := range tests {
		assert.Equal(t, want, audioDisplayName(location), location)
	}
}

func TestNativeAudioLauncher_CDAudioScheme(t *testing.T) {
	t.Parallel()
	l := NativeAudioLauncher(nil, nil, nil, nil)
	assert.Equal(t, []string{"cdaudio"}, l.Schemes)
	assert.True(t, l.Test(nil, "cdaudio://sr0"))
	assert.True(t, l.Test(nil, "cdaudio://sr12/9"))
	assert.False(t, l.Test(nil, "cdaudio://sr0/0"))
	assert.False(t, l.Test(nil, "cdaudio://sr1234"))
	assert.False(t, l.Test(nil, "cdaudio://hda"))
	assert.True(t, l.VirtualPathExists(nil, "cdaudio://sr1"))
}

func TestNativeAudioTrackExists_CueTracks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cue := "FILE \"a.bin\" BINARY\n  TRACK 01 MODE1/2352\n    INDEX 01 00:00:00\n" +
		"  TRACK 02 AUDIO\n    INDEX 01 00:00:10\n"
	cuePath := filepath.Join(dir, "a.cue")
	require.NoError(t, os.WriteFile(cuePath, []byte(cue), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.bin"), make([]byte, 20*2352), 0o600))

	assert.True(t, nativeAudioTrackExists(cuePath+"/2"))
	// The data track keeps its number but is not playable.
	assert.False(t, nativeAudioTrackExists(cuePath+"/1"))
	assert.False(t, nativeAudioTrackExists(cuePath+"/3"))
	assert.False(t, nativeAudioTrackExists(filepath.Join(dir, "missing.cue")+"/2"))
}

func TestNativeAudioOwnsName(t *testing.T) {
	t.Parallel()
	assert.True(t, NativeAudioOwnsName("cdaudio://sr0"))
	assert.True(t, NativeAudioOwnsName("roms/Audio/game.nsf/3"))
	assert.True(t, NativeAudioOwnsName("roms/Audio/album.cue/3"))
	assert.False(t, NativeAudioOwnsName("roms/Audio/song.mp3"))
	assert.False(t, NativeAudioOwnsName("roms/Audio/album.cue"))
}

func TestAudioDisplayName_CDAudio(t *testing.T) {
	t.Parallel()
	// No disc has been opened in sr99, so it has no album title.
	assert.Equal(t, "Audio CD", audioDisplayName("cdaudio://sr99"))
	assert.Equal(t, "Audio CD - 4", audioDisplayName("cdaudio://sr99/4"))
	assert.Equal(t, "cdaudio://bad", audioDisplayName("cdaudio://bad"))
	assert.Equal(t, "Album - 2", audioDisplayName("roms/Audio/Album.cue/2"))
}

// A source root file is not on disk to look into, so its tracks are vouched
// for by the shape of their path.
func TestNativeAudioTrackExists_SourceRoot(t *testing.T) {
	t.Parallel()

	assert.True(t, nativeAudioTrackExists("source://root/Music/game.nsf/3"))
	assert.True(t, nativeAudioTrackExists("source://root/Music/My%20Disc.cue/12"))
	for _, path := range []string{
		"source://root/Music/game.nsf",
		"source://root/Music/game.nsf/0",
		"source://root/Music/game.mp3/3",
		"source://root",
	} {
		assert.False(t, nativeAudioTrackExists(path), path)
	}
}
