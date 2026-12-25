//go:build linux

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

package command

import (
	"context"
	"errors"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type fakeThread struct {
	sets []int
	nice int
	cpus unix.CPUSet
}

// useFakeThread replaces the thread scheduling calls, and configures children
// to get nice 0 on CPUs 0 and 1.
func useFakeThread(t *testing.T) *fakeThread {
	t.Helper()
	thread := &fakeThread{nice: 10}
	thread.cpus.Set(0)
	original := schedOps
	schedOps = threadSchedOps{
		getAffinity: func(set *unix.CPUSet) error { *set = thread.cpus; return nil },
		setAffinity: func(set *unix.CPUSet) error { thread.cpus = *set; return nil },
		getNice:     func() (int, error) { return thread.nice, nil },
		setNice: func(nice int) error {
			thread.nice = nice
			thread.sets = append(thread.sets, nice)
			return nil
		},
	}
	SetChildScheduling(&Scheduling{CPUs: []int{0, 1}})
	t.Cleanup(func() {
		SetChildScheduling(nil)
		schedOps = original
	})
	return thread
}

func TestStartRestoresTheThread(t *testing.T) {
	for name, path := range map[string]string{"started": "true", "failed to start": "/does/not/exist"} {
		t.Run(name, func(t *testing.T) {
			thread := useFakeThread(t)
			cmd := exec.CommandContext(context.Background(), path)

			err := Start(cmd)
			if name == "started" {
				require.NoError(t, err)
				require.NoError(t, cmd.Wait())
			} else {
				require.Error(t, err)
			}

			var pinned unix.CPUSet
			pinned.Set(0)
			assert.Equal(t, []int{0, 10}, thread.sets, "nice 0 for the start, then back")
			assert.Equal(t, pinned, thread.cpus)
		})
	}
}

func TestStartLeavesUnchangedWhatItCouldNotSet(t *testing.T) {
	thread := useFakeThread(t)
	restores := 0
	schedOps.setNice = func(int) error {
		restores++
		return errors.New("not permitted")
	}

	cmd := exec.CommandContext(context.Background(), "true")
	require.NoError(t, Start(cmd))
	require.NoError(t, cmd.Wait())

	assert.Equal(t, 1, restores, "a failed set is not undone")
	assert.Equal(t, 10, thread.nice)
}

func TestStartWithoutChildSchedulingTouchesNothing(t *testing.T) {
	thread := useFakeThread(t)
	SetChildScheduling(nil)

	cmd := exec.CommandContext(context.Background(), "true")
	require.NoError(t, Start(cmd))
	require.NoError(t, cmd.Wait())

	assert.Empty(t, thread.sets)
}
