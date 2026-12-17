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

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/methods"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeRequestTracker counts RequestStarted/RequestEnded calls so tests can
// assert the post handler brackets every transport path.
type fakeRequestTracker struct {
	started atomic.Int64
	ended   atomic.Int64
}

func (f *fakeRequestTracker) RequestStarted() { f.started.Add(1) }
func (f *fakeRequestTracker) RequestEnded()   { f.ended.Add(1) }

type apiPlaybackStub struct{}

func (*apiPlaybackStub) Play(_, _ string, _ audio.PlaybackOptions) error { return nil }
func (*apiPlaybackStub) Stop(_ string) error                             { return nil }
func (*apiPlaybackStub) Pause(_ string) error                            { return nil }
func (*apiPlaybackStub) Resume(_ string) error                           { return nil }
func (*apiPlaybackStub) TogglePause(_ string) error                      { return nil }

func (*apiPlaybackStub) SkipTrack(string, int) error          { return nil }
func (*apiPlaybackStub) Seek(_ string, _ time.Duration) error { return nil }
func (*apiPlaybackStub) SetVolume(_ string, _ float64) error  { return nil }
func (*apiPlaybackStub) State(_ string) audio.PlaybackState   { return audio.PlaybackState{} }

// createTestPostHandler creates a POST handler with mocked dependencies for testing.
// Requests created by httptest use its reserved remote address by default; the
// wrapper treats that default as loopback. Tests exercising remote authority
// must set a different RemoteAddr explicitly. The returned tracker counts
// RequestStarted/RequestEnded calls so tests can assert balance.
func createTestPostHandler(t *testing.T) (http.HandlerFunc, *MethodMap, *fakeRequestTracker) {
	t.Helper()

	methodMap := NewMethodMap()

	// Add test methods
	err := methodMap.AddMethod("test.echo", func(_ requests.RequestEnv) (any, error) {
		return map[string]string{"echo": "success"}, nil
	}, true)
	require.NoError(t, err)

	err = methodMap.AddMethod("test.error", func(_ requests.RequestEnv) (any, error) {
		return nil, errors.New("test error")
	}, true)
	require.NoError(t, err)

	err = methodMap.AddMethod("test.expectederror", func(_ requests.RequestEnv) (any, error) {
		return nil, models.ClientErrf(models.ErrorCategoryUnsupported,
			"test-launcher: %w", zapscript.ErrNoControlCapabilities)
	}, true)
	require.NoError(t, err)

	err = methodMap.AddMethod("test.categorized", func(_ requests.RequestEnv) (any, error) {
		cause := fmt.Errorf("%w: /media/fat/games/secret.sfc", zapscript.ErrFileNotFound)
		return nil, models.CategorizedErr(models.ErrorCategoryMediaNotFound, "media not found", cause)
	}, true)
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.SetupBasicMock()

	fs := helpers.NewMemoryFS()
	configDir := t.TempDir()
	cfg, err := helpers.NewTestConfigWithPort(fs, configDir, 0)
	require.NoError(t, err)

	st, _ := state.NewState(platform, "test-boot-uuid")
	t.Cleanup(func() {
		st.StopService()
	})

	db := &database.Database{
		UserDB:  helpers.NewMockUserDBI(),
		MediaDB: helpers.NewMockMediaDBI(),
	}

	tokenQueue := make(chan *tokens.Token, 1)
	t.Cleanup(func() {
		close(tokenQueue)
	})

	confirmQueue := make(chan chan error, 10)
	tracker := &fakeRequestTracker{}
	playbackManager := &apiPlaybackStub{}
	postHandler := handlePostRequest(
		methodMap, platform, cfg, st,
		tokenQueue, confirmQueue, db,
		nil, nil, nil, playbackManager, nil, nil, nil, tracker,
	)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RemoteAddr == "192.0.2.1:1234" {
			r.RemoteAddr = "127.0.0.1:1234"
		}
		postHandler(w, r)
	})
	return handler, methodMap, tracker
}

