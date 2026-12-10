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
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/userdb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestHandleRunRestReturnsWhenServiceContextCancelled(t *testing.T) {
	t.Parallel()

	cfg := &config.Instance{}
	platform := mocks.NewMockPlatform()
	platform.SetupBasicMock()
	st, _ := state.NewState(platform, "test-boot-uuid")
	st.StopService()

	tokenQueue := make(chan *tokens.Token)
	router := chi.NewRouter()
	router.Get("/run/*", HandleRunRest(cfg, st, tokenQueue))

	req := httptest.NewRequestWithContext(
		context.Background(), http.MethodGet, "/run/SNES/Super%20Metroid.sfc", http.NoBody,
	)
	req.RemoteAddr = "127.0.0.1:1234"
	recorder := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		router.ServeHTTP(recorder, req)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("REST run handler blocked on token queue after service cancellation")
	}
	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
}

// Literal parentheses make net/url preserve RawPath, so chi returns an
// encoded wildcard even though URL.Path is already decoded.
func TestHandleRunRestDecodesPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		requestPath string
		remoteAddr  string
		allowRun    string
		wantText    string
	}{
		{
			name:        "plain path with encoded space",
			requestPath: "/run/SNES/Super%20Metroid.sfc",
			wantText:    "SNES/Super Metroid.sfc",
		},
		{
			name:        "path with parentheses and encoded space",
			requestPath: "/run/_Arcade/Youjyuden%20(JP).mra",
			wantText:    "_Arcade/Youjyuden (JP).mra",
		},
		{
			name:        "literal percent escape is not decoded twice",
			requestPath: "/run/_Arcade/Percent%2520Name.mra",
			wantText:    "_Arcade/Percent%20Name.mra",
		},
		{
			name:        "decoded path is used for remote authorization",
			requestPath: "/run/_Arcade/Youjyuden%20(JP).mra",
			remoteAddr:  "192.0.2.1:1234",
			allowRun:    "[service]\nallow_run = ['\\*\\*launch:_Arcade/Youjyuden \\(JP\\)\\.mra']",
			wantText:    "_Arcade/Youjyuden (JP).mra",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := &config.Instance{}
			if tt.allowRun != "" {
				require.NoError(t, cfg.LoadTOML(tt.allowRun))
			}

			platform := mocks.NewMockPlatform()
			platform.SetupBasicMock()
			st, _ := state.NewState(platform, "test-boot-uuid")
			t.Cleanup(st.StopService)

			tokenQueue := make(chan *tokens.Token, 1)
			router := chi.NewRouter()
			router.Get("/run/*", HandleRunRest(cfg, st, tokenQueue))

			req := httptest.NewRequestWithContext(
				context.Background(), http.MethodGet, tt.requestPath, http.NoBody,
			)
			req.RemoteAddr = tt.remoteAddr
			if req.RemoteAddr == "" {
				req.RemoteAddr = "127.0.0.1:1234"
			}
			recorder := httptest.NewRecorder()

			router.ServeHTTP(recorder, req)

			require.Equal(t, http.StatusOK, recorder.Code)
			select {
			case token := <-tokenQueue:
				assert.Equal(t, tt.wantText, token.Text)
				assert.Nil(t, token.Completion, "REST run stays fire-and-forget")
			default:
				t.Fatal("REST run handler did not send token to queue")
			}
		})
	}
}

func TestHandleRunRestRejectsMalformedEscapedPath(t *testing.T) {
	t.Parallel()

	platform := mocks.NewMockPlatform()
	platform.SetupBasicMock()
	st, _ := state.NewState(platform, "test-boot-uuid")
	t.Cleanup(st.StopService)

	tokenQueue := make(chan *tokens.Token, 1)
	handler := HandleRunRest(&config.Instance{}, st, tokenQueue)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/run/invalid", http.NoBody)
	req.URL.RawPath = "/run/%ZZ"

	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("*", "%ZZ")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	select {
	case token := <-tokenQueue:
		t.Fatalf("REST run handler queued malformed token: %q", token.Text)
	default:
	}
}

