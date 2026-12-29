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

// CP210x requests, addressed to the interface.
const (
	reqTypeVendorIfaceOut = 0x41
	reqTypeVendorIfaceIn  = 0xC1

	cp210xIfcEnable  = 0x00
	cp210xSetLineCtl = 0x03
	cp210xSetBreak   = 0x05
	cp210xSetMHS     = 0x07
	cp210xGetMDMSTS  = 0x08
	cp210xSetBaud    = 0x1E

	// cp210xMaskDTR and cp210xMaskRTS say which outputs a SET_MHS changes.
	cp210xMaskDTR = 0x0100
	cp210xMaskRTS = 0x0200
)

// Modem input bits, which CP210x and FTDI chips report the same way.
const (
	modemCTS = 0x10
	modemDSR = 0x20
	modemRI  = 0x40
	modemDCD = 0x80
)

func modemStatusBits(status uint8) *serial.ModemStatusBits {
	return &serial.ModemStatusBits{
		CTS: status&modemCTS != 0,
		DSR: status&modemDSR != 0,
		RI:  status&modemRI != 0,
		DCD: status&modemDCD != 0,
	}
}

// parityCode and stopCode are the parity and stop bit numbering that CP210x,
// FTDI and CDC ACM share.
func parityCode(parity serial.Parity) uint8 {
	switch parity {
	case serial.OddParity:
		return 1
	case serial.EvenParity:
		return 2
	case serial.MarkParity:
		return 3
	case serial.SpaceParity:
		return 4
	default:
		return 0
	}
}

func stopCode(stop serial.StopBits) uint8 {
	switch stop {
	case serial.OnePointFiveStopBits:
		return 1
	case serial.TwoStopBits:
		return 2
	default:
		return 0
	}
}

// cp210x drives Silicon Labs' CP2102 family (application note AN571).
type cp210x struct {
	dev   usbDevice
	iface uint16
}

func newCP210x(dev usbDevice, iface serialInterface) (*cp210x, error) {
	c := &cp210x{dev: dev, iface: uint16(iface.number)}
	if err := c.set(cp210xIfcEnable, 1, nil); err != nil {
		return nil, fmt.Errorf("CP210x enable: %w", err)
	}
	return c, nil
}

func (c *cp210x) set(request uint8, value uint16, data []byte) error {
	return controlOut(c.dev, reqTypeVendorIfaceOut, request, value, c.iface, data)
}

func (c *cp210x) setLine(line lineSettings) error {
	var baud [4]byte
	binary.LittleEndian.PutUint32(baud[:], uint32(line.baud)) //nolint:gosec // validated by lineFromMode
	if err := c.set(cp210xSetBaud, 0, baud[:]); err != nil {
		return err
	}
	value := uint16(line.dataBits)<<8 | //nolint:gosec // 5 to 8
		uint16(parityCode(line.parity))<<4 | uint16(stopCode(line.stopBits))
	return c.set(cp210xSetLineCtl, value, nil)
}

func (c *cp210x) setControl(dtr, rts bool) error {
	value := uint16(cp210xMaskDTR | cp210xMaskRTS)
	if dtr {
		value |= 0x01
	}
	if rts {
		value |= 0x02
	}
	return c.set(cp210xSetMHS, value, nil)
}

func (c *cp210x) modemStatus() (*serial.ModemStatusBits, error) {
	var status [1]byte
	if err := controlIn(c.dev, reqTypeVendorIfaceIn, cp210xGetMDMSTS, 0, c.iface, status[:]); err != nil {
		return nil, err
	}
	return modemStatusBits(status[0]), nil
}

func (c *cp210x) sendBreak(d time.Duration, _ func([]byte) error, sleep func(time.Duration)) error {
	if err := c.set(cp210xSetBreak, 1, nil); err != nil {
		return err
	}
	sleep(d)
	return c.set(cp210xSetBreak, 0, nil)
}
