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
	"errors"
	"fmt"
)

// ErrKioskHostTooOld refuses kiosk mode on a device whose host software has
// a menu Zaparoo can lock, but is running a version that cannot do it.
var ErrKioskHostTooOld = errors.New("kiosk mode needs a newer version of MiSTer Main")

// KioskHost is implemented by a platform that has a lock of its own to keep
// in step with Core's.
type KioskHost interface {
	// CheckKioskLock returns an error when the host software running now
	// cannot lock the device.
	CheckKioskLock() error
	// SetKioskLocked brings the host's own lock in line with Core's. It is
	// called on every change and again whenever the host may have lost it,
	// so it must be safe to repeat.
	SetKioskLocked(locked bool) error
}

// CheckKioskLock reports whether kiosk mode can be turned on for pl. A
// platform with no lock of its own always passes: Core's lock is the whole
// of it there.
func CheckKioskLock(pl Platform) error {
	host, ok := pl.(KioskHost)
	if !ok {
		return nil
	}
	if err := host.CheckKioskLock(); err != nil {
		return fmt.Errorf("check host kiosk lock: %w", err)
	}
	return nil
}

// SetKioskLocked passes Core's lock position to a platform that has a lock
// of its own, and does nothing for one that has none.
func SetKioskLocked(pl Platform, locked bool) error {
	host, ok := pl.(KioskHost)
	if !ok {
		return nil
	}
	if err := host.SetKioskLocked(locked); err != nil {
		return fmt.Errorf("set host kiosk lock: %w", err)
	}
	return nil
}