// The REST path hands its text to IsRunAllowed, which parses it, so the
// length bound has to apply before that and before the token is queued.
func TestHandleRunRestRejectsOversizedScript(t *testing.T) {
	t.Parallel()

	platform := mocks.NewMockPlatform()
	platform.SetupBasicMock()
	st, notifCh := state.NewState(platform, "test-boot-uuid")
	t.Cleanup(st.StopService)

	tokenQueue := make(chan *tokens.Token, 1)
	router := chi.NewRouter()
	router.Get("/run/*", HandleRunRest(&config.Instance{}, st, tokenQueue))

	oversized := strings.Repeat("A", zapscript.MaxScriptLength+1)
	req := httptest.NewRequestWithContext(
		context.Background(), http.MethodGet, "/run/"+oversized, http.NoBody,
	)
	req.RemoteAddr = "127.0.0.1:1234"
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, req)

	assert.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)
	select {
	case token := <-tokenQueue:
		t.Fatalf("REST run handler queued an over-long token: %d bytes", len(token.Text))
	default:
	}
	failed := nextRunFailed(t, notifCh)
	assert.Equal(t, models.ErrorCategoryInvalidScript, failed.Category)
	assert.Empty(t, failed.Script)
}

func TestHandleRunReturnsWhenRequestContextCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	platform := mocks.NewMockPlatform()
	platform.SetupBasicMock()
	st, _ := state.NewState(platform, "test-boot-uuid")

	env := requests.RequestEnv{
		Context:    ctx,
		State:      st,
		TokenQueue: make(chan *tokens.Token),
		Params:     []byte(`"SNES/Super Metroid.sfc"`),
	}

	done := make(chan error, 1)
	go func() {
		_, err := HandleRun(env)
		done <- err
	}()

	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("run handler blocked on token queue after request cancellation")
	}
}

