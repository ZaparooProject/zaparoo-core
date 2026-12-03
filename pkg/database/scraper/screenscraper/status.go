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

package screenscraper

import (
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// Status is the last quota the server reported, kept in memory for
// settings.auth.status. It never holds a credential.
type Status struct {
	CheckedAt time.Time
	// Error is a short, credential-free reason when the last check failed.
	Error string
	Quota Quota
}

var (
	statusMu   syncutil.RWMutex
	lastStatus *Status
	// statusGen changes whenever the saved login changes. A run records
	// status only under the generation it started with, so a run still
	// working for a removed or replaced login cannot bring its quota back.
	statusGen uint64
)

// LastStatus returns the last recorded status, if any.
func LastStatus() (Status, bool) {
	statusMu.RLock()
	defer statusMu.RUnlock()
	if lastStatus == nil {
		return Status{}, false
	}
	return *lastStatus, true
}

// ClearStatus forgets the recorded status, such as when the login is
// removed. Runs that started before it record nothing more.
func ClearStatus() {
	statusMu.Lock()
	defer statusMu.Unlock()
	lastStatus = nil
	statusGen++
}

// statusGeneration is the generation a run records its status under.
func statusGeneration() uint64 {
	statusMu.RLock()
	defer statusMu.RUnlock()
	return statusGen
}

// recordNewLogin starts a generation for a login that was just checked and
// records its quota, so earlier runs record nothing more.
func recordNewLogin(now time.Time, q *Quota) {
	statusMu.Lock()
	defer statusMu.Unlock()
	statusGen++
	lastStatus = &Status{CheckedAt: now, Quota: *q}
}

func recordQuota(now time.Time, gen uint64, q *Quota) {
	statusMu.Lock()
	defer statusMu.Unlock()
	if gen != statusGen {
		return
	}
	lastStatus = &Status{CheckedAt: now, Quota: *q}
}

func recordError(now time.Time, gen uint64, err error) {
	statusMu.Lock()
	defer statusMu.Unlock()
	if gen != statusGen {
		return
	}
	st := Status{CheckedAt: now, Error: err.Error()}
	if lastStatus != nil {
		st.Quota = lastStatus.Quota
	}
	lastStatus = &st
}
