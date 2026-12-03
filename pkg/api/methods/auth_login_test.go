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

package methods

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/screenscraper"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSSPassword = "hunter2-secret"

type loginCall struct {
	baseURL string
	login   screenscraper.Login
}

// stubScreenScraperLogin replaces the login check for one test. Tests using
// it cannot run in parallel: the check and the auth config are globals.
func stubScreenScraperLogin(t *testing.T, err error) *[]loginCall {
	t.Helper()
	calls := &[]loginCall{}
	orig := verifyScreenScraperLogin
	verifyScreenScraperLogin = func(
		_ context.Context, baseURL string, login screenscraper.Login,
	) (screenscraper.Quota, error) {
		*calls = append(*calls, loginCall{baseURL: baseURL, login: login})
		if err != nil {
			return screenscraper.Quota{}, err
		}
		return screenscraper.Quota{
			Username: login.Username, Level: 1, MaxThreads: 1,
			MaxRequestsPerDay: 20000, RequestsToday: 5,
		}, nil
	}
	t.Cleanup(func() { verifyScreenScraperLogin = orig })
	t.Cleanup(config.ClearAuthCfgForTesting)
	t.Cleanup(screenscraper.ClearStatus)
	return calls
}

func newLoginEnv(t *testing.T, params any) requests.RequestEnv {
	t.Helper()
	cfg, err := config.NewConfigWithFs(t.TempDir(), config.BaseDefaults, afero.NewMemMapFs())
	require.NoError(t, err)
	raw, err := json.Marshal(params)
	require.NoError(t, err)
	return requests.RequestEnv{
		Context: context.Background(),
		Config:  cfg,
		IsLocal: true,
		Params:  raw,
	}
}

func loginParams(username, password string) map[string]string {
	return map[string]string{"provider": "screenscraper", "username": username, "password": password}
}

func assertNoPassword(t *testing.T, v any, err error) {
	t.Helper()
	if err != nil {
		assert.NotContains(t, err.Error(), testSSPassword)
	}
	if v != nil {
		out, merr := json.Marshal(v)
		require.NoError(t, merr)
		assert.NotContains(t, string(out), testSSPassword)
	}
}

func TestSettingsAuthLogin_SuccessSaves(t *testing.T) {
	calls := stubScreenScraperLogin(t, nil)
	env := newLoginEnv(t, loginParams(" alice ", testSSPassword))

	result, err := HandleSettingsAuthLogin(env)
	require.NoError(t, err)
	assertNoPassword(t, result, err)
	resp, ok := result.(models.SettingsAuthLoginResponse)
	require.True(t, ok)
	assert.Equal(t, "screenscraper", resp.Provider)
	assert.Equal(t, "alice", resp.Username)
	require.NotNil(t, resp.Quota)
	assert.Equal(t, 20000, resp.Quota.MaxRequestsPerDay)

	require.Len(t, *calls, 1)
	assert.Equal(t, config.DefaultScreenScraperBaseURL, (*calls)[0].baseURL)
	assert.Equal(t, "alice", (*calls)[0].login.Username)

	entry := config.LookupAuth(config.GetAuthCfg(), config.DefaultScreenScraperBaseURL+"/jeuInfos.php")
	require.NotNil(t, entry)
	assert.Equal(t, "alice", entry.Username)
	assert.Equal(t, testSSPassword, entry.Password)
	assert.Empty(t, entry.Bearer)
}

func TestSettingsAuthLogin_UsesConfiguredBaseURL(t *testing.T) {
	calls := stubScreenScraperLogin(t, nil)
	env := newLoginEnv(t, loginParams("alice", testSSPassword))
	env.Config.SetScraperScreenScraperBaseURL("http://127.0.0.1:9/api2")

	_, err := HandleSettingsAuthLogin(env)
	require.NoError(t, err)
	require.Len(t, *calls, 1)
	assert.Equal(t, "http://127.0.0.1:9/api2", (*calls)[0].baseURL)
	assert.NotNil(t, config.LookupAuth(config.GetAuthCfg(), "http://127.0.0.1:9/api2/x"))
	assert.Nil(t, config.LookupAuth(config.GetAuthCfg(), config.DefaultScreenScraperBaseURL))
}

func TestSettingsAuthLogin_FailureSavesNothing(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{err: screenscraper.ErrBadLogin, want: "refused the username or password"},
		{err: screenscraper.ErrNoDevCredentials, want: "cannot use ScreenScraper"},
		{err: fmt.Errorf("%w (ssuserInfos.php)", screenscraper.ErrBusy), want: "busy"},
		{err: screenscraper.ErrDailyQuota, want: "requests for today"},
		{err: errors.New("dial tcp: sspassword=" + testSSPassword), want: "could not reach"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			stubScreenScraperLogin(t, tt.err)
			env := newLoginEnv(t, loginParams("alice", testSSPassword))

			result, err := HandleSettingsAuthLogin(env)
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), tt.want)
			assertNoPassword(t, result, err)
			assert.Empty(t, config.GetAuthCfg())
		})
	}
}