func TestValidateAddMappingParams(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		errorMsg  string
		params    models.AddMappingParams
		wantError bool
	}{
		{
			name: "valid complete params - exact match",
			params: models.AddMappingParams{
				Label:    "test mapping",
				Type:     userdb.MappingTypeID,
				Match:    userdb.MatchTypeExact,
				Pattern:  "test_pattern",
				Override: "test_override",
				Enabled:  true,
			},
			wantError: false,
		},
		{
			name: "valid complete params - partial match",
			params: models.AddMappingParams{
				Label:    "test mapping",
				Type:     userdb.MappingTypeValue,
				Match:    userdb.MatchTypePartial,
				Pattern:  "test_pattern",
				Override: "test_override",
				Enabled:  true,
			},
			wantError: false,
		},
		{
			name: "valid complete params - regex match",
			params: models.AddMappingParams{
				Label:    "test mapping",
				Type:     userdb.MappingTypeData,
				Match:    userdb.MatchTypeRegex,
				Pattern:  "^test.*pattern$",
				Override: "test_override",
				Enabled:  false,
			},
			wantError: false,
		},
		{
			name: "valid regex pattern - complex",
			params: models.AddMappingParams{
				Label:    "complex regex",
				Type:     userdb.MappingTypeID,
				Match:    userdb.MatchTypeRegex,
				Pattern:  "^[a-zA-Z0-9]+(\\.[a-zA-Z0-9]+)*$",
				Override: "test",
				Enabled:  true,
			},
			wantError: false,
		},
		{
			name: "invalid mapping type",
			params: models.AddMappingParams{
				Label:    "test mapping",
				Type:     "invalid_type",
				Match:    userdb.MatchTypeExact,
				Pattern:  "test_pattern",
				Override: "test_override",
				Enabled:  true,
			},
			wantError: true,
			errorMsg:  "type must be one of",
		},
		{
			name: "invalid match type",
			params: models.AddMappingParams{
				Label:    "test mapping",
				Type:     userdb.MappingTypeID,
				Match:    "invalid_match",
				Pattern:  "test_pattern",
				Override: "test_override",
				Enabled:  true,
			},
			wantError: true,
			errorMsg:  "match must be one of",
		},
		{
			name: "empty pattern",
			params: models.AddMappingParams{
				Label:    "test mapping",
				Type:     userdb.MappingTypeID,
				Match:    userdb.MatchTypeExact,
				Pattern:  "",
				Override: "test_override",
				Enabled:  true,
			},
			wantError: true,
			errorMsg:  "pattern is required",
		},
		{
			name: "invalid regex pattern - unclosed bracket",
			params: models.AddMappingParams{
				Label:    "test mapping",
				Type:     userdb.MappingTypeID,
				Match:    userdb.MatchTypeRegex,
				Pattern:  "[abc",
				Override: "test_override",
				Enabled:  true,
			},
			wantError: true,
			errorMsg:  "invalid regex pattern",
		},
		{
			name: "invalid regex pattern - unclosed parenthesis",
			params: models.AddMappingParams{
				Label:    "test mapping",
				Type:     userdb.MappingTypeValue,
				Match:    userdb.MatchTypeRegex,
				Pattern:  "(test",
				Override: "test_override",
				Enabled:  true,
			},
			wantError: true,
			errorMsg:  "invalid regex pattern",
		},
		{
			name: "invalid regex pattern - invalid repetition",
			params: models.AddMappingParams{
				Label:    "test mapping",
				Type:     userdb.MappingTypeData,
				Match:    userdb.MatchTypeRegex,
				Pattern:  "*invalid",
				Override: "test_override",
				Enabled:  true,
			},
			wantError: true,
			errorMsg:  "invalid regex pattern",
		},
		{
			name: "valid empty override",
			params: models.AddMappingParams{
				Label:    "test mapping",
				Type:     userdb.MappingTypeID,
				Match:    userdb.MatchTypeExact,
				Pattern:  "test_pattern",
				Override: "",
				Enabled:  true,
			},
			wantError: false,
		},
		{
			name: "valid special characters in pattern - non-regex",
			params: models.AddMappingParams{
				Label:    "special chars",
				Type:     userdb.MappingTypeValue,
				Match:    userdb.MatchTypeExact,
				Pattern:  "test[bracket](paren){brace}.dot*star+plus?question",
				Override: "test",
				Enabled:  true,
			},
			wantError: false,
		},
		{
			name: "valid unicode pattern - non-regex",
			params: models.AddMappingParams{
				Label:    "unicode test",
				Type:     userdb.MappingTypeID,
				Match:    userdb.MatchTypePartial,
				Pattern:  "测试日本語🎮", //nolint:gosmopolitan // Intentional unicode test
				Override: "test",
				Enabled:  true,
			},
			wantError: false,
		},
		{
			name: "valid unicode regex pattern",
			params: models.AddMappingParams{
				Label:    "unicode regex",
				Type:     userdb.MappingTypeData,
				Match:    userdb.MatchTypeRegex,
				Pattern:  "^[测试日本語🎮]+$", //nolint:gosmopolitan // Intentional unicode test
				Override: "test",
				Enabled:  true,
			},
			wantError: false,
		},
		{
			name: "boundary test - very long pattern",
			params: models.AddMappingParams{
				Label:    "long pattern",
				Type:     userdb.MappingTypeValue,
				Match:    userdb.MatchTypeExact,
				Pattern:  "a" + string(make([]byte, 1000)),
				Override: "test",
				Enabled:  true,
			},
			wantError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Validate struct tags
			err := validation.DefaultValidator.Validate(&tt.params)
			// Also validate regex pattern if match type is regex and struct validation passed
			if err == nil && tt.params.Match == userdb.MatchTypeRegex {
				err = validation.ValidateRegexPattern(tt.params.Pattern)
			}

			if tt.wantError {
				require.Error(t, err, "Expected error for test case: %s", tt.name)
				if tt.errorMsg != "" {
					assert.Contains(t, err.Error(), tt.errorMsg, "Error message should contain expected text")
				}
			} else {
				assert.NoError(t, err, "Expected no error for test case: %s", tt.name)
			}
		})
	}
}

