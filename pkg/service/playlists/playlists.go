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

package playlists

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
)

type PlaylistItem struct {
	ZapScript string
	Name      string
}

type Playlist struct {
	Repeat           *string `json:"-"`
	HoldToken        *tokens.Token
	AllowedCommands  tokens.CommandPolicy
	ID               string
	DeckID           string
	ProfileID        string
	Name             string
	Slot             string
	Readers          []string `json:"-"`
	Items            []PlaylistItem
	Original         []PlaylistItem
	Index            int
	Advance          time.Duration
	Idle             time.Duration
	Countdown        time.Duration
	EngineFromIndex  int    `json:"-"`
	Intent           Intent `json:"-"`
	SkipRun          int    `json:"-"`
	StopSeq          uint64 `json:"-"`
	Move             uint64 `json:"-"`
	Playing          bool
	ModeChange       bool `json:"-"`
	PausedByFailure  bool `json:"-"`
	Clear            bool
	Loop             bool
	LoopOne          bool
	ForceRelaunch    bool
	FromPlaylistItem bool `json:"-"`
	EngineStarted    bool `json:"-"`
	Reconfigure      bool `json:"-"`
	EngineFromArmed  bool `json:"-"`
	Armed            bool
	ShuffleSet       bool `json:"-"`
	Shuffle          bool `json:"-"`
	Refresh          bool
	Unsafe           bool
	CountdownSet     bool
	Shuffled         bool
	Ephemeral        bool
	StopStamped      bool `json:"-"`
	Completed        bool `json:"-"`
}

// DefaultCountdown is how long an automatic switch is announced when a
// playlist does not say.
const DefaultCountdown = 10 * time.Second

// EffectiveCountdown returns the notice length for an automatic switch.
func (p *Playlist) EffectiveCountdown() time.Duration {
	if p.CountdownSet {
		return p.Countdown
	}
	return DefaultCountdown
}

func NewPlaylist(id, name string, item []PlaylistItem) *Playlist {
	return &Playlist{
		ID:      id,
		Name:    name,
		Slot:    mediaslot.Primary,
		Items:   item,
		Index:   0,
		Playing: false,
	}
}

// transition copies a playlist for a move to a new position or playback
// state. Every field carries across, so one added later — Unsafe above, which
// decides whether items run with input and program rights — cannot be dropped
// by a copy that forgot to list it. Clear, ForceRelaunch, Refresh and
// FromPlaylistItem are the exception: they describe the single update that
// delivered them to the queue handler, not the playlist, so they never
// outlive it, and neither do EngineStarted, Reconfigure, ModeChange and
// Completed.
func transition(p *Playlist) *Playlist {
	out := *p
	out.ModeChange = false
	out.ShuffleSet = false
	out.Shuffle = false
	out.Repeat = nil
	out.Clear = false
	out.ForceRelaunch = false
	out.Refresh = false
	out.FromPlaylistItem = false
	out.EngineStarted = false
	out.EngineFromIndex = 0
	out.EngineFromArmed = false
	out.StopSeq = 0
	out.StopStamped = false
	out.Reconfigure = false
	out.Completed = false
	return &out
}

// moveTo is transition for a move to another item. A playlist that stopped
// only because an item failed to launch plays again from the new item; one
// that was paused on purpose stays paused and only its cursor moves.
func moveTo(p *Playlist, idx int) *Playlist {
	out := transition(p)
	out.Index = idx
	out.SkipRun = 0
	if out.PausedByFailure {
		out.Playing = true
		out.PausedByFailure = false
	}
	return out
}

func Next(p Playlist) *Playlist { //nolint:gocritic // value copy preserves immutable-style playlist updates
	idx := p.Index + 1
	if idx >= len(p.Items) {
		idx = 0
	}
	return moveTo(&p, idx)
}

// Intent is a request to play or pause whatever playlist is open in a slot,
// resolved by the queue worker against the playlist as it is at that moment.
type Intent int

const (
	// IntentNone marks an ordinary update that carries a whole playlist.
	IntentNone Intent = iota
	IntentPlay
	IntentPause
)

