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

package database

import (
	"runtime"
	"slices"
	"strings"
)

const (
	userDBFramePrefix = "/pkg/database/userdb."
	maxInFlightCalls  = 8
)

// UserDBCallsInFlight names the user database functions other goroutines are
// inside, for reporting a write that could not get the lock: whoever holds it
// is among them. It reads every goroutine's stack, so call it only on a
// failure. The names are code identifiers, never data.
func UserDBCallsInFlight() []string {
	count, _ := runtime.GoroutineProfile(nil)
	// Headroom for goroutines that start between the two calls.
	records := make([]runtime.StackRecord, count+32)
	count, ok := runtime.GoroutineProfile(records)
	if !ok {
		return nil
	}

	var calls []string
	for i := range records[:count] {
		frames := runtime.CallersFrames(records[i].Stack())
		// The outermost user database frame names the operation; frames
		// run from the innermost out, so the last match wins.
		name := ""
		for {
			frame, more := frames.Next()
			if _, after, found := strings.Cut(frame.Function, userDBFramePrefix); found {
				name = after
			}
			if !more {
				break
			}
		}
		if name != "" {
			calls = append(calls, name)
		}
	}
	slices.Sort(calls)
	calls = slices.Compact(calls)
	return calls[:min(len(calls), maxInFlightCalls)]
}
