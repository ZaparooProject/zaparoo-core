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
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.bug.st/serial"
)

// firmwarePort behaves like the tty2oled firmware on the other end of the
// serial line: it reads newline-terminated commands, reads the picture bytes
// that follow a CMDCOR line, and answers each handled command with ttyack;
// when acks are on.
type firmwarePort struct {
	serial.Port
	lineCh      chan string
	reply       map[string]string
	in          []byte
	out         []byte
	lines       []string
	pictures    [][]byte
	readTimeout time.Duration
	chunk       int
	mu          syncutil.Mutex
	acks        bool
	wantPicture bool
	closed      bool
}

func newFirmwarePort(acks bool) *firmwarePort {
	return &firmwarePort{
		acks:        acks,
		lineCh:      make(chan string, 64),
		readTimeout: time.Second,
	}
}

func (p *firmwarePort) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.wantPicture {
		p.wantPicture = false
		p.pictures = append(p.pictures, append([]byte(nil), b...))
		p.ackLocked()
		return len(b), nil
	}
	p.in = append(p.in, b...)
	for {
		i := strings.IndexByte(string(p.in), '\n')
		if i < 0 {
			break
		}
		line := string(p.in[:i])
		p.in = p.in[i+1:]
		p.lines = append(p.lines, line)
		select {
		case p.lineCh <- line:
		default:
		}
		if strings.HasPrefix(line, CmdCore+",") {
			p.wantPicture = true
			continue
		}
		p.out = append(p.out, p.reply[line]...)
		p.ackLocked()
	}
	return len(b), nil
}

func (p *firmwarePort) ackLocked() {
	if p.acks {
		p.out = append(p.out, ackReply...)
	}
}

func (p *firmwarePort) Read(b []byte) (int, error) {
	p.mu.Lock()
	timeout := p.readTimeout
	p.mu.Unlock()
	deadline := time.Now().Add(timeout)
	for {
		p.mu.Lock()
		if len(p.out) > 0 {
			n := len(p.out)
			if p.chunk > 0 && n > p.chunk {
				n = p.chunk
			}
			n = copy(b, p.out[:n])
			p.out = p.out[n:]
			p.mu.Unlock()
			return n, nil
		}
		p.mu.Unlock()
		if !time.Now().Before(deadline) {
			return 0, nil
		}
		time.Sleep(time.Millisecond)
	}
}

func (p *firmwarePort) SetReadTimeout(d time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.readTimeout = d
	return nil
}

func (p *firmwarePort) ResetInputBuffer() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.out = nil
	return nil
}

func (p *firmwarePort) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return nil
}

func (p *firmwarePort) setAcks(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.acks = on
}

func (p *firmwarePort) snapshot() (lines []string, pictures [][]byte, unread int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.lines...), append([][]byte(nil), p.pictures...), len(p.out)
}

// waitLine blocks until the firmware receives want.
func (p *firmwarePort) waitLine(t *testing.T, want string) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case line := <-p.lineCh:
			if line == want {
				return
			}
		case <-timeout:
			t.Fatalf("firmware never received %q", want)
		}
	}
}

// testTimings keeps the waits for a missing ack short, and drops the fixed
// pauses that only matter to real hardware.
func testTimings() timings {
	return timings{
		ack:            50 * time.Millisecond,
		pictureAck:     50 * time.Millisecond,
		startScreenAck: 50 * time.Millisecond,
	}
}

func newFirmwareReader(t *testing.T, port *firmwarePort, pl platforms.Platform) *Reader {
	t.Helper()
	if pl == nil {
		mp := mocks.NewMockPlatform()
		mp.On("Settings").Return(platforms.Settings{DataDir: t.TempDir()})
		pl = mp
	}
	r := NewReader(&config.Instance{}, pl)
	r.timing = testTimings()
	r.openPort = func(string, *serial.Mode) (serial.Port, error) { return port, nil }
	r.pictureManager = &PictureManager{
		cacheDir: t.TempDir(),
		httpClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     make(http.Header),
				Request:    req,
			}, nil
		})},
	}
	return r
}

