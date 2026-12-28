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
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/methods"
	apimiddleware "github.com/ZaparooProject/zaparoo-core/v2/pkg/api/middleware"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/gorilla/websocket"
	"github.com/olahol/melody"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeRemoteListener wraps a real listener so tests can pretend connections
// arrived from a non-loopback address. Required because melody/net.http
// expose RemoteAddr through the underlying net.Conn — the only clean way
// to override it is at the listener layer.
type fakeRemoteListener struct {
	net.Listener
	fakeAddr net.Addr
}

func (l *fakeRemoteListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err //nolint:wrapcheck // pass-through wrapper for tests
	}
	return &fakeRemoteConn{Conn: c, fakeAddr: l.fakeAddr}, nil
}

type fakeRemoteConn struct {
	net.Conn
	fakeAddr net.Addr
}

func (c *fakeRemoteConn) RemoteAddr() net.Addr { return c.fakeAddr }

// startWSServer spins up a minimal httptest server whose only message
// handler is decryptIncomingFrame. fakeRemote, if non-nil, replaces the
// connection's RemoteAddr to simulate a non-loopback client.
func startWSServer(
	t *testing.T,
	encryptionEnabled bool,
	gateway *apimiddleware.EncryptionGateway,
	fakeRemote net.Addr,
) (wsURL string, cleanup func()) {
	t.Helper()

	m := newWebSocketSession()
	m.HandleMessage(func(s *melody.Session, msg []byte) {
		clientIP := apimiddleware.ParseRemoteIP(s.Request.RemoteAddr)
		isLocal := apimiddleware.IsLoopbackAddr(s.Request.RemoteAddr)
		var sourceIP string
		if clientIP != nil {
			sourceIP = clientIP.String()
		}
		pt, _, ok := decryptIncomingFrame(s, msg, gateway, encryptionEnabled, isLocal, sourceIP, false)
		if !ok {
			return
		}
		// Echo plaintext back so the loopback bypass test can observe success.
		_ = s.Write(pt)
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		_ = m.HandleRequest(w, r)
	})

	srv := httptest.NewUnstartedServer(mux)
	if fakeRemote != nil {
		var lc net.ListenConfig
		ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)
		srv.Listener = &fakeRemoteListener{Listener: ln, fakeAddr: fakeRemote}
	}
	srv.Start()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	wsURL = "ws://" + u.Host + "/api"

	cleanup = func() {
		_ = m.Close()
		srv.Close()
	}
	return wsURL, cleanup
}

// dialWS opens a gorilla/websocket connection. Caller must close the conn.
func dialWS(t *testing.T, wsURL string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, resp, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	require.NoError(t, err)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	return c
}

func TestWSInjectsPlaybackManager(t *testing.T) {
	t.Parallel()

	methodMap := NewMethodMap()
	playbackManager := &apiPlaybackStub{}
	err := methodMap.AddMethod("test.playback", func(env requests.RequestEnv) (any, error) {
		assert.Same(t, playbackManager, env.PlaybackManager)
		return map[string]bool{"ok": true}, nil
	})
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.SetupBasicMock()
	cfg, err := helpers.NewTestConfigWithPort(helpers.NewMemoryFS(), t.TempDir(), 0)
	require.NoError(t, err)
	st, _ := state.NewState(platform, "test-boot-uuid")
	t.Cleanup(st.StopService)
	db := &database.Database{UserDB: helpers.NewMockUserDBI(), MediaDB: helpers.NewMockMediaDBI()}
	m := newWebSocketSession()
	m.HandleMessage(handleWSMessage(
		methodMap, platform, cfg, st, make(chan *tokens.Token, 1), make(chan chan error, 1), db,
		nil, nil, nil, playbackManager, nil, nil, nil, nil, nil, nil, false,
	))

	mux := http.NewServeMux()
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		_ = m.HandleRequest(w, r)
	})
	srv := httptest.NewServer(mux)
	defer func() {
		_ = m.Close()
		srv.Close()
	}()
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	conn := dialWS(t, "ws://"+u.Host+"/api")
	defer func() { _ = conn.Close() }()

	require.NoError(t, conn.WriteMessage(websocket.TextMessage,
		[]byte(`{"jsonrpc":"2.0","method":"test.playback","id":1}`)))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, msg, err := conn.ReadMessage()
	require.NoError(t, err)

	var resp models.ResponseObject
	require.NoError(t, json.Unmarshal(msg, &resp))
	assert.Nil(t, resp.Error)
}