// IntentUpdate returns an update that only plays or pauses the playlist open
// in slot. It carries no playlist of its own, so it cannot overwrite a move,
// shuffle or repeat change that lands before the worker reaches it.
func IntentUpdate(slot string, playing bool) *Playlist {
	intent := IntentPause
	if playing {
		intent = IntentPlay
	}
	return &Playlist{Slot: slot, Intent: intent}
}

// ApplyIntent resolves an intent-only update against the open playlist, or
// returns nil when none is open.
func ApplyIntent(open, update *Playlist) *Playlist {
	if open == nil || update == nil || update.Intent == IntentNone {
		return nil
	}
	if update.Intent == IntentPlay {
		return Play(*open)
	}
	return Pause(*open)
}

// SkipFailed returns the move past p's current item after its launch failed,
// or false when there is nowhere to go: the end of a playlist that does not
// loop, or every item having failed in a row. It keeps count, which any other
// move starts over.
func SkipFailed(p Playlist) (*Playlist, bool) { //nolint:gocritic // value copy, as Next
	if p.SkipRun+1 >= len(p.Items) || (p.Index+1 >= len(p.Items) && !p.Loop) {
		return nil, false
	}
	out := Next(p)
	out.SkipRun = p.SkipRun + 1
	return out, true
}

func Previous(p Playlist) *Playlist { //nolint:gocritic // value copy preserves immutable-style playlist updates
	idx := p.Index - 1
	if idx < 0 {
		idx = len(p.Items) - 1
	}
	return moveTo(&p, idx)
}

func Goto(p Playlist, idx int) *Playlist { //nolint:gocritic // value copy preserves immutable-style playlist updates
	// Handle empty playlist case
	switch {
	case len(p.Items) == 0:
		idx = 0
	case idx >= len(p.Items):
		idx = len(p.Items) - 1
	case idx < 0:
		idx = 0
	}
	return moveTo(&p, idx)
}

func Play(p Playlist) *Playlist { //nolint:gocritic // value copy preserves immutable-style playlist updates
	out := transition(&p)
	out.Playing = true
	out.Armed = false
	out.PausedByFailure = false
	return out
}

// Rearm returns p loaded and waiting for the device to go idle: not playing,
// position kept. The hold token is dropped because whatever held the playlist
// open is gone.
func Rearm(p Playlist) *Playlist { //nolint:gocritic // value copy preserves immutable-style playlist updates
	out := transition(&p)
	out.Playing = false
	out.Armed = true
	out.PausedByFailure = false
	out.HoldToken = nil
	return out
}

// StopRotating returns the reconfiguration that turns off p's advance and idle
// rotation and keeps everything else, including what is playing.
func StopRotating(p Playlist) *Playlist { //nolint:gocritic // value copy preserves immutable-style playlist updates
	out := transition(&p)
	out.Advance = 0
	out.Idle = 0
	out.Armed = false
	out.Reconfigure = true
	return out
}

func Pause(p Playlist) *Playlist { //nolint:gocritic // value copy preserves immutable-style playlist updates
	out := transition(&p)
	out.Playing = false
	out.Armed = false
	out.PausedByFailure = false
	return out
}

// Repeat modes of a playlist, as the API names them.
const (
	RepeatNone = "none"
	RepeatAll  = "all"
	RepeatOne  = "one"
)

// ErrInvalidRepeat is returned for a repeat mode that is not one of the
// Repeat constants.
var ErrInvalidRepeat = errors.New("invalid repeat mode")

// NormalizeRepeat returns the repeat mode named by mode, accepting "off" as
// RepeatNone.
func NormalizeRepeat(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case RepeatNone, "off":
		return RepeatNone, nil
	case RepeatAll:
		return RepeatAll, nil
	case RepeatOne:
		return RepeatOne, nil
	}
	return "", fmt.Errorf("%w: %q", ErrInvalidRepeat, mode)
}

// RepeatMode returns the playlist's repeat mode.
func (p *Playlist) RepeatMode() string {
	switch {
	case p.LoopOne:
		return RepeatOne
	case p.Loop:
		return RepeatAll
	}
	return RepeatNone
}

// SetRepeat returns p switched to repeat mode, keeping its position and
// playback.
func SetRepeat(p *Playlist, mode string) (*Playlist, error) {
	normalized, err := NormalizeRepeat(mode)
	if err != nil {
		return nil, err
	}
	out := transition(p)
	out.Loop = normalized == RepeatAll
	out.LoopOne = normalized == RepeatOne
	return out, nil
}