func TestSettingsAuthLogin_RejectsBadParams(t *testing.T) {
	calls := stubScreenScraperLogin(t, nil)
	for name, params := range map[string]any{
		"other provider": map[string]string{"provider": "plex", "username": "a", "password": testSSPassword},
		"no password":    loginParams("alice", ""),
		"no username":    loginParams("  ", testSSPassword),
		"not an object":  []string{testSSPassword},
	} {
		env := newLoginEnv(t, params)
		result, err := HandleSettingsAuthLogin(env)
		require.Error(t, err, name)
		assertNoPassword(t, result, err)
	}
	assert.Empty(t, *calls)
	assert.Empty(t, config.GetAuthCfg())
}

func TestSettingsAuthLogin_Access(t *testing.T) {
	tests := []struct {
		mutate func(*requests.RequestEnv)
		name   string
		allow  bool
	}{
		{name: "loopback", allow: true, mutate: func(*requests.RequestEnv) {}},
		{name: "paired admin", allow: true, mutate: func(e *requests.RequestEnv) {
			e.IsLocal = false
			e.ClientRole = "admin"
		}},
		{name: "paired member", mutate: func(e *requests.RequestEnv) {
			e.IsLocal = false
			e.ClientRole = "member"
		}},
		{name: "legacy LAN", mutate: func(e *requests.RequestEnv) {
			e.IsLocal = false
		}},
		{name: "API key", mutate: func(e *requests.RequestEnv) {
			e.IsLocal = false
			e.APIKeyAuthenticated = true
		}},
		{name: "remote dispatcher", mutate: func(e *requests.RequestEnv) {
			e.IsLocal = false
			e.ClientRole = "remote"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := stubScreenScraperLogin(t, nil)
			env := newLoginEnv(t, loginParams("alice", testSSPassword))
			tt.mutate(&env)

			_, err := HandleSettingsAuthLogin(env)
			if tt.allow {
				require.NoError(t, err)
				assert.Len(t, *calls, 1)
				return
			}
			require.Error(t, err)
			assert.Empty(t, *calls)
			assert.Empty(t, config.GetAuthCfg())

			_, err = HandleSettingsAuthStatus(withLoginParams(t, env, map[string]string{"provider": "screenscraper"}))
			require.Error(t, err, "status is held to the same bar")
			_, err = HandleSettingsAuthUnlink(withLoginParams(t, env, map[string]string{"provider": "screenscraper"}))
			require.Error(t, err, "unlink is held to the same bar")
		})
	}
}

func TestSettingsAuthLogin_RefusedWhileKioskLocked(t *testing.T) {
	calls := stubScreenScraperLogin(t, nil)
	f := newKioskFixture(t)
	f.lockOpen(t)
	require.True(t, f.lock.Locked())

	for _, base := range []requests.RequestEnv{f.local(), f.paired("admin")} {
		env := newLoginEnv(t, loginParams("alice", testSSPassword))
		env.Kiosk = base.Kiosk
		env.IsLocal = base.IsLocal
		env.ClientRole = base.ClientRole

		_, err := HandleSettingsAuthLogin(env)
		require.Error(t, err)
	}
	assert.Empty(t, *calls)
	assert.Empty(t, config.GetAuthCfg())
}

//nolint:gocritic // returns a modified copy
func withLoginParams(t *testing.T, env requests.RequestEnv, params any) requests.RequestEnv {
	t.Helper()
	raw, err := json.Marshal(params)
	require.NoError(t, err)
	env.Params = raw
	return env
}

func TestSettingsAuthStatus_ScreenScraper(t *testing.T) {
	stubScreenScraperLogin(t, nil)
	env := newLoginEnv(t, map[string]string{"provider": "screenscraper"})

	result, err := HandleSettingsAuthStatus(env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsAuthStatusResponse)
	require.True(t, ok)
	require.NotNil(t, resp.ScreenScraper)
	assert.False(t, resp.Linked)
	assert.False(t, resp.ScreenScraper.Set)
	assert.Nil(t, resp.ScreenScraper.CheckedAt)
	assert.Equal(t, screenscraper.HasDevCredentials(), resp.ScreenScraper.DevCredentials)

	require.NoError(t, env.Config.SaveAuthEntry(config.DefaultScreenScraperBaseURL, config.CredentialEntry{
		Username: "alice", Password: testSSPassword,
	}))
	result, err = HandleSettingsAuthStatus(env)
	require.NoError(t, err)
	assertNoPassword(t, result, err)
	resp, ok = result.(models.SettingsAuthStatusResponse)
	require.True(t, ok)
	assert.True(t, resp.Linked)
	assert.True(t, resp.ScreenScraper.Set)
	assert.Equal(t, "alice", resp.ScreenScraper.Username)
}

