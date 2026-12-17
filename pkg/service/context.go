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

package service

import (
	"sync"
	"sync/atomic"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/arcadecards"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/autoadvance"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlistmemory"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/profiles"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
)

// softwareTokenUpdate publishes a launch owner, or clears it. A nil token
// from a timed exit is scoped to both captured generations. A release clears
// the owner because media no hold token owns replaced the primary media.
//
// Owner publications and releases carry launchSeq, the order their launch
// began in. Playlist and token runs launch on separate goroutines, so their
// updates can arrive out of order; one from an older launch than the last
// applied is dropped. A zero launchSeq is unordered.
//
// An update with replaces set changes the text of that owner, and is dropped
// once anything else owns the media.
type softwareTokenUpdate struct {
	token           *tokens.Token
	replaces        *tokens.Token
	ownerGeneration uint64
	exitGeneration  uint64
	launchSeq       uint64
	release         bool
}

// ServiceContext holds the shared dependencies threaded through all
// service-layer functions. Created once in Start() and passed by pointer.
type ServiceContext struct {
	PlaybackManager audio.PlaybackManager
	Platform        platforms.Platform
	// LauncherCache resolves the launcher behind active media. It is the only
	// complete source: it holds launchers the platform cannot build itself, such
	// as native audio and the launchables media launchers behind virtual systems
	// and decks, so never resolve a launcher ID from Platform.Launchers instead.
	LauncherCache       platforms.LauncherResolver
	LaunchGuardCancel   chan struct{}
	BackgroundWG        *sync.WaitGroup
	Profiles            *profiles.Service
	LimitsManager       *playtime.LimitsManager
	State               *state.State
	UI                  *uievents.Service
	LaunchSoftwareQueue chan softwareTokenUpdate
	PlaylistQueue       chan *playlists.Playlist
	ConfirmQueue        chan chan error
	Config              *config.Instance
	ResolvedLaunchGuard chan *resolvedLaunchConfirmation
	DB                  *database.Database
	AutoAdvance         *autoadvance.Engine
	// PlaylistMemory remembers where playlists were left and which were
	// open. Nil remembers nothing.
	PlaylistMemory *playlistmemory.Memory
	// Positions keeps the position of long native audio tracks. Nil keeps
	// nothing.
	Positions *playlistmemory.PositionTracker
	// musicAutoplay starts the restored background playlist on the first
	// start of a boot. Nil when it is off.
	musicAutoplay atomic.Pointer[musicAutoplay]
	// launchIndicator is nil when the platform has none.
	launchIndicator *launchIndicator
	// ArcadeCards runs the arcade card sessions of launched games. Nil
	// when the device keeps no arcade cards.
	ArcadeCards *arcadecards.Manager
	// cards tracks the newest run of each scanned card that can write it.
	cards cardRuns
	// scans is the generation of the scripts queued tokens started, so a
	// newer scan can cut short the delays an earlier one left pending.
	scans scanGeneration
	// runs are the scripts queued tokens are running, so lifting a card in
	// hold mode can stop a download its run started.
	runs tokenRuns
	// launchSeq numbers media launches in the order they took the launch
	// gate. See softwareTokenUpdate.
	launchSeq atomic.Uint64
}
