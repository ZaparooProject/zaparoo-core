//go:build linux && !android

package mister

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rs/zerolog/log"
	"golang.org/x/sys/unix"
)

const (
	mmcIRQDevice             = "dw-mci"
	resourceTopologyInterval = time.Second
)

var (
	frontendResourceLeasePath = filepath.Join(string(filepath.Separator), "tmp", "zaparoo", "frontend.active.lock")
	interruptsPath            = filepath.Join(string(filepath.Separator), "proc", "interrupts")
	coreTasksPath             = filepath.Join(string(filepath.Separator), "proc", "self", "task")
	irqAffinityRoot           = filepath.Join(string(filepath.Separator), "proc", "irq")
)

type resourceTopologyHooks struct {
	leaseActive     func() (bool, error)
	setCoreAffinity func(bool) error
	setMMCAffinity  func(bool) error
}

type recurringWarning struct {
	lastError string
}

func (w *recurringWarning) report(err error, message string) {
	if err.Error() == w.lastError {
		return
	}
	w.lastError = err.Error()
	log.Warn().Err(err).Msg(message)
}

func (w *recurringWarning) reset() {
	w.lastError = ""
}

// StartResourceTopologyManager keeps CPU0 available to the software frontend
// only while frontend holds its kernel-backed activity lease. The lease is
// released automatically on exit or forced termination, so Core restarts and
// frontend startup ordering cannot leave topology in a stale state.
func StartResourceTopologyManager(ctx context.Context) {
	ticker := time.NewTicker(resourceTopologyInterval)
	go func() {
		defer ticker.Stop()
		runResourceTopologyManager(ctx, ticker.C, resourceTopologyHooks{
			leaseActive:     frontendResourceLeaseActive,
			setCoreAffinity: setCoreAffinity,
			setMMCAffinity:  setMMCAffinity,
		})
	}()
}

func runResourceTopologyManager(
	ctx context.Context,
	ticks <-chan time.Time,
	hooks resourceTopologyHooks,
) {
	initialized := false
	lastActive := false
	coreApplied := false
	coreActive := false
	var leaseWarning, coreWarning, irqWarning recurringWarning
	for {
		active, err := hooks.leaseActive()
		if err != nil {
			leaseWarning.report(err, "failed to read MiSTer frontend resource lease")
		} else {
			leaseWarning.reset()
			// Process affinity is applied when the lease changes, and retried
			// every pass until it succeeds. It is not reapplied in between:
			// Linux gives a new thread its creator's affinity, so once every
			// thread has the mask, every thread created later has it too,
			// Go's and cgo's alike. setCoreAffinity repeats its pass until no
			// thread needed changing, which covers a thread created mid-pass
			// by one it had not reached yet.
			if !coreApplied || active != coreActive {
				if affinityErr := hooks.setCoreAffinity(active); affinityErr != nil {
					coreApplied = false
					coreWarning.report(affinityErr, "failed to apply MiSTer Core CPU affinity")
				} else {
					coreApplied = true
					coreActive = active
					coreWarning.reset()
				}
			}
			if !initialized || active != lastActive {
				if irqErr := hooks.setMMCAffinity(active); irqErr != nil {
					irqWarning.report(irqErr, "failed to apply MiSTer MMC IRQ affinity")
				} else {
					irqWarning.reset()
					if active {
						log.Info().Msg("MiSTer frontend active: Core and MMC assigned to CPU1")
					} else {
						log.Info().Msg("MiSTer frontend inactive: Core assigned to CPU0, clear of Main on CPU1")
					}
					initialized = true
					lastActive = active
				}
			}
		}

		select {
		case <-ctx.Done():
			if affinityErr := hooks.setCoreAffinity(false); affinityErr != nil {
				log.Warn().Err(affinityErr).Msg("failed to restore MiSTer Core CPU affinity during shutdown")
			}
			if irqErr := hooks.setMMCAffinity(false); irqErr != nil {
				log.Warn().Err(irqErr).Msg("failed to restore MiSTer MMC IRQ affinity during shutdown")
			}
			return
		case <-ticks:
		}
	}
}

