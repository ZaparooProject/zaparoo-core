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
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/retroachievements"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/screenscraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/steamgriddb"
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

// verifyRetroAchievementsLogin is replaced in tests.
var verifyRetroAchievementsLogin = func(
	ctx context.Context, baseURL string, login retroachievements.Login,
) error {
	return retroachievements.VerifyLogin(ctx, loginClient, baseURL, login)
}

// verifySteamGridDBLogin is replaced in tests.
var verifySteamGridDBLogin = func(ctx context.Context, baseURL, key string) error {
	return steamgriddb.VerifyLogin(ctx, loginClient, baseURL, key)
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
	if params.Provider != models.AuthLinkProviderScreenScraper &&
		params.Provider != models.AuthLinkProviderRetroAchievements &&
		params.Provider != models.AuthLinkProviderSteamGridDB {
		return nil, models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: unsupported provider")
	}
	username := strings.TrimSpace(params.Username)
	if params.Provider == models.AuthLinkProviderSteamGridDB {
		// SteamGridDB has only an API key, sent as the password.
		username = ""
		params.Password = strings.TrimSpace(params.Password)
		if params.Password == "" {
			return nil, models.ClientErrf(
				models.ErrorCategoryInvalidParams,
				"invalid params: password (the API key) is required",
			)
		}
	} else if username == "" || params.Password == "" {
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

	ctx := env.Context
	if ctx == nil {
		ctx = context.Background()
	}
	resp := models.SettingsAuthLoginResponse{Provider: params.Provider, Username: username}
	var baseURL string
	switch params.Provider {
	case models.AuthLinkProviderRetroAchievements:
		if env.Config.ScraperRetroAchievementsBaseURLInvalid() {
			// The key is meant for the configured server, not the public
			// one an invalid address falls back to.
			return nil, models.ClientErrf(models.ErrorCategoryUnavailable,
				"[scraper.retroachievements] base_url is not a valid server address, so the web API key was not sent")
		}
		baseURL = env.Config.ScraperRetroAchievementsBaseURL()
		err := verifyRetroAchievementsLogin(ctx, baseURL, retroachievements.Login{
			Username: username, Key: params.Password,
		})
		if err != nil {
			return nil, retroAchievementsLoginError(err)
		}
	case models.AuthLinkProviderSteamGridDB:
		if env.Config.ScraperSteamGridDBBaseURLInvalid() {
			// The key is meant for the configured server, not the public
			// one an invalid address falls back to.
			return nil, models.ClientErrf(models.ErrorCategoryUnavailable,
				"[scraper.steamgriddb] base_url is not a valid server address, so the API key was not sent")
		}
		baseURL = env.Config.ScraperSteamGridDBBaseURL()
		if err := verifySteamGridDBLogin(ctx, baseURL, params.Password); err != nil {
			return nil, steamGridDBLoginError(err)
		}
	default:
		baseURL = env.Config.ScraperScreenScraperBaseURL()
		quota, err := verifyScreenScraperLogin(ctx, baseURL, screenscraper.Login{
			Username: username, Password: params.Password,
		})
		if err != nil {
			return nil, screenScraperLoginError(err)
		}
		resp.Quota = screenScraperQuotaModel(&quota)
	}

	if err := env.Config.SaveAuthEntry(baseURL, config.CredentialEntry{
		Username: username, Password: params.Password,
	}); err != nil {
		return nil, fmt.Errorf("failed to save login: %w", err)
	}
	switch params.Provider {
	case models.AuthLinkProviderRetroAchievements:
		retroachievements.RecordLogin(baseURL, time.Now())
	case models.AuthLinkProviderSteamGridDB:
		steamgriddb.RecordLogin(baseURL, time.Now())
	}
	log.Info().Str("provider", params.Provider).Msg("settings.auth.login saved")
	return resp, nil
}

// retroAchievementsLoginError turns a check failure into a client message.
// The retroachievements package keeps URLs and the key out of its errors; a
// transport failure is still reported generically.
func retroAchievementsLoginError(err error) error {
	switch {
	case errors.Is(err, retroachievements.ErrBadLogin):
		return models.ClientErrf(models.ErrorCategoryInvalidParams,
			"RetroAchievements refused the username or web API key")
	case errors.Is(err, retroachievements.ErrInsecureServer):
		return models.ClientErrf(models.ErrorCategoryInvalidParams,
			"the RetroAchievements server address is not secure, so the web API key was not sent")
	case errors.Is(err, retroachievements.ErrBusy), errors.Is(err, retroachievements.ErrRateLimited):
		return models.ClientErrf(models.ErrorCategoryBusy, "RetroAchievements is busy, try again later")
	default:
		log.Warn().Err(err).Msg("settings.auth.login: could not reach RetroAchievements")
		return models.ClientErrf(models.ErrorCategoryUnavailable, "could not reach RetroAchievements")
	}
}

// steamGridDBLoginError turns a check failure into a client message. The
// steamgriddb package keeps URLs and the key out of its errors; a transport
// failure is still reported generically.
func steamGridDBLoginError(err error) error {
	switch {
	case errors.Is(err, steamgriddb.ErrBadLogin):
		return models.ClientErrf(models.ErrorCategoryInvalidParams, "SteamGridDB refused the API key")
	case errors.Is(err, steamgriddb.ErrInsecureServer):
		return models.ClientErrf(models.ErrorCategoryInvalidParams,
			"the SteamGridDB server address is not secure, so the API key was not sent")
	case errors.Is(err, steamgriddb.ErrBusy), errors.Is(err, steamgriddb.ErrRateLimited):
		return models.ClientErrf(models.ErrorCategoryBusy, "SteamGridDB is busy, try again later")
	default:
		log.Warn().Err(err).Msg("settings.auth.login: could not reach SteamGridDB")
		return models.ClientErrf(models.ErrorCategoryUnavailable, "could not reach SteamGridDB")
	}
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
	removed, err := removeLogins(env, env.Config.ScraperScreenScraperBaseURL())
	if err != nil {
		return nil, err
	}
	screenscraper.ClearStatus()
	log.Info().Int("removed", len(removed)).Msg("settings.auth.unlink: screenscraper login removed")
	return models.SettingsAuthUnlinkResponse{Domains: removed}, nil
}

// retroAchievementsAuthStatus reports the saved username without its key.
func retroAchievementsAuthStatus(env *requests.RequestEnv) (any, error) {
	if !canManageLogins(env) {
		return nil, models.ClientErrf(models.ErrorCategoryForbidden, "%w", errLoginAccess)
	}
	st := &models.RetroAchievementsAuthStatus{}
	baseURL := env.Config.ScraperRetroAchievementsBaseURL()
	entry := config.LookupAuth(config.GetAuthCfg(), baseURL)
	if entry != nil && entry.Bearer == "" && entry.LinkedVia == "" &&
		entry.Username != "" && entry.Password != "" {
		st.Set = true
		st.Username = entry.Username
	}
	// A check made against another server says nothing about this login.
	if last, ok := retroachievements.LastStatus(); ok && last.BaseURL == baseURL {
		checked := last.CheckedAt.UTC().Format(time.RFC3339)
		st.CheckedAt = &checked
		st.Error = last.Error
	}
	return models.SettingsAuthStatusResponse{Linked: st.Set, RetroAchievements: st}, nil
}

// unlinkRetroAchievements removes the saved RetroAchievements login.
func unlinkRetroAchievements(env *requests.RequestEnv) (any, error) {
	if !canManageLogins(env) {
		return nil, models.ClientErrf(models.ErrorCategoryForbidden, "%w", errLoginAccess)
	}
	removed, err := removeLogins(env, env.Config.ScraperRetroAchievementsBaseURL())
	if err != nil {
		return nil, err
	}
	retroachievements.ClearStatus()
	log.Info().Int("removed", len(removed)).Msg("settings.auth.unlink: retroachievements login removed")
	return models.SettingsAuthUnlinkResponse{Domains: removed}, nil
}

// steamGridDBAuthStatus reports whether an API key is saved, without it.
func steamGridDBAuthStatus(env *requests.RequestEnv) (any, error) {
	if !canManageLogins(env) {
		return nil, models.ClientErrf(models.ErrorCategoryForbidden, "%w", errLoginAccess)
	}
	st := &models.SteamGridDBAuthStatus{}
	baseURL := env.Config.ScraperSteamGridDBBaseURL()
	entry := config.LookupAuth(config.GetAuthCfg(), baseURL)
	if entry != nil && entry.Bearer == "" && entry.LinkedVia == "" && entry.Password != "" {
		st.Set = true
	}
	// A check made against another server says nothing about this key.
	if last, ok := steamgriddb.LastStatus(); ok && last.BaseURL == baseURL {
		checked := last.CheckedAt.UTC().Format(time.RFC3339)
		st.CheckedAt = &checked
		st.Error = last.Error
	}
	return models.SettingsAuthStatusResponse{Linked: st.Set, SteamGridDB: st}, nil
}

// unlinkSteamGridDB removes the saved SteamGridDB API key.
func unlinkSteamGridDB(env *requests.RequestEnv) (any, error) {
	if !canManageLogins(env) {
		return nil, models.ClientErrf(models.ErrorCategoryForbidden, "%w", errLoginAccess)
	}
	removed, err := removeLogins(env, env.Config.ScraperSteamGridDBBaseURL())
	if err != nil {
		return nil, err
	}
	steamgriddb.ClearStatus()
	log.Info().Int("removed", len(removed)).Msg("settings.auth.unlink: steamgriddb key removed")
	return models.SettingsAuthUnlinkResponse{Domains: removed}, nil
}

// removeLogins removes every username and password login a scraper and its
// status would pick for baseURL, including one saved under a parent URL or
// a bare host, until none is left. A bearer token or an Online link is never
// a scraper login.
func removeLogins(env *requests.RequestEnv, baseURL string) ([]string, error) {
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
	return removed, nil
}
