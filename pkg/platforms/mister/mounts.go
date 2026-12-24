//go:build linux && !android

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

package mister

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
	"golang.org/x/sys/unix"
)

// mountEntry is one line of /proc/self/mountinfo, reduced to the fields
// mount ownership decisions need. Entries appear in mount order, so of two
// entries with the same Mountpoint the later one shadows the earlier.
//
// Kept as a local type rather than using helpers.MountEntry directly because
// it is the currency of the mounter interface below and of the ledger, and
// none of that wants the per-mount options field.
type mountEntry struct {
	Root       string // path inside the source filesystem, e.g. /zaparoo/profiles/x/saves
	Mountpoint string // where it is mounted, e.g. /media/fat/saves
	FSType     string // e.g. exfat, cifs
	Source     string // device or share, e.g. /dev/mmcblk0p1, //nas/share
}

// mounter abstracts the mount syscalls and mount table so the swap logic
// is unit-testable without root or a MiSTer.
type mounter interface {
	Mounts() ([]mountEntry, error)
	// BindMount returns the new mount's identity. On error it must leave no
	// bind mounted at target, so callers never own an untracked mount.
	BindMount(source, target string) (mountEntry, error)
	Unmount(target string) error
}

type sysMounter struct{}

func (sysMounter) Mounts() ([]mountEntry, error) {
	entries, err := helpers.ReadMountInfo()
	if err != nil {
		return nil, fmt.Errorf("failed to read mountinfo: %w", err)
	}
	return toMountEntries(entries), nil
}

func (m sysMounter) BindMount(source, target string) (mountEntry, error) {
	if err := unix.Mount(source, target, "", unix.MS_BIND, ""); err != nil {
		return mountEntry{}, fmt.Errorf("failed to bind mount %s on %s: %w", source, target, err)
	}

	mounts, err := m.Mounts()
	if err == nil {
		if stack := mountsAt(mounts, target); len(stack) > 0 {
			return stack[len(stack)-1], nil
		}
		err = errors.New("bind mount not visible in mountinfo")
	}

	// Verification failed after the syscall succeeded. Remove the bind now;
	// returning an error with it still live would leave an untracked mount
	// that later reconciles cannot safely identify or remove.
	if unmountErr := unix.Unmount(target, 0); unmountErr != nil {
		return mountEntry{}, errors.Join(
			fmt.Errorf("failed to verify bind mount %s on %s: %w", source, target, err),
			fmt.Errorf("failed to roll back unverified bind mount: %w", unmountErr),
		)
	}
	return mountEntry{}, fmt.Errorf("failed to verify bind mount %s on %s: %w", source, target, err)
}

