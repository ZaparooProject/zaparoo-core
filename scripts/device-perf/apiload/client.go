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

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/gorilla/websocket"
)

var errClosed = errors.New("connection closed")

type rpcError struct {
	Message string `json:"message"`
	Code    int    `json:"code"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message) }

type rpcResponse struct {
	Error  *rpcError       `json:"error"`
	Method string          `json:"method"`
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	size   int
}

// client is one WebSocket connection to Core. Calls on it run concurrently,
// as the clients' own requests do; Core decides how many it works on at once.
type client struct {
	conn    *websocket.Conn
	rec     *recorder
	pending map[string]chan rpcResponse
	done    chan struct{}
	mu      syncutil.Mutex
	writeMu syncutil.Mutex
	nextID  atomic.Int64
	notes   atomic.Int64
	timeout time.Duration
}

func dial(ctx context.Context, url, key, socket string, rec *recorder, timeout time.Duration) (*client, error) {
	header := http.Header{}
	if key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	if socket != "" {
		// Core's Unix listener, as a hosted frontend reaches it. The URL's
		// host is then only a name.
		dialer.NetDialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}
	}
	conn, resp, err := dialer.DialContext(ctx, url, header)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", url, err)
	}
	conn.SetReadLimit(-1)
	c := &client{
		conn:    conn,
		rec:     rec,
		pending: make(map[string]chan rpcResponse),
		done:    make(chan struct{}),
		timeout: timeout,
	}
	go c.readLoop()
	return c, nil
}

func (c *client) close() {
	_ = c.conn.Close()
	<-c.done
}

func (c *client) readLoop() {
	defer close(c.done)
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			c.mu.Lock()
			for id, ch := range c.pending {
				close(ch)
				delete(c.pending, id)
			}
			c.mu.Unlock()
			return
		}
		var resp rpcResponse
		if json.Unmarshal(data, &resp) != nil {
			continue
		}
		if resp.Method != "" || len(resp.ID) == 0 {
			c.notes.Add(1)
			continue
		}
		resp.size = len(data)
		id := string(resp.ID)
		c.mu.Lock()
		ch, ok := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ok {
			ch <- resp
		}
	}
}

// call sends one request, waits for its response and records the round trip
// under label. out, when not nil, receives the decoded result.
func (c *client) call(ctx context.Context, label, method string, params, out any) (time.Duration, error) {
	id := strconv.FormatInt(c.nextID.Add(1), 10)
	req := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": method}
	if params != nil {
		req["params"] = params
	}
	body, err := json.Marshal(req)
	if err != nil {
		return 0, fmt.Errorf("marshal %s: %w", method, err)
	}
	ch := make(chan rpcResponse, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()

	start := time.Now()
	c.writeMu.Lock()
	err = c.conn.WriteMessage(websocket.TextMessage, body)
	c.writeMu.Unlock()
	if err != nil {
		c.forget(id)
		c.rec.record(label, method, 0, 0, err)
		return 0, fmt.Errorf("write %s: %w", method, err)
	}

	timer := time.NewTimer(c.timeout)
	defer timer.Stop()
	select {
	case resp, ok := <-ch:
		elapsed := time.Since(start)
		if !ok {
			c.rec.record(label, method, elapsed, 0, errClosed)
			return elapsed, errClosed
		}
		var callErr error
		if resp.Error != nil {
			callErr = resp.Error
		} else if out != nil {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				callErr = fmt.Errorf("decode %s: %w", method, err)
			}
		}
		c.rec.record(label, method, elapsed, resp.size, callErr)
		return elapsed, callErr
	case <-timer.C:
		c.forget(id)
		err := fmt.Errorf("%s: no response after %s", method, c.timeout)
		c.rec.record(label, method, c.timeout, 0, err)
		return c.timeout, err
	case <-ctx.Done():
		c.forget(id)
		c.rec.cancel(label, method)
		return time.Since(start), fmt.Errorf("%s: %w", method, ctx.Err())
	}
}

func (c *client) forget(id string) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}
