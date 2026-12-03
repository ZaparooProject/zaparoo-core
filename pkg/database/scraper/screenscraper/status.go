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
// removed.
func ClearStatus() {
	statusMu.Lock()
	defer statusMu.Unlock()
	lastStatus = nil
}

func recordQuota(now time.Time, q *Quota) {
	statusMu.Lock()
	defer statusMu.Unlock()
	lastStatus = &Status{CheckedAt: now, Quota: *q}
}

func recordError(now time.Time, err error) {
	statusMu.Lock()
	defer statusMu.Unlock()
	st := Status{CheckedAt: now, Error: err.Error()}
	if lastStatus != nil {
		st.Quota = lastStatus.Quota
	}
	lastStatus = &st
}
