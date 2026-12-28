//go:build linux && !android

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

package mister

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	originalLogger := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.DebugLevel)
	t.Cleanup(func() { log.Logger = originalLogger })
	return &buf
}

func TestRecurringWarningReportsFirstOccurrenceOnlyOnRepeat(t *testing.T) {
	buf := captureLogs(t)

	var warning recurringWarning
	err := errors.New("boom")
	warning.report(err, "widget failed")
	warning.report(err, "widget failed")
	warning.report(err, "widget failed")

	assert.Equal(t, 1, strings.Count(buf.String(), `"level":"warn"`))
}

func TestRecurringWarningReWarnsAfterReset(t *testing.T) {
	buf := captureLogs(t)

	var warning recurringWarning
	err := errors.New("boom")
	warning.report(err, "widget failed")
	warning.reset()
	warning.report(err, "widget failed")

	assert.Equal(t, 2, strings.Count(buf.String(), `"level":"warn"`))
}

func TestRecurringWarningReWarnsWhenErrorTextChanges(t *testing.T) {
	buf := captureLogs(t)

	var warning recurringWarning
	warning.report(errors.New("boom"), "widget failed")
	warning.report(errors.New("bang"), "widget failed")

	assert.Equal(t, 2, strings.Count(buf.String(), `"level":"warn"`))
}

// TestRunResourceTopologyManagerSuppressesRepeatWarnLogsForPersistentFailure
// pins the fix for unbounded per-tick Warn log spam: a hook that fails with
// the same error on every tick (e.g. the frontend lease directory missing,
// or the MMC IRQ never found) must only Warn-log the first occurrence, not
// once per tick, while the hook is still retried every tick regardless (no
// backoff: instant recovery matters more than a saved retry here).
func TestRunResourceTopologyManagerSuppressesRepeatWarnLogsForPersistentFailure(t *testing.T) {
	buf := captureLogs(t)

	leaseErr := errors.New("frontend lease directory missing")
	var leaseCalls int
	hooks := resourceTopologyHooks{
		setCoreNice: func() error { return nil },
		leaseActive: func() (bool, error) {
			leaseCalls++
			return false, leaseErr
		},
		setCoreAffinity: func(bool) error { return nil },
		setMMCAffinity:  func(bool) error { return nil },
	}

	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		runResourceTopologyManager(ctx, ticks, hooks)
		close(done)
	}()

	const tickCount = 5
	for range tickCount {
		ticks <- time.Now()
	}
	cancel()
	<-done

	// One call happens immediately on entry, plus one per consumed tick.
	assert.Equal(t, tickCount+1, leaseCalls)
	assert.Equal(t, 1, strings.Count(buf.String(), `"level":"warn"`))
}

// TestRunResourceTopologyManagerReWarnsAfterRecoveryAndFailureAgain pins that
// suppression is per persistent-failure streak, not permanent: a transient
// failure that clears on success and then recurs must Warn-log again rather
// than staying silently suppressed forever.
func TestRunResourceTopologyManagerReWarnsAfterRecoveryAndFailureAgain(t *testing.T) {
	buf := captureLogs(t)

	leaseErr := errors.New("frontend lease directory missing")
	sequence := []error{leaseErr, leaseErr, nil, leaseErr, leaseErr}
	call := 0
	hooks := resourceTopologyHooks{
		setCoreNice: func() error { return nil },
		leaseActive: func() (bool, error) {
			err := sequence[call]
			call++
			return err == nil, err
		},
		setCoreAffinity: func(bool) error { return nil },
		setMMCAffinity:  func(bool) error { return nil },
	}

	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		runResourceTopologyManager(ctx, ticks, hooks)
		close(done)
	}()

	for range len(sequence) - 1 {
		ticks <- time.Now()
	}
	cancel()
	<-done

	assert.Equal(t, len(sequence), call)
	// First failure streak (calls 1-2): one Warn. Success (call 3) resets it.
	// Second failure streak (calls 4-5): a fresh Warn.
	assert.Equal(t, 2, strings.Count(buf.String(), `"level":"warn"`))
}

// The frontend owns CPU0 while it is active. Without it Core may use both
// CPUs, so a busy game on one does not hold up card scans.
func TestCoreCPUsLeaveCPU0ToTheFrontend(t *testing.T) {
	t.Parallel()

	active, inactive := coreCPUs(true), coreCPUs(false)
	assert.Equal(t, []bool{false, true}, []bool{active.IsSet(0), active.IsSet(1)})
	assert.Equal(t, []bool{true, true}, []bool{inactive.IsSet(0), inactive.IsSet(1)})
}

