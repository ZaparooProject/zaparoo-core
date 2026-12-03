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

package methods_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/methods"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readersEnv builds the config and state HandleReaders needs to resolve each
// reader's effective scan mode and the current hold owner.
func readersEnv(t *testing.T, tomlCfg string) (*config.Instance, *state.State) {
	t.Helper()

	cfg, err := testhelpers.NewTestConfig(nil, t.TempDir())
	require.NoError(t, err)
	if tomlCfg != "" {
		require.NoError(t, cfg.LoadTOML(tomlCfg))
	}

	mockPlatform := mocks.NewMockPlatform()
	mockPlatform.SetupBasicMock()
	st, _ := state.NewState(mockPlatform, "test-boot-uuid")

	return cfg, st
}

func createWriteCapableReader(readerID string) *mocks.MockReader {
	m := mocks.NewMockReader()
	m.On("ReaderID").Maybe().Return(readerID)
	m.On("Capabilities").Return([]readers.Capability{readers.CapabilityWrite})
	m.On("Connected").Maybe().Return(true)
	return m
}

func TestHandleReaderWrite(t *testing.T) {
	t.Parallel()

	t.Run("invalid JSON params", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{invalid json}`)

		_, err := methods.HandleReaderWrite(params, nil, nil, nil)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid params")
	})

	t.Run("missing required text field", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{}`)

		_, err := methods.HandleReaderWrite(params, nil, nil, nil)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid params")
	})

	t.Run("no readers available", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test"}`)

		_, err := methods.HandleReaderWrite(params, []readers.Reader{}, nil, nil)

		require.ErrorIs(t, err, readers.ErrNoWritableReader)
		require.EqualError(t, err, "failed to select writer: no readers with write capability connected")
		var quietErr *models.QuietClientError
		require.ErrorAs(t, err, &quietErr)
		assert.Equal(t, models.ErrorCategoryNotFound, quietErr.Category)
	})

	t.Run("strict mode - reader not found", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test", "readerId": "nonexistent"}`)
		m := createWriteCapableReader("reader-1")
		rs := []readers.Reader{m}

		_, err := methods.HandleReaderWrite(params, rs, nil, nil)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to select writer")
		assert.Contains(t, err.Error(), "not found")
		requireReaderErrCategory(t, err, models.ErrorCategoryNotFound)
		var quietErr *models.QuietClientError
		assert.NotErrorAs(t, err, &quietErr)
	})

	t.Run("strict mode - reader not connected", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test", "readerId": "reader-1"}`)
		m := mocks.NewMockReader()
		m.On("ReaderID").Return("reader-1")
		m.On("Connected").Return(false)
		rs := []readers.Reader{m}

		_, err := methods.HandleReaderWrite(params, rs, nil, nil)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to select writer")
		assert.Contains(t, err.Error(), "not connected")
		requireReaderErrCategory(t, err, models.ErrorCategoryUnavailable)
	})

	t.Run("strict mode - reader lacks write capability", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test", "readerId": "reader-1"}`)
		m := mocks.NewMockReader()
		m.On("ReaderID").Return("reader-1")
		m.On("Connected").Return(true)
		m.On("Capabilities").Return([]readers.Capability{readers.CapabilityDisplay})
		rs := []readers.Reader{m}

		_, err := methods.HandleReaderWrite(params, rs, nil, nil)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to select writer")
		assert.Contains(t, err.Error(), "write capability")
		requireReaderErrCategory(t, err, models.ErrorCategoryUnsupported)
	})

	t.Run("strict mode - success", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test data", "readerId": "reader-1"}`)
		m := createWriteCapableReader("reader-1")
		returnedToken := &tokens.Token{Data: "test data"}
		m.On("Write", "test data").Return(returnedToken, nil)
		rs := []readers.Reader{m}

		var wroteToken *tokens.Token
		setWroteToken := func(t *tokens.Token) { wroteToken = t }
		var writeActivity []bool

		var activityReaderIDs []string
		result, err := methods.HandleReaderWrite(
			params, rs, nil, setWroteToken, func(readerID string, active bool) {
				activityReaderIDs = append(activityReaderIDs, readerID)
				writeActivity = append(writeActivity, active)
			},
		)

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
		assert.Equal(t, returnedToken, wroteToken)
		assert.Equal(t, "reader-1", wroteToken.ReaderID)
		assert.Equal(t, []string{"reader-1", "reader-1"}, activityReaderIDs)
		assert.Equal(t, []bool{true, false}, writeActivity)
		m.AssertExpectations(t)
	})

	t.Run("preferred mode - uses last scanned reader", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test data"}`)
		m1 := createWriteCapableReader("reader-1")
		m2 := createWriteCapableReader("reader-2")
		returnedToken := &tokens.Token{Data: "test data"}
		m2.On("Write", "test data").Return(returnedToken, nil)
		rs := []readers.Reader{m1, m2}

		lastScanned := &tokens.Token{
			ReaderID: "reader-2",
			ScanTime: time.Now(),
		}

		var wroteToken *tokens.Token
		setWroteToken := func(t *tokens.Token) { wroteToken = t }

		result, err := methods.HandleReaderWrite(params, rs, lastScanned, setWroteToken)

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
		assert.Equal(t, returnedToken, wroteToken)
		m2.AssertExpectations(t)
	})

	t.Run("preferred mode - falls back to first available", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test data"}`)
		m1 := createWriteCapableReader("reader-1")
		m2 := createWriteCapableReader("reader-2")
		returnedToken := &tokens.Token{Data: "test data"}
		m1.On("Write", "test data").Return(returnedToken, nil)
		rs := []readers.Reader{m1, m2}

		var wroteToken *tokens.Token
		setWroteToken := func(t *tokens.Token) { wroteToken = t }

		result, err := methods.HandleReaderWrite(params, rs, nil, setWroteToken)

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
		assert.Equal(t, returnedToken, wroteToken)
		m1.AssertExpectations(t)
	})

	t.Run("preferred mode - ignores last scanned with zero time", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test data"}`)
		m1 := createWriteCapableReader("reader-1")
		m2 := createWriteCapableReader("reader-2")
		returnedToken := &tokens.Token{Data: "test data"}
		m1.On("Write", "test data").Return(returnedToken, nil)
		rs := []readers.Reader{m1, m2}

		lastScanned := &tokens.Token{
			ReaderID: "reader-2",
			// Zero ScanTime - should be ignored
		}

		var wroteToken *tokens.Token
		setWroteToken := func(t *tokens.Token) { wroteToken = t }

		result, err := methods.HandleReaderWrite(params, rs, lastScanned, setWroteToken)

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
		assert.Equal(t, returnedToken, wroteToken)
		m1.AssertExpectations(t)
	})

	t.Run("preferred mode - ignores last scanned with empty reader ID", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test data"}`)
		m1 := createWriteCapableReader("reader-1")
		returnedToken := &tokens.Token{Data: "test data"}
		m1.On("Write", "test data").Return(returnedToken, nil)
		rs := []readers.Reader{m1}

		lastScanned := &tokens.Token{
			ReaderID: "",
			ScanTime: time.Now(),
		}

		var wroteToken *tokens.Token
		setWroteToken := func(t *tokens.Token) { wroteToken = t }

		result, err := methods.HandleReaderWrite(params, rs, lastScanned, setWroteToken)

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
		assert.Equal(t, returnedToken, wroteToken)
		m1.AssertExpectations(t)
	})

	t.Run("write error from reader", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test data"}`)
		m := createWriteCapableReader("reader-1")
		m.On("Write", "test data").Return(nil, errors.New("hardware failure"))
		rs := []readers.Reader{m}
		var writeActivity []bool

		_, err := methods.HandleReaderWrite(
			params, rs, nil, nil, func(_ string, active bool) { writeActivity = append(writeActivity, active) },
		)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "error writing to reader")
		var quietErr *models.QuietClientError
		require.ErrorAs(t, err, &quietErr)
		assert.Equal(t, models.ErrorCategoryExecutionFailed, quietErr.Category)
		assert.Equal(t, []bool{true, false}, writeActivity)
		m.AssertExpectations(t)
	})

	t.Run("write cancelled - logs at debug level", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test data"}`)
		m := createWriteCapableReader("reader-1")
		m.On("Write", "test data").Return(nil, context.Canceled)
		rs := []readers.Reader{m}

		_, err := methods.HandleReaderWrite(params, rs, nil, nil)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "error writing to reader")
		var quietErr *models.QuietClientError
		require.ErrorAs(t, err, &quietErr)
		assert.Equal(t, models.ErrorCategoryCancelled, quietErr.Category)
		m.AssertExpectations(t)
	})

	t.Run("write returns nil token - does not call setWroteToken", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"text": "test data"}`)
		m := createWriteCapableReader("reader-1")
		m.On("Write", "test data").Return(nil, nil)
		rs := []readers.Reader{m}

		setCalled := false
		setWroteToken := func(_ *tokens.Token) { setCalled = true }

		result, err := methods.HandleReaderWrite(params, rs, nil, setWroteToken)

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
		assert.False(t, setCalled, "setWroteToken should not be called when token is nil")
		m.AssertExpectations(t)
	})
}

// Errors with an expected physical or user cause stay out of Sentry, which
// takes Error-level events. Genuine hardware failures stay at Error.
func TestHandleReaderWrite_LogLevel(t *testing.T) {
	// Not parallel: captures the global logger.
	tests := []struct {
		err   error
		name  string
		level string
	}{
		{
			name:  "reader unplugged",
			err:   fmt.Errorf("%w: failed to poll for tag: input / output error", readers.ErrReaderDisconnected),
			level: `"level":"warn"`,
		},
		{name: "no tag presented", err: readers.ErrTagNotDetected, level: `"level":"warn"`},
		{name: "unsupported tag", err: readers.ErrUnsupportedTagType, level: `"level":"warn"`},
		{name: "tag pulled away mid-write", err: readers.ErrTagRemoved, level: `"level":"warn"`},
		{name: "cancelled", err: context.Canceled, level: `"level":"debug"`},
		{name: "hardware failure", err: errors.New("hardware failure"), level: `"level":"error"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			originalLogger := log.Logger
			log.Logger = zerolog.New(zerolog.SyncWriter(&buf)).Level(zerolog.DebugLevel)
			t.Cleanup(func() { log.Logger = originalLogger })

			m := createWriteCapableReader("reader-1")
			m.On("Write", "test data").Return(nil, tt.err)

			_, err := methods.HandleReaderWrite(json.RawMessage(`{"text": "test data"}`), []readers.Reader{m}, nil, nil)

			require.Error(t, err)
			assert.Contains(t, buf.String(), tt.level)
			if tt.level != `"level":"error"` {
				assert.NotContains(t, buf.String(), `"level":"error"`)
			}
		})
	}
}

