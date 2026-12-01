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
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mediaslot"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/rs/zerolog/log"
)

// finishLimit bounds how long the end of a session waits for an emulator
// that is still writing its card as it exits.
const finishLimit = 10 * time.Second

// seat is one card inserted in a running game.
type seat struct {
	changedAt time.Time
	seen      map[string][]byte
	// stamps are the size and modification time each file last had, so a
	// write that leaves the card the same still shows the emulator is busy.
	stamps   map[string]fileStamp
	owner    Owner
	files    []platforms.ArcadeCardFile
	current  []byte
	saved    []byte
	revision uint64
	dirty    bool
}

// fileStamp is a file's size and modification time.
type fileStamp struct {
	modTime time.Time
	size    int64
}

// session is the running game's cards.
type session struct {
	done chan struct{}
	// finished closes once the session's files are saved and put back.
	finished chan struct{}
	ledger   *ledger
	seats    map[int]*seat
	target   platforms.ArcadeCardTarget
	id       uint64
	gen      uint64
	once     sync.Once
	mu       syncutil.Mutex
	// keepMu makes reading the saves that are ready and keeping them one
	// step, so the same change is never kept twice.
	keepMu syncutil.Mutex
	bound  bool
}

// save is a change to a card ready to be kept and delivered.
type save struct {
	owner    Owner
	data     []byte
	revision uint64
	seat     int
}

func newSeat(owner Owner, files []platforms.ArcadeCardFile, data []byte, revision uint64) *seat {
	st := &seat{
		owner:    owner,
		files:    files,
		seen:     make(map[string][]byte, len(files)),
		stamps:   make(map[string]fileStamp, len(files)),
		current:  data,
		saved:    data,
		revision: revision,
	}
	for i := range files {
		placed := data
		if placed == nil && files[i].Region != nil {
			placed = make([]byte, files[i].Region.Size)
		}
		st.seen[files[i].Path] = placed
	}
	return st
}

func seatFiles(files []platforms.ArcadeCardFile, seatIdx int) []platforms.ArcadeCardFile {
	var out []platforms.ArcadeCardFile
	for _, f := range files {
		if f.Seat == seatIdx {
			out = append(out, f)
		}
	}
	return out
}

func seatIndexes(files []platforms.ArcadeCardFile) []int {
	var out []int
	for _, f := range files {
		if !slices.Contains(out, f.Seat) {
			out = append(out, f.Seat)
		}
	}
	slices.Sort(out)
	return out
}

// Launch is a launch from a Zaparoo card that holds arcade cards.
type Launch struct {
	Launcher *platforms.Launcher
	Owner    Owner
	Path     string
	Memory   zapscript.Memory
	Writable bool
}