// Core's affinity is applied on start and on each lease change, not on every
// tick: a thread inherits its creator's affinity, so a steady state needs no
// reapplying. A failed apply is retried on the next tick.
func TestRunResourceTopologyManagerAppliesCoreAffinityOnTransitions(t *testing.T) {
	_ = captureLogs(t)

	leases := []bool{false, false, false, true, true, true, false, false}
	call := 0
	var applied []bool
	hooks := resourceTopologyHooks{
		setCoreNice: func() error { return nil },
		leaseActive: func() (bool, error) {
			active := leases[call]
			call++
			return active, nil
		},
		setCoreAffinity: func(active bool) error {
			applied = append(applied, active)
			return nil
		},
		setMMCAffinity: func(bool) error { return nil },
	}

	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		runResourceTopologyManager(ctx, ticks, hooks)
		close(done)
	}()
	for range len(leases) - 1 {
		ticks <- time.Now()
	}
	cancel()
	<-done

	// Start, frontend up, frontend down, then the shutdown restore.
	assert.Equal(t, []bool{false, true, false, false}, applied)
}

func TestRunResourceTopologyManagerRetriesFailedCoreAffinity(t *testing.T) {
	_ = captureLogs(t)

	calls := 0
	hooks := resourceTopologyHooks{
		setCoreNice: func() error { return nil },
		leaseActive: func() (bool, error) { return false, nil },
		setCoreAffinity: func(bool) error {
			calls++
			if calls <= 2 {
				return errors.New("transient")
			}
			return nil
		},
		setMMCAffinity: func(bool) error { return nil },
	}

	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		runResourceTopologyManager(ctx, ticks, hooks)
		close(done)
	}()
	for range 5 {
		ticks <- time.Now()
	}
	cancel()
	<-done

	// Two failures, a success on the third pass, nothing after, plus the
	// shutdown restore.
	assert.Equal(t, 4, calls)
}

// A thread created during a pass by a thread the pass has not reached yet
// inherits the old affinity and is not in the listing that pass took. The
// next pass must find it, and passes stop once nothing needed changing.
func TestApplyTaskAffinityCatchesThreadsCreatedMidPass(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	var oldSet, newSet unix.CPUSet
	oldSet.Set(0)
	oldSet.Set(1)
	newSet.Set(1)
	masks := map[int]unix.CPUSet{}
	addTask := func(tid int) {
		masks[tid] = oldSet
		require.NoError(t, os.Mkdir(filepath.Join(dir, strconv.Itoa(tid)), 0o750))
	}
	addTask(100)
	addTask(101)

	sets := 0
	spawned := false
	ops := taskAffinityOps{
		get: func(tid int, set *unix.CPUSet) error {
			*set = masks[tid]
			return nil
		},
		set: func(tid int, set *unix.CPUSet) error {
			sets++
			masks[tid] = *set
			if !spawned {
				// Thread 101, not yet changed, starts a new thread.
				spawned = true
				addTask(102)
			}
			return nil
		},
	}

	require.NoError(t, applyTaskAffinity(dir, &newSet, ops))
	for tid, mask := range masks {
		assert.Equal(t, newSet, mask, "thread %d", tid)
	}
	assert.Equal(t, 3, sets, "each thread is changed once")

	// Already applied: a pass changes nothing and stops.
	sets = 0
	require.NoError(t, applyTaskAffinity(dir, &newSet, ops))
	assert.Zero(t, sets)
}

// A thread that exits before it is changed may have started a thread with
// the old set that the listing missed, so a pass in which one vanished is
// not taken as settled.
func TestApplyTaskAffinityRescansAfterAThreadVanishes(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	var oldSet, newSet unix.CPUSet
	oldSet.Set(0)
	oldSet.Set(1)
	newSet.Set(1)
	masks := map[int]unix.CPUSet{}
	addTask := func(tid int) {
		masks[tid] = oldSet
		require.NoError(t, os.Mkdir(filepath.Join(dir, strconv.Itoa(tid)), 0o750))
	}
	addTask(100)
	addTask(101)
	masks[100] = newSet

	ops := taskAffinityOps{
		get: func(tid int, set *unix.CPUSet) error {
			mask, ok := masks[tid]
			if !ok {
				return unix.ESRCH
			}
			*set = mask
			return nil
		},
		set: func(tid int, set *unix.CPUSet) error {
			if tid == 101 {
				// 101 starts 102 with its old set, then exits.
				addTask(102)
				delete(masks, 101)
				require.NoError(t, os.Remove(filepath.Join(dir, "101")))
				return unix.ESRCH
			}
			masks[tid] = *set
			return nil
		},
	}

	require.NoError(t, applyTaskAffinity(dir, &newSet, ops))
	assert.Equal(t, newSet, masks[102], "the thread started by the vanished one is found and changed")
}