func TestHandleReaderWriteCancel(t *testing.T) {
	t.Parallel()

	t.Run("invalid JSON params", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{invalid json}`)

		_, err := methods.HandleReaderWriteCancel(params, nil)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid params")
	})

	t.Run("strict mode - reader not found", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"readerId": "nonexistent"}`)
		m := createWriteCapableReader("reader-1")
		rs := []readers.Reader{m}

		_, err := methods.HandleReaderWriteCancel(params, rs)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to select reader")
		requireReaderErrCategory(t, err, models.ErrorCategoryNotFound)
	})

	t.Run("strict mode - reader not connected", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"readerId": "reader-1"}`)
		m := mocks.NewMockReader()
		m.On("ReaderID").Return("reader-1")
		m.On("Connected").Return(false)
		rs := []readers.Reader{m}

		_, err := methods.HandleReaderWriteCancel(params, rs)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "not connected")
		requireReaderErrCategory(t, err, models.ErrorCategoryUnavailable)
	})

	t.Run("strict mode - reader lacks write capability", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"readerId": "reader-1"}`)
		m := mocks.NewMockReader()
		m.On("ReaderID").Return("reader-1")
		m.On("Connected").Return(true)
		m.On("Capabilities").Return([]readers.Capability{readers.CapabilityDisplay})
		rs := []readers.Reader{m}

		_, err := methods.HandleReaderWriteCancel(params, rs)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "write capability")
		requireReaderErrCategory(t, err, models.ErrorCategoryUnsupported)
	})

	t.Run("strict mode - cancels specific reader", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"readerId": "reader-1"}`)
		m := createWriteCapableReader("reader-1")
		m.On("CancelWrite").Return()
		rs := []readers.Reader{m}

		result, err := methods.HandleReaderWriteCancel(params, rs)

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
		m.AssertCalled(t, "CancelWrite")
	})

	// Params are optional per the API docs, and the TUI calls this method
	// without any, so missing and null params must cancel on all readers.
	for _, tc := range []struct {
		name   string
		params json.RawMessage
	}{
		{name: "no params", params: nil},
		{name: "null params", params: json.RawMessage(`null`)},
	} {
		t.Run("broadcast mode - "+tc.name, func(t *testing.T) {
			t.Parallel()

			m := createWriteCapableReader("reader-1")
			m.On("CancelWrite").Return()
			rs := []readers.Reader{m}

			result, err := methods.HandleReaderWriteCancel(tc.params, rs)

			require.NoError(t, err)
			assert.Equal(t, methods.NoContent{}, result)
			m.AssertCalled(t, "CancelWrite")
		})
	}

	t.Run("broadcast mode - cancels all write-capable readers", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{}`)
		m1 := createWriteCapableReader("reader-1")
		m1.On("CancelWrite").Return()
		m2 := createWriteCapableReader("reader-2")
		m2.On("CancelWrite").Return()

		// Display-only reader should not have CancelWrite called
		m3 := mocks.NewMockReader()
		m3.On("Capabilities").Return([]readers.Capability{readers.CapabilityDisplay})

		rs := []readers.Reader{m1, m2, m3}

		result, err := methods.HandleReaderWriteCancel(params, rs)

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
		m1.AssertCalled(t, "CancelWrite")
		m2.AssertCalled(t, "CancelWrite")
		m3.AssertNotCalled(t, "CancelWrite")
	})

	t.Run("broadcast mode - no readers is not an error", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{}`)

		result, err := methods.HandleReaderWriteCancel(params, []readers.Reader{})

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
	})

	t.Run("broadcast mode - no write-capable readers is not an error", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{}`)
		m := mocks.NewMockReader()
		m.On("Capabilities").Return([]readers.Capability{readers.CapabilityDisplay})
		rs := []readers.Reader{m}

		result, err := methods.HandleReaderWriteCancel(params, rs)

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
	})

	t.Run("broadcast mode - empty readerId treated as broadcast", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"readerId": ""}`)
		m := createWriteCapableReader("reader-1")
		m.On("CancelWrite").Return()
		rs := []readers.Reader{m}

		result, err := methods.HandleReaderWriteCancel(params, rs)

		require.NoError(t, err)
		assert.Equal(t, methods.NoContent{}, result)
		m.AssertCalled(t, "CancelWrite")
	})
}

func TestHandleReaders(t *testing.T) {
	t.Parallel()

	t.Run("empty readers list", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, "")
		result, err := methods.HandleReaders(cfg, st, []readers.Reader{})

		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		assert.Empty(t, resp.Readers)
	})

	t.Run("single reader", func(t *testing.T) {
		t.Parallel()

		m := mocks.NewMockReader()
		m.On("Path").Return("/dev/ttyUSB0")
		m.On("ReaderID").Return("pn532-a1b2c3d4e5f67890")
		m.On("Metadata").Return(readers.DriverMetadata{ID: "pn532"})
		m.On("IDs").Return([]string{"pn532"}).Maybe()
		m.On("Info").Return("PN532 on /dev/ttyUSB0")
		m.On("Connected").Return(true)
		m.On("Capabilities").Return([]readers.Capability{
			readers.CapabilityWrite,
			readers.CapabilityDisplay,
		})
		rs := []readers.Reader{m}

		cfg, st := readersEnv(t, "")
		result, err := methods.HandleReaders(cfg, st, rs)

		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		require.Len(t, resp.Readers, 1)

		info := resp.Readers[0]
		assert.Equal(t, "/dev/ttyUSB0", info.ID)
		assert.Equal(t, "pn532-a1b2c3d4e5f67890", info.ReaderID)
		assert.Equal(t, "pn532", info.Driver)
		assert.Equal(t, "PN532 on /dev/ttyUSB0", info.Info)
		assert.True(t, info.Connected)
		assert.ElementsMatch(t, []string{"write", "display"}, info.Capabilities)
	})

	t.Run("multiple readers", func(t *testing.T) {
		t.Parallel()

		m1 := mocks.NewMockReader()
		m1.On("Path").Return("/dev/ttyUSB0")
		m1.On("ReaderID").Return("pn532-a1b2c3d4e5f67890")
		m1.On("Metadata").Return(readers.DriverMetadata{ID: "pn532"})
		m1.On("IDs").Return([]string{"pn532"}).Maybe()
		m1.On("Info").Return("PN532 on /dev/ttyUSB0")
		m1.On("Connected").Return(true)
		m1.On("Capabilities").Return([]readers.Capability{readers.CapabilityWrite})

		m2 := mocks.NewMockReader()
		m2.On("Path").Return("localhost:1883/zaparoo/tokens")
		m2.On("ReaderID").Return("mqtt-f8e7d6c5b4a39281")
		m2.On("Metadata").Return(readers.DriverMetadata{ID: "mqtt"})
		m2.On("IDs").Return([]string{"mqtt"}).Maybe()
		m2.On("Info").Return("MQTT localhost:1883/zaparoo/tokens")
		m2.On("Connected").Return(false)
		m2.On("Capabilities").Return([]readers.Capability{})

		rs := []readers.Reader{m1, m2}

		cfg, st := readersEnv(t, "")
		result, err := methods.HandleReaders(cfg, st, rs)

		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		require.Len(t, resp.Readers, 2)

		assert.Equal(t, "pn532-a1b2c3d4e5f67890", resp.Readers[0].ReaderID)
		assert.Equal(t, "mqtt-f8e7d6c5b4a39281", resp.Readers[1].ReaderID)
	})

	t.Run("skips nil readers", func(t *testing.T) {
		t.Parallel()

		m := mocks.NewMockReader()
		m.On("Path").Return("/dev/ttyUSB0")
		m.On("ReaderID").Return("pn532-a1b2c3d4e5f67890")
		m.On("Metadata").Return(readers.DriverMetadata{ID: "pn532"})
		m.On("IDs").Return([]string{"pn532"}).Maybe()
		m.On("Info").Return("PN532 on /dev/ttyUSB0")
		m.On("Connected").Return(true)
		m.On("Capabilities").Return([]readers.Capability{})

		rs := []readers.Reader{nil, m, nil}

		cfg, st := readersEnv(t, "")
		result, err := methods.HandleReaders(cfg, st, rs)

		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		require.Len(t, resp.Readers, 1)
		assert.Equal(t, "pn532-a1b2c3d4e5f67890", resp.Readers[0].ReaderID)
	})

	t.Run("reader with no capabilities", func(t *testing.T) {
		t.Parallel()

		m := mocks.NewMockReader()
		m.On("Path").Return("/tmp/zaparoo/tokens.txt")
		m.On("ReaderID").Return("file-1029384756abcdef")
		m.On("Metadata").Return(readers.DriverMetadata{ID: "file"})
		m.On("IDs").Return([]string{"file"}).Maybe()
		m.On("Info").Return("/tmp/zaparoo/tokens.txt")
		m.On("Connected").Return(true)
		m.On("Capabilities").Return([]readers.Capability{})

		rs := []readers.Reader{m}

		cfg, st := readersEnv(t, "")
		result, err := methods.HandleReaders(cfg, st, rs)

		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		require.Len(t, resp.Readers, 1)
		assert.Empty(t, resp.Readers[0].Capabilities)
	})
}

func TestHandleReadersScanMode(t *testing.T) {
	t.Parallel()

	newReader := func(driver, path, readerID string) *mocks.MockReader {
		m := mocks.NewMockReader()
		m.On("Path").Return(path).Maybe()
		m.On("ReaderID").Return(readerID).Maybe()
		m.On("Metadata").Return(readers.DriverMetadata{ID: driver}).Maybe()
		m.On("IDs").Return([]string{driver}).Maybe()
		m.On("Info").Return(driver + " on " + path).Maybe()
		m.On("Connected").Return(true).Maybe()
		m.On("Capabilities").Return([]readers.Capability{readers.CapabilityRemovable}).Maybe()
		return m
	}

	t.Run("reports the global mode when nothing overrides it", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, "[readers.scan]\nmode = \"hold\"")
		rs := []readers.Reader{newReader("pn532", "/dev/ttyUSB0", "pn532-aaaaaaaa")}

		result, err := methods.HandleReaders(cfg, st, rs)
		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		require.Len(t, resp.Readers, 1)
		assert.Equal(t, config.ScanModeHold, resp.Readers[0].ScanMode)
	})

	t.Run("reports per-driver and per-connection overrides", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, `
