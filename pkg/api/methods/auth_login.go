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
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/permissions"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/screenscraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
	"github.com/rs/zerolog/log"
)

// maxLoginFieldLen bounds a username or password sent to settings.auth.login.
const maxLoginFieldLen = 256

// loginClient checks logins. It does not retry: a refused login must not be
// sent again, and the server counts failed requests against the account.
var loginClient = &http.Client{
	Timeout:   30 * time.Second,
	Transport: useragent.Transport(nil),
}

// verifyScreenScraperLogin is replaced in tests.
var verifyScreenScraperLogin = func(
	ctx context.Context, baseURL string, login screenscraper.Login,
) (screenscraper.Quota, error) {
	return screenscraper.VerifyLogin(ctx, loginClient, baseURL, login)
}

var errLoginAccess = errors.New(
	"service logins can only be managed from the device itself or a paired admin client, " +
		"and the device must be unlocked")

// canManageLogins reports whether the request may save or read a service
// login: loopback, or a paired admin over an encrypted session, and never
// while the kiosk lock is on. API keys, legacy clients and the remote
// dispatcher are refused.
func canManageLogins(env *requests.RequestEnv) bool {
	if env.Kiosk.Locked() {
		return false
	}
	switch requestGrant(env).Access() {
	case permissions.AccessLocalhost:
		return true
	case permissions.AccessAdmin:
		return permissions.Role(env.ClientRole) == permissions.RoleAdmin
	default:
		return false
	}
}

// HandleSettingsAuthLogin checks a username and password against the service
// and saves them to auth.toml only when the service accepts them.
//
//nolint:gocritic // single-use parameter in API handler
func HandleSettingsAuthLogin(env requests.RequestEnv) (any, error) {
	if !canManageLogins(&env) {
		return nil, models.ClientErrf(models.ErrorCategoryForbidden, "%w", errLoginAccess)
	}
	var params models.SettingsAuthLoginParams
	if len(env.Params) == 0 {
		return nil, models.ClientErrf(
			models.ErrorCategoryInvalidParams,
			"invalid params: provider, username and password are required",
		)
	}
	// The raw params hold the password, so neither they nor the decode
	// error are logged or returned.
	if err := json.Unmarshal(env.Params, &params); err != nil {
		return nil, models.ClientErrf(
			models.ErrorCategoryInvalidParams,
			"invalid params: expected provider, username and password",
		)
	}
	if params.Provider != models.AuthLinkProviderScreenScraper {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: unsupported provider")
	}
	username := strings.TrimSpace(params.Username)
	if username == "" || params.Password == "" {
		return nil, models.ClientErrf(
			models.ErrorCategoryInvalidParams,
			"invalid params: username and password are required",
		)
	}
	if len(username) > maxLoginFieldLen || len(params.Password) > maxLoginFieldLen {
		return nil, models.ClientErrf(
			models.ErrorCategoryInvalidParams,
			"invalid params: username or password too long",
		)
	}

	baseURL := env.Config.ScraperScreenScraperBaseURL()
	ctx := env.Context
	if ctx == nil {
		ctx = context.Background()
	}
	quota, err := verifyScreenScraperLogin(ctx, baseURL, screenscraper.Login{
		Username: username, Password: params.Password,
	})
	if err != nil {
		return nil, screenScraperLoginError(err)
	}

	if err := env.Config.SaveAuthEntry(baseURL, config.CredentialEntry{
		Username: username, Password: params.Password,
	}); err != nil {
		return nil, fmt.Errorf("failed to save login: %w", err)
	}
	log.Info().Str("provider", params.Provider).Msg("settings.auth.login saved")
	return models.SettingsAuthLoginResponse{
		Provider: params.Provider,
		Username: username,
		Quota:    screenScraperQuotaModel(&quota),
	}, nil
}