// Prepare puts the launch's arcade card where the emulator reads it and
// starts the session. The returned undo puts everything back for a launch
// that then fails to start.
func (m *Manager) Prepare(ctx context.Context, l *Launch) (undo func(), err error) {
	if m.d.Locate == nil {
		return nil, ErrUnsupported
	}
	target, ok, err := m.d.Locate(m.d.Config, l.Launcher, l.Path)
	if err != nil {
		// The game may have card support that could not be checked, so it
		// does not start without the player's card.
		m.notify(modelsFailed, nil, l.Owner.ReaderID, err)
		return nil, fmt.Errorf("locate arcade card: %w", err)
	}
	if !ok || target.Family == nil || len(target.Files) == 0 {
		return nil, ErrUnsupported
	}
	family := target.Family
	if !l.Writable {
		m.notify(modelsFailed, family, l.Owner.ReaderID, ErrNotWritable)
		return nil, ErrNotWritable
	}
	slot, err := arcadecard.Select(l.Memory, family)
	if err != nil {
		m.notify(modelsFailed, family, l.Owner.ReaderID, err)
		return nil, fmt.Errorf("choose arcade card: %w", err)
	}
	data, err := m.cardData(ctx, &slot, family)
	if err != nil {
		m.notify(modelsFailed, family, l.Owner.ReaderID, err)
		return nil, err
	}
	m.adopt(l.Owner.UID, family, data, slot.Card.Revision)

	// Media playing before was stopped before this runs, but its session
	// may not have ended yet; it ends here so both never share the files.
	m.mu.Lock()
	prev, ending := m.session, m.ending
	m.session, m.ending = nil, nil
	m.mu.Unlock()
	for _, old := range []*session{prev, ending} {
		if old != nil {
			m.finish(old, true)
		}
	}
	// Files a session could not put back are put back first, or the new
	// ledger would replace the record of them.
	if err := m.reconcile(); err != nil {
		m.notify(modelsFailed, family, l.Owner.ReaderID, err)
		return nil, err
	}

	led := &ledger{
		Family: family.ID,
		Owners: []ledgerOwner{{UID: l.Owner.UID, ReaderID: l.Owner.ReaderID, Revision: slot.Card.Revision}},
	}
	if err := m.placeAll(led, &target, data); err != nil {
		if restoreErr := m.restore(led); restoreErr != nil {
			logErr(restoreErr, "could not put arcade card files back")
		}
		m.notify(modelsFailed, family, l.Owner.ReaderID, err)
		return nil, fmt.Errorf("place arcade card: %w", err)
	}
	s := &session{
		done:     make(chan struct{}),
		finished: make(chan struct{}),
		target:   target,
		ledger:   led,
		seats:    map[int]*seat{0: newSeat(l.Owner, seatFiles(target.Files, 0), data, slot.Card.Revision)},
	}

	m.mu.Lock()
	m.nextID++
	s.id = m.nextID
	m.session = s
	m.mu.Unlock()
	m.wg.Add(1)
	go m.watch(s)
	log.Info().Str("family", family.ID).Bool("blank", slot.Blank).Msg("arcade card placed")
	return func() { m.end(s, false) }, nil
}

func (m *Manager) placeAll(led *ledger, target *platforms.ArcadeCardTarget, data []byte) error {
	for _, p := range target.MoveAside {
		if slices.Contains(led.Aside, p) || !m.exists(p) {
			continue
		}
		led.Aside = append(led.Aside, p)
		if err := m.writeLedger(led); err != nil {
			return err
		}
		if _, err := m.moveAside(p); err != nil {
			return err
		}
	}
	for _, idx := range seatIndexes(target.Files) {
		var seatData []byte
		if idx == 0 {
			seatData = data
		}
		if err := m.place(led, seatFiles(target.Files, idx), seatData); err != nil {
			return err
		}
	}
	return nil
}

// MediaStarted ties a session to the media its launch published.
func (m *Manager) MediaStarted(e state.MediaStart) { //nolint:gocritic // the observer interface passes it by value
	if e.Slot != mediaslot.Primary {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.session; s != nil && !s.bound {
		s.bound = true
		s.gen = e.Gen
	}
}

// MediaEnded ends the session of media that stopped.
func (m *Manager) MediaEnded(e state.MediaEnd) { //nolint:gocritic // the observer interface passes it by value
	if e.Slot != mediaslot.Primary {
		return
	}
	m.mu.Lock()
	s := m.session
	if s == nil || !s.bound || s.gen != e.Gen {
		m.mu.Unlock()
		return
	}
	m.session = nil
	// A launch that comes before this finishes waits for it.
	m.ending = s
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.finish(s, true)
	}()
}

// Active reports whether a card game is running.
func (m *Manager) Active() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.session != nil
}

func (m *Manager) end(s *session, deliver bool) {
	m.mu.Lock()
	if m.session == s {
		m.session = nil
	}
	m.mu.Unlock()
	m.finish(s, deliver)
}

// finish saves what the game last wrote, then puts the files back. A call
// while another is finishing the session waits for it.
func (m *Manager) finish(s *session, deliver bool) {
	first := false
	s.once.Do(func() {
		first = true
		close(s.done)
	})
	if !first {
		<-s.finished
		return
	}
	defer close(s.finished)
	if deliver {
		m.settle(s)
		if !m.commit(s, true) {
			// The ledger still shows the change, so the next start or card
			// launch keeps it before putting the files back.
			log.Warn().Msg("arcade card save not kept; its files are put back after it is kept")
			return
		}
	}
	s.mu.Lock()
	err := m.restore(s.ledger)
	s.mu.Unlock()
	if err != nil {
		logErr(err, "could not put arcade card files back; they are put back at the next start")
		return
	}
	log.Info().Str("family", s.target.Family.ID).Msg("arcade card session ended")
}

