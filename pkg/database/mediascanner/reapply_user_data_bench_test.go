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

package mediascanner

import (
	"context"
	"fmt"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
)

// listedUserData is a UserDB that only lists the given user data rows.
type listedUserData struct {
	database.UserDBI
	rows []database.MediaUserData
}

func (l *listedUserData) ListMediaUserData() ([]database.MediaUserData, error) {
	return l.rows, nil
}

// BenchmarkReapplyMediaUserData_Unchanged measures the re-apply an
// incremental index runs when every flag is already in place, over a library
// whose flagged files are spread across many systems.
func BenchmarkReapplyMediaUserData_Unchanged(b *testing.B) {
	const systemCount = 32
	for _, perSystem := range []int{100, 1_000} {
		b.Run(fmt.Sprintf("%dx%d", systemCount, perSystem), func(b *testing.B) {
			ctx := context.Background()
			mediaDB, cleanup := testhelpers.NewInMemoryMediaDB(b)
			b.Cleanup(cleanup)
			userDB := &listedUserData{}
			for _, system := range systemdefs.AllSystems()[:systemCount] {
				paths := make([]string, perSystem)
				for i := range paths {
					paths[i] = fmt.Sprintf("roms/%s/Game %05d.bin", system.ID, i)
					userDB.rows = append(userDB.rows, database.MediaUserData{
						SystemID: system.ID, Path: paths[i], IsFavorite: true, IsLiked: i%2 == 0,
					})
				}
				indexMediaPaths(b, mediaDB, system.ID, paths...)
			}
			if _, err := reapplyMediaUserData(ctx, mediaDB, userDB); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				_, writes, err := reapplyMediaUserDataCountingWrites(ctx, mediaDB, userDB)
				if err != nil {
					b.Fatal(err)
				}
				if writes != 0 {
					b.Fatalf("unchanged re-apply wrote %d files", writes)
				}
			}
		})
	}
}
