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

package tty2oled

import (
	"bytes"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
	"go.bug.st/serial"
)

const (
	// ackReply is what the firmware writes once it has handled a line, and
	// for CMDCOR once it has read and drawn the picture data.
	ackReply = "ttyack;"

	// ackTimeout bounds the wait for an ack after a command line.
	ackTimeout = time.Second

	// pictureAckTimeout bounds the wait for an ack after picture data: 8 KiB
	// takes about 0.7s at 115200 baud before the transition is drawn.
	pictureAckTimeout = 3 * time.Second

	// startScreenAckTimeout bounds the wait for an ack after CMDSORG, which
	// the firmware sends once its start screen animation is drawn (about
	// 2.5s on an ESP32).
	startScreenAckTimeout = 6 * time.Second

	// startScreenHold is the pause after CMDSORG for a display that does not
	// ack, as the MiSTer daemon sleeps 4s there.
	startScreenHold = 4 * time.Second

	// ackMissLimit is how many unanswered commands in a row, with no ack
	// seen yet, mark a display as one that does not ack (firmware with
	// CMDSTTYACK,0, or firmware older than ttyack). From then on each
	// command gets the MiSTer daemon's fixed pause instead: WaitDuration, or
	// startScreenHold after CMDSORG.
	ackMissLimit = 3
)

// timings holds the reader's waits. Tests shorten them.
type timings struct {
	ack            time.Duration
	pictureAck     time.Duration
	startScreenAck time.Duration
	pause          time.Duration
	startScreen    time.Duration
}

func defaultTimings() timings {
	return timings{
		ack:            ackTimeout,
		pictureAck:     pictureAckTimeout,
		startScreenAck: startScreenAckTimeout,
		pause:          WaitDuration,
		startScreen:    startScreenHold,
	}
}

// ackTracker learns whether the display acks its commands. Reset on every
// Open, since a different firmware can be plugged in.
type ackTracker struct {
	mu     syncutil.Mutex
	misses int
	seen   bool
	off    bool
}

func (a *ackTracker) reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.misses = 0
	a.seen = false
	a.off = false
}

func (a *ackTracker) disabled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.off
}

// hit records an ack. A display marked as one that does not ack has had
// acks turned back on, so it is waited for again.
func (a *ackTracker) hit() (turnedOn bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	turnedOn = a.off
	a.seen = true
	a.misses = 0
	a.off = false
	return turnedOn
}

// miss records an unanswered command and reports whether the display has
// now been marked as one that does not ack.
func (a *ackTracker) miss() (turnedOff bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen || a.off {
		return false
	}
	a.misses++
	if a.misses >= ackMissLimit {
		a.off = true
		return true
	}
	return false
}

// discardInput drops anything the display sent that was not waited for, so
// a late ack for an earlier command is not taken as the next one's.
func discardInput(port serial.Port) {
	if err := port.ResetInputBuffer(); err != nil {
		log.Debug().Err(err).Msg("tty2oled: failed to discard serial input")
	}
}

// settleCommand waits until the display has handled a command line.
func (r *Reader) settleCommand(port serial.Port, command string) {
	if command == CmdOrgLogo {
		r.settle(port, r.timing.startScreenAck, r.timing.startScreen)
		return
	}
	r.settle(port, r.timing.ack, r.timing.pause)
}

// settle waits until the display has handled what was just written. While
// the display may ack, it waits up to timeout for the ack. Once the display
// is known not to ack, it waits the fallback pause instead, still listening,
// so a display that has acks turned back on is noticed. A wait that ends
// without an ack, even early on a read error, lasts at least the fallback.
func (r *Reader) settle(port serial.Port, timeout, fallback time.Duration) {
	start := time.Now()
	fixed := r.acks.disabled()
	wait := timeout
	if fixed {
		wait = fallback
	}
	if waitForAck(port, wait) {
		if r.acks.hit() {
			log.Info().Str("device", r.getDevicePath()).
				Msg("tty2oled: display acknowledges commands again")
		}
		return
	}
	if rest := fallback - time.Since(start); rest > 0 {
		time.Sleep(rest)
	}
	if fixed {
		return
	}
	if r.acks.miss() {
		log.Info().Str("device", r.getDevicePath()).
			Msg("tty2oled: display does not acknowledge commands, using fixed delay")
		return
	}
	log.Debug().Str("device", r.getDevicePath()).Dur("timeout", timeout).
		Msg("tty2oled: no acknowledgment from display")
}

// waitForAck reads from port until the firmware's ack arrives or timeout
// passes. Other output, such as debug prints, is skipped.
func waitForAck(port serial.Port, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	var pending []byte
	buf := make([]byte, 64)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		if err := port.SetReadTimeout(remaining); err != nil {
			log.Debug().Err(err).Msg("tty2oled: failed to set ack read timeout")
			return false
		}
		n, err := port.Read(buf)
		if n > 0 {
			pending = append(pending, buf[:n]...)
			if bytes.Contains(pending, []byte(ackReply)) {
				return true
			}
			if keep := len(ackReply) - 1; len(pending) > keep {
				pending = pending[len(pending)-keep:]
			}
		}
		if err != nil {
			log.Debug().Err(err).Msg("tty2oled: failed to read acknowledgment")
			return false
		}
	}
}
