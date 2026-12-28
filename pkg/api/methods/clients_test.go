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

package methods

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/permissions"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/userdb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleClients_Success(t *testing.T) {
	t.Parallel()

	mockUserDB := helpers.NewMockUserDBI()
	mockUserDB.On("ListClients").Return([]database.Client{
		{ClientID: "id-1", ClientName: "App One", CreatedAt: 1700000000, LastSeenAt: 1700001000},
		{ClientID: "id-2", ClientName: "App Two", CreatedAt: 1700100000, LastSeenAt: 1700101000},
	}, nil)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{UserDB: mockUserDB},
		IsLocal:  true,
	}

	result, err := HandleClients(env)
	require.NoError(t, err)

	resp, ok := result.(models.ClientsResponse)
	require.True(t, ok)
	require.Len(t, resp.Clients, 2)
	assert.Equal(t, "id-1", resp.Clients[0].ClientID)
	assert.Equal(t, "App One", resp.Clients[0].ClientName)
	assert.Equal(t, int64(1700000000), resp.Clients[0].CreatedAt)
	assert.Equal(t, int64(1700001000), resp.Clients[0].LastSeenAt)
	assert.Equal(t, "id-2", resp.Clients[1].ClientID)
	mockUserDB.AssertExpectations(t)
}

func TestHandleClients_Empty(t *testing.T) {
	t.Parallel()

	mockUserDB := helpers.NewMockUserDBI()
	mockUserDB.On("ListClients").Return([]database.Client{}, nil)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{UserDB: mockUserDB},
		IsLocal:  true,
	}

	result, err := HandleClients(env)
	require.NoError(t, err)
	resp, ok := result.(models.ClientsResponse)
	require.True(t, ok)
	assert.Empty(t, resp.Clients)
}

func TestHandleClients_DatabaseError(t *testing.T) {
	t.Parallel()

	mockUserDB := helpers.NewMockUserDBI()
	mockUserDB.On("ListClients").Return([]database.Client{}, errors.New("db error"))

	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{UserDB: mockUserDB},
		IsLocal:  true,
	}

	_, err := HandleClients(env)
	require.Error(t, err)
}

func TestHandleClients_RemoteRejected(t *testing.T) {
	t.Parallel()

	mockUserDB := helpers.NewMockUserDBI()
	// Expect no DB call since we should be rejected before reaching it.
	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{UserDB: mockUserDB},
		IsLocal:  false,
	}

	_, err := HandleClients(env)
	require.ErrorIs(t, err, ErrLocalhostOnly)
	mockUserDB.AssertNotCalled(t, "ListClients")
}

func TestHandleClientsCurrent(t *testing.T) {
	t.Parallel()

	adminCapabilities := []string{
		string(permissions.CapDeviceBluetooth),
		string(permissions.CapDevicePower),
		string(permissions.CapInput),
		string(permissions.CapPlaytimeExtend),
		string(permissions.CapProfilesManage),
		string(permissions.CapScreenshot),
		string(permissions.CapSettingsWrite),
		string(permissions.CapUpdateApply),
	}
	memberCapabilities := []string{
		string(permissions.CapInput),
		string(permissions.CapScreenshot),
	}
	//nolint:govet // Test table field order favors readability.
	tests := []struct {
		name                string
		clientRole          string
		wantRole            string
		wantCapabilities    []string
		wantAccess          permissions.Access
		isLocal             bool
		apiKeyAuthenticated bool
		wantPaired          bool
	}{
		{
			name:             "remote paired member",
			clientRole:       string(permissions.RoleMember),
			wantRole:         string(permissions.RoleMember),
			wantCapabilities: memberCapabilities,
			wantAccess:       permissions.AccessMember,
			wantPaired:       true,
		},
		{
			name:             "remote paired admin",
			clientRole:       string(permissions.RoleAdmin),
			wantRole:         string(permissions.RoleAdmin),
			wantCapabilities: adminCapabilities,
			wantAccess:       permissions.AccessAdmin,
			wantPaired:       true,
		},
		{
			name:             "remote legacy is fail closed",
			wantCapabilities: []string{},
			wantAccess:       permissions.AccessLegacy,
		},
		{
			name:                "API key is unpaired admin",
			wantCapabilities:    adminCapabilities,
			wantAccess:          permissions.AccessAdmin,
			apiKeyAuthenticated: true,
		},
		{
			name:             "local unpaired gets local grant",
			wantCapabilities: adminCapabilities,
			wantAccess:       permissions.AccessLocalhost,
			isLocal:          true,
		},
		{
			name:             "local paired member gets local grant",
			clientRole:       string(permissions.RoleMember),
			wantRole:         string(permissions.RoleMember),
			wantCapabilities: adminCapabilities,
			wantAccess:       permissions.AccessLocalhost,
			isLocal:          true,
			wantPaired:       true,
		},
		{
			name:             "unknown paired role degrades to member",
			clientRole:       "superuser",
			wantCapabilities: memberCapabilities,
			wantAccess:       permissions.AccessMember,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := HandleClientsCurrent(requests.RequestEnv{
				ClientRole:          tt.clientRole,
				IsLocal:             tt.isLocal,
				APIKeyAuthenticated: tt.apiKeyAuthenticated,
			})
			require.NoError(t, err)
			resp, ok := result.(models.ClientsCurrentResponse)
			require.True(t, ok)
			assert.Equal(t, tt.wantPaired, resp.Paired)
			assert.Equal(t, string(tt.wantAccess), resp.Access)
			assert.Equal(t, tt.wantCapabilities, resp.Capabilities)
			assert.NotNil(t, resp.Capabilities)
			if tt.wantPaired {
				require.NotNil(t, resp.Role)
				assert.Equal(t, tt.wantRole, *resp.Role)
			} else {
				assert.Nil(t, resp.Role)
			}
		})
	}
}

