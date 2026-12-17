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

package retroachievements

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/jonboulle/clockwork"
)

// Status is what the server last said about the saved login, kept in memory
// for settings.auth.status. It never holds a credential.
type Status struct {
	CheckedAt time.Time
	// BaseURL is the server the check was made against, so a status is not
	// reported for a login saved under another server.
	BaseURL string
	// Error is a short, credential-free reason when the last check failed.
	Error string
}

var (
	statusMu   syncutil.RWMutex
	lastStatus *Status
	// statusGen changes whenever the saved login changes. A run records
	// status only under the generation it started with, so a run still
	// working for a removed or replaced login cannot record against the new
	// one.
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

func statusGeneration() uint64 {
	statusMu.RLock()
	defer statusMu.RUnlock()
	return statusGen
}

// RecordLogin records a login VerifyLogin accepted for baseURL, once it is
// saved. Runs still working for the login it replaced record nothing more.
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

// userProfile is the part of API_GetUserProfile the login check reads.
//
//nolint:tagliatelle // the server's field names
type userProfile struct {
	User string `json:"User"`
}

// VerifyLogin checks a username and web API key with one request and
// returns nil when the server accepts them. It records nothing; the caller
// calls RecordLogin once the login is saved.
func VerifyLogin(ctx context.Context, hc *http.Client, baseURL string, login Login) error {
	username := strings.TrimSpace(login.Username)
	if username == "" || login.Key == "" {
		return ErrBadLogin
	}
	c := newClient(hc, clockwork.NewRealClock(), baseURL, "", login.Key, 0)
	var profile userProfile
	err := c.api(ctx, "API_GetUserProfile", url.Values{"u": {username}}, &profile)
	if errors.Is(err, ErrNotFound) {
		// No such user.
		return ErrBadLogin
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(profile.User), username) {
		return ErrBadLogin
	}
	return nil
}
