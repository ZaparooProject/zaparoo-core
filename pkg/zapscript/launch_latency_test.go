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

package zapscript

import (
	"bytes"
	"testing"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// captureDebugLog sends the global logger to a buffer at debug level for the
// rest of the test.
func captureDebugLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	originalLogger := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.DebugLevel)
	t.Cleanup(func() { log.Logger = originalLogger })
	return &buf
}

// A launch from a scanned token logs how long it took from the scan to the
// point the platform is asked to start the media.
func TestLaunchClosure_LogsScanToLaunchLatency(t *testing.T) {
	buf := captureDebugLog(t)
	mockPlatform := admitPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("LaunchMedia", cfg, "/games/NES/Mario.nes",
		mock.Anything, mock.Anything, mock.Anything).Return(nil).Once()

	env := &platforms.CmdEnv{
		Cmd:      zapscript.Command{Name: "launch", AdvArgs: zapscript.NewAdvArgs(map[string]string{})},
		Cfg:      cfg,
		Source:   "reader",
		ScanTime: time.Now().Add(-250 * time.Millisecond),
	}
	launch := getLaunchClosure(mockPlatform, env, false)
	require.NoError(t, launch(launchTarget{path: "/games/NES/Mario.nes", systemID: "NES"}))

	out := buf.String()
	assert.Contains(t, out, `"message":"scan to launch"`)
	assert.Contains(t, out, `"source":"reader"`)
	assert.Contains(t, out, `"sinceScan":`)
	mockPlatform.AssertExpectations(t)
}

// A command with no token time has no scan to measure from, so nothing is
// logged rather than a duration since the zero time.
func TestLaunchClosure_NoScanTimeNoLatencyLog(t *testing.T) {
	buf := captureDebugLog(t)
	mockPlatform := admitPlatform()
	cfg := &config.Instance{}
	mockPlatform.On("LaunchMedia", cfg, "/games/NES/Mario.nes",
		mock.Anything, mock.Anything, mock.Anything).Return(nil).Once()

	env := &platforms.CmdEnv{
		Cmd: zapscript.Command{Name: "launch", AdvArgs: zapscript.NewAdvArgs(map[string]string{})},
		Cfg: cfg,
	}
	launch := getLaunchClosure(mockPlatform, env, false)
	require.NoError(t, launch(launchTarget{path: "/games/NES/Mario.nes", systemID: "NES"}))

	assert.NotContains(t, buf.String(), "scan to launch")
	mockPlatform.AssertExpectations(t)
}