// TestWSNoContentResultIsNull pins the wire shape of a void method over the
// plaintext WebSocket path. The encrypted path is not tested separately:
// sendWSEncryptedResponse builds the identical models.ResponseObject and only
// then encrypts it, so TestNoContentResponseObjectCarriesNullResult in
// pkg/api/methods covers it by construction.
func TestWSNoContentResultIsNull(t *testing.T) {
	t.Parallel()

	methodMap := NewMethodMap()
	err := methodMap.AddMethod("test.nocontent", func(_ requests.RequestEnv) (any, error) {
		return methods.NoContent{}, nil
	})
	require.NoError(t, err)

	platform := mocks.NewMockPlatform()
	platform.SetupBasicMock()
	cfg, err := helpers.NewTestConfigWithPort(helpers.NewMemoryFS(), t.TempDir(), 0)
	require.NoError(t, err)
	st, _ := state.NewState(platform, "test-boot-uuid")
	t.Cleanup(st.StopService)
	db := &database.Database{UserDB: helpers.NewMockUserDBI(), MediaDB: helpers.NewMockMediaDBI()}
	m := newWebSocketSession()
	m.HandleMessage(handleWSMessage(
		methodMap, platform, cfg, st, make(chan *tokens.Token, 1), make(chan chan error, 1), db,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, false,
	))

	mux := http.NewServeMux()
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		_ = m.HandleRequest(w, r)
	})
	srv := httptest.NewServer(mux)
	defer func() {
		_ = m.Close()
		srv.Close()
	}()
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	conn := dialWS(t, "ws://"+u.Host+"/api")
	defer func() { _ = conn.Close() }()

	require.NoError(t, conn.WriteMessage(websocket.TextMessage,
		[]byte(`{"jsonrpc":"2.0","method":"test.nocontent","id":1}`)))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, msg, err := conn.ReadMessage()
	require.NoError(t, err)

	// Decode into raw messages: a decoded ResponseObject cannot tell a null
	// result apart from a missing result key, and the key must be present.
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(msg, &fields))

	result, ok := fields["result"]
	require.True(t, ok, "void method must send a result key, not omit it")
	assert.JSONEq(t, "null", string(result))
	assert.NotContains(t, fields, "error")
}

// TestWSEncryption_RemotePlaintextRejectedWhenEnabled pins:
// remote IP + encryption=true + plaintext frame → -32002 plaintext error,
// then connection closed.
func TestWSEncryption_RemotePlaintextRejectedWhenEnabled(t *testing.T) {
	t.Parallel()

	gateway := apimiddleware.NewEncryptionGateway(helpers.NewMockUserDBI())
	fakeRemote := &net.TCPAddr{IP: net.ParseIP("203.0.113.5"), Port: 12345}

	wsURL, cleanup := startWSServer(t, true, gateway, fakeRemote)
	defer cleanup()

	conn := dialWS(t, wsURL)
	defer func() { _ = conn.Close() }()

	// Send a plaintext JSON-RPC request — not an encrypted first frame.
	require.NoError(t, conn.WriteMessage(websocket.TextMessage,
		[]byte(`{"jsonrpc":"2.0","method":"version","id":1}`)))

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, msg, err := conn.ReadMessage()
	require.NoError(t, err, "server must send a plaintext error before closing")

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(msg, &parsed))
	errObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.InDelta(t, float64(-32002), errObj["code"], 0,
		"remote plaintext on encryption=true must trigger -32002")

	// Subsequent read should fail (server closed the connection).
	_, _, err = conn.ReadMessage()
	require.Error(t, err)
}

// TestWSEncryption_UnsupportedVersionPlaintextError pins:
// well-formed first frame with v=2 → -32001 plaintext error + close.
func TestWSEncryption_UnsupportedVersionPlaintextError(t *testing.T) {
	t.Parallel()

	gateway := apimiddleware.NewEncryptionGateway(helpers.NewMockUserDBI())
	fakeRemote := &net.TCPAddr{IP: net.ParseIP("203.0.113.5"), Port: 12345}

	wsURL, cleanup := startWSServer(t, true, gateway, fakeRemote)
	defer cleanup()

	conn := dialWS(t, wsURL)
	defer func() { _ = conn.Close() }()

	frame := apimiddleware.EncryptedFirstFrame{
		Version:     2,
		Ciphertext:  "AA==",
		AuthToken:   "00000000-0000-0000-0000-000000000000",
		SessionSalt: "3zMzoum7Y3eh+peN25WzDg==", // base64 of 16 bytes
	}
	//nolint:gosec // G117 false positive: hardcoded all-zero UUID, not a credential
	body, err := json.Marshal(frame)
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, body))

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, msg, err := conn.ReadMessage()
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(msg, &parsed))
	errObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.InDelta(t, float64(-32001), errObj["code"], 0,
		"unsupported encryption version must trigger -32001")

	// data.supported must be present per JSON-RPC 2.0 §5.1.
	errData, ok := errObj["data"].(map[string]any)
	require.True(t, ok)
	supported, ok := errData["supported"].([]any)
	require.True(t, ok)
	require.Len(t, supported, 1)
	assert.InDelta(t, float64(1), supported[0], 0)
}