func TestValidateUpdateMappingParams(t *testing.T) {
	t.Parallel()

	// Helper function to create string pointers
	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }

	tests := []struct {
		params    models.UpdateMappingParams
		name      string
		errorMsg  string
		wantError bool
	}{
		{
			name: "valid partial update - label only",
			params: models.UpdateMappingParams{
				ID:    1,
				Label: strPtr("updated label"),
			},
			wantError: false,
		},
		{
			name: "valid partial update - enabled only",
			params: models.UpdateMappingParams{
				ID:      1,
				Enabled: boolPtr(false),
			},
			wantError: false,
		},
		{
			name: "valid partial update - type only",
			params: models.UpdateMappingParams{
				ID:   1,
				Type: strPtr(userdb.MappingTypeValue),
			},
			wantError: false,
		},
		{
			name: "valid partial update - match only",
			params: models.UpdateMappingParams{
				ID:    1,
				Match: strPtr(userdb.MatchTypePartial),
			},
			wantError: false,
		},
		{
			name: "valid partial update - pattern only",
			params: models.UpdateMappingParams{
				ID:      1,
				Pattern: strPtr("new_pattern"),
			},
			wantError: false,
		},
		{
			name: "valid partial update - override only",
			params: models.UpdateMappingParams{
				ID:       1,
				Override: strPtr("new_override"),
			},
			wantError: false,
		},
		{
			name: "valid complete update",
			params: models.UpdateMappingParams{
				ID:       1,
				Label:    strPtr("updated mapping"),
				Enabled:  boolPtr(true),
				Type:     strPtr(userdb.MappingTypeData),
				Match:    strPtr(userdb.MatchTypeRegex),
				Pattern:  strPtr("^test.*$"),
				Override: strPtr("updated_override"),
			},
			wantError: false,
		},
		{
			name: "valid regex pattern update",
			params: models.UpdateMappingParams{
				ID:      1,
				Match:   strPtr(userdb.MatchTypeRegex),
				Pattern: strPtr("^[a-zA-Z0-9]+\\.(jpg|png|gif)$"),
			},
			wantError: false,
		},
		{
			name: "all fields nil",
			params: models.UpdateMappingParams{
				ID: 1,
			},
			wantError: true,
			errorMsg:  "at least one field must be provided",
		},
		{
			name: "invalid type",
			params: models.UpdateMappingParams{
				ID:   1,
				Type: strPtr("invalid_type"),
			},
			wantError: true,
			errorMsg:  "type must be one of",
		},
		{
			name: "invalid match type",
			params: models.UpdateMappingParams{
				ID:    1,
				Match: strPtr("invalid_match"),
			},
			wantError: true,
			errorMsg:  "match must be one of",
		},
		{
			name: "empty pattern",
			params: models.UpdateMappingParams{
				ID:      1,
				Pattern: strPtr(""),
			},
			wantError: true,
			errorMsg:  "pattern must be at least 1",
		},
		{
			name: "invalid regex pattern with regex match",
			params: models.UpdateMappingParams{
				ID:      1,
				Match:   strPtr(userdb.MatchTypeRegex),
				Pattern: strPtr("[abc"),
			},
			wantError: true,
			errorMsg:  "invalid regex pattern",
		},
		{
			name: "invalid regex pattern - unclosed parenthesis",
			params: models.UpdateMappingParams{
				ID:      1,
				Match:   strPtr(userdb.MatchTypeRegex),
				Pattern: strPtr("(test"),
			},
			wantError: true,
			errorMsg:  "invalid regex pattern",
		},
		{
			name: "invalid regex pattern - invalid repetition",
			params: models.UpdateMappingParams{
				ID:      1,
				Match:   strPtr(userdb.MatchTypeRegex),
				Pattern: strPtr("*invalid"),
			},
			wantError: true,
			errorMsg:  "invalid regex pattern",
		},
		{
			name: "valid empty override update",
			params: models.UpdateMappingParams{
				ID:       1,
				Override: strPtr(""),
			},
			wantError: false,
		},
		{
			name: "valid special characters in pattern - non-regex match",
			params: models.UpdateMappingParams{
				ID:      1,
				Match:   strPtr(userdb.MatchTypeExact),
				Pattern: strPtr("test[bracket](paren){brace}.dot*star+plus?question"),
			},
			wantError: false,
		},
		{
			name: "mixed valid and invalid - should fail on invalid",
			params: models.UpdateMappingParams{
				ID:      1,
				Label:   strPtr("valid label"),
				Type:    strPtr("invalid_type"),
				Pattern: strPtr("valid_pattern"),
			},
			wantError: true,
			errorMsg:  "type must be one of",
		},
		{
			name: "valid unicode pattern update",
			params: models.UpdateMappingParams{
				ID:      1,
				Pattern: strPtr("测试日本語🎮"), //nolint:gosmopolitan // Intentional unicode test
			},
			wantError: false,
		},
		{
			name: "valid unicode regex pattern update",
			params: models.UpdateMappingParams{
				ID:      1,
				Match:   strPtr(userdb.MatchTypeRegex),
				Pattern: strPtr("^[测试日本語🎮]+$"), //nolint:gosmopolitan // Intentional unicode test
			},
			wantError: false,
		},
		{
			name: "regex match with nil pattern - validates security fix",
			params: models.UpdateMappingParams{
				ID:    1,
				Match: strPtr(userdb.MatchTypeRegex),
				// Pattern is intentionally nil
			},
			wantError: true,
			errorMsg:  "pattern is required for regex match",
		},
		// Additional regression tests for the security fix
		{
			name: "regex match with nil pattern and other fields - validates security fix",
			params: models.UpdateMappingParams{
				ID:      1,
				Label:   strPtr("test"),
				Match:   strPtr(userdb.MatchTypeRegex),
				Enabled: boolPtr(true),
				// Pattern is intentionally nil
			},
			wantError: true,
			errorMsg:  "pattern is required for regex match",
		},
		{
			name: "non-regex match with nil pattern - should not error",
			params: models.UpdateMappingParams{
				ID:    1,
				Match: strPtr(userdb.MatchTypeExact),
				// Pattern is intentionally nil - this should be allowed for non-regex
			},
			wantError: false,
		},
		{
			name: "partial match with nil pattern - should not error",
			params: models.UpdateMappingParams{
				ID:    1,
				Match: strPtr(userdb.MatchTypePartial),
				// Pattern is intentionally nil - this should be allowed for non-regex
			},
			wantError: false,
		},
		{
			name: "regex match with valid pattern - should work",
			params: models.UpdateMappingParams{
				ID:      1,
				Match:   strPtr(userdb.MatchTypeRegex),
				Pattern: strPtr("^valid.*regex$"),
			},
			wantError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Validate struct tags
			err := validation.DefaultValidator.Validate(&tt.params)
			// Check at least one field is provided
			if err == nil {
				err = validateUpdateMappingHasFields(&tt.params)
			}
			// Validate regex pattern if match type is regex
			if err == nil && tt.params.Match != nil && *tt.params.Match == userdb.MatchTypeRegex {
				if tt.params.Pattern == nil {
					err = errors.New("pattern is required for regex match")
				} else {
					err = validation.ValidateRegexPattern(*tt.params.Pattern)
				}
			}

			if tt.wantError {
				require.Error(t, err, "Expected error for test case: %s", tt.name)
				if tt.errorMsg != "" {
					assert.Contains(t, err.Error(), tt.errorMsg, "Error message should contain expected text")
				}
			} else {
				assert.NoError(t, err, "Expected no error for test case: %s", tt.name)
			}
		})
	}
}

