//go:build unix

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

package mac

// Process tracking is kept free of darwin-only code so it can be tested on
// every Unix platform.

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
	"github.com/shirou/gopsutil/v4/process"
)

const (
	defaultCustomKillTimeout = 2 * time.Second
	defaultTermTimeout       = 3 * time.Second
	defaultKillTimeout       = time.Second
	stopPollInterval         = 50 * time.Millisecond
)

// processTracker owns the process of the running launch and the launcher
// that started it, and stops them on request. The zero value is ready to use.
type processTracker struct {
	activeMedia    func() *models.ActiveMedia
	setActiveMedia func(*models.ActiveMedia)
	tracked        *os.Process
	completed      *os.Process
	done           chan struct{}
	lastConfig     *config.Instance
	lastLauncher   platforms.Launcher
	// Stop timings; zero means the default.
	customKillTimeout time.Duration
	termTimeout       time.Duration
	killTimeout       time.Duration
	mu                syncutil.Mutex
	waitClaimed       bool
}

func orDefault(d, fallback time.Duration) time.Duration {
	if d <= 0 {
		return fallback
	}
	return d
}

// SetTrackedProcess records the process of a new launch. A different process
// still being tracked is killed: only one launch runs at a time.
func (t *processTracker) SetTrackedProcess(proc *os.Process) {
	t.mu.Lock()
	defer t.mu.Unlock()

	// The Steam tracker can report the same game again with a new handle.
	if t.tracked != nil && proc != nil && t.tracked.Pid == proc.Pid {
		return
	}
	if t.tracked != nil && t.tracked != proc {
		log.Debug().Int("pid", t.tracked.Pid).Msg("killing previous tracked process for a new launch")
		if err := t.tracked.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			log.Warn().Err(err).Msg("failed to kill previous tracked process")
		}
	}

	t.tracked = proc
	t.completed = nil
	t.waitClaimed = false
	if proc == nil {
		t.done = nil
	} else {
		t.done = make(chan struct{})
	}
}

// WaitTrackedProcess waits for and reaps proc. StopActiveLauncher shares the
// same completion channel, so the process is reaped exactly once.
func (t *processTracker) WaitTrackedProcess(proc *os.Process) error {
	t.mu.Lock()
	if t.tracked != proc {
		t.mu.Unlock()
		return errors.New("process is no longer tracked")
	}
	if t.done == nil {
		t.done = make(chan struct{})
	}
	done := t.done
	if t.waitClaimed {
		t.mu.Unlock()
		<-done
		return nil
	}
	t.waitClaimed = true
	t.mu.Unlock()

	_, err := proc.Wait()
	t.finish(proc, done)
	if err != nil {
		return fmt.Errorf("wait for tracked process: %w", err)
	}
	return nil
}

func (t *processTracker) finish(proc *os.Process, done chan struct{}) {
	close(done)

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tracked == proc {
		t.tracked = nil
		t.completed = proc
		t.done = nil
		t.waitClaimed = false
	}
}

// ClearTrackedProcessMedia clears active media only when proc is the launch
// that most recently finished, so an old waiter cannot clear the media of the
// launch that replaced it.
func (t *processTracker) ClearTrackedProcessMedia(proc *os.Process) bool {
	t.mu.Lock()
	if t.completed != proc || t.tracked != nil {
		t.mu.Unlock()
		return false
	}
	t.completed = nil
	t.mu.Unlock()

	t.clearMedia()
	return true
}

// claimWaiterLocked makes sure something reaps proc, so a stopped child does
// not linger as a zombie that still looks alive. Callers hold mu.
func (t *processTracker) claimWaiterLocked(proc *os.Process) {
	if t.done == nil {
		t.done = make(chan struct{})
	}
	if t.waitClaimed {
		return
	}
	t.waitClaimed = true
	done := t.done
	go func() {
		// A process Core did not start, such as a Steam game, cannot be
		// waited on; liveness polling covers it instead. It stays tracked, so
		// a stop that fails to end it can be retried.
		if _, err := proc.Wait(); err != nil {
			log.Debug().Err(err).Int("pid", proc.Pid).Msg("tracked process wait ended with error")
			close(done)
			return
		}
		t.finish(proc, done)
	}()
}

func (t *processTracker) setLastLauncher(launcher *platforms.Launcher, cfg *config.Instance) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastLauncher = *launcher
	t.lastConfig = cfg
}

// forget drops proc and launcher once a stop has dealt with them, leaving
// anything a newer launch recorded meanwhile alone.
func (t *processTracker) forget(proc *os.Process, launcher *platforms.Launcher) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if proc != nil && t.tracked == proc {
		t.tracked = nil
		t.done = nil
		t.waitClaimed = false
	}
	if t.lastLauncher.ID == launcher.ID {
		t.lastLauncher = platforms.Launcher{}
		t.lastConfig = nil
	}
}

func (t *processTracker) clearMedia() {
	if t.setActiveMedia != nil {
		t.setActiveMedia(nil)
	}
}

