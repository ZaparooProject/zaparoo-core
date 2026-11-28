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

package pn532

import (
	"context"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
)

// scanForwarder hands the reader's scans to the service in order, without
// making the go-pn532 polling goroutine wait for the service to take them.
//
// The service writes to a card from the goroutine that takes scans, and a
// go-pn532 write waits for the polling cycle under way to finish, callbacks
// included. A callback that blocked on the service while the service waited
// on that write would never return.
type scanForwarder struct {
	out     chan<- readers.Scan
	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
	pending []queuedScan
	mu      syncutil.Mutex
	stopped bool
}

// queuedScan is a scan waiting to be forwarded. delivered, when set, is
// closed once the service has taken it.
type queuedScan struct {
	delivered chan struct{}
	scan      readers.Scan
}

func newScanForwarder(out chan<- readers.Scan) *scanForwarder {
	f := &scanForwarder{
		out:  out,
		wake: make(chan struct{}, 1),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	go f.run()
	return f
}

// send queues scan for the service. It never blocks. A scan sent after close
// is dropped.
func (f *scanForwarder) send(scan readers.Scan) { //nolint:gocritic // hugeParam: copied into the queue anyway
	f.queue(&queuedScan{scan: scan})
}

// sendWait queues scan and waits until the service has taken it, ctx ends or
// the forwarder closes. It is for the session goroutine once polling has
// ended, which must not report the reader gone before the service has its
// last scans; never call it from a go-pn532 callback.
//
//nolint:gocritic // hugeParam: the scan is copied into the queue anyway
func (f *scanForwarder) sendWait(ctx context.Context, scan readers.Scan) {
	delivered := make(chan struct{})
	if !f.queue(&queuedScan{scan: scan, delivered: delivered}) {
		return
	}
	select {
	case <-delivered:
	case <-ctx.Done():
	case <-f.done:
	}
}

func (f *scanForwarder) queue(item *queuedScan) bool {
	f.mu.Lock()
	if f.stopped {
		f.mu.Unlock()
		return false
	}
	f.pending = append(f.pending, *item)
	f.mu.Unlock()
	select {
	case f.wake <- struct{}{}:
	default:
	}
	return true
}

func (f *scanForwarder) run() {
	defer close(f.done)
	for {
		f.mu.Lock()
		if len(f.pending) == 0 {
			f.mu.Unlock()
			select {
			case <-f.wake:
				continue
			case <-f.stop:
				return
			}
		}
		item := f.pending[0]
		f.pending[0] = queuedScan{}
		f.pending = f.pending[1:]
		f.mu.Unlock()

		select {
		case f.out <- item.scan:
			if item.delivered != nil {
				close(item.delivered)
			}
		case <-f.stop:
			return
		}
	}
}

// close stops forwarding and waits for the forwarding goroutine to exit.
// Scans the service has not taken yet are dropped: the reader is going away.
func (f *scanForwarder) close() {
	f.mu.Lock()
	if f.stopped {
		f.mu.Unlock()
		<-f.done
		return
	}
	f.stopped = true
	f.pending = nil
	f.mu.Unlock()
	close(f.stop)
	<-f.done
}