// settle waits for an emulator still writing its card as it exits.
func (m *Manager) settle(s *session) {
	deadline := m.d.Clock.Now().Add(finishLimit)
	quietSince := m.d.Clock.Now()
	for m.d.Clock.Now().Before(deadline) {
		if m.observe(s) {
			quietSince = m.d.Clock.Now()
		}
		if m.d.Clock.Since(quietSince) >= settleTime {
			return
		}
		select {
		case <-m.ctx.Done():
			return
		case <-m.d.Clock.After(pollInterval):
		}
	}
}

func (m *Manager) watch(s *session) {
	defer m.wg.Done()
	t := m.d.Clock.NewTicker(pollInterval)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-s.done:
			return
		case <-t.Chan():
			m.commit(s, false)
		}
	}
}

// observe reads the session's files and reports whether any changed.
func (m *Manager) observe(s *session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	now := m.d.Clock.Now()
	for _, st := range s.seats {
		for i := range st.files {
			f := &st.files[i]
			if m.restamp(st, f.Path) {
				changed = true
			}
			data, ok, err := m.readCard(f)
			if err != nil {
				continue
			}
			if !ok {
				data = nil
			}
			if prev, seen := st.seen[f.Path]; seen && bytes.Equal(prev, data) {
				continue
			}
			st.seen[f.Path] = data
			changed = true
			if data == nil || !s.target.Family.ValidData(data) {
				continue
			}
			st.current = data
			st.changedAt = now
			st.dirty = !bytes.Equal(data, st.saved)
		}
	}
	return changed
}

// restamp records a file's size and modification time, and reports whether
// they changed since the last look. MiSTer's Main rewrites a whole Neo Geo
// save as the core unloads, card included, without changing the card.
func (m *Manager) restamp(st *seat, path string) bool {
	var stamp fileStamp
	if info, err := m.d.Fs.Stat(path); err == nil {
		stamp = fileStamp{modTime: info.ModTime(), size: info.Size()}
	}
	prev, seen := st.stamps[path]
	st.stamps[path] = stamp
	return seen && (prev.size != stamp.size || !prev.modTime.Equal(stamp.modTime))
}

// poll reads the session's files and returns the saves that are ready:
// changes that have stopped changing, or every change when final is set.
// A save counts as kept only once keep has stored it.
func (m *Manager) poll(s *session, final bool) []save {
	m.observe(s)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := m.d.Clock.Now()
	var out []save
	for _, idx := range sortedSeats(s.seats) {
		st := s.seats[idx]
		if !st.dirty || (!final && now.Sub(st.changedAt) < settleTime) {
			continue
		}
		out = append(out, save{owner: st.owner, data: st.current, revision: st.revision + 1, seat: idx})
	}
	return out
}

// keep stores the saves that are ready on the device, and returns those it
// kept and whether every one was kept. A save that is not kept stays
// waiting, so the next poll tries it again.
func (m *Manager) keep(s *session, final bool) (kept []save, ok bool) {
	s.keepMu.Lock()
	defer s.keepMu.Unlock()
	family := s.target.Family
	ok = true
	for _, sv := range m.poll(s, final) {
		if err := m.saveRecord(sv.owner.UID, family, sv.data, sv.revision); err != nil {
			logErr(err, "could not keep arcade card save")
			m.notify(modelsFailed, family, sv.owner.ReaderID, err)
			ok = false
			continue
		}
		log.Info().Str("family", family.ID).Uint64("revision", sv.revision).Msg("arcade card saved on device")
		m.acknowledge(s, &sv)
		kept = append(kept, sv)
	}
	return kept, ok
}

// acknowledge marks a kept save as the seat's saved data.
func (m *Manager) acknowledge(s *session, sv *save) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.seats[sv.seat]
	if st == nil || st.owner.UID != sv.owner.UID {
		return
	}
	st.revision = max(st.revision, sv.revision)
	st.saved = sv.data
	st.dirty = !bytes.Equal(st.current, st.saved)
	m.markPlaced(s, st)
}