func TestHandleGenerateMedia_SystemFiltering(t *testing.T) {
	tests := []struct {
		name               string
		params             string
		errorContains      string
		optimizationStatus string
		wantError          bool
	}{
		{
			name:      "no parameters - all systems",
			params:    "",
			wantError: false,
		},
		{
			name:      "null systems parameter - all systems",
			params:    `{"systems": null}`,
			wantError: false,
		},
		{
			name:      "empty systems array - all systems",
			params:    `{"systems": []}`,
			wantError: false,
		},
		{
			name:               "single valid system with stale optimization status",
			params:             `{"systems": ["NES"]}`,
			optimizationStatus: mediadb.IndexingStatusRunning,
			wantError:          false,
		},
		{
			name:      "multiple valid systems",
			params:    `{"systems": ["NES", "SNES", "Genesis"]}`,
			wantError: false,
		},
		{
			name:          "invalid system ID",
			params:        `{"systems": ["invalid_system"]}`,
			wantError:     true,
			errorContains: "unknown system: invalid_system",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Cancel any leftover background goroutine and wait for it
			// to release the global statusInstance before starting.
			CancelIndexing()
			ClearIndexingStatus()

			// Create mock environment
			mockPlatform := mocks.NewMockPlatform()
			mockPlatform.On("ID").Return("test-platform").Maybe()
			mockPlatform.On("Settings").Return(platforms.Settings{}).Maybe()
			mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).
				Return([]platforms.Launcher{}).Maybe()
			mockPlatform.On("RootDirs", mock.Anything).Return([]string{"/test/path"}).Maybe()

			mockUserDB := &helpers.MockUserDBI{}
			mockMediaDB := helpers.NewMockMediaDBI()

			// Indexing re-applies the UserDB projection near the end of a run. It
			// normally loses the race with the cancellation below, but when it
			// wins, an unexpected call panics the whole test binary rather than
			// failing this test (#1379).
			mockUserDB.On("ListMediaUserData").Return([]database.MediaUserData{}, nil).Maybe()

			// Persisted optimization state is restart intent, not process ownership.
			mockMediaDB.On("GetOptimizationStatus").Return(tt.optimizationStatus, nil)
			mockMediaDB.On("SetOptimizationStatus", mock.Anything).Return(nil).Maybe()

			// Mock additional methods that might be called
			mockMediaDB.On("GetIndexingStatus").Return("", nil).Maybe()
			mockMediaDB.On("SetIndexingStatus", mock.Anything).Return(nil).Maybe()
			mockMediaDB.On("SetIndexingSystems", mock.Anything).Return(nil).Maybe()
			mockMediaDB.On("GetIndexingSystems").Return([]string{}, nil).Maybe()
			mockMediaDB.On("InvalidateCountCache").Return(nil).Maybe()
			mockMediaDB.On("TruncateSystems", mock.Anything).Return(nil).Maybe()
			mockMediaDB.On("SetLastIndexedSystem", mock.Anything).Return(nil).Maybe()
			mockMediaDB.On("UnsafeGetSQLDb").Return((*sql.DB)(nil)).Maybe() // For WAL checkpoint

			// Mock GetMax*ID methods for media indexing
			mockMediaDB.On("GetMaxSystemID").Return(int64(0), nil).Maybe()
			mockMediaDB.On("GetMaxTitleID").Return(int64(0), nil).Maybe()
			mockMediaDB.On("GetMaxMediaID").Return(int64(0), nil).Maybe()
			mockMediaDB.On("GetMaxTagTypeID").Return(int64(0), nil).Maybe()
			mockMediaDB.On("GetMaxTagID").Return(int64(0), nil).Maybe()
			mockMediaDB.On("GetMaxMediaTagID").Return(int64(0), nil).Maybe()

			// Mock Find/Insert methods for media indexing
			mockMediaDB.On("FindOrInsertSystem", mock.Anything).Return(database.System{DBID: 1}, nil).Maybe()
			mockMediaDB.On("FindOrInsertMediaTitle", mock.Anything).Return(database.MediaTitle{DBID: 1}, nil).Maybe()
			mockMediaDB.On("FindOrInsertMedia", mock.Anything).Return(database.Media{DBID: 1}, nil).Maybe()
			mockMediaDB.On("FindOrInsertTagType", mock.Anything).Return(database.TagType{DBID: 1}, nil).Maybe()
			mockMediaDB.On("FindOrInsertTag", mock.Anything).Return(database.Tag{DBID: 1}, nil).Maybe()
			mockMediaDB.On("FindOrInsertMediaTag", mock.Anything).Return(database.MediaTag{DBID: 1}, nil).Maybe()
			mockMediaDB.On("InsertTagType", mock.Anything).Return(database.TagType{DBID: 1}, nil).Maybe()
			mockMediaDB.On("InsertTag", mock.Anything).Return(database.Tag{DBID: 1}, nil).Maybe()

			// Mock transaction methods
			mockMediaDB.On("BeginTransaction", mock.Anything).Return(nil).Maybe()
			mockMediaDB.On("CommitTransaction").Return(nil).Maybe()
			mockMediaDB.On("RollbackTransaction").Return(nil).Maybe()
			mockMediaDB.On("UpdateLastGenerated").Return(nil).Maybe()
			mockMediaDB.On("Truncate").Return(nil).Maybe()
			mockMediaDB.On("CreateSecondaryIndexes").Return(nil).Maybe()
			mockMediaDB.On("PopulateSystemTagsCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
			mockMediaDB.On("RefreshSlugSearchCacheForSystems", mock.Anything, mock.Anything).Return(nil).Maybe()
			mockMediaDB.On("RunBackgroundOptimization", mock.Anything, mock.Anything).Return().Maybe()
			mockMediaDB.On("RunBackgroundOptimizationWithLease",
				mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
			mockMediaDB.On("TrackBackgroundOperation").Return().Maybe()
			mockMediaDB.On("GetOptimizationStatus").Return("pending", nil).Maybe()
			mockMediaDB.On("BackgroundOperationDone").Return().Maybe()

			// Mock total media count
			mockMediaDB.On("GetTotalMediaCount").Return(0, nil).Maybe()
			mockMediaDB.On("GetLastGenerated").Return(time.Time{}, nil).Maybe()

			// Mock optimized JOIN methods for PopulateScanStateFromDB
			mockMediaDB.On("GetAllSystems").Return([]database.System{}, nil).Maybe()
			mockMediaDB.On("GetAllTagTypes").Return([]database.TagType{}, nil).Maybe()
			mockMediaDB.On("GetAllTags").Return([]database.Tag{}, nil).Maybe()
			mockMediaDB.On("GetTitlesWithSystems").Return([]database.TitleWithSystem{}, nil).Maybe()
			mockMediaDB.On("GetMediaWithFullPath").Return([]database.MediaWithFullPath{}, nil).Maybe()

			db := &database.Database{
				UserDB:  mockUserDB,
				MediaDB: mockMediaDB,
			}

			cfg := &config.Instance{}
			appState, _ := state.NewState(mockPlatform, "test-boot-uuid")

			env := requests.RequestEnv{
				Context:  context.Background(),
				Platform: mockPlatform,
				Config:   cfg,
				State:    appState,
				Database: db,
				Params:   []byte(tt.params),
			}

			// Call the handler
			result, err := HandleGenerateMedia(env)

			// Verify error expectations
			if tt.wantError {
				require.Error(t, err)
				if tt.errorContains != "" {
					assert.Contains(t, err.Error(), tt.errorContains)
				}
				return
			}

			require.NoError(t, err)
			assert.Equal(t, NoContent{}, result)

			// Cancel the background indexing goroutine and wait for it
			// to finish so it doesn't leak into the next subtest.
			appState.StopService()
			require.Eventually(t, func() bool {
				return !statusInstance.isRunning()
			}, 5*time.Second, 10*time.Millisecond,
				"background indexing goroutine did not stop")

			// Verify mock expectations were met
			mockMediaDB.AssertExpectations(t)
			mockPlatform.AssertExpectations(t)
		})
	}
}