// Unmount removes the topmost mount at target. EBUSY gets a few brief
// retries (a file may be transiently open), then a lazy detach so the
// mount at least disappears from the namespace once its users exit.
func (sysMounter) Unmount(target string) error {
	var err error
	for range 3 {
		err = unix.Unmount(target, 0)
		if err == nil {
			return nil
		}
		if !errors.Is(err, unix.EBUSY) {
			return fmt.Errorf("failed to unmount %s: %w", target, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	log.Warn().Str("target", target).
		Msg("profiles: unmount busy, detaching lazily")
	if err := unix.Unmount(target, unix.MNT_DETACH); err != nil {
		return fmt.Errorf("failed to lazily unmount %s: %w", target, err)
	}
	return nil
}

// toMountEntries drops the per-mount options field helpers.ParseMountInfo
// carries but the mount ownership logic here has no use for.
func toMountEntries(entries []helpers.MountEntry) []mountEntry {
	out := make([]mountEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, mountEntry{
			Root:       e.Root,
			Mountpoint: e.Mountpoint,
			FSType:     e.FSType,
			Source:     e.Source,
		})
	}
	return out
}

// sameMountPath compares two mount paths. Every profile data target sits on
// exFAT or FAT, where mountinfo reports whichever casing the kernel holds for
// the directory: a user's "Saves" folder is listed as such for a mount made on
// "saves".
func sameMountPath(a, b string) bool {
	return strings.EqualFold(a, b)
}

// mountsAt returns the mounts stacked on target in mount order: the last
// entry is the one paths currently resolve through.
func mountsAt(mounts []mountEntry, target string) []mountEntry {
	var stack []mountEntry
	for _, m := range mounts {
		if sameMountPath(m.Mountpoint, target) {
			stack = append(stack, m)
		}
	}
	return stack
}

// mountLedgerEntry records one bind mount we created: enough of its
// mountinfo identity to prove a mount at Target is ours before we ever
// unmount it.
type mountLedgerEntry struct {
	Target    string `json:"target"`
	Root      string `json:"root"`
	Source    string `json:"source"`
	ProfileID string `json:"profileId"`
	Item      string `json:"item"`
}

// mountLedger persists the binds we own. It lives on tmpfs (/run) so it
// has exactly the lifetime of the kernel mount state it describes: both
// survive a service restart and both vanish on reboot.
type mountLedger struct {
	fs      afero.Fs
	path    string
	entries []mountLedgerEntry
}

func loadMountLedger(fs afero.Fs, path string) *mountLedger {
	l := &mountLedger{fs: fs, path: path}
	data, err := afero.ReadFile(fs, path)
	if err != nil {
		return l
	}
	if err := json.Unmarshal(data, &l.entries); err != nil {
		log.Warn().Err(err).Str("path", path).
			Msg("profiles: discarding unreadable mount ledger")
		l.entries = nil
	}
	return l
}

func (l *mountLedger) save() error {
	data, err := json.Marshal(l.entries)
	if err != nil {
		return fmt.Errorf("failed to encode mount ledger: %w", err)
	}
	if err := l.fs.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return fmt.Errorf("failed to create mount ledger dir: %w", err)
	}
	if err := afero.WriteFile(l.fs, l.path, data, 0o644); err != nil {
		return fmt.Errorf("failed to write mount ledger: %w", err)
	}
	return nil
}

// matches reports whether the live mount is the one this entry records.
func (e *mountLedgerEntry) matches(m *mountEntry) bool {
	return sameMountPath(e.Target, m.Mountpoint) && e.Root == m.Root && e.Source == m.Source
}

// find returns our ledger entry for the given live mount, or nil when the
// mount is not one we created.
func (l *mountLedger) find(m *mountEntry) *mountLedgerEntry {
	for i := range l.entries {
		e := &l.entries[i]
		if e.matches(m) {
			return e
		}
	}
	return nil
}

// owns reports whether the given mount entry at target is one we created.
func (l *mountLedger) owns(m *mountEntry) bool {
	return l.find(m) != nil
}

func (l *mountLedger) add(entry *mountLedgerEntry) error {
	l.entries = append(l.entries, *entry)
	return l.save()
}

// remove drops the ledger entry matching the given mount.
func (l *mountLedger) remove(m *mountEntry) {
	l.removeInMemory(m)
	if err := l.save(); err != nil {
		log.Error().Err(err).Msg("profiles: failed to update mount ledger")
	}
}

func (l *mountLedger) removeInMemory(m *mountEntry) {
	kept := l.entries[:0]
	for _, e := range l.entries {
		if e.matches(m) {
			continue
		}
		kept = append(kept, e)
	}
	l.entries = kept
}

// prune drops ledger entries whose mounts no longer exist (e.g. manually
// unmounted while we weren't looking).
func (l *mountLedger) prune(mounts []mountEntry) {
	kept := l.entries[:0]
	for _, e := range l.entries {
		found := false
		for i := range mounts {
			if e.matches(&mounts[i]) {
				found = true
				break
			}
		}
		if found {
			kept = append(kept, e)
		}
	}
	if len(kept) != len(l.entries) {
		l.entries = kept
		if err := l.save(); err != nil {
			log.Error().Err(err).Msg("profiles: failed to prune mount ledger")
		}
	}
}
