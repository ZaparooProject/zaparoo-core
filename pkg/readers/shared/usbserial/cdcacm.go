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
	"encoding/binary"
	"fmt"
	"time"

	"go.bug.st/serial"
)

// CDC ACM requests, from the USB PSTN subclass specification.
const (
	cdcSetLineCoding  = 0x20
	cdcSetControlLine = 0x22
	cdcSendBreak      = 0x23

	// cdcMaxBreak is the longest timed break in milliseconds. The next value
	// means a break with no end.
	cdcMaxBreak = 0xFFFE
)

// claimer is a usbDevice that can take a second interface.
type claimer interface {
	claim(iface uint8) error
}

// cdcACM drives an adapter that follows the USB standard for serial ports. It
// has two interfaces: the data one the port reads and writes, and the control
// one before it that takes requests.
type cdcACM struct {
	dev     usbDevice
	control uint16
}

func newCDCACM(dev usbDevice, iface serialInterface) (*cdcACM, error) {
	if iface.number == 0 {
		return nil, fmt.Errorf("%w: no control interface", ErrUnsupportedChip)
	}
	control := iface.number - 1
	if c, ok := dev.(claimer); ok {
		if err := c.claim(control); err != nil {
			return nil, err
		}
	}
	return &cdcACM{dev: dev, control: uint16(control)}, nil
}

func (c *cdcACM) setLine(line lineSettings) error {
	var coding [7]byte
	binary.LittleEndian.PutUint32(coding[:4], uint32(line.baud)) //nolint:gosec // validated by lineFromMode
	coding[4] = stopCode(line.stopBits)
	coding[5] = parityCode(line.parity)
	coding[6] = uint8(line.dataBits) //nolint:gosec // 5 to 8
	return controlOut(c.dev, reqTypeClassOut, cdcSetLineCoding, 0, c.control, coding[:])
}

func (c *cdcACM) setControl(dtr, rts bool) error {
	var value uint16
	if dtr {
		value |= 0x01
	}
	if rts {
		value |= 0x02
	}
	return controlOut(c.dev, reqTypeClassOut, cdcSetControlLine, value, c.control, nil)
}

func (*cdcACM) modemStatus() (*serial.ModemStatusBits, error) {
	return nil, fmt.Errorf("%w: a CDC adapter only reports its inputs as they change", ErrUnsupportedChip)
}

func (c *cdcACM) sendBreak(d time.Duration, _ func([]byte) error, sleep func(time.Duration)) error {
	// Rounded up, so the break is never shorter than asked for.
	millis := max((d + time.Millisecond - 1).Milliseconds(), 1)
	if millis > cdcMaxBreak {
		return fmt.Errorf("a break of %s is too long", d)
	}
	err := controlOut(c.dev, reqTypeClassOut, cdcSendBreak, uint16(millis), c.control, nil) //nolint:gosec // bounded
	if err != nil {
		return err
	}
	sleep(d)
	return nil
}