func makeScrapeEnvWithPlatform(t *testing.T, scrapers map[string]platforms.Scraper) requests.RequestEnv {
	t.Helper()
	pl := mocks.NewMockPlatform()
	pl.On("Scrapers", mock.Anything).Return(scrapers)
	return requests.RequestEnv{
		Context:  context.Background(),
		Platform: pl,
	}
}

func TestHandleScrapers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		scrapers map[string]platforms.Scraper
		wantIDs  []string
	}{
		{
			name:     "empty scraper map returns empty list",
			scrapers: map[string]platforms.Scraper{},
			wantIDs:  []string{},
		},
		{
			name: "single scraper returned",
			scrapers: map[string]platforms.Scraper{
				"gamelist.xml": emptyPlatformScraper("gamelist.xml", "ES gamelist.xml"),
			},
			wantIDs: []string{"gamelist.xml"},
		},
		{
			name: "multiple scrapers all returned",
			scrapers: map[string]platforms.Scraper{
				"gamelist.xml":  emptyPlatformScraper("gamelist.xml", "ES gamelist.xml"),
				"screenscraper": emptyPlatformScraper("screenscraper", "ScreenScraper"),
			},
			wantIDs: []string{"gamelist.xml", "screenscraper"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := makeScrapeEnvWithPlatform(t, tt.scrapers)

			result, err := HandleScrapers(env)
			require.NoError(t, err)

			resp, ok := result.(models.ScrapersResponse)
			require.True(t, ok, "result should be ScrapersResponse")

			gotIDs := make([]string, 0, len(resp.Scrapers))
			for _, s := range resp.Scrapers {
				gotIDs = append(gotIDs, s.ID)
				// Name must not be empty for any registered scraper.
				assert.NotEmpty(t, s.Name)
			}
			assert.ElementsMatch(t, tt.wantIDs, gotIDs)
		})
	}
}

