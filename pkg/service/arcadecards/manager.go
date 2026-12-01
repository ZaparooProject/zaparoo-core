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

// Package arcadecards runs the arcade card sessions of launched games.
//
// A launch from a Zaparoo card holding an arcade card starts a session: the
// card's bytes go into the files the emulator reads, the player's own card
// files are moved aside, and the files are watched while the game runs. Each
// change the game makes is kept on the device and written back to the
// Zaparoo card, straight away when the card is on the reader and otherwise
// on its next tap. When the game ends the files are put back as they were.
//
// The device copy of a card lives in the cards directory, named by the hash
// of its data, and the store maps each card to its newest copy. A card whose
// stored revision is behind the device's has a save waiting for it.
package arcadecards

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const (
	// pollInterval is how often the card files of a session are checked.
	pollInterval = time.Second
	// settleTime is how long a changed card file must stay the same before
	// it is saved, so a game writing its card in pieces is saved once.
	settleTime = 2 * time.Second
	// writeTimeout bounds writing a save to a Zaparoo card on the reader.
	writeTimeout = 15 * time.Second
	// fetchTimeout bounds fetching a device copy from Online.
	fetchTimeout = 30 * time.Second
	ledgerName   = "session.json"
	asideSuffix  = ".zaparoo-aside"
)

var (
	// ErrUnsupported refuses an arcade card for a game without card
	// support on this device.
	ErrUnsupported = errors.New("this game has no arcade card support here")
	// ErrNoSession refuses a player card when no card game is running.
	ErrNoSession = errors.New("no arcade card game is running")
	// ErrNotWritable refuses an arcade card on a Zaparoo card Core cannot
	// write back to, since the game's saves would be lost.
	ErrNotWritable = errors.New("the card cannot be written, so its arcade card cannot be saved")
	// ErrMissingCopy reports a card kept on another device whose copy could
	// not be found here or fetched.
	ErrMissingCopy = errors.New("the arcade card's data is not on this device")
)

// Record is the store's entry for one card: its newest device copy.
type Record struct {
	UpdatedAt time.Time
	Key       string
	Family    string
	Hash      string
	Size      int64
	Revision  uint64
}

// Store keeps the newest device copy of each card.
type Store interface {
	GetArcadeCard(key string) (Record, bool, error)
	SetArcadeCard(rec *Record) error
	ArcadeCardHashInUse(hash string) (bool, error)
}

// Owner is the Zaparoo card a session's card came from.
type Owner struct {
	UID      string
	ReaderID string
	// Text is the card's text as last read or written.
	Text string
}

// Deps are what a Manager needs from the service.
type Deps struct {
	Fs     afero.Fs
	Clock  clockwork.Clock
	Store  Store
	Config *config.Instance
	// Locate returns where the emulator of a launch keeps its card. Nil
	// means no launcher on this platform has card support.
	Locate func(cfg *config.Instance, launcher *platforms.Launcher, path string) (
		platforms.ArcadeCardTarget, bool, error)
	// Write writes text to the card uid on the reader, and returns the text
	// now on the card. A card that is not on the reader fails.
	Write func(ctx context.Context, readerID, uid, text string) (string, error)
	// Present reports whether the card is on its reader now.
	Present func(readerID, uid string) bool
	// Fetch downloads a device copy kept by another device. Nil when the
	// device cannot reach one.
	Fetch func(ctx context.Context, hash string, size int64, destination string) error
	// Notify sends a cards.arcade notification.
	Notify func(*models.ArcadeCardParams)
	// Saved plays the sound of a save written to its card.
	Saved func()
	// Supersede stops a run of the card still going from writing the
	// memory it read, which a save has replaced.
	Supersede func(uid string)
	// DataDir is Core's data directory.
	DataDir string
}

// Manager owns the arcade card session of the running game.
type Manager struct {
	ctx     context.Context
	cancel  context.CancelFunc
	session *session
	// ending is the session of media that ended, still saving and putting
	// its files back.
	ending  *session
	d       Deps
	wg      sync.WaitGroup
	nextID  uint64
	mu      syncutil.Mutex
	writeMu syncutil.Mutex
	saveMu  syncutil.Mutex
}

// New returns a Manager. Start must run before it is used.
func New(d *Deps) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{d: *d, ctx: ctx, cancel: cancel}
}

func (m *Manager) dir() string {
	return filepath.Join(m.d.DataDir, config.ArcadeCardsDir)
}

func (m *Manager) copyPath(hash string) string {
	return filepath.Join(m.dir(), hash+".bin")
}

func recordKey(uid, family string) string {
	return uid + "/" + family
}

// Start puts back the card files of a session a crash or power cut left
// behind, keeping any save the game made first.
func (m *Manager) Start() error {
	return m.reconcile()
}

// Stop ends the running session, saving what the game wrote, and stops the
// watcher.
func (m *Manager) Stop() {
	m.mu.Lock()
	s := m.session
	m.session = nil
	m.mu.Unlock()
	// Cancelled first so the final save neither waits for the files to
	// settle nor holds shutdown on a card write; it waits for the next tap.
	m.cancel()
	if s != nil {
		m.finish(s, true)
	}
	m.wg.Wait()
}

func (m *Manager) notify(state string, family *arcadecard.Family, readerID string, err error) {
	if m.d.Notify == nil {
		return
	}
	p := &models.ArcadeCardParams{State: state, ReaderID: readerID}
	if family != nil {
		p.Game = family.Name
	}
	if err != nil {
		p.Message = publicMessage(err)
	}
	m.d.Notify(p)
}

// publicMessage returns why err failed without paths or card data.
func publicMessage(err error) string {
	for _, known := range []error{
		ErrUnsupported, ErrNoSession, ErrNotWritable, ErrMissingCopy,
		arcadecard.ErrWrongGame, arcadecard.ErrChecksum, arcadecard.ErrVersion,
		arcadecard.ErrInvalid, arcadecard.ErrNoCard,
	} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "the arcade card could not be saved"
}

func logErr(err error, msg string) {
	log.Warn().Err(err).Msg(msg)
}
