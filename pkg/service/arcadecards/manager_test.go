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

package arcadecards

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/jonboulle/clockwork"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testDataDir = "/data"
	testUID     = "04aa11"
	testReader  = "reader-1"
	cardPath    = "/emu/initd.zip.card"
	waitLimit   = 5 * time.Second
)

type fakeStore struct {
	records map[string]Record
	setErr  error
	mu      syncutil.Mutex
}

func newFakeStore() *fakeStore {
	return &fakeStore{records: map[string]Record{}}
}

func (s *fakeStore) GetArcadeCard(key string) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[key]
	return r, ok, nil
}

func (s *fakeStore) SetArcadeCard(rec *Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.setErr != nil {
		return s.setErr
	}
	s.records[rec.Key] = *rec
	return nil
}

func (s *fakeStore) failSets(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setErr = err
}

func (s *fakeStore) ArcadeCardHashInUse(hash string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.records {
		if r.Hash == hash {
			return true, nil
		}
	}
	return false, nil
}

func (s *fakeStore) get(t *testing.T, uid, family string) Record {
	t.Helper()
	r, ok, err := s.GetArcadeCard(recordKey(uid, family))
	require.NoError(t, err)
	require.True(t, ok, "no record for %s/%s", uid, family)
	return r
}

type harness struct {
	fetchErr error
	fs       afero.Fs
	clock    *clockwork.FakeClock
	store    *fakeStore
	m        *Manager
	notes    chan *models.ArcadeCardParams
	writes   chan string
	saves    chan struct{}
	target   platforms.ArcadeCardTarget
	maxText  int
	mu       syncutil.Mutex
	present  bool
	located  bool
}

func newHarness(t *testing.T, family string, files ...platforms.ArcadeCardFile) *harness {
	t.Helper()
	f, ok := arcadecard.FamilyByID(family)
	require.True(t, ok)
	if len(files) == 0 {
		files = []platforms.ArcadeCardFile{{Path: cardPath}}
	}
	h := &harness{
		fs:      afero.NewMemMapFs(),
		clock:   clockwork.NewFakeClock(),
		store:   newFakeStore(),
		notes:   make(chan *models.ArcadeCardParams, 64),
		writes:  make(chan string, 64),
		saves:   make(chan struct{}, 64),
		target:  platforms.ArcadeCardTarget{Family: f, Files: files},
		located: true,
	}
	h.m = h.newManager()
	t.Cleanup(h.m.Stop)
	return h
}

// newManager returns another manager on the harness's disk and store, as
// after a restart.
func (h *harness) newManager() *Manager {
	return New(&Deps{
		Fs:      h.fs,
		Clock:   h.clock,
		Store:   h.store,
		Config:  &config.Instance{},
		DataDir: testDataDir,
		Locate: func(*config.Instance, *platforms.Launcher, string) (platforms.ArcadeCardTarget, bool, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.target, h.located, nil
		},
		Write: func(_ context.Context, _, _, text string) (string, error) {
			h.mu.Lock()
			limit := h.maxText
			h.mu.Unlock()
			if limit > 0 && len(text) > limit {
				return "", fmt.Errorf("%w: %d bytes", ErrTooLarge, len(text))
			}
			h.writes <- text
			return text, nil
		},
		Present: func(readerID, uid string) bool {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.present && readerID == testReader && uid == testUID
		},
		Fetch: func(_ context.Context, hash string, _ int64, destination string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.fetchErr != nil {
				return h.fetchErr
			}
			return fmt.Errorf("no object %s for %s", hash, destination)
		},
		Notify: func(p *models.ArcadeCardParams) { h.notes <- p },
		// The saved notification goes out before Saved is called.
		Saved: func() { h.saves <- struct{}{} },
	})
}

func (h *harness) setPresent(v bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.present = v
}

func (h *harness) waitNote(t *testing.T, want string) *models.ArcadeCardParams {
	t.Helper()
	timeout := time.After(waitLimit)
	for {
		select {
		case p := <-h.notes:
			if p.State == want {
				return p
			}
		case <-timeout:
			t.Fatalf("no %s notification", want)
			return nil
		}
	}
}

func (h *harness) noNote(t *testing.T) {
	t.Helper()
	select {
	case p := <-h.notes:
		t.Fatalf("unexpected notification %+v", p)
	default:
	}
}

func (h *harness) waitWrite(t *testing.T) string {
	t.Helper()
	select {
	case text := <-h.writes:
		return text
	case <-time.After(waitLimit):
		t.Fatal("card not written")
		return ""
	}
}