func TestSettingsAuthStatus_URLProbeUnchanged(t *testing.T) {
	stubScreenScraperLogin(t, nil)
	env := newLoginEnv(t, map[string]string{"url": "https://api.zaparoo.com"})
	env.IsLocal = false

	result, err := HandleSettingsAuthStatus(env)
	require.NoError(t, err)
	resp, ok := result.(models.SettingsAuthStatusResponse)
	require.True(t, ok)
	assert.Nil(t, resp.ScreenScraper)
	assert.False(t, resp.Linked)

	_, err = HandleSettingsAuthStatus(withLoginParams(t, env, map[string]string{"provider": "nope"}))
	require.Error(t, err)
}

func TestSettingsAuthUnlink_ScreenScraper(t *testing.T) {
	stubScreenScraperLogin(t, nil)
	env := newAuthUnlinkTestEnv(t)
	t.Cleanup(screenscraper.ClearStatus)

	require.NoError(t, env.Config.SaveAuthEntry(config.DefaultScreenScraperBaseURL, config.CredentialEntry{
		Username: "alice", Password: testSSPassword,
	}))
	// The Online link must survive a ScreenScraper unlink.
	require.NoError(t, env.Config.SaveAuthEntry("https://api.zaparoo.com",
		config.CredentialEntry{Bearer: "b1", LinkedVia: "https://api.zaparoo.com"}))

	result, err := HandleSettingsAuthUnlink(withLoginParams(t, env, map[string]string{"provider": "screenscraper"}))
	require.NoError(t, err)
	resp, ok := result.(models.SettingsAuthUnlinkResponse)
	require.True(t, ok)
	assert.Equal(t, []string{config.DefaultScreenScraperBaseURL}, resp.Domains)

	creds := config.GetAuthCfg()
	require.Len(t, creds, 1)
	assert.Equal(t, "b1", creds["https://api.zaparoo.com"].Bearer)
	_, ok = screenscraper.LastStatus()
	assert.False(t, ok)

	_, err = HandleSettingsAuthUnlink(withLoginParams(t, env, map[string]string{"provider": "nope"}))
	require.Error(t, err)
}

func TestSettingsAuthUnlink_ScreenScraperParentAndHostEntries(t *testing.T) {
	stubScreenScraperLogin(t, nil)
	env := newAuthUnlinkTestEnv(t)
	t.Cleanup(screenscraper.ClearStatus)

	base, err := url.Parse(config.DefaultScreenScraperBaseURL)
	require.NoError(t, err)
	parent := base.Scheme + "://" + base.Host
	// Status and the scraper pick a login saved under a parent URL or a bare
	// host just as they pick one under the base URL, so unlink removes them.
	for _, key := range []string{parent, base.Host} {
		require.NoError(t, env.Config.SaveAuthEntry(key, config.CredentialEntry{
			Username: "alice", Password: testSSPassword,
		}))
	}
	require.NoError(t, env.Config.SaveAuthEntry("https://other.example", config.CredentialEntry{
		Username: "bob", Password: "other",
	}))

	result, err := HandleSettingsAuthUnlink(withLoginParams(t, env, map[string]string{"provider": "screenscraper"}))
	require.NoError(t, err)
	resp, ok := result.(models.SettingsAuthUnlinkResponse)
	require.True(t, ok)
	assert.ElementsMatch(t, []string{parent, base.Host}, resp.Domains)
	assert.Nil(t, config.LookupAuth(config.GetAuthCfg(), config.DefaultScreenScraperBaseURL))
	assert.Contains(t, config.GetAuthCfg(), "https://other.example")

	status, err := HandleSettingsAuthStatus(withLoginParams(t, env, map[string]string{"provider": "screenscraper"}))
	require.NoError(t, err)
	statusResp, ok := status.(models.SettingsAuthStatusResponse)
	require.True(t, ok)
	assert.False(t, statusResp.Linked)
}

func TestSettingsAuthUnlink_OnlineLeavesScreenScraperLogin(t *testing.T) {
	stubScreenScraperLogin(t, nil)
	env := newAuthUnlinkTestEnv(t)

	require.NoError(t, env.Config.SaveAuthEntry(config.DefaultScreenScraperBaseURL, config.CredentialEntry{
		Username: "alice", Password: testSSPassword,
	}))
	_, err := HandleSettingsAuthUnlink(withLoginParams(t, env, map[string]string{}))
	require.NoError(t, err)
	assert.NotNil(t, config.LookupAuth(config.GetAuthCfg(), config.DefaultScreenScraperBaseURL))
}
