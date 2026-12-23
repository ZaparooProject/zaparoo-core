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

package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dialClientHookWS opens a WebSocket to server, over its Unix socket with the
// listener key when unix is set, else over its TCP listener.
func dialClientHookWS(t *testing.T, server *networkTestServer, unix bool, userAgent string) *websocket.Conn {
	t.Helper()
	header := http.Header{}
	header.Set("User-Agent", userAgent)
	header.Set("Authorization", "Bearer "+networkTestListenerKey)
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	url := "ws://" + server.listener.Addr().String() + "/api/v0.1"
	if unix {
		dialer.NetDialContext = server.dialUnix
		url = "ws://core.invalid/api/v0.1"
	}
	conn, resp, err := dialer.DialContext(t.Context(), url, header)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	return conn
}

func closeClientHookWS(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	require.NoError(t, conn.WriteMessage(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
	require.NoError(t, conn.Close())
}

// localClientEvents serves only the Unix listener, whose clients are on the
// device, and reports to rec.
func localClientEvents(rec *clientEventRecorder) func(*ListenerOptions) {
	return func(o *ListenerOptions) {
		o.ClientEvents = rec
		o.Network = false
	}
}

func TestWebSocketClientEvents(t *testing.T) {
	t.Parallel()

	frontend := ClientInfo{Name: "Zaparoo-Frontend", Version: "2.3.0", Local: true}

	t.Run("a client connects when it speaks and disconnects when it leaves", func(t *testing.T) {
		t.Parallel()
		rec := &clientEventRecorder{}
		server := startAPITestServer(t, helpers.NewMemoryFS(), "127.0.0.1", 0, apiTestUnixNetwork,
			localClientEvents(rec))
		conn := dialClientHookWS(t, server, true, "Zaparoo-Frontend/2.3.0")

		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(networkTestVersionCall)))
		var reply map[string]json.RawMessage
		require.NoError(t, conn.ReadJSON(&reply))
		require.Contains(t, reply, "result")
		assert.Equal(t, []clientEvent{{"connected", frontend}}, rec.recorded())

		closeClientHookWS(t, conn)
		require.Eventually(t, func() bool { return len(rec.recorded()) == 2 }, 5*time.Second, time.Millisecond)
		assert.Equal(t, []clientEvent{{"connected", frontend}, {"disconnected", frontend}}, rec.recorded())
		server.stop(t)
	})

	t.Run("a client that only listens connects once its transport settles", func(t *testing.T) {
		t.Parallel()
		rec := &clientEventRecorder{}
		server := startAPITestServer(t, helpers.NewMemoryFS(), "127.0.0.1", 0, apiTestUnixNetwork,
			localClientEvents(rec))
		conn := dialClientHookWS(t, server, true, "Listener/1")

		require.Eventually(t, func() bool { return len(rec.recorded()) == 1 }, 5*time.Second, time.Millisecond)
		listener := ClientInfo{Name: "Listener", Version: "1", Local: true}
		assert.Equal(t, []clientEvent{{"connected", listener}}, rec.recorded())
		closeClientHookWS(t, conn)
		require.Eventually(t, func() bool { return len(rec.recorded()) == 2 }, 5*time.Second, time.Millisecond)
		server.stop(t)
	})

	t.Run("a remote client with an API key connects", func(t *testing.T) {
		t.Parallel()
		rec := &clientEventRecorder{}
		server := startAPITestServer(t, helpers.NewMemoryFS(), "127.0.0.1", 0, apiTestSuppliedTCP,
			func(o *ListenerOptions) { o.ClientEvents = rec })
		conn := dialClientHookWS(t, server, false, "Tool/1")
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(networkTestVersionCall)))
		var reply map[string]json.RawMessage
		require.NoError(t, conn.ReadJSON(&reply))
		assert.Equal(t, []clientEvent{{"connected", ClientInfo{Name: "Tool", Version: "1"}}}, rec.recorded())
		server.stop(t)
	})

	t.Run("a remote client that never authenticates does not connect", func(t *testing.T) {
		t.Parallel()
		rec := &clientEventRecorder{}
		// A supplied TCP listener's clients are never at the device.
		server := startAPITestServer(t, helpers.NewMemoryFS(), "127.0.0.1", 0, apiTestSuppliedTCP,
			func(o *ListenerOptions) { o.ClientEvents = rec })
		server.cfg.SetEncryptionEnabled(true)
		conn := dialClientHookWS(t, server, false, "Zaparoo-Frontend/2.3.0")

		// Plaintext from a remote client is refused when encryption is on.
		// The refusal shows the server handled the session past its connect.
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(networkTestVersionCall)))
		var reply map[string]json.RawMessage
		require.NoError(t, conn.ReadJSON(&reply))
		require.Contains(t, reply, "error")
		assert.Empty(t, rec.recorded())
		server.stop(t)
	})
}
