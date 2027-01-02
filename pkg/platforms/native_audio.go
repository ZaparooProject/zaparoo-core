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
	"fmt"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/go-slugs"
	"github.com/ZaparooProject/go-slugs/filetitle"
	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio/cdda"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio/gme"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
)

const NativeAudioLauncherID = "native-audio"

// ExclusiveAudioHost is implemented by a platform whose sound output only one
// program can hold at a time. A sound Core plays as a game starts would leave
// that game silent.
type ExclusiveAudioHost interface {
	ExclusiveAudio() bool
}

// HasExclusiveAudio reports whether Core and games compete for pl's sound
// output.
func HasExclusiveAudio(pl Platform) bool {
	host, ok := pl.(ExclusiveAudioHost)
	return ok && host.ExclusiveAudio()
}

// NativeAudioLauncher returns the launcher that plays audio files in-process via the
// shared malgo output device. Playback and the media state hooks are injected so the
// launcher carries no package-level globals. stopPrimaryMedia wraps an explicit stop
// of the primary slot: native audio has no OS process, so no platform tracker notices
// the stop and the drain callback only fires for tracks that end on their own, which
// leaves the service to run the stop it is handed and clear the active media around it.
// resumeAt, when not nil, returns how far into a primary track playback got last time
// and how long the track was then.
func NativeAudioLauncher(
	playback audio.PlaybackManager,
	setBackgroundMedia func(*models.ActiveMedia),
	stopPrimaryMedia func(ctx context.Context, stop func() error) error,
	resumeAt func(path string) (position, length time.Duration),
) Launcher {
	controls := map[string]Control{
		ControlTogglePause: {Func: nativeAudioControl(playback, nil, nil, ControlTogglePause)},
		ControlPause:       {Func: nativeAudioControl(playback, nil, nil, ControlPause)},
		ControlResume:      {Func: nativeAudioControl(playback, nil, nil, ControlResume)},
		ControlStop:        {Func: nativeAudioControl(playback, setBackgroundMedia, stopPrimaryMedia, ControlStop)},
		ControlFastForward: {Func: nativeAudioControl(playback, nil, nil, ControlFastForward)},
		ControlRewind:      {Func: nativeAudioControl(playback, nil, nil, ControlRewind)},
		ControlNext:        {Func: nativeAudioControl(playback, nil, nil, ControlNext)},
		ControlPrevious:    {Func: nativeAudioControl(playback, nil, nil, ControlPrevious)},
	}
	// Background media is published by the launch itself rather than by the
	// launch pipeline, so it carries the control names from here.
	controlNames := ControlNames(&Launcher{Controls: controls})
	return Launcher{
		ID:       NativeAudioLauncherID,
		Name:     "Zaparoo audio player",
		SystemID: "Audio",
		Folders:  []string{"Audio", "Music"},
		// Playlist files are listed with audio so they can be browsed and
		// picked; launching one runs it as a playlist instead.
		Extensions: slices.Concat(audio.SupportedExtensions, audio.PlaylistExtensions),
		// An audio CD in a drive is cdaudio://srN, or cdaudio://srN/<n> for
		// one track.
		Schemes: []string{readers.CDAudioScheme},
		// A single track of a multi-track chiptune file or cue sheet is
		// <file>/<n>.
		Test: func(_ *config.Instance, path string) bool {
			return nativeAudioTrackExists(path)
		},
		// The track path is not on disk, so the launch lookup asks here.
		VirtualPathExists: func(_ *config.Instance, path string) bool {
			return nativeAudioTrackExists(path)
		},
		Launch: func(cfg *config.Instance, path string, opts *LaunchOptions) (*os.Process, error) {
			return launchNativeAudio(playback, setBackgroundMedia, resumeAt, controlNames, cfg, path, opts)
		},
		Controls: controls,
	}
}

// MusicVolumeGain converts a configured music volume level (0-200) to the
// playback gain native audio plays at. 0 is silent.
func MusicVolumeGain(cfg *config.Instance) float64 {
	if cfg == nil {
		return 1.0
	}
	return float64(cfg.AudioMusicVolume()) / 100.0
}

func launchNativeAudio(
	playback audio.PlaybackManager,
	setBackgroundMedia func(*models.ActiveMedia),
	resumeAt func(path string) (position, length time.Duration),
	controlNames []string,
	cfg *config.Instance,
	path string,
	opts *LaunchOptions,
) (*os.Process, error) {
	if playback == nil {
		return nil, errors.New("native audio playback is not initialized")
	}

	slot := mediaslot.Primary
	if opts != nil {
		var err error
		slot, err = mediaslot.Normalize(opts.Slot)
		if err != nil {
			return nil, fmt.Errorf("normalize native audio slot: %w", err)
		}
	}

	playOpts := audio.PlaybackOptions{Volume: MusicVolumeGain(cfg)}
	if opts != nil {
		playOpts.Stream = opts.AudioStream
		playOpts.Context = opts.Context
	}

	if slot == mediaslot.Primary && resumeAt != nil {
		playOpts.StartAt, playOpts.StartAtDuration = resumeAt(path)
	}
	if err := playback.Play(slot, path, playOpts); err != nil {
		return nil, fmt.Errorf("play native audio: %w", err)
	}

	if slot == mediaslot.Background && setBackgroundMedia != nil {
		name := audioDisplayName(path)
		if opts != nil && opts.AudioStream.Name() != "" {
			name = opts.AudioStream.Name()
		}
		media := models.NewActiveMedia("Audio", "Audio", path, name, NativeAudioLauncherID)
		media.LauncherControls = slices.Clone(controlNames)
		setBackgroundMedia(media)
	}

	return nil, nil //nolint:nilnil // native audio has no OS process to return
}

