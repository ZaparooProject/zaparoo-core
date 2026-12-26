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
	"fmt"
	"os/exec"
	"runtime"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
	"golang.org/x/sys/unix"
)

// Scheduling is the CPU priority and affinity a started program gets.
type Scheduling struct {
	CPUs []int
	Nice int
}

// threadSchedOps reads and writes the scheduling of the calling thread.
type threadSchedOps struct {
	getAffinity func(*unix.CPUSet) error
	setAffinity func(*unix.CPUSet) error
	getNice     func() (int, error)
	setNice     func(int) error
}

var (
	// schedMu guards childScheduling, and keeps a pass over Core's own
	// threads from changing a thread while it is starting a program.
	schedMu         syncutil.RWMutex
	childScheduling *Scheduling

	schedOps = threadSchedOps{
		getAffinity: func(set *unix.CPUSet) error { return unix.SchedGetaffinity(0, set) },
		setAffinity: func(set *unix.CPUSet) error { return unix.SchedSetaffinity(0, set) },
		getNice: func() (int, error) {
			// The syscall returns 20 - nice.
			prio, err := unix.Getpriority(unix.PRIO_PROCESS, unix.Gettid())
			return 20 - prio, err //nolint:wrapcheck // Only logged by the caller
		},
		setNice: func(nice int) error {
			return unix.Setpriority(unix.PRIO_PROCESS, unix.Gettid(), nice)
		},
	}
)

// SetChildScheduling makes Start give programs this scheduling instead of
// whatever Core's starting thread has. A platform that lowers Core's own
// priority or pins it to a CPU sets this so programs do not inherit that.
// Nil returns to plain inheritance.
func SetChildScheduling(s *Scheduling) {
	schedMu.Lock()
	defer schedMu.Unlock()
	childScheduling = s
}

// HoldStarts runs fn while no program is being started. Use it around changes
// to the scheduling of Core's threads.
//
//nolint:wrapcheck // fn's error is the caller's own
func HoldStarts(fn func() error) error {
	schedMu.Lock()
	defer schedMu.Unlock()
	return fn()
}

// Start is cmd.Start with the scheduling set by SetChildScheduling. A child
// copies the thread that forks it, so the calling thread takes that scheduling
// for the start and is then restored. The thread is not discarded instead,
// because Pdeathsig fires when the parent thread exits. A scheduling that
// cannot be applied is logged and the program still starts.
//
//nolint:wrapcheck // Wrapping exec errors loses important context
func Start(cmd *exec.Cmd) error {
	schedMu.RLock()
	defer schedMu.RUnlock()
	return startLocked(cmd)
}

// StartContext is Start, but starts nothing once ctx is done, including while
// it waited for HoldStarts. Use it for a program that outlives ctx, so that
// cmd cannot carry ctx itself.
func StartContext(ctx context.Context, cmd *exec.Cmd) error {
	schedMu.RLock()
	defer schedMu.RUnlock()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("not starting program: %w", err)
	}
	return startLocked(cmd)
}

//nolint:wrapcheck // Wrapping exec errors loses important context
func startLocked(cmd *exec.Cmd) error {
	if childScheduling == nil {
		return cmd.Start()
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	restore := applyScheduling(childScheduling)
	defer restore()
	return cmd.Start()
}

// applyScheduling gives the calling thread s and returns a function that puts
// back what it changed.
func applyScheduling(s *Scheduling) func() {
	var undo []func() error

	var oldCPUs, cpus unix.CPUSet
	for _, cpu := range s.CPUs {
		cpus.Set(cpu)
	}
	if err := schedOps.getAffinity(&oldCPUs); err != nil {
		log.Warn().Err(err).Msg("failed to read thread affinity")
	} else if err := schedOps.setAffinity(&cpus); err != nil {
		log.Warn().Err(err).Msg("failed to set affinity for started program")
	} else {
		undo = append(undo, func() error { return schedOps.setAffinity(&oldCPUs) })
	}

	if oldNice, err := schedOps.getNice(); err != nil {
		log.Warn().Err(err).Msg("failed to read thread nice level")
	} else if err := schedOps.setNice(s.Nice); err != nil {
		log.Warn().Err(err).Msg("failed to set nice level for started program")
	} else {
		undo = append(undo, func() error { return schedOps.setNice(oldNice) })
	}

	return func() {
		for _, fn := range undo {
			if err := fn(); err != nil {
				log.Warn().Err(err).Msg("failed to restore thread scheduling")
			}
		}
	}
}