// screenScraperLoginError turns a check failure into a client message. The
// screenscraper package keeps URLs and credentials out of its errors; a
// transport failure is still reported generically.
func screenScraperLoginError(err error) error {
	switch {
	case errors.Is(err, screenscraper.ErrBadLogin):
		return models.ClientErrf(models.ErrorCategoryInvalidParams, "ScreenScraper refused the username or password")
	case errors.Is(err, screenscraper.ErrNoDevCredentials):
		return models.ClientErrf(models.ErrorCategoryUnsupported, "this build of Core cannot use ScreenScraper")
	case errors.Is(err, screenscraper.ErrBadDevCredentials),
		errors.Is(err, screenscraper.ErrBlacklisted):
		return models.ClientErrf(
			models.ErrorCategoryUnavailable,
			"ScreenScraper refused this version of Core, update Core",
		)
	case errors.Is(err, screenscraper.ErrBusy), errors.Is(err, screenscraper.ErrAPIClosed),
		errors.Is(err, screenscraper.ErrRateLimited):
		return models.ClientErrf(models.ErrorCategoryBusy, "ScreenScraper is busy, try again later")
	case errors.Is(err, screenscraper.ErrDailyQuota), errors.Is(err, screenscraper.ErrTooManyUnknown):
		return models.ClientErrf(
			models.ErrorCategoryUnavailable,
			"the ScreenScraper account has used its requests for today",
		)
	default:
		log.Warn().Err(err).Msg("settings.auth.login: could not reach ScreenScraper")
		return models.ClientErrf(models.ErrorCategoryUnavailable, "could not reach ScreenScraper")
	}
}

func screenScraperQuotaModel(q *screenscraper.Quota) *models.ScreenScraperQuota {
	return &models.ScreenScraperQuota{
		Level:             q.Level,
		MaxThreads:        q.MaxThreads,
		MaxRequestsPerMin: q.MaxRequestsPerMin,
		MaxRequestsPerDay: q.MaxRequestsPerDay,
		RequestsToday:     q.RequestsToday,
		MaxFailedPerDay:   q.MaxFailedPerDay,
		FailedToday:       q.FailedToday,
	}
}

// screenScraperAuthStatus reports the saved login without its password.
func screenScraperAuthStatus(env *requests.RequestEnv) (any, error) {
	if !canManageLogins(env) {
		return nil, models.ClientErrf(models.ErrorCategoryForbidden, "%w", errLoginAccess)
	}
	st := &models.ScreenScraperAuthStatus{DevCredentials: screenscraper.HasDevCredentials()}
	entry := config.LookupAuth(config.GetAuthCfg(), env.Config.ScraperScreenScraperBaseURL())
	if entry != nil && entry.Username != "" && entry.Password != "" {
		st.Set = true
		st.Username = entry.Username
	}
	if last, ok := screenscraper.LastStatus(); ok {
		checked := last.CheckedAt.UTC().Format(time.RFC3339)
		st.CheckedAt = &checked
		st.Error = last.Error
		if last.Quota.MaxRequestsPerDay > 0 || last.Quota.Username != "" {
			st.Quota = screenScraperQuotaModel(&last.Quota)
		}
	}
	return models.SettingsAuthStatusResponse{Linked: st.Set, ScreenScraper: st}, nil
}

// unlinkScreenScraper removes the saved ScreenScraper login.
func unlinkScreenScraper(env *requests.RequestEnv) (any, error) {
	if !canManageLogins(env) {
		return nil, models.ClientErrf(models.ErrorCategoryForbidden, "%w", errLoginAccess)
	}
	baseURL := env.Config.ScraperScreenScraperBaseURL()
	// Remove every login the scraper and status would pick, including one
	// saved under a parent URL or a bare host, until none is left. A bearer
	// token or an Online link is never a ScreenScraper login.
	creds := maps.Clone(config.GetAuthCfg())
	removed := []string{}
	for {
		domain, stored := config.LookupAuthKey(creds, baseURL)
		if stored == nil || stored.Bearer != "" || stored.LinkedVia != "" {
			break
		}
		removed = append(removed, domain)
		delete(creds, domain)
	}
	if len(removed) > 0 {
		if err := env.Config.DeleteAuthEntries(removed); err != nil {
			return nil, fmt.Errorf("failed to remove login: %w", err)
		}
	}
	screenscraper.ClearStatus()
	log.Info().Int("removed", len(removed)).Msg("settings.auth.unlink: screenscraper login removed")
	return models.SettingsAuthUnlinkResponse{Domains: removed}, nil
}