func nativeAudioControl(
	playback audio.PlaybackManager,
	setBackgroundMedia func(*models.ActiveMedia),
	stopPrimaryMedia func(ctx context.Context, stop func() error) error,
	action string,
) ControlFunc {
	return func(ctx context.Context, _ *config.Instance, params ControlParams) error {
		if playback == nil {
			return errors.New("native audio playback is not initialized")
		}
		rawSlot := params.Args[string(gozapscript.KeySlot)]
		if rawSlot == "" {
			rawSlot = mediaslot.Primary
		}
		slot, err := mediaslot.Normalize(rawSlot)
		if err != nil {
			return fmt.Errorf("normalize slot: %w", err)
		}

		switch action {
		case ControlTogglePause:
			return playback.TogglePause(slot)
		case ControlPause:
			return playback.Pause(slot)
		case ControlResume:
			return playback.Resume(slot)
		case ControlStop:
			stop := func() error {
				if stopErr := playback.Stop(slot); stopErr != nil {
					return fmt.Errorf("stop native audio: %w", stopErr)
				}
				return nil
			}
			if slot == mediaslot.Background {
				if err := stop(); err != nil {
					return err
				}
				// Launching set the background media, so stopping clears it. The
				// background playlist is service state and stays with the caller.
				if setBackgroundMedia != nil {
					setBackgroundMedia(nil)
				}
				return nil
			}
			if stopPrimaryMedia == nil {
				return stop()
			}
			return stopPrimaryMedia(ctx, stop)
		case ControlFastForward:
			return playback.Seek(slot, controlSeekDuration(params.Args, 10*time.Second))
		case ControlRewind:
			return playback.Seek(slot, -controlSeekDuration(params.Args, 10*time.Second))
		case ControlNext:
			return playback.SkipTrack(slot, 1)
		case ControlPrevious:
			return playback.SkipTrack(slot, -1)
		default:
			return fmt.Errorf("unsupported native audio control: %s", action)
		}
	}
}

func controlSeekDuration(args map[string]string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(args["seconds"])
	if raw == "" {
		return fallback
	}
	seconds, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	return time.Duration(seconds * float64(time.Second))
}

// nativeAudioTrackExists reports whether path names a track of a multi-track
// chiptune file or cue sheet that exists, or an audio CD drive. A drive is
// not opened here: whether it holds a disc is found out on launch. So is
// whether a track in a source root exists, since the file has to be copied out
// of the root to be read.
func nativeAudioTrackExists(path string) bool {
	if cdda.IsCDAudioPath(path) {
		_, _, err := cdda.ParseCDAudioPath(path)
		return err == nil
	}
	if IsSourcePath(path) {
		_, segments, err := SourceLocation(path)
		if err != nil {
			return false
		}
		_, _, ok := audio.SplitTrackPath(strings.Join(segments, "/"))
		return ok
	}
	file, track, ok := audio.SplitTrackPath(path)
	if !ok {
		return false
	}
	info, err := os.Stat(file)
	if err != nil || info.IsDir() {
		return false
	}
	if strings.EqualFold(filepath.Ext(file), ".cue") {
		album, _, cueErr := cdda.ReadCue(nil, file)
		if cueErr != nil {
			return false
		}
		for i := range album.Tracks {
			if album.Tracks[i].Number == track+1 {
				return true
			}
		}
		return false
	}
	count, err := gme.TrackCount(file)
	return err == nil && track < count
}

// NativeAudioOwnsName reports whether native audio names the media at path
// itself, rather than from the path's file or URL: a track of a multi-track
// file, or an audio CD.
func NativeAudioOwnsName(path string) bool {
	if cdda.IsCDAudioPath(path) {
		return true
	}
	_, _, ok := audio.SplitTrackPath(path)
	return ok
}

func audioDisplayName(location string) string {
	if audio.IsStreamURL(location) {
		u, err := url.Parse(location)
		if err != nil || u.Host == "" {
			return location
		}
		// A stream is named by the last part of its path, as a file is,
		// or by its host when the path names nothing.
		base := pathpkg.Base(u.Path)
		if base == "/" || base == "." {
			return u.Hostname()
		}
		return filetitle.Parse(strings.TrimSuffix(base, pathpkg.Ext(base)), false, slugs.MediaTypeGame)
	}
	if cdda.IsCDAudioPath(location) {
		drive, track, err := cdda.ParseCDAudioPath(location)
		if err != nil {
			return location
		}
		if track > 0 {
			return fmt.Sprintf("%s - %d", cdda.AlbumName(drive), track)
		}
		return cdda.AlbumName(drive)
	}
	if file, track, ok := audio.SplitTrackPath(location); ok {
		return fmt.Sprintf("%s - %d", audioDisplayName(file), track+1)
	}
	base := filepath.Base(location)
	return filetitle.Parse(strings.TrimSuffix(base, filepath.Ext(base)), false, slugs.MediaTypeGame)
}