// TestWSEncryption_LoopbackPlaintextAllowedWhenEnabled pins the spec
// contract: even with encryption=true, plaintext from 127.0.0.1 works
// without pairing. Run without overriding RemoteAddr — httptest naturally
// uses 127.0.0.1.
func TestWSEncryption_LoopbackPlaintextAllowedWhenEnabled(t *testing.T) {
	t.Parallel()

	gateway := apimiddleware.NewEncryptionGateway(helpers.NewMockUserDBI())

	wsURL, cleanup := startWSServer(t, true, gateway, nil)
	defer cleanup()

	conn := dialWS(t, wsURL)
	defer func() { _ = conn.Close() }()

	plaintext := []byte(`{"jsonrpc":"2.0","method":"version","id":1}`)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, plaintext))

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, got, err := conn.ReadMessage()
	require.NoError(t, err, "loopback plaintext must be accepted on encryption=true")
	assert.Equal(t, plaintext, got, "test echo handler returns the plaintext unchanged")
}

func TestWSAcceptsBatchSizedRequests(t *testing.T) {
	t.Parallel()

	gateway := apimiddleware.NewEncryptionGateway(helpers.NewMockUserDBI())

	wsURL, cleanup := startWSServer(t, true, gateway, nil)
	defer cleanup()

	conn := dialWS(t, wsURL)
	defer func() { _ = conn.Close() }()

	payload := bytes.Repeat([]byte("a"), 2048)
	message := append([]byte(`{"jsonrpc":"2.0","method":"test.echo","params":{"path":"`), payload...)
	message = append(message, []byte(`"},"id":1}`)...)
	require.Greater(t, len(message), 512, "payload must exceed melody's default message limit")
	require.Less(t, len(message), websocketMaxMessageSize)

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, message))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, got, err := conn.ReadMessage()
	require.NoError(t, err, "batch-sized request should not be rejected with close code 1009")
	assert.Equal(t, message, got)
}

func TestWSRejectsOverLimitRequests(t *testing.T) {
	t.Parallel()

	gateway := apimiddleware.NewEncryptionGateway(helpers.NewMockUserDBI())

	wsURL, cleanup := startWSServer(t, true, gateway, nil)
	defer cleanup()

	conn := dialWS(t, wsURL)
	defer func() { _ = conn.Close() }()

	payload := bytes.Repeat([]byte("a"), websocketMaxMessageSize)
	message := append([]byte(`{"jsonrpc":"2.0","method":"test.echo","params":{"path":"`), payload...)
	message = append(message, []byte(`"},"id":1}`)...)
	require.Greater(t, len(message), websocketMaxMessageSize)

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, message))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, _, err := conn.ReadMessage()
	require.Error(t, err, "over-limit request should be rejected")
	if !websocket.IsCloseError(err, websocket.CloseMessageTooBig) {
		assert.Contains(t, strings.ToLower(err.Error()), "message too big")
	}
}

// A plaintext first frame settles the session's transport mode, which is what
// re-enables notification delivery. Until that frame arrives the mode is
// unknown, because a paired client may negotiate encryption instead even when
// the server only treats encryption as optional.
func TestDecryptIncomingFrame_PlaintextFrameSettlesAuthState(t *testing.T) {
	t.Parallel()

	before := make(chan webSocketAuthState, 1)
	after := make(chan webSocketAuthState, 1)
	accepted := make(chan bool, 1)

	m := newWebSocketSession()
	m.HandleConnect(func(s *melody.Session) {
		// Mirror the real upgrade handler for the optional-encryption case.
		s.Set(melodySessionAuthStateKey, webSocketAuthUnsettled)
		s.Set(melodySessionNotifQueueKey, &wsNotificationQueue{})
	})
	// This runs on melody's readPump goroutine, so it reports back rather than
	// asserting: a failed require here would stop that goroutine before "ack"
	// is written and leave the test blocked on ReadMessage instead of failing.
	m.HandleMessage(func(s *melody.Session, msg []byte) {
		before <- getWebSocketAuthState(s)
		_, _, ok := decryptIncomingFrame(s, msg, nil, false, true, "127.0.0.1", false)
		accepted <- ok
		after <- getWebSocketAuthState(s)
		_ = s.Write([]byte("ack"))
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		_ = m.HandleRequest(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer func() { _ = m.Close() }()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	conn := dialWS(t, "ws://"+u.Host+"/api")
	defer func() { _ = conn.Close() }()

	require.NoError(t, conn.WriteMessage(
		websocket.TextMessage, []byte(`{"jsonrpc":"2.0","id":"1","method":"version"}`),
	))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, _, err = conn.ReadMessage()
	require.NoError(t, err)

	require.True(t, <-accepted, "a plaintext frame is accepted when encryption is optional")
	assert.Equal(t, webSocketAuthUnsettled, <-before,
		"transport mode is unknown until the client's first frame")
	assert.Equal(t, webSocketAuthPlaintext, <-after,
		"a plaintext first frame settles the session as plaintext")
}