func openFirmwareReader(t *testing.T, port *firmwarePort, pl platforms.Platform) *Reader {
	t.Helper()
	r := newFirmwareReader(t, port, pl)
	require.NoError(t, r.Open(config.ReadersConnect{Driver: "tty2oled", Path: "/dev/ttyUSB0"}, nil, readers.OpenOpts{}))
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestOpenSendsStartupSequenceOnce(t *testing.T) {
	t.Parallel()

	port := newFirmwarePort(true)
	r := openFirmwareReader(t, port, nil)

	lines, _, unread := port.snapshot()
	require.Len(t, lines, 6, "each startup command is sent once: %q", lines)
	assert.Equal(t, CmdHandshake, lines[0])
	assert.Equal(t, fmt.Sprintf("%s,%d", CmdContrast, ContrastDefault), lines[1])
	assert.True(t, strings.HasPrefix(lines[2], CmdSetTime+","), lines[2])
	// Sent when rotation is off too, to clear one the device still holds.
	assert.Equal(t, CmdRotate+",0", lines[3])
	assert.Equal(t, fmt.Sprintf("%s,%d,%d,%d", CmdScreensaver,
		DefaultScreensaverMode, DefaultScreensaverInterval, DefaultScreensaverStart), lines[4])
	assert.Equal(t, CmdOrgLogo, lines[5])
	assert.Zero(t, unread, "every ack was read")
	assert.Equal(t, StateConnected, r.getState())
	assert.False(t, r.acks.disabled())

	require.NoError(t, r.Close())
	port.mu.Lock()
	defer port.mu.Unlock()
	assert.True(t, port.closed)
}

func TestDisplayPictureSendsDataThenWaitsForAck(t *testing.T) {
	t.Parallel()

	port := newFirmwarePort(true)
	r := openFirmwareReader(t, port, nil)
	// An ack wait after the CMDCOR line would sit out this whole timeout,
	// since the firmware only acks once the picture data has arrived.
	r.timing.ack = 10 * time.Second
	picturePath := filepath.Join(t.TempDir(), "SNES.gsc")
	writeTestPicture(t, picturePath)

	start := time.Now()
	require.NoError(t, r.displayPicture(picturePath))

	assert.Less(t, time.Since(start), 5*time.Second, "waited for an ack after the CMDCOR line")
	lines, pictures, unread := port.snapshot()
	assert.Equal(t, CmdCore+",SNES,"+DefaultTransition, lines[len(lines)-1])
	require.Len(t, pictures, 1)
	assert.Len(t, pictures[0], 2048)
	assert.Zero(t, unread, "the ack after the picture data was read")
}

func TestSettleFallsBackWhenDisplayNeverAcks(t *testing.T) {
	t.Parallel()

	port := newFirmwarePort(false)
	r := newFirmwareReader(t, port, nil)

	for i := range ackMissLimit {
		assert.False(t, r.acks.disabled(), "disabled after %d misses", i)
		require.NoError(t, r.sendCommandOnPort(port, "CMDNULL"))
	}
	assert.True(t, r.acks.disabled())

	r.acks.reset()
	assert.False(t, r.acks.disabled(), "a new connection learns again")
}

func TestSettleKeepsWaitingOnceDisplayHasAcked(t *testing.T) {
	t.Parallel()

	port := newFirmwarePort(true)
	r := newFirmwareReader(t, port, nil)
	require.NoError(t, r.sendCommandOnPort(port, "CMDNULL"))

	port.setAcks(false)
	for range ackMissLimit + 2 {
		require.NoError(t, r.sendCommandOnPort(port, "CMDNULL"))
	}
	assert.False(t, r.acks.disabled(), "a display that has acked is not switched to the fixed delay")
}

func TestSettleReturnsToAcksWhenTheDisplayAcksAgain(t *testing.T) {
	t.Parallel()

	port := newFirmwarePort(false)
	r := newFirmwareReader(t, port, nil)
	r.timing.pause = 50 * time.Millisecond
	for range ackMissLimit {
		require.NoError(t, r.sendCommandOnPort(port, "CMDNULL"))
	}
	require.True(t, r.acks.disabled())

	port.setAcks(true)
	require.NoError(t, r.sendCommandOnPort(port, "CMDNULL"))
	assert.False(t, r.acks.disabled(), "an ack during the fixed delay turns acks back on")
}

// failingReadPort fails every read straight away, as a USB transfer error
// can without closing the port.
type failingReadPort struct {
	*firmwarePort
}

func (*failingReadPort) Read([]byte) (int, error) {
	return 0, io.ErrUnexpectedEOF
}

func TestSettleKeepsTheFallbackPauseWhenAReadFails(t *testing.T) {
	t.Parallel()

	port := &failingReadPort{newFirmwarePort(false)}
	r := newFirmwareReader(t, port.firmwarePort, nil)
	r.timing.pause = 50 * time.Millisecond

	start := time.Now()
	r.settle(port, r.timing.ack, r.timing.pause)
	assert.GreaterOrEqual(t, time.Since(start), r.timing.pause, "a failed read still waits the fixed delay")
}

func TestStaleAckIsNotTakenForTheNextCommand(t *testing.T) {
	t.Parallel()

	port := newFirmwarePort(false)
	port.out = []byte(ackReply)
	r := newFirmwareReader(t, port, nil)

	require.NoError(t, r.sendCommandOnPort(port, "CMDNULL"))

	r.acks.mu.Lock()
	defer r.acks.mu.Unlock()
	assert.False(t, r.acks.seen)
	assert.Equal(t, 1, r.acks.misses)
}

func TestWaitForAckSkipsOtherOutput(t *testing.T) {
	t.Parallel()

	port := newFirmwarePort(true)
	port.chunk = 3
	port.reply = map[string]string{CmdHardwareInfo: "HWESP32DE;230702;\r\n"}
	r := newFirmwareReader(t, port, nil)

	require.NoError(t, r.sendCommandOnPort(port, CmdHardwareInfo))

	_, _, unread := port.snapshot()
	assert.Zero(t, unread)
	r.acks.mu.Lock()
	defer r.acks.mu.Unlock()
	assert.True(t, r.acks.seen)
}

// ackWithErrorPort returns the ack together with a read error, as a port
// that closes mid-read can.
type ackWithErrorPort struct {
	*firmwarePort
}

func (*ackWithErrorPort) Read(b []byte) (int, error) {
	return copy(b, ackReply), io.ErrUnexpectedEOF
}

func TestWaitForAckUsesBytesReadWithAnError(t *testing.T) {
	t.Parallel()
	assert.True(t, waitForAck(&ackWithErrorPort{newFirmwarePort(true)}, time.Second))
}

// panickingPicturePlatform panics when asked for a picture for "boom", and
// reports that it was asked.
type panickingPicturePlatform struct {
	*mocks.MockPlatform
	asked chan struct{}
}

func (p *panickingPicturePlatform) TTY2OLEDPictureName(media *models.ActiveMedia) string {
	if media.Name == "boom" {
		close(p.asked)
		panic("picture lookup failed")
	}
	return ""
}

func TestOperationWorkerRecoversFromPanic(t *testing.T) {
	t.Parallel()

	mp := mocks.NewMockPlatform()
	mp.On("Settings").Return(platforms.Settings{DataDir: t.TempDir()})
	pl := &panickingPicturePlatform{MockPlatform: mp, asked: make(chan struct{})}
	port := newFirmwarePort(true)
	r := openFirmwareReader(t, port, pl)

	require.NoError(t, r.OnMediaChange(&models.ActiveMedia{SystemID: "NES", Name: "boom"}))
	select {
	case <-pl.asked:
	case <-time.After(10 * time.Second):
		t.Fatal("worker never picked up the first operation")
	}

	require.NoError(t, r.OnMediaChange(&models.ActiveMedia{SystemID: "Genesis", Name: "fine"}))
	port.waitLine(t, "Genesis")
	assert.Equal(t, StateConnected, r.getState())
}
