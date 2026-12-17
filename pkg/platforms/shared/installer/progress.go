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

package installer

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

const (
	// progressInterval is the least time between two progress reports.
	progressInterval = time.Second
	// progressUnknownStep is how far a download of unknown size must get
	// before it is reported again.
	progressUnknownStep = 1 << 20
	bytesPerMB          = 1024 * 1024
)

// errDismissed is the cause of a download cancelled from its loader.
var errDismissed = errors.New("download dismissed")

// progressGate is the time of the last progress report for one event, shared
// by every stage of the work behind it.
type progressGate struct {
	last time.Time
	sent bool
}

// progressThrottle passes on a stage's progress at most once per
// progressInterval for the whole event, and only when the whole percent
// changed, or for an unknown size, when at least progressUnknownStep more
// arrived. A stage's first report needs only the interval, so a new stage
// shows at the next permitted report.
type progressThrottle struct {
	gate     *progressGate
	clock    clockwork.Clock
	emit     func(done, total int64)
	lastDone int64
	lastPct  int64
	started  bool
}

func newProgressThrottle(clock clockwork.Clock, emit func(done, total int64)) *progressThrottle {
	return newStageThrottle(&progressGate{}, clock, emit)
}

func newStageThrottle(gate *progressGate, clock clockwork.Clock, emit func(done, total int64)) *progressThrottle {
	return &progressThrottle{gate: gate, clock: clock, emit: emit}
}

func percentOf(done, total int64) int64 {
	if total <= 0 {
		return -1
	}
	return min(done, total) * 100 / total
}

func (t *progressThrottle) report(done, total int64) {
	if t == nil || t.emit == nil {
		return
	}
	now := t.clock.Now()
	pct := percentOf(done, total)
	if t.gate.sent && now.Sub(t.gate.last) < progressInterval {
		return
	}
	if t.started {
		if total > 0 && pct == t.lastPct {
			return
		}
		if total <= 0 && done-t.lastDone < progressUnknownStep {
			return
		}
	}
	t.started = true
	t.gate.sent = true
	t.gate.last = now
	t.lastDone = done
	t.lastPct = pct
	t.emit(done, total)
}

func formatMB(b int64) string {
	return strconv.FormatFloat(float64(b)/bytesPerMB, 'f', 1, 64)
}

// progressText is the loader text for a stage's progress, in English with
// its translation key and parameters.
func progressText(name, stage string, done, total int64) (msg, key string, params map[string]string) {
	pct := strconv.FormatInt(percentOf(done, total), 10)
	if stage == models.UIProgressStageExtract {
		if total <= 0 {
			pct = "0"
		}
		return fmt.Sprintf("Extracting %s... %s%%", name, pct),
			models.UIKeyExtractingMessage,
			map[string]string{"name": name, "percent": pct}
	}
	if total <= 0 {
		return fmt.Sprintf("Downloading %s... %s MB", name, formatMB(done)),
			models.UIKeyDownloadProgressUnknownMessage,
			map[string]string{"name": name, "done": formatMB(done)}
	}
	return fmt.Sprintf("Downloading %s... %s%% (%s / %s MB)", name, pct, formatMB(done), formatMB(total)),
		models.UIKeyDownloadProgressMessage,
		map[string]string{"name": name, "percent": pct, "done": formatMB(done), "total": formatMB(total)}
}

// loader is the UI shown while media downloads. Dismissing it cancels the
// download.
type loader struct {
	handle *uievents.Handle
	done   chan struct{}
	clock  clockwork.Clock
	gate   *progressGate
	name   string
}

// openLoader shows a dismissible loader saying name is downloading. A
// dismissal calls cancel with errDismissed. It never fails: without a UI
// service, or when the loader cannot open, progress goes nowhere.
func openLoader(
	ctx context.Context,
	ui *uievents.Service,
	clock clockwork.Clock,
	name string,
	cancel context.CancelCauseFunc,
) *loader {
	l := &loader{name: name, clock: clock, gate: &progressGate{}, done: make(chan struct{})}
	if ui == nil {
		return l
	}
	handle, err := ui.Open(ctx, &uievents.Request{
		Kind:        models.UIEventKindLoader,
		Message:     fmt.Sprintf("Downloading %s...", name),
		MessageKey:  models.UIKeyDownloadingMessage,
		Params:      map[string]string{"name": name},
		Dismissible: true,
	})
	if err != nil {
		log.Warn().Err(err).Msg("error opening loading event")
		return l
	}
	l.handle = handle
	go func() {
		select {
		case result, ok := <-handle.Results:
			if ok && result.Resolution.Outcome == models.UIOutcomeDismissed {
				log.Info().Msgf("download of %s dismissed", name)
				cancel(errDismissed)
			}
		case <-l.done:
		}
	}()
	return l
}

// stage returns a throttled progress reporter for one stage of the work.
func (l *loader) stage(stage string) func(done, total int64) {
	if l == nil || l.handle == nil {
		return nil
	}
	t := newStageThrottle(l.gate, l.clock, func(done, total int64) {
		msg, key, params := progressText(l.name, stage, done, total)
		err := l.handle.Progress(&uievents.ProgressUpdate{
			Progress:   models.UIProgress{Stage: stage, BytesDone: done, BytesTotal: max(total, 0)},
			Message:    msg,
			MessageKey: key,
			Params:     params,
		})
		if err != nil && !errors.Is(err, uievents.ErrEventNotActive) && !errors.Is(err, uievents.ErrNoActiveEvent) {
			log.Debug().Err(err).Msg("error reporting download progress")
		}
	})
	return t.report
}

// close completes the loader and stops watching for a dismissal.
func (l *loader) close() {
	close(l.done)
	if l.handle == nil {
		return
	}
	if err := l.handle.Complete(models.UIOutcomeCompleted); err != nil {
		log.Warn().Err(err).Msg("error hiding loading dialog")
	}
}
