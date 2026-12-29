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
package usbserial

import (
	"fmt"
	"time"

	"go.bug.st/serial"
)

// FTDI requests.
const (
	ftdiReset       = 0
	ftdiModemCtrl   = 1
	ftdiSetFlow     = 2
	ftdiSetBaud     = 3
	ftdiSetData     = 4
	ftdiModemStatus = 5
	ftdiSetLatency  = 9

	ftdiDTRMask  = 0x0100
	ftdiRTSMask  = 0x0200
	ftdiBreakBit = 1 << 14

	// ftdiStatusLen is the status header at the start of every packet the
	// chip sends.
	ftdiStatusLen = 2
	// ftdiLatency is how many milliseconds the chip holds a part-filled packet
	// before sending it. Replies are short, so its default of 16 ms would be
	// added to every one.
	ftdiLatency = 4
	// ftdiClock8 is the chip's 3 MHz baud clock in eighths, the finest step
	// its divisor has.
	ftdiClock8 = 3_000_000 * 8
	ftdiMaxDiv = 0x3FFF
)

// ftdiFraction is the code for each number of eighths in a divisor.
var ftdiFraction = [8]uint32{0, 3, 2, 4, 1, 5, 6, 7}

// ftdi drives FTDI's FT232 family.
type ftdi struct {
	dev  usbDevice
	line lineSettings
	// port is the chip's port number, or zero on a single-port chip.
	port uint16
}

func newFTDI(dev usbDevice, desc deviceDescriptor, iface serialInterface) (*ftdi, error) {
	f := &ftdi{dev: dev}
	if desc.productID == ftdiProductFT2232 || desc.productID == ftdiProductFT4232 {
		f.port = uint16(iface.number) + 1
	}
	if err := f.set(ftdiReset, 0, f.port); err != nil {
		return nil, fmt.Errorf("FTDI reset: %w", err)
	}
	if err := f.set(ftdiSetFlow, 0, f.port); err != nil {
		return nil, fmt.Errorf("FTDI flow control: %w", err)
	}
	if err := f.set(ftdiSetLatency, ftdiLatency, f.port); err != nil {
		return nil, fmt.Errorf("FTDI latency: %w", err)
	}
	return f, nil
}

func (f *ftdi) set(request uint8, value, index uint16) error {
	return controlOut(f.dev, reqTypeVendorOut, request, value, index, nil)
}

// ftdiDivisor returns the baud rate register's value and index words.
func ftdiDivisor(baud int) (value, index uint16, err error) {
	if baud <= 0 {
		return 0, 0, fmt.Errorf("invalid baud rate %d", baud)
	}
	eighths := (ftdiClock8 + baud/2) / baud
	whole := eighths >> 3
	if whole < 1 || whole > ftdiMaxDiv {
		return 0, 0, fmt.Errorf("FTDI cannot run at %d baud", baud)
	}
	code := uint32(whole) | ftdiFraction[eighths&7]<<14 //nolint:gosec // whole is at most ftdiMaxDiv
	// The two top rates have codes of their own.
	switch code {
	case 1:
		code = 0
	case 0x4001:
		code = 1
	}
	return uint16(code & 0xFFFF), uint16(code >> 16), nil //nolint:gosec // 17-bit code
}

func (f *ftdi) dataValue() uint16 {
	return uint16(f.line.dataBits) | //nolint:gosec // 5 to 8
		uint16(parityCode(f.line.parity))<<8 | uint16(stopCode(f.line.stopBits))<<11
}

func (f *ftdi) setLine(line lineSettings) error {
	if line.dataBits < 7 {
		return fmt.Errorf("%w: FTDI has no %d-bit mode", ErrUnsupportedChip, line.dataBits)
	}
	value, index, err := ftdiDivisor(line.baud)
	if err != nil {
		return err
	}
	if f.port != 0 {
		index = index<<8 | f.port
	}
	if err := f.set(ftdiSetBaud, value, index); err != nil {
		return err
	}
	f.line = line
	return f.set(ftdiSetData, f.dataValue(), f.port)
}

func (f *ftdi) setControl(dtr, rts bool) error {
	value := uint16(ftdiDTRMask | ftdiRTSMask)
	if dtr {
		value |= 0x01
	}
	if rts {
		value |= 0x02
	}
	return f.set(ftdiModemCtrl, value, f.port)
}

func (f *ftdi) modemStatus() (*serial.ModemStatusBits, error) {
	var status [2]byte
	if err := controlIn(f.dev, reqTypeVendorIn, ftdiModemStatus, 0, f.port, status[:]); err != nil {
		return nil, err
	}
	return modemStatusBits(status[0]), nil
}

func (f *ftdi) sendBreak(d time.Duration, _ func([]byte) error, sleep func(time.Duration)) error {
	if err := f.set(ftdiSetData, f.dataValue()|ftdiBreakBit, f.port); err != nil {
		return err
	}
	sleep(d)
	return f.set(ftdiSetData, f.dataValue(), f.port)
}

// payload drops the status header from a received packet. A packet with
// nothing else in it is sent whenever the latency timer runs out.
func (*ftdi) payload(packet []byte) []byte {
	return packet[min(len(packet), ftdiStatusLen):]
}