// Running out of passes is reported, so the manager tries again next tick
// rather than taking the affinity as applied.
func TestApplyTaskAffinityReportsAnUnsettledBudget(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	var newSet unix.CPUSet
	newSet.Set(1)
	next := 100
	require.NoError(t, os.Mkdir(filepath.Join(dir, strconv.Itoa(next)), 0o750))
	ops := taskAffinityOps{
		get: func(int, *unix.CPUSet) error { return nil }, // never matches
		set: func(int, *unix.CPUSet) error {
			// Every change starts another thread with the old set.
			next++
			return os.Mkdir(filepath.Join(dir, strconv.Itoa(next)), 0o750)
		},
	}

	err := applyTaskAffinity(dir, &newSet, ops)
	require.ErrorIs(t, err, errTasksUnsettled)
}

// Every thread is lowered, including one started mid-pass, and an idle worker
// keeps its lower priority.
func TestApplyTaskNiceLowersEveryThreadButIdleOnes(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	levels := map[int]int{}
	addTask := func(tid, nice int) {
		levels[tid] = nice
		require.NoError(t, os.Mkdir(filepath.Join(dir, strconv.Itoa(tid)), 0o750))
	}
	addTask(100, 1)
	addTask(101, 0)
	addTask(102, 19)

	spawned := false
	ops := taskNiceOps{
		get: func(tid int) (int, error) { return levels[tid], nil },
		set: func(tid, nice int) error {
			levels[tid] = nice
			if !spawned {
				spawned = true
				addTask(103, 0)
			}
			return nil
		},
	}

	require.NoError(t, applyTaskNice(dir, coreNice, ops))
	assert.Equal(t, map[int]int{100: 10, 101: 10, 102: 19, 103: 10}, levels)
}

func TestApplyTaskNiceReportsASetFailure(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "100"), 0o750))

	err := applyTaskNice(dir, coreNice, taskNiceOps{
		get: func(int) (int, error) { return 0, nil },
		set: func(int, int) error { return unix.EPERM },
	})
	require.ErrorIs(t, err, unix.EPERM)
}

// A pass that did not finish leaves threads at the old level, so it is run
// again on the next tick, and not after it has succeeded.
func TestRunResourceTopologyManagerRetriesUnfinishedNice(t *testing.T) {
	_ = captureLogs(t)

	calls := 0
	hooks := resourceTopologyHooks{
		setCoreNice: func() error {
			calls++
			if calls <= 2 {
				return errTasksUnsettled
			}
			return nil
		},
		leaseActive:     func() (bool, error) { return false, nil },
		setCoreAffinity: func(bool) error { return nil },
		setMMCAffinity:  func(bool) error { return nil },
	}

	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		runResourceTopologyManager(ctx, ticks, hooks)
		close(done)
	}()
	for range 5 {
		ticks <- time.Now()
	}
	cancel()
	<-done

	assert.Equal(t, 3, calls)
}

// useOwnThreadAsCore makes the calling thread the only one listed as Core's,
// so the real system calls change nothing else in the test binary. The thread
// is left locked, so it is discarded with the test's goroutine.
func useOwnThreadAsCore(t *testing.T) int {
	t.Helper()
	runtime.LockOSThread()
	tid := unix.Gettid()
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, strconv.Itoa(tid)), 0o750))
	original := coreTasksPath
	coreTasksPath = dir
	t.Cleanup(func() { coreTasksPath = original })
	return tid
}

func TestSetCoreNiceLowersCoreThreads(t *testing.T) {
	tid := useOwnThreadAsCore(t)

	require.NoError(t, setCoreNice())

	prio, err := unix.Getpriority(unix.PRIO_PROCESS, tid)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, 20-prio, coreNice)
}

func TestSetCoreAffinityAppliesToCoreThreads(t *testing.T) {
	tid := useOwnThreadAsCore(t)
	var allowed unix.CPUSet
	require.NoError(t, unix.SchedGetaffinity(tid, &allowed))
	if !allowed.IsSet(0) || !allowed.IsSet(1) {
		t.Skip("needs CPUs 0 and 1")
	}

	require.NoError(t, setCoreAffinity(true))

	var got unix.CPUSet
	require.NoError(t, unix.SchedGetaffinity(tid, &got))
	assert.Equal(t, coreCPUs(true), got)
}
