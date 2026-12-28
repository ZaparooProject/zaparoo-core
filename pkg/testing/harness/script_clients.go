//go:build linux && !android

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

package harness

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/client"
	"github.com/gorilla/websocket"
	"github.com/rogpeppe/go-internal/testscript"
)

// cmdWSClient opens and closes WebSocket API clients that name themselves
// with a User-Agent, the way the Frontend and Core's own CLI do. open waits
// for the reply to one request, so the client has authenticated by the time
// the next line runs.
//
//	ws-client open NAME USER-AGENT
//	ws-client close NAME
func cmdWSClient(ts *testscript.TestScript, neg bool, args []string) {
	noNeg(ts, neg, "ws-client")
	st := running(ts)
	switch {
	case len(args) == 3 && args[0] == "open":
		if _, ok := st.wsClients[args[1]]; ok {
			ts.Fatalf("ws-client: %s is already open", args[1])
		}
		conn := openWSClient(ts, st.in, args[2])
		if st.wsClients == nil {
			st.wsClients = map[string]*websocket.Conn{}
		}
		st.wsClients[args[1]] = conn
		ts.Defer(func() { _ = conn.Close() })
	case len(args) == 2 && args[0] == "close":
		conn, ok := st.wsClients[args[1]]
		if !ok {
			ts.Fatalf("ws-client: %s is not open", args[1])
		}
		delete(st.wsClients, args[1])
		ts.Check(conn.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
		ts.Check(conn.Close())
	default:
		ts.Fatalf("usage: ws-client open NAME USER-AGENT | ws-client close NAME")
	}
}

// closeWSClients drops the named clients along with the service they were
// connected to, so a script can open the same names on the next one.
func (st *scriptState) closeWSClients() {
	for _, conn := range st.wsClients {
		_ = conn.Close()
	}
	st.wsClients = nil
}

func openWSClient(ts *testscript.TestScript, in *Instance, userAgent string) *websocket.Conn {
	ctx, cancel := ctxFor(ScriptWaitTimeout)
	defer cancel()
	socket := filepath.Join(in.Layout.Temp, "api.sock")
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	header := http.Header{}
	header.Set("User-Agent", userAgent)
	header.Set("Authorization", "Bearer "+in.API.Key)
	conn, resp, err := dialer.DialContext(ctx, "ws://core.invalid"+client.APIPath, header)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	ts.Check(err)
	deadline, _ := ctx.Deadline()
	ts.Check(conn.SetReadDeadline(deadline))
	ts.Check(conn.WriteMessage(websocket.TextMessage,
		[]byte(`{"jsonrpc":"2.0","id":"ws-client","method":"version"}`)))
	for {
		var reply struct {
			ID json.RawMessage `json:"id"`
		}
		ts.Check(conn.ReadJSON(&reply))
		if string(reply.ID) == `"ws-client"` {
			break
		}
	}
	ts.Check(conn.SetReadDeadline(time.Time{}))
	return conn
}