// The platform hands scrapers over as a map, so without sorting the list
// came back in a different order on each call.
func TestHandleScrapers_SortedByName(t *testing.T) {
	t.Parallel()

	scrapers := map[string]platforms.Scraper{}
	for id, name := range map[string]string{
		"vps": "VPS", "arcadedb": "ArcadeDB", "gamelist.xml": "ES gamelist.xml",
		"screenscraper": "ScreenScraper", "hasheous": "Hasheous", "mame": "MAME",
		"launchbox": "LaunchBox", "steamgriddb": "SteamGridDB",
	} {
		scrapers[id] = emptyPlatformScraper(id, name)
	}
	env := makeScrapeEnvWithPlatform(t, scrapers)

	want := []string{"arcadedb", "gamelist.xml", "hasheous", "launchbox", "mame", "screenscraper", "steamgriddb", "vps"}
	for range 20 {
		result, err := HandleScrapers(env)
		require.NoError(t, err)
		resp, ok := result.(models.ScrapersResponse)
		require.True(t, ok)
		got := make([]string, 0, len(resp.Scrapers))
		for _, s := range resp.Scrapers {
			got = append(got, s.ID)
		}
		require.Equal(t, want, got)
	}
}

func TestHandleScrapers_ReportsSkipImagesSupport(t *testing.T) {
	t.Parallel()

	mixed := emptyPlatformScraper("mixed", "Mixed")
	mixed.SupportsSkipImages = true
	env := makeScrapeEnvWithPlatform(t, map[string]platforms.Scraper{
		"mixed":    mixed,
		"art-only": emptyPlatformScraper("art-only", "Art only"),
	})

	result, err := HandleScrapers(env)
	require.NoError(t, err)
	resp, ok := result.(models.ScrapersResponse)
	require.True(t, ok)
	supported := make(map[string]bool, len(resp.Scrapers))
	for _, s := range resp.Scrapers {
		supported[s.ID] = s.SupportsSkipImages
	}
	assert.Equal(t, map[string]bool{"mixed": true, "art-only": false}, supported)

	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"supportsSkipImages":false`, "the field is always present")
}

// A scraper that leaves SupportedSystemIDs unset covers every system and must
// still report an array: clients decoding a list reject null (#1854).
func TestHandleScrapers_UnsetSupportedSystemsIsEmptyArray(t *testing.T) {
	t.Parallel()

	env := makeScrapeEnvWithPlatform(t, map[string]platforms.Scraper{
		"all": emptyPlatformScraper("all", "All systems"),
	})

	result, err := HandleScrapers(env)
	require.NoError(t, err)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"supportedSystems":[]`)
	assert.NotContains(t, string(raw), `"supportedSystems":null`)
}