func (h *harness) read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := afero.ReadFile(h.fs, path)
	require.NoError(t, err)
	return data
}

func (h *harness) put(t *testing.T, path string, data []byte) {
	t.Helper()
	require.NoError(t, h.fs.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, afero.WriteFile(h.fs, path, data, 0o644))
}

func (h *harness) exists(path string) bool {
	_, err := h.fs.Stat(path)
	return err == nil
}

// prepare starts a session and waits for its watcher to be running.
func (h *harness) prepare(t *testing.T, owner Owner, writable bool) func() {
	t.Helper()
	undo, err := h.m.Prepare(context.Background(), &Launch{
		Memory:   memoryOf(t, owner.Text),
		Owner:    owner,
		Path:     "/roms/naomi/initd.zip",
		Writable: writable,
	})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	require.NoError(t, h.clock.BlockUntilContext(ctx, 1))
	return undo
}

// gameWrites changes a card file as the emulator would, then lets the
// change settle so the watcher saves it.
func (h *harness) gameWrites(t *testing.T, path string, data []byte) {
	t.Helper()
	h.putCardFile(t, path, data)
	s := h.session(t)
	h.m.observe(s)
	h.clock.Advance(settleTime)
}

func (h *harness) putCardFile(t *testing.T, path string, data []byte) {
	t.Helper()
	h.put(t, path, data)
}

func (h *harness) session(t *testing.T) *session {
	t.Helper()
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	require.NotNil(t, h.m.session)
	return h.m.session
}

func memoryOf(t *testing.T, text string) zapscript.Memory {
	t.Helper()
	script, err := zapscript.NewParser(text).ParseScript()
	require.NoError(t, err)
	return script.Memory
}

func encode(t *testing.T, c *arcadecard.Card) string {
	t.Helper()
	text, err := arcadecard.Encode(c)
	require.NoError(t, err)
	return text
}

func family(t *testing.T, id string) *arcadecard.Family {
	t.Helper()
	f, ok := arcadecard.FamilyByID(id)
	require.True(t, ok)
	return f
}

func launchText(card string) string {
	return `**launch:/roms/naomi/initd.zip||$card="` + card + `"`
}

func playerText(card string) string {
	return `$card="` + card + `"`
}

// cardIn returns the card of a family a card text holds.
func cardIn(t *testing.T, text string, f *arcadecard.Family) arcadecard.Card {
	t.Helper()
	slot, err := arcadecard.Select(memoryOf(t, text), f)
	require.NoError(t, err)
	require.False(t, slot.Blank)
	return slot.Card
}

// noise returns n bytes that do not compress.
func noise(n int) []byte {
	out := make([]byte, 0, n+sha256.Size)
	sum := sha256.Sum256([]byte("arcade card"))
	for len(out) < n {
		out = append(out, sum[:]...)
		sum = sha256.Sum256(sum[:])
	}
	return out[:n]
}

func fill(b byte, n int) []byte {
	return bytes.Repeat([]byte{b}, n)
}

func owner(text string) Owner {
	return Owner{UID: testUID, ReaderID: testReader, Text: text}
}

func TestPreparePlacesCardAndMovesUserFilesAside(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	h.target.MoveAside = []string{"/emu/other.card", "/emu/missing.card"}
	h.put(t, cardPath, []byte("user card"))
	h.put(t, "/emu/other.card", []byte("other"))
	initd := family(t, "initiald")
	data := fill(0x42, arcadecard.MagneticSize)

	undo := h.prepare(t, owner(launchText(encode(t, new(arcadecard.NewCard(initd, data, 3))))), true)

	assert.Equal(t, data, h.read(t, cardPath))
	assert.Equal(t, []byte("user card"), h.read(t, cardPath+asideSuffix))
	assert.Equal(t, []byte("other"), h.read(t, "/emu/other.card"+asideSuffix))
	assert.False(t, h.exists("/emu/other.card"))
	assert.False(t, h.exists("/emu/missing.card"+asideSuffix))
	assert.True(t, h.exists(h.m.ledgerPath()))
	assert.True(t, h.m.Active())
	rec := h.store.get(t, testUID, "initiald")
	assert.Equal(t, uint64(3), rec.Revision, "the loaded card is kept on the device")

	undo()
	assert.False(t, h.m.Active())
	assert.Equal(t, []byte("user card"), h.read(t, cardPath))
	assert.Equal(t, []byte("other"), h.read(t, "/emu/other.card"))
	assert.False(t, h.exists(cardPath+asideSuffix))
	assert.False(t, h.exists(h.m.ledgerPath()))
}