func sortedSeats(seats map[int]*seat) []int {
	out := make([]int, 0, len(seats))
	for idx := range seats {
		out = append(out, idx)
	}
	slices.Sort(out)
	return out
}

// markPlaced records a seat's saved data in the ledger, so a crash after it
// is not taken for a change still to save. Called with s.mu held.
func (m *Manager) markPlaced(s *session, st *seat) {
	hash := hashOf(st.saved)
	for i := range s.ledger.Files {
		for _, f := range st.files {
			if s.ledger.Files[i].Path == f.Path {
				s.ledger.Files[i].Placed = hash
			}
		}
	}
	for i := range s.ledger.Owners {
		if s.ledger.Owners[i].UID == st.owner.UID {
			s.ledger.Owners[i].Revision = st.revision
		}
	}
	if err := m.writeLedger(s.ledger); err != nil {
		logErr(err, "could not update arcade card ledger")
	}
}

// commit keeps each save that is ready on the device and delivers it to its
// card. It reports whether every save was kept.
func (m *Manager) commit(s *session, final bool) bool {
	kept, ok := m.keep(s, final)
	for _, sv := range kept {
		m.deliver(s, sv.owner, s.target.Family)
	}
	return ok
}

// deliver writes a card's newest save to it when it is on the reader, and
// otherwise leaves it for the card's next tap.
func (m *Manager) deliver(s *session, owner Owner, family *arcadecard.Family) {
	if m.d.Present == nil || !m.d.Present(owner.ReaderID, owner.UID) {
		m.notify(modelsPending, family, owner.ReaderID, nil)
		return
	}
	s.mu.Lock()
	text := ""
	for _, st := range s.seats {
		if st.owner.UID == owner.UID {
			text = st.owner.Text
		}
	}
	s.mu.Unlock()
	ups, err := m.waiting(owner.UID, text)
	if err != nil || len(ups) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, writeTimeout)
	defer cancel()
	newText, err := m.writeUpdates(ctx, owner, text, ups)
	if err != nil {
		log.Info().Err(err).Msg("arcade card not written, it is written at the card's next tap")
		m.notify(modelsPending, family, owner.ReaderID, nil)
		return
	}
	m.setOwnerText(owner.UID, newText)
	m.notify(modelsSaved, family, owner.ReaderID, nil)
	if m.d.Saved != nil {
		m.d.Saved()
	}
}

func (m *Manager) setOwnerText(uid, text string) {
	m.mu.Lock()
	s := m.session
	m.mu.Unlock()
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.seats {
		if st.owner.UID == uid {
			st.owner.Text = text
		}
	}
}

// flushOwner saves at once whatever a running game wrote to a card, so a tap
// of that card writes it without waiting for the change to settle.
func (m *Manager) flushOwner(uid string) {
	m.mu.Lock()
	s := m.session
	m.mu.Unlock()
	if s == nil {
		return
	}
	kept, _ := m.keep(s, true)
	for _, sv := range kept {
		if sv.owner.UID != uid {
			m.deliver(s, sv.owner, s.target.Family)
		}
	}
}

// reconcile undoes a session a crash left behind, keeping what the game
// saved in it first.
func (m *Manager) reconcile() error {
	led, err := m.readLedger()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		logErr(err, "arcade card ledger unreadable")
		return nil
	}
	if family, ok := arcadecard.FamilyByID(led.Family); ok {
		for _, owner := range led.Owners {
			for i := range led.Files {
				lf := &led.Files[i]
				if lf.Seat != owner.Seat {
					continue
				}
				data, changed := m.changedCard(lf)
				if !changed || !family.ValidData(data) {
					continue
				}
				// A save that cannot be kept leaves the files and ledger as
				// they are, so the save is not lost and is tried again.
				if err := m.saveRecord(owner.UID, family, data, owner.Revision+1); err != nil {
					return fmt.Errorf("keep arcade card save from an unfinished session: %w", err)
				}
				log.Info().Str("family", family.ID).Msg("kept arcade card save from an unfinished session")
				break
			}
		}
	}
	if err := m.restore(led); err != nil {
		return fmt.Errorf("put back arcade card files: %w", err)
	}
	return nil
}
