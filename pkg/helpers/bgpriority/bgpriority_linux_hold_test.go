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

//go:build linux

package bgpriority

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHoldKeepsApplyOut(t *testing.T) {
	failure := errors.New("from fn")
	applied := make(chan struct{})

	err := Hold(func() error {
		go func() {
			Apply()
			close(applied)
		}()
		assert.Never(t, func() bool {
			select {
			case <-applied:
				return true
			default:
				return false
			}
		}, 50*time.Millisecond, 10*time.Millisecond)
		return failure
	})

	require.ErrorIs(t, err, failure)
	<-applied
}