func TestHandlePostRequest_AppliesMethodSpecificTimeout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		method  string
		timeout time.Duration
	}{
		{name: "normal request", method: "test.timeout", timeout: config.APIRequestTimeout},
		{name: "backup request", method: models.MethodSettingsBackup, timeout: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			handler, methodMap, _ := createTestPostHandler(t)
			deadlineCh := make(chan time.Time, 1)
			methodMap.Store(tt.method, methodDefinition{
				handler: func(env requests.RequestEnv) (any, error) {
					deadline, ok := env.Context.Deadline()
					if !ok {
						deadline = time.Time{}
					}
					deadlineCh <- deadline
					return map[string]bool{"ok": true}, nil
				},
				legacyAllowed: true,
			})

			reqBody := `{"jsonrpc":"2.0","id":"` + uuid.New().String() + `","method":"` + tt.method + `"}`
			//nolint:noctx // test helper, no context needed
			req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
			req.Header.Set("Content-Type", "application/json")
			rr := httptest.NewRecorder()

			beforeRequest := time.Now()
			handler(rr, req)
			require.Equal(t, http.StatusOK, rr.Code)

			select {
			case deadline := <-deadlineCh:
				if tt.timeout == 0 {
					assert.True(t, deadline.IsZero(), "backup request must not have a whole-operation deadline")
				} else {
					assert.WithinDuration(t, beforeRequest.Add(tt.timeout), deadline, time.Second)
				}
			case <-time.After(time.Second):
				t.Fatal("handler did not report request deadline")
			}
		})
	}
}

func TestHandlePostRequest_InjectsPlaybackManager(t *testing.T) {
	t.Parallel()

	methodMap := NewMethodMap()
	playbackManager := &apiPlaybackStub{}
	err := methodMap.AddMethod("test.playback", func(env requests.RequestEnv) (any, error) {
		assert.Same(t, playbackManager, env.PlaybackManager)
		return map[string]bool{"ok": true}, nil
	}, true)
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.SetupBasicMock()
	fs := helpers.NewMemoryFS()
	cfg, err := helpers.NewTestConfigWithPort(fs, t.TempDir(), 0)
	require.NoError(t, err)
	st, _ := state.NewState(platform, "test-boot-uuid")
	t.Cleanup(st.StopService)
	db := &database.Database{UserDB: helpers.NewMockUserDBI(), MediaDB: helpers.NewMockMediaDBI()}
	tokenQueue := make(chan *tokens.Token, 1)
	confirmQueue := make(chan chan error, 1)
	handler := handlePostRequest(
		methodMap, platform, cfg, st, tokenQueue, confirmQueue, db,
		nil, nil, nil, playbackManager, nil, nil, nil, nil,
	)

	reqBody := `{"jsonrpc":"2.0","id":"` + uuid.New().String() + `","method":"test.playback"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	handler(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
}

// TestHandlePostRequest_ValidRequest tests that a valid JSON-RPC request returns HTTP 200.
func TestHandlePostRequest_ValidRequest(t *testing.T) {
	t.Parallel()

	handler, _, tracker := createTestPostHandler(t)

	reqBody := `{"jsonrpc":"2.0","id":"` + uuid.New().String() + `","method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "successful request should return HTTP 200")

	// Verify response is valid JSON-RPC
	var resp models.ResponseObject
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err, "response should be valid JSON")
	require.Equal(t, "2.0", resp.JSONRPC)
	require.NotNil(t, resp.Result, "successful response should have a result")

	assert.Equal(t, int64(1), tracker.started.Load(), "RequestStarted should fire once")
	assert.Equal(t, tracker.started.Load(), tracker.ended.Load(),
		"RequestStarted and RequestEnded must balance")
}

