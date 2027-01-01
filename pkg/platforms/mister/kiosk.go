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
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/spf13/afero"
)

const (
	// mainCommandKiosk is the Main fork's own lock: with it on, nothing on
	// the device opens Main's menu.
	mainCommandKiosk = "kiosk"
	// mainCapabilityKioskSealed is advertised by a Main whose lock also
	// covers the controls that leave a running core without the menu: the
	// keyboard reset combinations, the user button and the console lease.
	mainCapabilityKioskSealed = "kiosk_sealed"
)

var _ platforms.KioskHost = (*Platform)(nil)

// CheckKioskLock implements platforms.KioskHost.
func (*Platform) CheckKioskLock() error {
	return checkMainKiosk(newMainCommands(afero.NewOsFs()))
}

// SetKioskLocked implements platforms.KioskHost. It fails when the running
// Main has no lock, or is between processes; the caller offers it again.
func (*Platform) SetKioskLocked(locked bool) error {
	return setMainKiosk(newMainCommands(afero.NewOsFs()), locked)
}

func setMainKiosk(main *mainCommands, locked bool) error {
	arg := "off"
	if locked {
		arg = "on"
	}
	return main.send(mainCommandKiosk, arg)
}

func checkMainKiosk(main *mainCommands) error {
	if !main.supports(mainCommandKiosk) || !main.supports(mainCapabilityKioskSealed) {
		return platforms.ErrKioskHostTooOld
	}
	return nil
}
