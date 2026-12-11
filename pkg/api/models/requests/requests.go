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

package requests

import (
	"context"
	"encoding/json"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/kiosk"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/profiles"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
)

type RequestEnv struct {
	// Context is the per-request context. It should be derived from the app's
	// state context (st.GetContext()) with config.APIRequestTimeout, so it
	// cancels on app shutdown and on timeout. For HTTP, it should also cancel
	// when the HTTP connection closes.
	Context       context.Context
	Platform      platforms.Platform
	Config        *config.Instance
	State         *state.State
	Database      *database.Database
	LimitsManager *playtime.LimitsManager
	Profiles      *profiles.Service
	// Kiosk is the device's kiosk lock. Nil means the device has none, which
	// every query on it reports as off.
	Kiosk           *kiosk.Service
	LauncherCache   *helpers.LauncherCache
	Player          audio.Player
	PlaybackManager audio.PlaybackManager
	UI              *uievents.Service
	TokenQueue      chan<- *tokens.Token
	ConfirmQueue    chan<- chan error
	IndexPauser     *syncutil.Pauser
	ScrapePauser    *syncutil.Pauser
	BackupPauser    *syncutil.Pauser
	// InputSession is non-nil only for durable transports such as WebSocket.
	// It owns keyboard and gamepad inputs held across requests.
	InputSession platforms.InputSession
	// ZapScriptHold is non-nil only for durable transports such as WebSocket.
	// It disables ZapScript until the connection closes and reports whether
	// this call acquired a new hold.
	ZapScriptHold func() (acquired bool)
	// LevelsSubscribe is non-nil only for WebSocket connections. It turns
	// the media.levels notification on or off for the connection.
	LevelsSubscribe func(enabled bool)
	ClientID        string
	PlatformID      string
	// ClientRole is the paired client's permission role ("admin" or
	// "member"), or "" when the request carries no paired identity (local
	// connections, plaintext WebSocket, HTTP). See pkg/api/permissions.
	ClientRole string
	// PairedClientID is the paired client's stable ID, the same across its
	// connections, or "" when the request carries no paired identity.
	PairedClientID string
	Params         json.RawMessage
	IsLocal        bool
	// APIKeyAuthenticated is true when static API-key middleware authenticated
	// this non-paired request. It grants admin authority, not localhost access.
	APIKeyAuthenticated bool
	// ExcludeHidden is the normalized browse preference for this request only.
	// It is not authorization and never applies to explicit launch resolution.
	ExcludeHidden bool
}