func frontendResourceLeaseActive() (bool, error) {
	//nolint:gosec // Fixed internal path assembled from constant components.
	file, err := os.OpenFile(
		frontendResourceLeasePath,
		os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW,
		0o600,
	)
	if err != nil {
		return false, fmt.Errorf("opening frontend resource lease: %w", err)
	}
	defer func() { _ = file.Close() }()

	//nolint:gosec // File descriptors fit in int on supported MiSTer Linux.
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("probing frontend resource lease: %w", err)
	}
	//nolint:gosec // File descriptors fit in int on supported MiSTer Linux.
	if unlockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_UN); unlockErr != nil {
		return false, fmt.Errorf("unlocking frontend resource lease probe: %w", unlockErr)
	}
	return false, nil
}

func coreCPU(frontendActive bool) int {
	if frontendActive {
		return 1
	}
	return 0
}

// setCoreAffinity keeps Core off whichever CPU the foreground needs. The
// frontend takes CPU0, so Core joins Main on CPU1. Without it, Main pins itself
// to CPU1 and Core takes CPU0: on both CPUs, a long index or scrape on slow
// storage competed with Main for CPU1 and stalled its OSD and input.
func setCoreAffinity(frontendActive bool) error {
	var cpus unix.CPUSet
	cpus.Set(coreCPU(frontendActive))
	return applyTaskAffinity(coreTasksPath, &cpus, taskAffinityOps{
		get: unix.SchedGetaffinity,
		set: unix.SchedSetaffinity,
	})
}

// maxAffinityPasses bounds applyTaskAffinity. Each pass after the first only
// finds threads created during the one before, so two passes are the norm.
const maxAffinityPasses = 5

type taskAffinityOps struct {
	get func(tid int, set *unix.CPUSet) error
	set func(tid int, set *unix.CPUSet) error
}

// errAffinityUnsettled is returned when applyTaskAffinity runs out of passes
// before a pass found nothing to change. The manager retries it next tick.
var errAffinityUnsettled = errors.New("thread affinity did not settle")

// applyTaskAffinity gives every thread of the process the CPU set, passing
// over the thread list until a pass changes nothing. A thread created during
// a pass by a thread not yet changed inherits the old set and may be missed
// by the listing that pass took; the next pass finds it. A thread that exits
// before it is changed may have started such a thread, so it also counts as
// a change. Running out of passes is an error, so the caller tries again.
func applyTaskAffinity(tasksDir string, cpus *unix.CPUSet, ops taskAffinityOps) error {
	for range maxAffinityPasses {
		tasks, err := os.ReadDir(tasksDir)
		if err != nil {
			return fmt.Errorf("reading Core tasks: %w", err)
		}
		changed := 0
		for _, task := range tasks {
			tid, parseErr := strconv.Atoi(task.Name())
			if parseErr != nil {
				continue
			}
			var current unix.CPUSet
			if getErr := ops.get(tid, &current); getErr == nil && current == *cpus {
				continue
			}
			if affinityErr := ops.set(tid, cpus); affinityErr != nil {
				if !errors.Is(affinityErr, unix.ESRCH) {
					return fmt.Errorf("setting task %d affinity: %w", tid, affinityErr)
				}
				// Gone before it was changed: rescan for any thread it
				// created with the old set.
			}
			changed++
		}
		if changed == 0 {
			return nil
		}
	}
	return errAffinityUnsettled
}

func setMMCAffinity(frontendActive bool) error {
	return setMMCAffinityAt(interruptsPath, irqAffinityRoot, frontendActive)
}

func setMMCAffinityAt(interruptsFile, affinityRoot string, frontendActive bool) error {
	interrupts, err := os.ReadFile(interruptsFile) //nolint:gosec // Internal path or controlled test path.
	if err != nil {
		return fmt.Errorf("reading interrupts: %w", err)
	}
	irq, ok := findIRQ(string(interrupts), mmcIRQDevice)
	if !ok {
		return errors.New("MiSTer MMC IRQ not found")
	}

	cpus := "0-1"
	if frontendActive {
		cpus = "1"
	}
	affinityPath := filepath.Join(affinityRoot, strconv.Itoa(irq), "smp_affinity_list")
	if err = os.WriteFile(affinityPath, []byte(cpus), 0o600); err != nil {
		return fmt.Errorf("writing IRQ %d affinity: %w", irq, err)
	}
	return nil
}

func findIRQ(interrupts, device string) (int, bool) {
	for line := range strings.SplitSeq(interrupts, "\n") {
		irqText, devices, found := strings.Cut(line, ":")
		if !found || !strings.Contains(devices, device) {
			continue
		}
		irq, err := strconv.Atoi(strings.TrimSpace(irqText))
		if err == nil {
			return irq, true
		}
	}
	return 0, false
}