// Note on revocation semantics: HandleClientsDelete is forward-only —
// it deletes the row but does not actively close in-flight WebSocket
// sessions. The "new connections fail after revoke" property is
// covered end-to-end by `TestIntegration_RevokedClientCannotConnect` in
// `pkg/api/integration_encryption_test.go`, which mocks
// `GetClientByToken` to return an error post-revoke and asserts
// `EstablishSession` rejects with `ErrUnknownAuthToken`. The tests
// below cover only the HTTP/RPC handler shape.

func TestHandleClientsDelete_Success(t *testing.T) {
	t.Parallel()

	env, mockUserDB, _ := newProfilesEnv(t)
	env.IsLocal = true
	mockUserDB.On("DeleteClient", "client-uuid").Return(nil)

	params, err := json.Marshal(models.ClientsDeleteParams{ClientID: "client-uuid"})
	require.NoError(t, err)
	env.Params = params

	result, err := HandleClientsDelete(env)
	require.NoError(t, err)
	_, ok := result.(NoContent)
	assert.True(t, ok)
	mockUserDB.AssertExpectations(t)
}

func TestHandleClientsDelete_MissingClientID(t *testing.T) {
	t.Parallel()

	mockUserDB := helpers.NewMockUserDBI()
	params, err := json.Marshal(models.ClientsDeleteParams{ClientID: ""})
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{UserDB: mockUserDB},
		IsLocal:  true,
		Params:   params,
	}

	_, err = HandleClientsDelete(env)
	require.Error(t, err)
	mockUserDB.AssertNotCalled(t, "DeleteClient")
}

func TestHandleClientsDelete_DatabaseError(t *testing.T) {
	t.Parallel()

	env, mockUserDB, _ := newProfilesEnv(t)
	env.IsLocal = true
	mockUserDB.On("DeleteClient", "client-uuid").Return(errors.New("disk I/O error"))

	params, err := json.Marshal(models.ClientsDeleteParams{ClientID: "client-uuid"})
	require.NoError(t, err)
	env.Params = params

	_, err = HandleClientsDelete(env)
	var clientErr *models.ClientError
	require.ErrorAs(t, err, &clientErr)
	assert.Equal(t, models.ErrorCategoryInternal, clientErr.Category)
}

func TestHandleClientsDelete_ErrorCategories(t *testing.T) {
	t.Parallel()

	tests := []struct {
		err      error
		category string
	}{
		{err: fmt.Errorf("%w: client-uuid", userdb.ErrClientNotFound), category: models.ErrorCategoryNotFound},
		{err: userdb.ErrLastClientAdmin, category: models.ErrorCategoryConflict},
	}
	for _, tt := range tests {
		t.Run(tt.category, func(t *testing.T) {
			t.Parallel()

			env, mockUserDB, _ := newProfilesEnv(t)
			env.IsLocal = true
			mockUserDB.On("DeleteClient", "client-uuid").Return(tt.err)

			params, err := json.Marshal(models.ClientsDeleteParams{ClientID: "client-uuid"})
			require.NoError(t, err)
			env.Params = params

			_, err = HandleClientsDelete(env)
			var clientErr *models.ClientError
			require.ErrorAs(t, err, &clientErr)
			assert.Equal(t, tt.category, clientErr.Category)
		})
	}
}

func TestHandleClientsDelete_RemoteRejected(t *testing.T) {
	t.Parallel()

	mockUserDB := helpers.NewMockUserDBI()
	params, err := json.Marshal(models.ClientsDeleteParams{ClientID: "client-uuid"})
	require.NoError(t, err)

	env := requests.RequestEnv{
		Context:  context.Background(),
		Database: &database.Database{UserDB: mockUserDB},
		IsLocal:  false,
		Params:   params,
	}

	_, err = HandleClientsDelete(env)
	require.ErrorIs(t, err, ErrLocalhostOnly)
	mockUserDB.AssertNotCalled(t, "DeleteClient")
}
