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

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/bgpriority"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/command"
	"github.com/rs/zerolog/log"
	"golang.org/x/sys/unix"
)

const (
	mmcIRQDevice             = "dw-mci"
	resourceTopologyInterval = time.Second

	// coreNice keeps Core behind the game or program in the foreground when
	// both want the same CPU. Idle background workers stay lower still.
	coreNice = 10
)

var (
	frontendResourceLeasePath = filepath.Join(string(filepath.Separator), "tmp", "zaparoo", "frontend.active.lock")
	interruptsPath            = filepath.Join(string(filepath.Separator), "proc", "interrupts")
	coreTasksPath             = filepath.Join(string(filepath.Separator), "proc", "self", "task")
	irqAffinityRoot           = filepath.Join(string(filepath.Separator), "proc", "irq")
)

type resourceTopologyHooks struct {
	leaseActive     func() (bool, error)
	setCoreNice     func() error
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

// StartResourceTopologyManager lowers Core's priority and keeps CPU0 available
// to the software frontend only while frontend holds its kernel-backed activity lease. The lease is
// released automatically on exit or forced termination, so Core restarts and
// frontend startup ordering cannot leave topology in a stale state.
func StartResourceTopologyManager(ctx context.Context) {
	// Programs Core starts get normal priority and both CPUs, not Core's.
	command.SetChildScheduling(&command.Scheduling{CPUs: []int{0, 1}})
	ticker := time.NewTicker(resourceTopologyInterval)
	go func() {
		defer ticker.Stop()
		runResourceTopologyManager(ctx, ticker.C, resourceTopologyHooks{
			leaseActive:     frontendResourceLeaseActive,
			setCoreNice:     setCoreNice,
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
	niced := false
	var niceWarning recurringWarning
	for {
		// Retried until a whole pass succeeds. Threads created after that
		// copy the level.
		if !niced {
			if niceErr := hooks.setCoreNice(); niceErr != nil {
				niceWarning.report(niceErr, "failed to lower MiSTer Core priority")
			} else {
				niced = true
			}
		}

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
						log.Info().Msg("MiSTer frontend inactive: Core assigned to CPUs 0-1")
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

// coreCPUs is where Core may run. The frontend takes CPU0, so Core joins Main
// on CPU1 while it is active. Otherwise the kernel places Core on whichever CPU
// has room, and Core's low priority keeps it behind Main and the game.
func coreCPUs(frontendActive bool) unix.CPUSet {
	var cpus unix.CPUSet
	cpus.Set(1)
	if !frontendActive {
		cpus.Set(0)
	}
	return cpus
}

func setCoreAffinity(frontendActive bool) error {
	cpus := coreCPUs(frontendActive)
	return command.HoldStarts(func() error { //nolint:wrapcheck // Error from the closure
		return applyTaskAffinity(coreTasksPath, &cpus, taskAffinityOps{
			get: unix.SchedGetaffinity,
			set: unix.SchedSetaffinity,
		})
	})
}

// setCoreNice lowers every thread of Core. Linux keeps a nice level per
// thread, so setting it once would reach only the calling thread.
func setCoreNice() error {
	ops := taskNiceOps{
		get: func(tid int) (int, error) {
			// The syscall returns 20 - nice.
			prio, err := unix.Getpriority(unix.PRIO_PROCESS, tid)
			return 20 - prio, err //nolint:wrapcheck // Wrapped by applyTaskNice
		},
		set: func(tid, nice int) error {
			return unix.Setpriority(unix.PRIO_PROCESS, tid, nice)
		},
	}
	return command.HoldStarts(func() error { //nolint:wrapcheck // Error from the closure
		return bgpriority.Hold(func() error {
			return applyTaskNice(coreTasksPath, coreNice, ops)
		})
	})
}

// maxTaskPasses bounds applyToTasks. Each pass after the first only finds
// threads created during the one before, so two passes are the norm.
const maxTaskPasses = 5

type taskAffinityOps struct {
	get func(tid int, set *unix.CPUSet) error
	set func(tid int, set *unix.CPUSet) error
}

type taskNiceOps struct {
	get func(tid int) (int, error)
	set func(tid, nice int) error
}

// errTasksUnsettled is returned when applyToTasks runs out of passes before a
// pass found nothing to change. The manager retries on the next tick.
var errTasksUnsettled = errors.New("thread settings did not settle")

// applyTaskAffinity gives every thread of the process the CPU set.
func applyTaskAffinity(tasksDir string, cpus *unix.CPUSet, ops taskAffinityOps) error {
	return applyToTasks(tasksDir, func(tid int) (bool, error) {
		var current unix.CPUSet
		if getErr := ops.get(tid, &current); getErr == nil && current == *cpus {
			return false, nil
		}
		if err := ops.set(tid, cpus); err != nil {
			return true, fmt.Errorf("setting task %d affinity: %w", tid, err)
		}
		return true, nil
	})
}

// applyTaskNice raises the nice level of every thread of the process to at
// least nice. A thread already that low in priority, such as an idle worker,
// is left alone.
func applyTaskNice(tasksDir string, nice int, ops taskNiceOps) error {
	return applyToTasks(tasksDir, func(tid int) (bool, error) {
		if current, getErr := ops.get(tid); getErr == nil && current >= nice {
			return false, nil
		}
		if err := ops.set(tid, nice); err != nil {
			return true, fmt.Errorf("setting task %d nice level: %w", tid, err)
		}
		return true, nil
	})
}

// applyToTasks calls apply for every thread of the process, passing over the
// thread list until a pass changes nothing. A thread created during a pass by
// a thread not yet changed inherits the old setting and may be missed by the
// listing that pass took; the next pass finds it. A thread that exits before
// it is changed may have started such a thread, so it also counts as a change.
// Running out of passes is an error, so the caller can try again.
func applyToTasks(tasksDir string, apply func(tid int) (changed bool, err error)) error {
	for range maxTaskPasses {
		tasks, err := os.ReadDir(tasksDir)
		if err != nil {
			return fmt.Errorf("reading Core tasks: %w", err)
		}
		changes := 0
		for _, task := range tasks {
			tid, parseErr := strconv.Atoi(task.Name())
			if parseErr != nil {
				continue
			}
			changed, applyErr := apply(tid)
			// Gone before it was changed: rescan for any thread it created
			// with the old setting.
			if applyErr != nil && !errors.Is(applyErr, unix.ESRCH) {
				return applyErr
			}
			if changed {
				changes++
			}
		}
		if changes == 0 {
			return nil
		}
	}
	return errTasksUnsettled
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