func TestPrepareBlankCardRemovesFile(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	h.put(t, cardPath, []byte("user card"))

	undo := h.prepare(t, owner(launchText("")), true)
	assert.False(t, h.exists(cardPath), "the game formats a blank card itself")
	_, ok, err := h.store.GetArcadeCard(recordKey(testUID, "initiald"))
	require.NoError(t, err)
	assert.False(t, ok, "a blank card has no device copy yet")

	undo()
	assert.Equal(t, []byte("user card"), h.read(t, cardPath))
}

func TestPrepareRefusals(t *testing.T) {
	t.Parallel()
	initd := family(t, "initiald")
	good := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 1))))

	t.Run("not writable", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "initiald")
		_, err := h.m.Prepare(context.Background(), &Launch{Memory: memoryOf(t, good), Owner: owner(good)})
		require.ErrorIs(t, err, ErrNotWritable)
		p := h.waitNote(t, models.ArcadeCardFailed)
		assert.Equal(t, initd.Name, p.Game)
		assert.Equal(t, ErrNotWritable.Error(), p.Message)
		assert.False(t, h.exists(cardPath))
	})
	t.Run("unsupported", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "initiald")
		h.located = false
		_, err := h.m.Prepare(context.Background(), &Launch{
			Memory: memoryOf(t, good), Owner: owner(good), Writable: true,
		})
		require.ErrorIs(t, err, ErrUnsupported)
		h.noNote(t)
	})
	t.Run("other game", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "derby")
		_, err := h.m.Prepare(context.Background(), &Launch{
			Memory: memoryOf(t, good), Owner: owner(good), Writable: true,
		})
		require.ErrorIs(t, err, arcadecard.ErrWrongGame)
		assert.Equal(t, arcadecard.ErrWrongGame.Error(), h.waitNote(t, models.ArcadeCardFailed).Message)
		assert.False(t, h.m.Active())
	})
	t.Run("wrong size", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "initiald")
		bad := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, 10), 1))))
		_, err := h.m.Prepare(context.Background(), &Launch{
			Memory: memoryOf(t, bad), Owner: owner(bad), Writable: true,
		})
		require.ErrorIs(t, err, arcadecard.ErrInvalid)
		h.waitNote(t, models.ArcadeCardFailed)
	})
}

func TestMediaBindsSessionByGeneration(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	h.prepare(t, owner(launchText("")), true)

	h.m.MediaStarted(state.MediaStart{Slot: mediaslot.Background, Gen: 0})
	h.m.MediaStarted(state.MediaStart{Slot: mediaslot.Primary, Gen: 5})
	h.m.MediaStarted(state.MediaStart{Slot: mediaslot.Primary, Gen: 6})
	h.m.MediaEnded(state.MediaEnd{Slot: mediaslot.Primary, Gen: 6})
	h.m.MediaEnded(state.MediaEnd{Slot: mediaslot.Background, Gen: 5})
	assert.True(t, h.m.Active(), "only the media the launch published ends the session")

	h.m.MediaEnded(state.MediaEnd{Slot: mediaslot.Primary, Gen: 5})
	assert.False(t, h.m.Active())
	h.m.Stop()
	assert.False(t, h.exists(h.m.ledgerPath()))
}

func TestSaveWrittenStraightAwayWhileCardIsHeld(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	h.put(t, cardPath, []byte("user card"))
	h.setPresent(true)
	initd := family(t, "initiald")
	text := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 4))))
	h.prepare(t, owner(text), true)

	played := fill(2, arcadecard.MagneticSize)
	h.gameWrites(t, cardPath, played)

	written := h.waitWrite(t)
	h.waitNote(t, models.ArcadeCardSaved)
	c := cardIn(t, written, initd)
	assert.Equal(t, played, c.Data)
	assert.Equal(t, uint64(5), c.Revision)
	assert.Contains(t, written, "**launch:/roms/naomi/initd.zip", "the card's script is kept")
	rec := h.store.get(t, testUID, "initiald")
	assert.Equal(t, uint64(5), rec.Revision)
	assert.Equal(t, played, h.read(t, h.m.copyPath(rec.Hash)))
	select {
	case <-h.saves:
	case <-time.After(waitLimit):
		t.Fatal("save sound not played")
	}

	h.m.Stop()
	assert.Equal(t, []byte("user card"), h.read(t, cardPath), "the player's own card is put back")
	select {
	case extra := <-h.writes:
		t.Fatalf("saved twice: %s", extra)
	default:
	}
	assert.Empty(t, h.saves, "the save sound plays once")
}

func TestSaveWaitsForTapWhileGameRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	initd := family(t, "initiald")
	text := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 1))))
	h.prepare(t, owner(text), true)

	played := fill(3, arcadecard.MagneticSize)
	h.gameWrites(t, cardPath, played)
	h.waitNote(t, models.ArcadeCardPending)
	assert.Empty(t, h.writes)

	res, err := h.m.HandleScan(context.Background(), &Scan{
		Owner: owner(text), Text: text, Writable: true, MediaActive: true,
	})
	require.NoError(t, err)
	assert.True(t, res.Consumed, "a tap while the game runs only saves")
	assert.Equal(t, res.Text, h.waitWrite(t))
	assert.Equal(t, played, cardIn(t, res.Text, initd).Data)
	assert.Equal(t, uint64(2), cardIn(t, res.Text, initd).Revision)
	h.waitNote(t, models.ArcadeCardSaved)

	// The card is up to date now, so the next tap runs as usual.
	res, err = h.m.HandleScan(context.Background(), &Scan{
		Owner: owner(res.Text), Text: res.Text, Writable: true, MediaActive: true,
	})
	require.NoError(t, err)
	assert.False(t, res.Consumed)
	assert.Empty(t, h.writes)
}

func TestTapWithNoGameSavesThenRuns(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	initd := family(t, "initiald")
	text := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 1))))
	h.prepare(t, owner(text), true)
	played := fill(4, arcadecard.MagneticSize)
	h.put(t, cardPath, played)
	h.m.Stop()
	h.waitNote(t, models.ArcadeCardPending)

	m := h.newManager()
	defer m.Stop()
	require.NoError(t, m.Start())
	res, err := m.HandleScan(context.Background(), &Scan{Owner: owner(text), Text: text, Writable: true})
	require.NoError(t, err)
	assert.False(t, res.Consumed, "with no game running the tap goes on to launch")
	assert.Equal(t, played, cardIn(t, res.Text, initd).Data)
	assert.Equal(t, res.Text, h.waitWrite(t))
}

func TestBlankCardIsFilledOnSave(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	initd := family(t, "initiald")
	text := launchText("")
	h.prepare(t, owner(text), true)
	played := fill(9, arcadecard.MagneticSize)
	h.gameWrites(t, cardPath, played)
	h.waitNote(t, models.ArcadeCardPending)

	res, err := h.m.HandleScan(context.Background(), &Scan{
		Owner: owner(text), Text: text, Writable: true, MediaActive: true,
	})
	require.NoError(t, err)
	assert.True(t, res.Consumed)
	c := cardIn(t, res.Text, initd)
	assert.Equal(t, played, c.Data)
	assert.Equal(t, uint64(1), c.Revision)
}

func TestTooLargeSaveWritesReference(t *testing.T) {
	t.Parallel()
	vs4 := family(t, "vs4")
	h := newHarness(t, "vs4")
	h.maxText = 1024
	h.setPresent(true)
	text := launchText("")
	h.prepare(t, owner(text), true)

	played := noise(arcadecard.ICCardSize)
	h.gameWrites(t, cardPath, played)
	written := h.waitWrite(t)
	h.waitNote(t, models.ArcadeCardSaved)
	c := cardIn(t, written, vs4)
	require.True(t, c.Reference)
	assert.Equal(t, uint64(len(played)), c.Size)
	assert.Equal(t, played, h.read(t, h.m.copyPath(c.HashHex())))
	h.m.Stop()

	// Another launch from the reference loads the device copy.
	h2 := newHarness(t, "vs4")
	h2.fs = h.fs
	h2.store = h.store
	h2.m = h2.newManager()
	t.Cleanup(h2.m.Stop)
	h2.prepare(t, owner(written), true)
	assert.Equal(t, played, h2.read(t, cardPath))
}

func TestReferenceWithoutCopy(t *testing.T) {
	t.Parallel()
	vs4 := family(t, "vs4")
	data := fill(5, arcadecard.ICCardSize)
	text := launchText(encode(t, new(arcadecard.NewReference(vs4, data, 2))))

	h := newHarness(t, "vs4")
	h.fetchErr = errors.New("offline")
	_, err := h.m.Prepare(context.Background(), &Launch{Memory: memoryOf(t, text), Owner: owner(text), Writable: true})
	require.ErrorIs(t, err, ErrMissingCopy)
	assert.Equal(t, ErrMissingCopy.Error(), h.waitNote(t, models.ArcadeCardFailed).Message)

	// A fetch that brings the copy lets the launch go ahead.
	h2 := newHarness(t, "vs4")
	h2.m = New(&Deps{
		Fs: h2.fs, Clock: h2.clock, Store: h2.store, DataDir: testDataDir,
		Locate: func(*config.Instance, *platforms.Launcher, string) (platforms.ArcadeCardTarget, bool, error) {
			return h2.target, true, nil
		},
		Fetch: func(_ context.Context, _ string, _ int64, destination string) error {
			return afero.WriteFile(h2.fs, destination, data, 0o600)
		},
	})
	t.Cleanup(h2.m.Stop)
	h2.prepare(t, owner(text), true)
	assert.Equal(t, data, h2.read(t, cardPath))
}

