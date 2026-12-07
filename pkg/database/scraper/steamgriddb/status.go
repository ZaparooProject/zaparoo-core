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
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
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
// when the server accepts it. Any refusal is an error, a 404 included, so a
// wrong base path does not pass. It records nothing; the caller calls
// RecordLogin once the key is saved.
func VerifyLogin(ctx context.Context, hc *http.Client, baseURL, key string) error {
	if strings.TrimSpace(key) == "" {
		return ErrBadLogin
	}
	c := newClient(hc, clockwork.NewRealClock(), baseURL, "", key, 0)
	_, err := c.api(ctx, "/search/autocomplete/tetris", "search", nil)
	return err
}

// keyEntry reports whether a saved login has the shape of a SteamGridDB
// key: a password with no username, bearer token or Online link.
func keyEntry(e *config.CredentialEntry) bool {
	return e != nil && e.Password != "" && e.Username == "" && e.Bearer == "" && e.LinkedVia == ""
}

// SavedKeyDomains returns the auth.toml entries holding a SteamGridDB key
// that applies to baseURL, the most specific first. Other logins for the same
// host, such as a bearer token or a username and password, are passed over.
func SavedKeyDomains(creds map[string]config.CredentialEntry, baseURL string) []string {
	creds = maps.Clone(creds)
	var out []string
	for {
		domain, entry := config.LookupAuthKey(creds, baseURL)
		if entry == nil {
			break
		}
		if keyEntry(entry) {
			out = append(out, domain)
		}
		delete(creds, domain)
	}
	slices.SortStableFunc(out, func(a, b string) int { return len(b) - len(a) })
	return out
}

// SavedKey returns the SteamGridDB key saved for baseURL, or "".
func SavedKey(creds map[string]config.CredentialEntry, baseURL string) string {
	domains := SavedKeyDomains(creds, baseURL)
	if len(domains) == 0 {
		return ""
	}
	return creds[domains[0]].Password
}
