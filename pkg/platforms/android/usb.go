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

package android

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/ccid"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/pn532"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbhost"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbserial"
	"github.com/rs/zerolog/log"
)

// usbClassSmartCard is the USB interface class of CCID readers, such as the
// ACR122U.
const usbClassSmartCard = 0x0B

// USBDevice is a USB device the host may open. Node is Android's name for it.
type USBDevice = usbhost.Device

// IsUSBReader reports whether a USB device could be a reader Core can use, from
// its IDs and the classes of its interfaces. The host asks the user only for
// these: a serial adapter is only known to have a reader behind it once Core
// has spoken to it.
func IsUSBReader(vendor, product uint16, interfaceClasses []byte) bool {
	return usbserial.HostSupports(vendor, product) || slices.Contains(interfaceClasses, usbClassSmartCard)
}

// SetUSBDevices replaces the USB devices Core may use. The host calls it
// whenever one it has permission for is plugged in or removed, and auto-detect
// looks again straight away.
func (p *Platform) SetUSBDevices(devices []USBDevice) error {
	if p.usb == nil {
		return errors.New("no Android host")
	}
	if err := p.usb.SetDevices(devices); err != nil {
		return fmt.Errorf("set USB devices: %w", err)
	}
	names := make([]string, 0, len(devices))
	for i := range devices {
		names = append(names, strings.TrimSpace(devices[i].Manufacturer+" "+devices[i].Product))
	}
	log.Info().Strs("devices", names).Msg("USB devices offered by the host")
	return nil
}

// ReaderHotplugToken changes whenever the host offers different USB devices.
func (p *Platform) ReaderHotplugToken() string {
	if p.usb == nil {
		return ""
	}
	return p.usb.Token()
}

// SupportedReaders lists the readers that reach their hardware over USB.
func (p *Platform) SupportedReaders(cfg *config.Instance) []readers.Reader {
	if p.usb == nil {
		return nil
	}
	var enabled []readers.Reader
	for _, reader := range []readers.Reader{pn532.NewReader(cfg), ccid.NewReader(cfg)} {
		metadata := reader.Metadata()
		driver := config.DriverInfo{
			ID:                metadata.ID,
			DefaultEnabled:    metadata.DefaultEnabled,
			DefaultAutoDetect: metadata.DefaultAutoDetect,
		}
		if cfg.IsReaderEnabled(driver, config.ReaderEnableContextCandidate) {
			enabled = append(enabled, reader)
		}
	}
	return enabled
}

// attachUSB points Core's USB drivers at the host's devices, for as long as
// the service runs.
func (p *Platform) attachUSB() {
	if p.usb == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.usbDetach == nil {
		p.usbDetach = usbhost.Attach(p.usb)
	}
}

func (p *Platform) detachUSB() {
	p.mu.Lock()
	detach := p.usbDetach
	p.usbDetach = nil
	p.mu.Unlock()
	if detach != nil {
		detach()
	}
}