[readers.scan]
mode = "tap"

[readers.drivers.opticaldrive]
scan_mode = "hold"

[[readers.connect]]
driver = "pn532"
path = "/dev/ttyUSB1"
scan_mode = "hold"
`)
		rs := []readers.Reader{
			newReader("pn532", "/dev/ttyUSB0", "pn532-aaaaaaaa"),
			newReader("pn532", "/dev/ttyUSB1", "pn532-bbbbbbbb"),
			newReader("opticaldrive", "/dev/sr0", "opticaldrive-cccccccc"),
		}

		result, err := methods.HandleReaders(cfg, st, rs)
		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		require.Len(t, resp.Readers, 3)

		assert.Equal(t, config.ScanModeTap, resp.Readers[0].ScanMode)
		assert.Equal(t, config.ScanModeHold, resp.Readers[1].ScanMode)
		assert.Equal(t, config.ScanModeHold, resp.Readers[2].ScanMode)
	})

	t.Run("reports a track reader's mode, name and card", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, `
[[readers.connect]]
driver = "pn532"
path = "/dev/ttyUSB1"
scan_mode = "track"
name = "slot1"
`)
		empty := newReader("pn532", "/dev/ttyUSB0", "pn532-aaaaaaaa")
		slot := newReader("pn532", "/dev/ttyUSB1", "pn532-bbbbbbbb")
		st.SetReader(empty)
		st.SetReader(slot)
		st.SetReaderToken("pn532-bbbbbbbb", &tokens.Token{
			UID:      "cart-uid",
			Text:     "**launch:/games/mslug.zip",
			ReaderID: "pn532-bbbbbbbb",
		}, time.Now())

		result, err := methods.HandleReaders(cfg, st, []readers.Reader{empty, slot})
		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		require.Len(t, resp.Readers, 2)

		assert.Empty(t, resp.Readers[0].Name)
		assert.Nil(t, resp.Readers[0].Token)

		assert.Equal(t, config.ScanModeTrack, resp.Readers[1].ScanMode)
		assert.Equal(t, "slot1", resp.Readers[1].Name)
		require.NotNil(t, resp.Readers[1].Token)
		assert.Equal(t, "cart-uid", resp.Readers[1].Token.UID)
		assert.Equal(t, "pn532-bbbbbbbb", resp.Readers[1].Token.ReaderID)
		assert.Equal(t, "**launch:/games/mslug.zip", resp.Readers[1].Token.Text)
	})

	t.Run("a write on a track reader records the card's new contents", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, `