func vf4Files() []platforms.ArcadeCardFile {
	return []platforms.ArcadeCardFile{
		{Path: "/emu/vf4-p1.card", Seat: 0},
		{Path: "/emu/vf4-p2.card", Seat: 1},
	}
}

func TestPlayerCardsFillSeatsThenSwap(t *testing.T) {
	t.Parallel()
	vf4 := family(t, "vf4")
	h := newHarness(t, "vf4", vf4Files()...)
	a := Owner{UID: testUID, ReaderID: testReader}
	a.Text = launchText(encode(t, new(arcadecard.NewCard(vf4, fill(0xA, arcadecard.RFIDSize), 1))))
	h.prepare(t, a, true)
	assert.False(t, h.exists("/emu/vf4-p2.card"), "the second seat starts empty")

	scanPlayer := func(uid string, data []byte) ScanResult {
		t.Helper()
		text := playerText(encode(t, new(arcadecard.NewCard(vf4, data, 1))))
		res, err := h.m.HandleScan(context.Background(), &Scan{
			Owner: Owner{UID: uid, ReaderID: testReader, Text: text}, Text: text, Writable: true, MediaActive: true,
		})
		require.NoError(t, err)
		return res
	}

	res := scanPlayer("bb", fill(0xB, arcadecard.RFIDSize))
	assert.True(t, res.Consumed, "a player card never runs")
	assert.Equal(t, fill(0xB, arcadecard.RFIDSize), h.read(t, "/emu/vf4-p2.card"))
	assert.Equal(t, fill(0xA, arcadecard.RFIDSize), h.read(t, "/emu/vf4-p1.card"))

	// Card A's play is saved before card C takes its seat.
	h.putCardFile(t, "/emu/vf4-p1.card", fill(0xAA, arcadecard.RFIDSize))
	scanPlayer("cc", fill(0xC, arcadecard.RFIDSize))
	assert.Equal(t, fill(0xC, arcadecard.RFIDSize), h.read(t, "/emu/vf4-p1.card"))
	rec := h.store.get(t, testUID, "vf4")
	assert.Equal(t, uint64(2), rec.Revision)
	assert.Equal(t, fill(0xAA, arcadecard.RFIDSize), h.read(t, h.m.copyPath(rec.Hash)))
	h.waitNote(t, models.ArcadeCardPending)

	h.m.Stop()
	assert.False(t, h.exists("/emu/vf4-p1.card"))
	assert.False(t, h.exists("/emu/vf4-p2.card"))
}

func TestPlayerCardWithoutGameIsRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "vf4")
	text := playerText(encode(t, new(arcadecard.NewCard(family(t, "vf4"), fill(1, arcadecard.RFIDSize), 1))))
	res, err := h.m.HandleScan(context.Background(), &Scan{Owner: owner(text), Text: text, Writable: true})
	require.ErrorIs(t, err, ErrNoSession)
	assert.True(t, res.Consumed)
	assert.Equal(t, ErrNoSession.Error(), h.waitNote(t, models.ArcadeCardFailed).Message)
}

func TestPlayerCardForOtherGameIsRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "vf4", vf4Files()...)
	h.prepare(t, owner(launchText("")), true)
	text := playerText(encode(t, new(arcadecard.NewCard(family(t, "initiald"), fill(1, arcadecard.MagneticSize), 1))))
	res, err := h.m.HandleScan(context.Background(), &Scan{
		Owner: Owner{UID: "bb", ReaderID: testReader, Text: text}, Text: text, Writable: true, MediaActive: true,
	})
	require.ErrorIs(t, err, arcadecard.ErrWrongGame)
	assert.True(t, res.Consumed)
	h.waitNote(t, models.ArcadeCardFailed)
	assert.False(t, h.exists("/emu/vf4-p2.card"))
}

func TestStartRecoversCrashedSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	h.target.MoveAside = []string{"/emu/other.card"}
	h.put(t, cardPath, []byte("user card"))
	h.put(t, "/emu/other.card", []byte("other"))
	initd := family(t, "initiald")
	text := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 6))))
	h.prepare(t, owner(text), true)
	played := fill(7, arcadecard.MagneticSize)
	h.put(t, cardPath, played)

	// The process dies: nothing is finished or put back.
	h.m.cancel()
	h.m.wg.Wait()

	m := h.newManager()
	defer m.Stop()
	require.NoError(t, m.Start())
	rec := h.store.get(t, testUID, "initiald")
	assert.Equal(t, uint64(7), rec.Revision, "the game's last save is kept")
	assert.Equal(t, played, h.read(t, m.copyPath(rec.Hash)))
	assert.Equal(t, []byte("user card"), h.read(t, cardPath))
	assert.Equal(t, []byte("other"), h.read(t, "/emu/other.card"))
	assert.False(t, h.exists(m.ledgerPath()))

	// The save waits for the card's next tap.
	res, err := m.HandleScan(context.Background(), &Scan{Owner: owner(text), Text: text, Writable: true})
	require.NoError(t, err)
	assert.Equal(t, played, cardIn(t, res.Text, initd).Data)
}

func TestStartWithUnchangedCrashedSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	initd := family(t, "initiald")
	text := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 6))))
	h.prepare(t, owner(text), true)
	h.m.cancel()
	h.m.wg.Wait()

	m := h.newManager()
	defer m.Stop()
	require.NoError(t, m.Start())
	assert.Equal(t, uint64(6), h.store.get(t, testUID, "initiald").Revision)
	assert.False(t, h.exists(cardPath))
}

func TestNeoGeoRegionKeepsBackupRAM(t *testing.T) {
	t.Parallel()
	region := &arcadecard.Region{Offset: 0x10000, Size: arcadecard.NeoGeoSize, FileSize: 0x12000}
	const sav = "/saves/NEOGEO/mslug.sav"
	h := newHarness(t, "neogeo", platforms.ArcadeCardFile{Path: sav, Region: region})
	original := fill(0x77, region.FileSize)
	h.put(t, sav, original)
	neogeo := family(t, "neogeo")
	card := fill(0x11, arcadecard.NeoGeoSize)
	text := launchText(encode(t, new(arcadecard.NewCard(neogeo, card, 1))))
	h.prepare(t, owner(text), true)

	placed := h.read(t, sav)
	assert.Equal(t, original[:region.Offset], placed[:region.Offset], "backup RAM is untouched")
	assert.Equal(t, card, placed[region.Offset:])

	// The game saves its high scores and the memory card.
	played := bytes.Clone(placed)
	copy(played, "HISCORE")
	copy(played[region.Offset:], "PLAYER")
	h.gameWrites(t, sav, played)
	h.waitNote(t, models.ArcadeCardPending)
	h.m.Stop()

	after := h.read(t, sav)
	assert.Equal(t, []byte("HISCORE"), after[:7], "shared high scores stay")
	assert.Equal(t, original[region.Offset:], after[region.Offset:], "the machine's memory card is put back")
	rec := h.store.get(t, testUID, "neogeo")
	saved := h.read(t, h.m.copyPath(rec.Hash))
	assert.Equal(t, []byte("PLAYER"), saved[:6])
	assert.Len(t, saved, arcadecard.NeoGeoSize)
}

// MiSTer's Main rewrites a whole Neo Geo save as the core unloads, card
// included but unchanged, so the end of a session must see those writes and
// wait for them before it puts the player's own card back.
func TestRewriteWithSameCardCountsAsActivity(t *testing.T) {
	t.Parallel()
	region := &arcadecard.Region{Offset: 0x10000, Size: arcadecard.NeoGeoSize, FileSize: 0x12000}
	const sav = "/saves/NEOGEO/kof98.sav"
	h := newHarness(t, "neogeo", platforms.ArcadeCardFile{Path: sav, Region: region})
	h.put(t, sav, fill(0x77, region.FileSize))
	neogeo := family(t, "neogeo")
	text := launchText(encode(t, new(arcadecard.NewCard(neogeo, fill(0x11, arcadecard.NeoGeoSize), 1))))
	h.prepare(t, owner(text), true)
	s := h.session(t)

	h.m.observe(s)
	assert.False(t, h.m.observe(s), "an untouched file is quiet")

	rewritten := h.read(t, sav)
	copy(rewritten, "HISCORE")
	h.put(t, sav, rewritten)
	stamp := time.Date(2026, 12, 1, 14, 51, 18, 0, time.UTC)
	require.NoError(t, h.fs.Chtimes(sav, stamp, stamp))
	assert.True(t, h.m.observe(s), "a rewrite that keeps the card is still a write")
	assert.False(t, h.m.observe(s), "and the file is quiet again once it stops")

	require.NoError(t, h.fs.Chtimes(sav, stamp.Add(time.Second), stamp.Add(time.Second)))
	assert.True(t, h.m.observe(s), "a write of the same bytes is still a write")
}

