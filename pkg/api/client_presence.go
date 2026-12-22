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
	"strings"

	apimiddleware "github.com/ZaparooProject/zaparoo-core/v2/pkg/api/middleware"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/olahol/melody"
)

// maxClientProductLen bounds the name and version a client reports, which
// end up in hook scripts and logs.
const maxClientProductLen = 128

const melodySessionPresenceKey = "clientPresence"

// ClientInfo identifies an API client to the client hooks.
type ClientInfo struct {
	// Name and Version are the first product in the client's User-Agent,
	// such as "Zaparoo-Frontend" and "2.3.0". Both are empty when it sent none.
	Name    string
	Version string
	// Local is true when the client is on the same device.
	Local bool
}

// ClientEvents receives the start and end of API client sessions. Calls for
// one session arrive in order, connect before disconnect, and must not block.
type ClientEvents interface {
	ClientConnected(info ClientInfo)
	ClientDisconnected(info ClientInfo)
}

// clientPresence reports one client session to ClientEvents. A session
// connects once it has authenticated, not when its socket opens, so a client
// that never authenticates runs no hook. Only a session that connected
// reports its disconnect.
type clientPresence struct {
	events    ClientEvents
	info      ClientInfo
	mu        syncutil.Mutex
	connected bool
	closed    bool
}

func newClientPresence(events ClientEvents, info ClientInfo) *clientPresence {
	if events == nil {
		return nil
	}
	return &clientPresence{events: events, info: info}
}

// connect reports the session started. Later calls do nothing, as does a
// call after the session closed. The event is sent under the lock so a
// disconnect racing it cannot be reported first.
func (p *clientPresence) connect() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.connected || p.closed {
		return
	}
	p.connected = true
	p.events.ClientConnected(p.info)
}

// disconnect reports the session ended, if it connected.
func (p *clientPresence) disconnect() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.connected {
		p.events.ClientDisconnected(p.info)
	}
}

// webSocketClientInfo describes the client behind a WebSocket upgrade.
func webSocketClientInfo(r *http.Request) ClientInfo {
	if r == nil {
		return ClientInfo{}
	}
	name, version := parseClientProduct(r.UserAgent())
	return ClientInfo{Name: name, Version: version, Local: apimiddleware.IsLocalRequest(r)}
}

// parseClientProduct reads the first product of a User-Agent, such as
// "Zaparoo-Frontend/2.3.0" in "Zaparoo-Frontend/2.3.0 (mister)".
func parseClientProduct(userAgent string) (name, version string) {
	product := strings.TrimSpace(userAgent)
	if end := strings.IndexAny(product, " \t"); end >= 0 {
		product = product[:end]
	}
	name, version, _ = strings.Cut(product, "/")
	return truncateClientProduct(name), truncateClientProduct(version)
}

func truncateClientProduct(s string) string {
	if len(s) <= maxClientProductLen {
		return s
	}
	return strings.ToValidUTF8(s[:maxClientProductLen], "")
}

func attachClientPresence(s *melody.Session, events ClientEvents) {
	if p := newClientPresence(events, webSocketClientInfo(s.Request)); p != nil {
		s.Set(melodySessionPresenceKey, p)
	}
}

// connectClientPresence reports a session whose transport mode settled, if it
// authenticated. A legacy remote client is admitted without credentials, so
// settling alone does not make it one a hook may run for.
func connectClientPresence(s *melody.Session) {
	if sessionGrant(s.Request, getClientSession(s), "").Authenticated() {
		getClientPresence(s).connect()
	}
}

func getClientPresence(s *melody.Session) *clientPresence {
	v, ok := s.Get(melodySessionPresenceKey)
	if !ok {
		return nil
	}
	p, ok := v.(*clientPresence)
	if !ok {
		return nil
	}
	return p
}