func (t *processTracker) mediaActive() bool {
	return t.activeMedia != nil && t.activeMedia() != nil
}

// stop ends the running launch: the launcher's own Kill first, then SIGTERM
// to the process tree, then SIGKILL. The launcher and process are kept until
// the stop is confirmed, so a failed stop can be retried.
func (t *processTracker) stop() error {
	t.mu.Lock()
	proc := t.tracked
	launcher := t.lastLauncher
	cfg := t.lastConfig
	if proc != nil {
		t.claimWaiterLocked(proc)
	}
	t.mu.Unlock()

	if launcher.Kill == nil && proc == nil {
		// Nothing to stop with: a browser tab, an "open" hand-off or no launch
		// at all. The media cannot be confirmed running, so it is cleared.
		t.forget(nil, &launcher)
		t.clearMedia()
		return nil
	}

	stopped := false
	if launcher.Kill != nil {
		if cfg == nil {
			cfg = &config.Instance{}
		}
		log.Debug().Str("launcher", launcher.ID).Msg("using custom Kill function for launcher")
		if err := launcher.Kill(cfg); err != nil {
			log.Warn().Err(err).Msg("custom Kill function failed, falling back to signals")
		} else {
			stopped = proc == nil || waitForExit(proc, orDefault(t.customKillTimeout, defaultCustomKillTimeout))
		}
	}

	if !stopped && proc != nil {
		stopped = t.terminateTree(proc)
	}

	if !stopped {
		// A launcher Kill reporting nothing to stop is the normal answer
		// when nothing is playing.
		if !t.mediaActive() {
			t.forget(proc, &launcher)
			return nil
		}
		log.Warn().Msg("active launcher did not stop, leaving active media in place")
		return fmt.Errorf("mac: %w", platforms.ErrStopFailed)
	}

	t.forget(proc, &launcher)
	t.clearMedia()
	return nil
}

// terminateTree asks proc and everything it started to quit, then forces
// them. Emulators often run the game in a child process.
func (t *processTracker) terminateTree(proc *os.Process) bool {
	if !helpers.IsProcessRunning(proc) {
		return true
	}
	pid := int32(proc.Pid) //nolint:gosec // PIDs fit in int32

	signalTree(processTree(pid), (*process.Process).Terminate, "SIGTERM")
	if waitForExit(proc, orDefault(t.termTimeout, defaultTermTimeout)) {
		return true
	}

	log.Debug().Int32("pid", pid).Msg("process did not quit, sending SIGKILL")
	signalTree(processTree(pid), (*process.Process).Kill, "SIGKILL")
	return waitForExit(proc, orDefault(t.killTimeout, defaultKillTimeout))
}

// waitForExit polls until proc is gone or timeout passes. Polling covers
// processes Core did not start and so cannot wait on.
func waitForExit(proc *os.Process, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !helpers.IsProcessRunning(proc) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(stopPollInterval)
	}
}

// processTree returns pid and its descendants, children before parents.
func processTree(pid int32) []*process.Process {
	root, err := process.NewProcess(pid)
	if err != nil {
		return nil
	}
	return append(descendants(root), root)
}

func descendants(proc *process.Process) []*process.Process {
	children, err := proc.Children()
	if err != nil {
		return nil
	}
	result := make([]*process.Process, 0, len(children))
	for _, child := range children {
		result = append(result, descendants(child)...)
		result = append(result, child)
	}
	return result
}

func signalTree(procs []*process.Process, send func(*process.Process) error, name string) {
	for _, proc := range procs {
		if err := send(proc); err != nil {
			log.Debug().Err(err).Int32("pid", proc.Pid).Str("signal", name).Msg("failed to signal process")
		}
	}
}

// appProcesses returns the running processes whose executable is inside the
// app bundle at app.
func appProcesses(app string) []*process.Process {
	prefix := strings.TrimSuffix(app, "/") + "/Contents/"
	procs, err := process.Processes()
	if err != nil {
		log.Debug().Err(err).Msg("failed to list processes")
		return nil
	}
	var result []*process.Process
	for _, proc := range procs {
		exe, err := proc.Exe()
		if err == nil && strings.HasPrefix(exe, prefix) {
			result = append(result, proc)
		}
	}
	return result
}

// quitApp asks every process of the app bundle at app to quit, forcing any
// that ignore it. It reports an error only when the app is still running.
func quitApp(app string, timeout time.Duration) error {
	procs := appProcesses(app)
	if len(procs) == 0 {
		return nil
	}
	signalTree(procs, (*process.Process).Terminate, "SIGTERM")
	if appGone(procs, timeout) {
		return nil
	}
	signalTree(procs, (*process.Process).Kill, "SIGKILL")
	if appGone(procs, defaultKillTimeout) {
		return nil
	}
	return fmt.Errorf("%s is still running", app)
}

func appGone(procs []*process.Process, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		alive := false
		for _, proc := range procs {
			if running, err := proc.IsRunning(); err == nil && running {
				alive = true
				break
			}
		}
		if !alive {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(stopPollInterval)
	}
}