// shuffleFunc puts items in a random order in place. Tests replace it.
//
//nolint:gochecknoglobals // swapped only by tests for deterministic orders
var shuffleFunc = func(items []PlaylistItem) {
	//nolint:gosec // Playlist order is not security sensitive.
	rand.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })
}

// ShuffleItems puts the items of a playlist that was just loaded in a random
// order and marks it shuffled, keeping the order they loaded in so shuffle
// can be turned off again.
func ShuffleItems(p *Playlist) {
	p.Original = slices.Clone(p.Items)
	items := slices.Clone(p.Items)
	shuffleFunc(items)
	p.Items = items
	p.Shuffled = true
}

// SetShuffle returns p with shuffle turned on or off, keeping the current
// item current and the playback as it is. Turning it on moves the current
// item to the front and shuffles the rest behind it; turning it off puts the
// items back in the order they loaded in. A playlist already in the asked
// state is returned unchanged.
func SetShuffle(p *Playlist, on bool) *Playlist {
	out := transition(p)
	if on == p.Shuffled {
		return out
	}
	if on {
		out.Original = slices.Clone(p.Items)
		if len(p.Items) == 0 {
			out.Items = nil
			out.Index = 0
			out.Shuffled = true
			return out
		}
		cur := min(max(p.Index, 0), len(p.Items)-1)
		items := make([]PlaylistItem, 0, len(p.Items))
		items = append(items, p.Items[cur])
		items = append(items, p.Items[:cur]...)
		items = append(items, p.Items[cur+1:]...)
		shuffleFunc(items[1:])
		out.Items = items
		out.Index = 0
		out.Shuffled = true
		return out
	}

	out.Shuffled = false
	if len(p.Original) != len(p.Items) {
		// Nothing to restore: the order stays as it is.
		out.Original = nil
		return out
	}
	current := p.Current()
	out.Items = slices.Clone(p.Original)
	out.Original = nil
	// Items that are identical in every field cannot be told apart, so the
	// first of them is the current one.
	idx := slices.Index(out.Items, current)
	if idx < 0 {
		idx = LocateItem(out.Items, current.ZapScript, -1)
	}
	out.Index = max(idx, 0)
	return out
}

// Current returns the item at the playlist's index, clamped into range. It
// only reads: the stored playlist is shared between goroutines, so a read
// that repaired an out-of-range index in place would be a data race.
func (p *Playlist) Current() PlaylistItem {
	if len(p.Items) == 0 {
		return PlaylistItem{}
	}
	return p.Items[min(max(p.Index, 0), len(p.Items)-1)]
}

// APIState returns the playlist as the API reports it.
func (p *Playlist) APIState() models.PlaylistState {
	items := make([]models.PlaylistItemInfo, 0, len(p.Items))
	for _, item := range p.Items {
		items = append(items, models.PlaylistItemInfo{
			Name:      item.Name,
			ZapScript: item.ZapScript,
		})
	}

	state := models.PlaylistState{
		ID:      p.ID,
		Name:    p.Name,
		Slot:    p.Slot,
		Items:   items,
		Index:   p.Index,
		Total:   len(p.Items),
		Playing: p.Playing,
		Repeat:  p.RepeatMode(),
		Unsafe:  p.Unsafe,
		Shuffle: p.Shuffled,
		Armed:   p.Armed,
	}
	if p.Advance > 0 {
		ms := p.Advance.Milliseconds()
		state.AdvanceMs = &ms
	}
	if p.Idle > 0 {
		ms := p.Idle.Milliseconds()
		state.IdleMs = &ms
	}
	if p.CountdownSet {
		ms := p.Countdown.Milliseconds()
		state.CountdownMs = &ms
	}
	return state
}

type PlaylistController struct {
	Active     *Playlist
	Background *Playlist
	Current    *Playlist
	HoldToken  *tokens.Token
	Queue      chan<- *Playlist
	// LaunchResolved, when set, is told once the launcher of a launch is
	// known whether that launcher publishes the media itself later, outside
	// the launch call. Only the playlist worker sets it.
	LaunchResolved func(publishesLater bool)
}