// TestHandlePostRequest_NoContentResultIsNull pins the wire shape of a void
// method over HTTP POST: "result" present and null, per docs/api/methods.md
// and JSON-RPC 2.0 §5.
func TestHandlePostRequest_NoContentResultIsNull(t *testing.T) {
	t.Parallel()

	handler, methodMap, _ := createTestPostHandler(t)

	err := methodMap.AddMethod("test.nocontent", func(_ requests.RequestEnv) (any, error) {
		return methods.NoContent{}, nil
	}, true)
	require.NoError(t, err)

	reqBody := `{"jsonrpc":"2.0","id":"` + uuid.New().String() + `","method":"test.nocontent"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)

	// Decode into raw messages: a decoded ResponseObject cannot tell a null
	// result apart from a missing result key, and the key must be present.
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &fields))

	result, ok := fields["result"]
	require.True(t, ok, "void method must send a result key, not omit it")
	assert.JSONEq(t, "null", string(result))
	assert.NotContains(t, fields, "error")
}

func TestHandlePostRequest_RejectsUnpairedRemoteOnUnknownPlatform(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)
	reqBody := `{"jsonrpc":"2.0","id":"current-client","method":"clients.current"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "198.51.100.1:1234"
	recorder := httptest.NewRecorder()

	handler(recorder, req)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response models.ResponseObject
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.NotNil(t, response.Error)
	assert.Contains(t, response.Error.Message, "client role does not permit")
}

// TestHandlePostRequest_InvalidJSON tests that malformed JSON returns HTTP 200 with JSON-RPC parse error.
func TestHandlePostRequest_InvalidJSON(t *testing.T) {
	t.Parallel()

	handler, _, tracker := createTestPostHandler(t)

	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(`{invalid json`))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	// JSON-RPC 2.0 spec: HTTP 200 even for JSON-RPC errors (error is in the body)
	require.Equal(t, http.StatusOK, rr.Code, "JSON-RPC error should still return HTTP 200")

	// Verify JSON-RPC error response
	var resp models.ResponseErrorObject
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err, "response should be valid JSON")
	require.NotNil(t, resp.Error, "should contain error object")
	require.Equal(t, -32700, resp.Error.Code, "should be parse error code")

	assert.Equal(t, int64(1), tracker.started.Load(), "RequestStarted should fire once")
	assert.Equal(t, tracker.started.Load(), tracker.ended.Load(),
		"RequestStarted and RequestEnded must balance even on parse error")
}