func TestHandleScrapers_IDAndNameMatch(t *testing.T) {
	t.Parallel()

	env := makeScrapeEnvWithPlatform(t, map[string]platforms.Scraper{
		"gamelist.xml": emptyPlatformScraper("gamelist.xml", "ES gamelist.xml"),
	})

	result, err := HandleScrapers(env)
	require.NoError(t, err)

	resp, ok := result.(models.ScrapersResponse)
	require.True(t, ok)
	require.Len(t, resp.Scrapers, 1)
	assert.Equal(t, "gamelist.xml", resp.Scrapers[0].ID)
	assert.Equal(t, "ES gamelist.xml", resp.Scrapers[0].Name)
}

func TestHandleHealthCheck(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		expectedStatus string
	}{
		{
			name:           "returns ok status",
			expectedStatus: "ok",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Create mock environment
			mockPlatform := mocks.NewMockPlatform()
			mockUserDB := &helpers.MockUserDBI{}
			mockMediaDB := helpers.NewMockMediaDBI()

			db := &database.Database{
				UserDB:  mockUserDB,
				MediaDB: mockMediaDB,
			}

			cfg := &config.Instance{}
			appState, _ := state.NewState(mockPlatform, "test-boot-uuid")

			env := requests.RequestEnv{
				Context:  context.Background(),
				Platform: mockPlatform,
				Config:   cfg,
				State:    appState,
				Database: db,
				Params:   []byte(`{}`),
			}

			// Call the handler
			result, err := HandleHealthCheck(env)

			// Verify response
			require.NoError(t, err)
			require.NotNil(t, result)

			response, ok := result.(models.HealthCheckResponse)
			require.True(t, ok, "Response should be HealthCheckResponse type")
			assert.Equal(t, tt.expectedStatus, response.Status)
		})
	}
}