func TestNonArcadeScanIsUntouched(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	text := "**launch:/roms/genesis/sonic.md"
	res, err := h.m.HandleScan(context.Background(), &Scan{Owner: owner(text), Text: text, Writable: true})
	require.NoError(t, err)
	assert.False(t, res.Consumed)
	assert.Equal(t, text, res.Text)
	h.noNote(t)
}

// advanceUntil moves the clock on until done closes, for work that waits on
// the clock.
func (h *harness) advanceUntil(t *testing.T, done <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	for {
		select {
		case <-done:
			return
		default:
		}
		require.NoError(t, h.clock.BlockUntilContext(ctx, 1))
		h.clock.Advance(pollInterval)
	}
}

func TestPrepareWaitsForEndingSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	h.put(t, cardPath, []byte("user card"))
	initd := family(t, "initiald")
	text := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 1))))
	h.prepare(t, owner(text), true)
	h.m.MediaStarted(state.MediaStart{Slot: mediaslot.Primary, Gen: 1})
	played := fill(2, arcadecard.MagneticSize)
	h.putCardFile(t, cardPath, played)
	first := h.session(t)

	// The game ends, and another card game launches while the first is
	// still saving and putting its files back.
	h.m.MediaEnded(state.MediaEnd{Slot: mediaslot.Primary, Gen: 1})
	next := fill(3, arcadecard.MagneticSize)
	other := Owner{UID: "bb", ReaderID: testReader}
	other.Text = launchText(encode(t, new(arcadecard.NewCard(initd, next, 1))))
	launch := &Launch{Memory: memoryOf(t, other.Text), Owner: other, Path: "/roms/naomi/initd.zip", Writable: true}
	done := make(chan struct{})
	var err error
	go func() {
		defer close(done)
		_, err = h.m.Prepare(context.Background(), launch)
	}()
	// The ending session cannot finish until the clock moves, so a launch
	// that does not wait for it is done by now.
	select {
	case <-done:
		t.Fatal("the launch placed its card while the ending session was still saving")
	case <-time.After(100 * time.Millisecond):
	}
	h.advanceUntil(t, done)
	require.NoError(t, err)
	h.advanceUntil(t, first.finished)

	rec := h.store.get(t, testUID, "initiald")
	assert.Equal(t, uint64(2), rec.Revision, "the first game's save is kept under its own card")
	assert.Equal(t, played, h.read(t, h.m.copyPath(rec.Hash)))
	assert.Equal(t, next, h.read(t, cardPath), "the ending session does not take the new card out")
	assert.True(t, h.m.Active())

	h.m.Stop()
	assert.Equal(t, []byte("user card"), h.read(t, cardPath))
}

func TestSaveNotKeptIsTriedAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	initd := family(t, "initiald")
	text := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 1))))
	h.prepare(t, owner(text), true)

	h.store.failSets(errors.New("disk full"))
	played := fill(2, arcadecard.MagneticSize)
	h.gameWrites(t, cardPath, played)
	h.waitNote(t, models.ArcadeCardFailed)
	assert.Equal(t, uint64(1), h.store.get(t, testUID, "initiald").Revision)

	h.store.failSets(nil)
	h.clock.Advance(pollInterval)
	h.waitNote(t, models.ArcadeCardPending)
	rec := h.store.get(t, testUID, "initiald")
	assert.Equal(t, uint64(2), rec.Revision)
	assert.Equal(t, played, h.read(t, h.m.copyPath(rec.Hash)))
}

func TestUnkeptSaveLeftForRecovery(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	h.put(t, cardPath, []byte("user card"))
	initd := family(t, "initiald")
	text := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 1))))
	h.prepare(t, owner(text), true)
	played := fill(2, arcadecard.MagneticSize)
	h.putCardFile(t, cardPath, played)

	h.store.failSets(errors.New("disk full"))
	h.m.Stop()
	assert.Equal(t, played, h.read(t, cardPath), "the files stay until the save is kept")
	assert.True(t, h.exists(h.m.ledgerPath()))

	m := h.newManager()
	defer m.Stop()
	require.Error(t, m.Start(), "still cannot keep it")
	assert.True(t, h.exists(m.ledgerPath()))
	h.store.failSets(nil)
	require.NoError(t, m.Start())
	rec := h.store.get(t, testUID, "initiald")
	assert.Equal(t, uint64(2), rec.Revision)
	assert.Equal(t, played, h.read(t, m.copyPath(rec.Hash)))
	assert.Equal(t, []byte("user card"), h.read(t, cardPath))
}