[[readers.connect]]
driver = "pn532"
path = "/dev/ttyUSB1"
scan_mode = "track"
`)
		plain := newReader("pn532", "/dev/ttyUSB0", "pn532-aaaaaaaa")
		slot := newReader("pn532", "/dev/ttyUSB1", "pn532-bbbbbbbb")
		st.SetReader(plain)
		st.SetReader(slot)
		for _, id := range []string{"pn532-aaaaaaaa", "pn532-bbbbbbbb"} {
			st.SetReaderToken(id, &tokens.Token{
				UID: id + "-uid", Text: "**launch:/games/old.zip", ReaderID: id,
			}, time.Now())
		}

		for _, id := range []string{"pn532-aaaaaaaa", "pn532-bbbbbbbb"} {
			methods.RecordWrittenToken(cfg, st, &tokens.Token{
				UID: id + "-uid", Text: "**launch:/games/new.zip", ReaderID: id,
			})
			assert.Equal(t, "**launch:/games/new.zip", st.GetWroteToken(id).Text)
		}

		got, ok := st.ReaderToken("pn532-bbbbbbbb")
		require.True(t, ok)
		assert.Equal(t, "**launch:/games/new.zip", got.Text, "a slot follows what was written to its card")
		got, ok = st.ReaderToken("pn532-aaaaaaaa")
		require.True(t, ok)
		assert.Equal(t, "**launch:/games/old.zip", got.Text, "other modes keep the card as it was scanned")
	})

	t.Run("no hold owner", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, "")
		rs := []readers.Reader{newReader("pn532", "/dev/ttyUSB0", "pn532-aaaaaaaa")}

		result, err := methods.HandleReaders(cfg, st, rs)
		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		assert.Empty(t, resp.HoldOwnerReaderID)
		assert.Empty(t, resp.HoldScanMode)
	})

	t.Run("hold owner reports its reader and effective policy", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, "[readers.scan]\nmode = \"hold\"")
		r := newReader("pn532", "/dev/ttyUSB0", "pn532-aaaaaaaa")
		st.SetReader(r)
		st.SetSoftwareToken(&tokens.Token{
			UID:      "secret-card-uid",
			Text:     "**launch:/games/secret.rom",
			ReaderID: "pn532-aaaaaaaa",
		})

		result, err := methods.HandleReaders(cfg, st, []readers.Reader{r})
		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		assert.Equal(t, "pn532-aaaaaaaa", resp.HoldOwnerReaderID)
		assert.Equal(t, config.ScanModeHold, resp.HoldScanMode)

		// Diagnostics must never carry what is written on the token.
		encoded, err := json.Marshal(resp)
		require.NoError(t, err)
		assert.NotContains(t, string(encoded), "secret-card-uid")
		assert.NotContains(t, string(encoded), "secret.rom")
	})

	// A reader can disconnect while it still owns the running media. Reporting
	// the owner with an empty mode reads as a missing field rather than a
	// policy that can still be resolved.
	t.Run("owner whose reader has disconnected still reports a mode", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, "[readers.scan]\nmode = \"hold\"")
		st.SetSoftwareToken(&tokens.Token{
			UID:      "card",
			Text:     "**launch:/games/game.rom",
			ReaderID: "pn532-gone",
		})

		result, err := methods.HandleReaders(cfg, st, nil)
		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		assert.Equal(t, "pn532-gone", resp.HoldOwnerReaderID)
		assert.Equal(t, config.ScanModeHold, resp.HoldScanMode)
	})

	// The exit path keeps the decision a disconnected reader was making, so a
	// hold reader on a globally-tap device still exits. Reporting the global
	// mode here told a client the opposite of what removal would do.
	t.Run("disconnected owner reports the mode its removal will use", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, "[readers.scan]\nmode = \"tap\"")
		st.SetSoftwareToken(&tokens.Token{
			UID:      "card",
			Text:     "**launch:/games/game.rom",
			ReaderID: "pn532-gone",
		})

		result, err := methods.HandleReaders(cfg, st, nil)
		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		assert.Equal(t, config.ScanModeHold, resp.HoldScanMode,
			"a disconnected owner keeps hold, so the report must say hold")
	})

	// A #tap owner whose reader disconnected declared its own mode, and that
	// still wins: the disconnect rule only covers an owner with no trait.
	t.Run("disconnected owner keeps its own tap override", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, "[readers.scan]\nmode = \"hold\"")
		st.SetSoftwareToken(&tokens.Token{
			UID:      "card",
			Text:     "#tap||**launch:/games/game.rom",
			ReaderID: "pn532-gone",
			Traits:   tokens.ResolveTraits(map[string]any{tokens.TraitTap: true}),
		})

		result, err := methods.HandleReaders(cfg, st, nil)
		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		assert.Equal(t, config.ScanModeTap, resp.HoldScanMode)
	})

	t.Run("hold owner reports its token override", func(t *testing.T) {
		t.Parallel()

		cfg, st := readersEnv(t, "[readers.scan]\nmode = \"hold\"")
		r := newReader("pn532", "/dev/ttyUSB0", "pn532-aaaaaaaa")
		st.SetReader(r)
		st.SetSoftwareToken(&tokens.Token{
			UID:      "card",
			Text:     "#tap||**launch:/games/game.rom",
			ReaderID: "pn532-aaaaaaaa",
			Traits:   tokens.ResolveTraits(map[string]any{tokens.TraitTap: true}),
		})

		result, err := methods.HandleReaders(cfg, st, []readers.Reader{r})
		require.NoError(t, err)
		resp, ok := result.(models.ReadersResponse)
		require.True(t, ok)
		assert.Equal(t, config.ScanModeTap, resp.HoldScanMode,
			"the owner's own override outranks its reader's configured mode")
	})
}

func requireReaderErrCategory(t *testing.T, err error, category string) {
	t.Helper()
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, category, clientErr.Category)
}
