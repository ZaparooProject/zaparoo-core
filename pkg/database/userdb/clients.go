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

package userdb

import (
	"errors"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
)

// ErrLastClientAdmin is returned when deleting the final admin client.
var ErrLastClientAdmin = errors.New("cannot delete the last admin client")

// ErrClientNotFound is returned when deleting a client that does not exist.
var ErrClientNotFound = errors.New("client not found")

func (db *UserDB) CreateClient(c *database.Client) error {
	return sqlCreateClient(db.ctx, db.sql.Load(), c)
}

func (db *UserDB) GetClientByToken(authToken string) (*database.Client, error) {
	return sqlGetClientByToken(db.ctx, db.sql.Load(), authToken)
}

func (db *UserDB) ListClients() ([]database.Client, error) {
	return sqlListClients(db.ctx, db.sql.Load())
}

// ReplaceAllClients atomically replaces every paired client row. Device
// backup restore uses this to carry the destination's paired clients across
// a restored user database, since portable snapshots are created without
// client rows.
func (db *UserDB) ReplaceAllClients(clients []database.Client) error {
	return sqlReplaceAllClients(db.ctx, db.sql.Load(), clients)
}

func (db *UserDB) DeleteClient(clientID string) error {
	return sqlDeleteClient(db.ctx, db.sql.Load(), clientID)
}

func (db *UserDB) UpdateClientLastSeen(authToken string, lastSeenAt int64) error {
	return sqlUpdateClientLastSeen(db.ctx, db.sql.Load(), authToken, lastSeenAt)
}

func (db *UserDB) CountClients() (int, error) {
	return sqlCountClients(db.ctx, db.sql.Load())
}