func TestPrepareRecoversUnfinishedSessionFirst(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	h.put(t, cardPath, []byte("user card"))
	initd := family(t, "initiald")
	text := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 1))))
	h.prepare(t, owner(text), true)
	played := fill(2, arcadecard.MagneticSize)
	h.put(t, cardPath, played)
	h.m.cancel()
	h.m.wg.Wait()

	// The next start could not put the files back, and a card game launches.
	m := h.newManager()
	t.Cleanup(m.Stop)
	other := Owner{UID: "bb", ReaderID: testReader}
	next := fill(3, arcadecard.MagneticSize)
	other.Text = launchText(encode(t, new(arcadecard.NewCard(initd, next, 1))))
	_, err := m.Prepare(context.Background(), &Launch{
		Memory: memoryOf(t, other.Text), Owner: other, Path: "/roms/naomi/initd.zip", Writable: true,
	})
	require.NoError(t, err)
	rec := h.store.get(t, testUID, "initiald")
	assert.Equal(t, uint64(2), rec.Revision, "the unfinished session's save is kept first")
	assert.Equal(t, played, h.read(t, m.copyPath(rec.Hash)))
	assert.Equal(t, next, h.read(t, cardPath))

	m.Stop()
	assert.Equal(t, []byte("user card"), h.read(t, cardPath))
	assert.False(t, h.exists(m.ledgerPath()))
}

func TestSameOwnerTapRaisesSeatRevision(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	initd := family(t, "initiald")
	text := launchText(encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 1))))
	h.prepare(t, owner(text), true)

	// The card was played on another device meanwhile and is tapped again.
	newer := playerText(encode(t, new(arcadecard.NewCard(initd, fill(5, arcadecard.MagneticSize), 2))))
	res, err := h.m.HandleScan(context.Background(), &Scan{
		Owner: owner(newer), Text: newer, Writable: true, MediaActive: true,
	})
	require.NoError(t, err)
	assert.True(t, res.Consumed)

	played := fill(6, arcadecard.MagneticSize)
	h.gameWrites(t, cardPath, played)
	h.waitNote(t, models.ArcadeCardPending)
	assert.Equal(t, uint64(3), h.store.get(t, testUID, "initiald").Revision, "newer than the card")

	res, err = h.m.HandleScan(context.Background(), &Scan{
		Owner: owner(newer), Text: newer, Writable: true, MediaActive: true,
	})
	require.NoError(t, err)
	assert.Equal(t, res.Text, h.waitWrite(t))
	c := cardIn(t, res.Text, initd)
	assert.Equal(t, played, c.Data)
	assert.Equal(t, uint64(3), c.Revision)
}

func TestSaveOnlyPlayerTapDoesNotFail(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	initd := family(t, "initiald")
	card := encode(t, new(arcadecard.NewCard(initd, fill(1, arcadecard.MagneticSize), 1)))
	h.prepare(t, owner(launchText(card)), true)
	played := fill(4, arcadecard.MagneticSize)
	h.put(t, cardPath, played)
	h.m.Stop()
	h.waitNote(t, models.ArcadeCardPending)

	m := h.newManager()
	defer m.Stop()
	require.NoError(t, m.Start())
	text := playerText(card)
	res, err := m.HandleScan(context.Background(), &Scan{Owner: owner(text), Text: text, Writable: true})
	require.NoError(t, err)
	assert.True(t, res.Consumed)
	assert.Equal(t, played, cardIn(t, h.waitWrite(t), initd).Data)
	h.waitNote(t, models.ArcadeCardSaved)
	h.noNote(t)
}

func TestReferenceCopyOfWrongSizeIsRefused(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "initiald")
	initd := family(t, "initiald")
	data := fill(5, arcadecard.MagneticSize+1)
	ref := arcadecard.NewReference(initd, data, 1)
	h.put(t, h.m.copyPath(ref.HashHex()), data)
	text := launchText(encode(t, &ref))
	_, err := h.m.Prepare(context.Background(), &Launch{Memory: memoryOf(t, text), Owner: owner(text), Writable: true})
	require.ErrorIs(t, err, arcadecard.ErrInvalid)
	assert.False(t, h.exists(cardPath))
}
