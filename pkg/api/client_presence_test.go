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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/olahol/melody"
	"github.com/stretchr/testify/assert"
)

type clientEvent struct {
	kind string
	info ClientInfo
}

type clientEventRecorder struct {
	events []clientEvent
	mu     syncutil.Mutex
}

func (r *clientEventRecorder) ClientConnected(info ClientInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, clientEvent{kind: "connected", info: info})
}

func (r *clientEventRecorder) ClientDisconnected(info ClientInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, clientEvent{kind: "disconnected", info: info})
}

func (r *clientEventRecorder) recorded() []clientEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]clientEvent(nil), r.events...)
}

func TestParseClientProduct(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, userAgent, wantName, wantVersion string
	}{
		{name: "frontend", userAgent: "Zaparoo-Frontend/2.3.0", wantName: "Zaparoo-Frontend", wantVersion: "2.3.0"},
		{
			name: "comment after product", userAgent: "Zaparoo-Core/2.18.0 (mister; linux/arm)",
			wantName: "Zaparoo-Core", wantVersion: "2.18.0",
		},
		{name: "tab after product", userAgent: "Tool/1\tOther/2", wantName: "Tool", wantVersion: "1"},
		{name: "no version", userAgent: "curl", wantName: "curl"},
		{name: "none", userAgent: ""},
		{name: "surrounding space", userAgent: "  Tool/1  ", wantName: "Tool", wantVersion: "1"},
		{
			name: "long name is cut", userAgent: strings.Repeat("a", 300) + "/1",
			wantName: strings.Repeat("a", maxClientProductLen), wantVersion: "1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			name, version := parseClientProduct(tt.userAgent)
			assert.Equal(t, tt.wantName, name)
			assert.Equal(t, tt.wantVersion, version)
		})
	}
}

func TestClientPresence(t *testing.T) {
	t.Parallel()

	info := ClientInfo{Name: "Zaparoo-Frontend", Version: "2.3.0", Local: true}

	t.Run("connects once and disconnects once", func(t *testing.T) {
		t.Parallel()
		rec := &clientEventRecorder{}
		p := newClientPresence(rec, info)
		p.connect()
		p.connect()
		p.disconnect()
		p.disconnect()
		assert.Equal(t, []clientEvent{{"connected", info}, {"disconnected", info}}, rec.recorded())
	})

	t.Run("a session that never connected reports nothing", func(t *testing.T) {
		t.Parallel()
		rec := &clientEventRecorder{}
		p := newClientPresence(rec, info)
		p.disconnect()
		p.connect()
		assert.Empty(t, rec.recorded(), "no connect after close, no disconnect without connect")
	})

	t.Run("no events receiver", func(t *testing.T) {
		t.Parallel()
		p := newClientPresence(nil, info)
		assert.Nil(t, p)
		p.connect()
		p.disconnect()
	})
}

// A platform with legacy access admits remote clients without credentials.
// They settle as plaintext like a local client does, but run no hook.
func TestClientPresenceNeedsAnAuthenticatedSession(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		remoteAddr string
		want       int
	}{
		{name: "local plaintext", remoteAddr: "127.0.0.1:5000", want: 2},
		{name: "legacy remote plaintext", remoteAddr: "203.0.113.5:5000"},
	}
	for _, tt := range tests {
		for _, queued := range []bool{true, false} {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				rec := &clientEventRecorder{}
				r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v0.1", http.NoBody)
				r.RemoteAddr = tt.remoteAddr
				s := &melody.Session{Request: r}
				if queued {
					s.Set(melodySessionNotifQueueKey, &wsNotificationQueue{})
				}
				attachClientPresence(s, rec)
				settleWebSocketTransport(s, webSocketAuthPlaintext, false)
				getClientPresence(s).disconnect()
				assert.Len(t, rec.recorded(), tt.want)
			})
		}
	}
}
