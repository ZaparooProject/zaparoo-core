//go:build !windows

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

package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/idle"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const hookStartupKey = "hook-startup-key"

// hookStartupPlatform has a client connect while StartPost runs, and records
// whether a key press from its hook came before StartPost returned.
type hookStartupPlatform struct {
	*embeddedTestPlatform
	conn    *websocket.Conn
	pressed chan bool
	addr    net.Addr
	started atomic.Bool
}

func (p *hookStartupPlatform) StartPost(
	ctx context.Context, _ *config.Instance, _ platforms.LauncherContextManager,
	_ func() *models.ActiveMedia, _ func(*models.ActiveMedia), _ *database.Database, _ *idle.Scheduler,
) error {
	dialer := websocket.Dialer{NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", p.addr.String())
	}}
	conn, resp, err := dialer.DialContext(ctx, "ws://core.invalid/api/v0.1",
		http.Header{"Authorization": {"Bearer " + hookStartupKey}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return fmt.Errorf("dial api: %w", err)
	}
	p.conn = conn
	request := []byte(`{"jsonrpc":"2.0","id":1,"method":"version"}`)
	if err := conn.WriteMessage(websocket.TextMessage, request); err != nil {
		return fmt.Errorf("send request: %w", err)
	}
	// The reply follows the connect event, so the hook is queued by now.
	if _, _, err := conn.ReadMessage(); err != nil {
		return fmt.Errorf("read reply: %w", err)
	}
	// An absence check: long enough for a worker that is already running.
	select {
	case <-p.pressed:
		return errors.New("client hook ran before StartPost returned")
	case <-time.After(250 * time.Millisecond):
	}
	p.started.Store(true)
	return nil
}

func (p *hookStartupPlatform) KeyboardPress(string) error {
	p.pressed <- p.started.Load()
	return nil
}

func TestClientHooksWaitForPlatformStartup(t *testing.T) {
	previousCache := helpers.GlobalLauncherCache
	t.Cleanup(func() { helpers.GlobalLauncherCache = previousCache })
	helpers.GlobalLauncherCache = &helpers.LauncherCache{}

	// A connected client starts the device monitor, which would otherwise read
	// the host's system bus and probe the internet.
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "no-bus"))
	base, cfg, opts := embeddedFixture(t, t.TempDir())
	cfg.SetInternetCheck(false)
	base.On("StartPre", mock.Anything).Return(nil)
	base.On("Stop").Return(nil)
	base.On("LookupMapping", mock.Anything).Return("", false).Maybe()
	opts.APIKeys = func() []string { return []string{hookStartupKey} }
	cfg.SetServiceOnClientConnect("**input.keyboard:{f1}")
	platform := &hookStartupPlatform{
		embeddedTestPlatform: base, addr: opts.Listener.Addr(), pressed: make(chan bool, 1),
	}

	result, err := StartEmbedded(platform, cfg, opts)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = platform.conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		assert.NoError(t, result.StopContext(ctx))
	})
	select {
	case started := <-platform.pressed:
		assert.True(t, started)
	case <-time.After(10 * time.Second):
		t.Fatal("the hook queued during startup never ran")
	}
}
