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
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"go.bug.st/serial"
)

const (
	vendorWCH      = 0x1a86
	vendorProlific = 0x067b

	// Standard USB request type bits.
	reqTypeVendorOut = 0x40
	reqTypeVendorIn  = 0xC0
	reqTypeClassOut  = 0x21
	reqTypeClassIn   = 0xA1

	// controlTimeout bounds a control transfer.
	controlTimeout = time.Second
)

// ErrUnsupportedChip is returned for an adapter variant the driver cannot
// run, such as a multi-port PL256x.
var ErrUnsupportedChip = errors.New("unsupported USB serial chip variant")

type chipKind int

const (
	chipCH34x chipKind = iota + 1
	chipPL2303
	chipCP210x
	chipFTDI
	chipCDC
)

func (k chipKind) String() string {
	switch k {
	case chipCH34x:
		return "CH34x"
	case chipPL2303:
		return "PL2303"
	case chipCP210x:
		return "CP210x"
	case chipFTDI:
		return "FTDI"
	case chipCDC:
		return "CDC ACM"
	default:
		return "unknown"
	}
}

// usbID is a USB vendor and product ID.
type usbID struct {
	vendor  uint16
	product uint16
}

// ch34xDevices are the single-port CH340/CH341 chips, under WCH's vendor ID
// and the other IDs the same chip is sold with. CH343, CH9102 and other WCH
// chips speak a different protocol.
var ch34xDevices = []usbID{
	{vendorWCH, 0x5523},
	{vendorWCH, 0x7522},
	{vendorWCH, 0x7523},
	{0x2184, 0x0057},
	{0x4348, 0x5523},
	{0x9986, 0x7523},
}

// pl2303Products are Prolific's own PL2303 product IDs. Prolific makes other
// USB devices too, so the vendor ID alone is not enough.
var pl2303Products = []uint16{0x2303, 0x2304, 0x23a3, 0x23b3, 0x23c3, 0x23d3, 0x23e3, 0x23f3}

// supportedChip returns the chip family of a supported adapter.
func supportedChip(vendor, product uint16) (chipKind, bool) {
	switch {
	case slices.Contains(ch34xDevices, usbID{vendor: vendor, product: product}):
		return chipCH34x, true
	case vendor == vendorProlific && slices.Contains(pl2303Products, product):
		return chipPL2303, true
	default:
		return 0, false
	}
}

const (
	ftdiProductFT2232 = 0x6010
	ftdiProductFT4232 = 0x6011
)

// hostDevices are the adapters driven only where a host application offers
// them. On a system with its own USB drivers the kernel serves these, and one
// left without a driver usually has another program using it, as FTDI chips
// often do.
var hostDevices = map[usbID]chipKind{
	{0x10c4, 0xea60}: chipCP210x, // CP2102, CP2102N, CP2104
	{0x10c4, 0xea70}: chipCP210x, // CP2105
	{0x10c4, 0xea71}: chipCP210x, // CP2108

	{0x0403, 0x6001}:            chipFTDI, // FT232R
	{0x0403, ftdiProductFT2232}: chipFTDI,
	{0x0403, ftdiProductFT4232}: chipFTDI,
	{0x0403, 0x6014}:            chipFTDI, // FT232H
	{0x0403, 0x6015}:            chipFTDI, // FT230X, FT231X

	{vendorWCH, 0x55d3}: chipCDC, // CH343
	{vendorWCH, 0x55d4}: chipCDC, // CH9102
	{vendorWCH, 0x55d8}: chipCDC, // CH9101
}

// hostChip returns the chip family of an adapter a host application offers.
func hostChip(vendor, product uint16) (chipKind, bool) {
	if kind, ok := supportedChip(vendor, product); ok {
		return kind, true
	}
	kind, ok := hostDevices[usbID{vendor: vendor, product: product}]
	return kind, ok
}

// HostSupports reports whether this package can drive the USB device with
// these IDs when a host application offers it, so the host knows which devices
// to ask the user for.
func HostSupports(vendor, product uint16) bool {
	_, ok := hostChip(vendor, product)
	return ok
}

// lineSettings is a validated serial.Mode.
type lineSettings struct {
	baud     int
	dataBits int
	parity   serial.Parity
	stopBits serial.StopBits
}

// lineFromMode validates a mode, applying go.bug.st/serial's defaults of 9600
// baud and 8 data bits for zero values.
func lineFromMode(mode *serial.Mode) (lineSettings, error) {
	line := lineSettings{baud: 9600, dataBits: 8}
	if mode == nil {
		return line, nil
	}
	if mode.BaudRate < 0 || int64(mode.BaudRate) > math.MaxUint32 {
		return line, fmt.Errorf("invalid baud rate %d", mode.BaudRate)
	}
	if mode.BaudRate > 0 {
		line.baud = mode.BaudRate
	}
	if mode.DataBits != 0 {
		if mode.DataBits < 5 || mode.DataBits > 8 {
			return line, fmt.Errorf("invalid data bits %d", mode.DataBits)
		}
		line.dataBits = mode.DataBits
	}
	switch mode.Parity {
	case serial.NoParity, serial.OddParity, serial.EvenParity, serial.MarkParity, serial.SpaceParity:
		line.parity = mode.Parity
	default:
		return line, fmt.Errorf("invalid parity %d", mode.Parity)
	}
	switch mode.StopBits {
	case serial.OneStopBit, serial.OnePointFiveStopBits, serial.TwoStopBits:
		line.stopBits = mode.StopBits
	default:
		return line, fmt.Errorf("invalid stop bits %d", mode.StopBits)
	}
	return line, nil
}

// chipDriver is the vendor protocol of one adapter family.
type chipDriver interface {
	// setLine applies the baud rate and framing.
	setLine(line lineSettings) error
	// setControl sets the DTR and RTS outputs.
	setControl(dtr, rts bool) error
	// modemStatus reads the modem input lines.
	modemStatus() (*serial.ModemStatusBits, error)
	// sendBreak holds a break condition for at least d, waiting with sleep.
	// write sends bytes on the data endpoint, for chips that can only
	// simulate a break.
	sendBreak(d time.Duration, write func([]byte) error, sleep func(time.Duration)) error
}

// framer is a chipDriver whose received packets hold more than the data.
type framer interface {
	// payload returns the data in a received packet, which may be none.
	payload(packet []byte) []byte
}

// newChipDriver initialises the adapter behind dev.
func newChipDriver(dev usbDevice, t *target) (chipDriver, error) {
	switch t.chip {
	case chipCH34x:
		return newCH34x(dev)
	case chipPL2303:
		return newPL2303(dev, t.desc, t.iface)
	case chipCP210x:
		return newCP210x(dev, t.iface)
	case chipFTDI:
		return newFTDI(dev, t.desc, t.iface)
	case chipCDC:
		return newCDCACM(dev, t.iface)
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedChip, t.chip)
	}
}

// controlIn runs an IN control transfer that must fill buf.
func controlIn(dev usbDevice, reqType, request uint8, value, index uint16, buf []byte) error {
	n, err := dev.control(reqType, request, value, index, buf, controlTimeout)
	if err != nil {
		return fmt.Errorf("control request %#02x: %w", request, err)
	}
	if n != len(buf) {
		return fmt.Errorf("control request %#02x: short reply of %d bytes", request, n)
	}
	return nil
}

// controlOut runs an OUT control transfer.
func controlOut(dev usbDevice, reqType, request uint8, value, index uint16, data []byte) error {
	if _, err := dev.control(reqType, request, value, index, data, controlTimeout); err != nil {
		return fmt.Errorf("control request %#02x: %w", request, err)
	}
	return nil
}