// TestHandlePostRequest_UnknownMethod tests that an unknown method returns HTTP 200 with method not found error.
func TestHandlePostRequest_UnknownMethod(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	reqBody := `{"jsonrpc":"2.0","id":"` + uuid.New().String() + `","method":"nonexistent.method"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "JSON-RPC error should still return HTTP 200")

	var resp models.ResponseErrorObject
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.NotNil(t, resp.Error)
	require.Equal(t, -32601, resp.Error.Code, "should be method not found error code")
}

// TestHandlePostRequest_WrongContentType tests that non-JSON content type returns HTTP 415.
func TestHandlePostRequest_WrongContentType(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(`{"test":"data"}`))
	req.Header.Set("Content-Type", "text/plain")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusUnsupportedMediaType, rr.Code, "wrong content-type should return 415")
}

// TestHandlePostRequest_ContentTypeWithCharset tests that content-type with charset is accepted.
func TestHandlePostRequest_ContentTypeWithCharset(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	reqBody := `{"jsonrpc":"2.0","id":"` + uuid.New().String() + `","method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "content-type with charset should be accepted")
}

// TestHandlePostRequest_Notification tests that a notification (request without ID) is handled correctly.
// Per JSON-RPC 2.0 spec: "The Server MUST NOT reply to a Notification"
func TestHandlePostRequest_Notification(t *testing.T) {
	t.Parallel()

	handler, _, tracker := createTestPostHandler(t)

	// JSON-RPC notification (no ID field)
	reqBody := `{"jsonrpc":"2.0","method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	// Server MUST NOT reply to notifications - expect 204 No Content
	require.Equal(t, http.StatusNoContent, rr.Code, "notification should return HTTP 204 No Content")
	require.Empty(t, rr.Body.Bytes(), "notification should have empty response body")

	assert.Equal(t, int64(1), tracker.started.Load(), "RequestStarted should fire for notifications too")
	assert.Equal(t, tracker.started.Load(), tracker.ended.Load(),
		"RequestStarted and RequestEnded must balance on the notification path")
}

// TestHandlePostRequest_MethodError tests that a method returning an error produces correct JSON-RPC error.
func TestHandlePostRequest_MethodError(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	reqBody := `{"jsonrpc":"2.0","id":"` + uuid.New().String() + `","method":"test.error"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "method error should still return HTTP 200")

	var resp models.ResponseErrorObject
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.NotNil(t, resp.Error)
	require.Contains(t, resp.Error.Message, "test error")
}

// TestHandlePostRequest_ExpectedError tests that ClientError errors return a proper
// JSON-RPC error and are logged at warn level instead of error.
func TestHandlePostRequest_ExpectedError(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	reqBody := `{"jsonrpc":"2.0","id":"` + uuid.New().String() + `","method":"test.expectederror"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)

	var resp models.ResponseErrorObject
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.NotNil(t, resp.Error)
	assert.Contains(t, resp.Error.Message, "no control capabilities")
}

// TestHandlePostRequest_CategorizedError tests that a CategorizedError puts
// its category in error.data and only the safe message on the wire.
func TestHandlePostRequest_CategorizedError(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	reqBody := `{"jsonrpc":"2.0","id":"` + uuid.New().String() + `","method":"test.categorized"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	assert.NotContains(t, rr.Body.String(), "/media/fat", "cause must not reach the wire")

	var resp models.ResponseErrorObject
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	require.NotNil(t, resp.Error)
	assert.Equal(t, 1, resp.Error.Code)
	assert.Equal(t, "media not found", resp.Error.Message)
	data, ok := resp.Error.Data.(map[string]any)
	require.True(t, ok, "error.data should be an object, got %T", resp.Error.Data)
	assert.Equal(t, models.ErrorCategoryMediaNotFound, data["category"])
}

// TestHandlePostRequest_OversizedBody tests that oversized request bodies are rejected.
func TestHandlePostRequest_OversizedBody(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	// Create a body larger than 1MB
	largeBody := strings.Repeat("x", 2<<20) // 2MB
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(largeBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	// Body limit triggers HTTP 413 Request Entity Too Large
	require.Equal(t, http.StatusRequestEntityTooLarge, rr.Code, "oversized body should return HTTP 413")
	require.Contains(t, rr.Body.String(), "Request body too large", "should indicate body size limit exceeded")
}

// TestHandlePostRequest_EmptyBody tests that an empty request body is handled correctly.
func TestHandlePostRequest_EmptyBody(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	// Empty body should return JSON-RPC parse error or invalid request
	require.Equal(t, http.StatusOK, rr.Code, "empty body should return HTTP 200 with JSON-RPC error")

	var resp models.ResponseErrorObject
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.NotNil(t, resp.Error)
}

// errReader is an io.Reader that returns a specified error after reading some data.
type errReader struct {
	err error
}

func (r *errReader) Read([]byte) (int, error) {
	return 0, r.err
}

// TestHandlePostRequest_ClientDisconnect tests that a client disconnecting mid-request
// is handled gracefully with a 400 response instead of a 500.
func TestHandlePostRequest_ClientDisconnect(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", &errReader{err: io.ErrUnexpectedEOF})
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusBadRequest, rr.Code)
}

// TestHandlePostRequest_InvalidJSONRPCVersion tests that wrong JSON-RPC version is rejected.
func TestHandlePostRequest_InvalidJSONRPCVersion(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	reqBody := `{"jsonrpc":"1.0","id":"` + uuid.New().String() + `","method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code, "invalid version should return HTTP 200 with JSON-RPC error")

	var resp models.ResponseErrorObject
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.NotNil(t, resp.Error)
	require.Equal(t, -32600, resp.Error.Code, "should be invalid request error code")
}

// TestHandlePostRequest_StringID tests that string IDs are echoed back correctly.
func TestHandlePostRequest_StringID(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	reqBody := `{"jsonrpc":"2.0","id":"my-custom-string-id","method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)

	var resp map[string]any
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.Equal(t, "my-custom-string-id", resp["id"], "string ID should be echoed back as string")
}

// TestHandlePostRequest_NumberID tests that number IDs are echoed back correctly.
func TestHandlePostRequest_NumberID(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	reqBody := `{"jsonrpc":"2.0","id":12345,"method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)

	var resp map[string]any
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.InDelta(t, float64(12345), resp["id"], 0.001, "number ID should be echoed back as number")
}

// TestHandlePostRequest_MissingID tests that missing ID is treated as notification (no response).
// Per JSON-RPC 2.0 spec: "The Server MUST NOT reply to a Notification"
func TestHandlePostRequest_MissingID(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	// Request without ID field = notification
	reqBody := `{"jsonrpc":"2.0","method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	// Server MUST NOT reply to notifications - expect 204 No Content
	require.Equal(t, http.StatusNoContent, rr.Code)
	require.Empty(t, rr.Body.Bytes(), "notification should not have response body")
}

// TestHandlePostRequest_NullID tests that explicit null ID is treated as request (must respond with null ID).
func TestHandlePostRequest_NullID(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	// Request with explicit null ID
	reqBody := `{"jsonrpc":"2.0","id":null,"method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)

	var resp map[string]any
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	// Explicit null ID should be echoed back as null
	require.Nil(t, resp["id"], "explicit null ID should be echoed back as null")
	// But it should have a result (unlike notification which wouldn't process)
	require.NotNil(t, resp["result"], "request with null ID should have a result")
}

// TestHandlePostRequest_UUIDStringID tests backward compatibility with UUID string IDs.
func TestHandlePostRequest_UUIDStringID(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	testUUID := uuid.New().String()
	reqBody := `{"jsonrpc":"2.0","id":"` + testUUID + `","method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)

	var resp map[string]any
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.Equal(t, testUUID, resp["id"], "UUID string ID should be echoed back unchanged")
}

// TestHandlePostRequest_InvalidObjectID tests that object IDs are rejected.
func TestHandlePostRequest_InvalidObjectID(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	// Object ID is invalid per JSON-RPC spec
	reqBody := `{"jsonrpc":"2.0","id":{"nested":"object"},"method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)

	// Should return an error response for invalid ID type
	var resp map[string]any
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	// The request should fail to parse due to invalid ID
	require.NotNil(t, resp["error"], "object ID should cause an error")
}

// TestHandlePostRequest_InvalidArrayID tests that array IDs are rejected.
func TestHandlePostRequest_InvalidArrayID(t *testing.T) {
	t.Parallel()

	handler, _, _ := createTestPostHandler(t)

	// Array ID is invalid per JSON-RPC spec
	reqBody := `{"jsonrpc":"2.0","id":[1,2,3],"method":"test.echo"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)

	// Should return an error response for invalid ID type
	var resp map[string]any
	err := json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	// The request should fail to parse due to invalid ID
	require.NotNil(t, resp["error"], "array ID should cause an error")
}

// TestHandlePostRequest_ResponseWithCallback tests that methods returning
// ResponseWithCallback have their result unwrapped and AfterWrite called.
func TestHandlePostRequest_ResponseWithCallback(t *testing.T) {
	t.Parallel()

	handler, methodMap, _ := createTestPostHandler(t)

	afterWriteCalled := false
	err := methodMap.AddMethod("test.callback", func(_ requests.RequestEnv) (any, error) {
		return models.ResponseWithCallback{
			Result:     map[string]string{"status": "updated"},
			AfterWrite: func() { afterWriteCalled = true },
		}, nil
	}, true)
	require.NoError(t, err)

	reqBody := `{"jsonrpc":"2.0","id":"` + uuid.New().String() + `","method":"test.callback"}`
	//nolint:noctx // test helper, no context needed
	req := httptest.NewRequest(http.MethodPost, "/api", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")

	rr := httptest.NewRecorder()
	handler(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)

	// Verify the response contains the unwrapped result, not the wrapper
	var resp models.ResponseObject
	err = json.Unmarshal(rr.Body.Bytes(), &resp)
	require.NoError(t, err)
	require.Equal(t, "2.0", resp.JSONRPC)

	resultMap, ok := resp.Result.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "updated", resultMap["status"])

	// AfterWrite should have been called after the response was written
	assert.True(t, afterWriteCalled, "AfterWrite callback should be invoked after response")
}
