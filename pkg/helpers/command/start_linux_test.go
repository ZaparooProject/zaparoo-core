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
	"runtime"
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

func TestStartContextStartsNothingOnceDone(t *testing.T) {
	thread := useFakeThread(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cmd := exec.CommandContext(context.Background(), "true")
	require.ErrorIs(t, StartContext(ctx, cmd), context.Canceled)

	assert.Nil(t, cmd.Process)
	assert.Empty(t, thread.sets)
}

// The context can end while the start waits for a pass over Core's threads.
func TestStartContextChecksAfterWaitingForHeldStarts(t *testing.T) {
	useFakeThread(t)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(context.Background(), "true")
	started := make(chan error, 1)

	require.NoError(t, HoldStarts(func() error {
		go func() { started <- StartContext(ctx, cmd) }()
		cancel()
		return nil
	}))

	require.ErrorIs(t, <-started, context.Canceled)
	assert.Nil(t, cmd.Process)
}

func TestStartContextStarts(t *testing.T) {
	useFakeThread(t)

	cmd := exec.CommandContext(context.Background(), "true")
	require.NoError(t, StartContext(context.Background(), cmd))
	require.NoError(t, cmd.Wait())
}

func TestStartRunsWhenSchedulingCannotBeReadOrRestored(t *testing.T) {
	failure := errors.New("not permitted")
	for name, broken := range map[string]func(){
		"affinity read": func() { schedOps.getAffinity = func(*unix.CPUSet) error { return failure } },
		"affinity set":  func() { schedOps.setAffinity = func(*unix.CPUSet) error { return failure } },
		"nice read":     func() { schedOps.getNice = func() (int, error) { return 0, failure } },
		"nice restore": func() {
			schedOps.setNice = func(nice int) error {
				if nice != 0 {
					return failure
				}
				return nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			useFakeThread(t)
			broken()

			cmd := exec.CommandContext(context.Background(), "true")
			require.NoError(t, Start(cmd))
			require.NoError(t, cmd.Wait())
		})
	}
}

// The real system calls, asking for what the thread already has so that no
// privilege is needed.
func TestStartWithTheThreadsOwnScheduling(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var cpus unix.CPUSet
	require.NoError(t, schedOps.getAffinity(&cpus))
	nice, err := schedOps.getNice()
	require.NoError(t, err)

	own := &Scheduling{Nice: nice}
	for cpu := 0; len(own.CPUs) < cpus.Count(); cpu++ {
		if cpus.IsSet(cpu) {
			own.CPUs = append(own.CPUs, cpu)
		}
	}
	SetChildScheduling(own)
	t.Cleanup(func() { SetChildScheduling(nil) })

	cmd := exec.CommandContext(context.Background(), "true")
	require.NoError(t, Start(cmd))
	require.NoError(t, cmd.Wait())

	var after unix.CPUSet
	require.NoError(t, schedOps.getAffinity(&after))
	assert.Equal(t, cpus, after)
}
