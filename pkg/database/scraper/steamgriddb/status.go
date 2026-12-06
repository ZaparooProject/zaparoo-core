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

package steamgriddb

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/jonboulle/clockwork"
)

// Status is what the server last said about the saved key, kept in memory
// for settings.auth.status. It never holds a credential.
type Status struct {
	CheckedAt time.Time
	// BaseURL is the server the check was made against, so a status is not
	// reported for a key saved under another server.
	BaseURL string
	// Error is a short, credential-free reason when the last check failed.
	Error string
}

var (
	statusMu   syncutil.RWMutex
	lastStatus *Status
	// statusGen changes whenever the saved key changes. A run records status
	// only under the generation it started with, so a run still working for
	// a removed or replaced key cannot record against the new one.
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

// ClearStatus forgets the recorded status, such as when the key is removed.
// Runs that started before it record nothing more.
func ClearStatus() {
	statusMu.Lock()
	defer statusMu.Unlock()
	lastStatus = nil
	statusGen++
}

func statusGeneration() uint64 {
	statusMu.RLock()
	defer statusMu.RUnlock()
	return statusGen
}

// RecordLogin records a key VerifyLogin accepted for baseURL, once it is
// saved. Runs still working for the key it replaced record nothing more.
func RecordLogin(baseURL string, now time.Time) {
	statusMu.Lock()
	defer statusMu.Unlock()
	statusGen++
	lastStatus = &Status{CheckedAt: now, BaseURL: strings.TrimRight(baseURL, "/")}
}

func recordStatus(now time.Time, gen uint64, baseURL string, err error) {
	statusMu.Lock()
	defer statusMu.Unlock()
	if gen != statusGen {
		return
	}
	st := Status{CheckedAt: now, BaseURL: baseURL}
	if err != nil {
		st.Error = err.Error()
	}
	lastStatus = &st
}

// VerifyLogin checks an API key with one search request and returns nil
// when the server accepts it. It records nothing; the caller calls
// RecordLogin once the key is saved.
func VerifyLogin(ctx context.Context, hc *http.Client, baseURL, key string) error {
	if strings.TrimSpace(key) == "" {
		return ErrBadLogin
	}
	c := newClient(hc, clockwork.NewRealClock(), baseURL, "", key, 0)
	_, err := c.search(ctx, "zaparoo")
	return err
}
