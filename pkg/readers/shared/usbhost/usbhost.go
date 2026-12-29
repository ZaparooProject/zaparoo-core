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

// Package usbhost lets a host application hand Core the USB devices it may
// use, for systems such as Android where a program cannot read sysfs or open a
// usbfs node itself. The devices appear to Core's USB drivers as an in-memory
// sysfs tree, and opening one asks the host for a descriptor. Everywhere else
// no Bus is attached and the drivers use the system's own sysfs and usbfs.
package usbhost

import (
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/spf13/afero"
)

const (
	sysfsUSBDevices = "/sys/bus/usb/devices"
	nodePrefix      = "/dev/bus/usb/"
	// hostBus is the bus number in the name of every host device. The kernel
	// numbers real buses from one.
	hostBus = "0"
	// maxPorts bounds the made-up port numbers, which drivers accept up to
	// three digits of.
	maxPorts = 999
	// maxDescriptors bounds one device's descriptors: the device descriptor
	// and one configuration, whose length is a 16-bit field.
	maxDescriptors = 18 + 65535
	maxDevices     = 64
	maxString      = 256
)

var (
	// ErrGone is returned for a device the host no longer lists.
	ErrGone = errors.New("USB device is gone")
	// ErrRefused is returned when the host could not open a device it lists.
	ErrRefused = errors.New("host refused the USB device")
	errInvalid = errors.New("invalid host USB device")
)

// Device is a USB device the host may open.
type Device struct {
	// Node is the usbfs node, such as "/dev/bus/usb/001/004". The kernel gives
	// a device a new one each time it is plugged in.
	Node         string
	Manufacturer string
	Product      string
	Serial       string
	// Descriptors is the raw device descriptor followed by its configuration.
	Descriptors []byte
}

// Opener opens a listed device by node and gives the caller the descriptor,
// with no interface claimed.
type Opener func(node string) (*os.File, error)

// Bus is the set of devices a host offers.
type Bus struct {
	fs      afero.Fs
	open    Opener
	names   map[string]string
	plugs   map[string]uint64
	version uint64
	mu      syncutil.RWMutex
}

// New returns a Bus with no devices.
func New(open Opener) *Bus {
	return &Bus{fs: emptyTree(), open: open, names: map[string]string{}, plugs: map[string]uint64{}}
}

var current atomic.Pointer[Bus]

// Attach makes bus the one Core's USB drivers use, in place of the system's
// own USB devices. The returned function detaches it, unless another Bus has
// been attached since.
func Attach(bus *Bus) (detach func()) {
	current.Store(bus)
	return func() { current.CompareAndSwap(bus, nil) }
}

// Current returns the attached Bus, or nil when the system's own USB devices
// are used.
func Current() *Bus {
	return current.Load()
}

func emptyTree() afero.Fs {
	fs := afero.NewMemMapFs()
	_ = fs.MkdirAll(sysfsUSBDevices, 0o755)
	return fs
}

// parseNode returns the bus and device numbers of a usbfs node.
func parseNode(node string) (bus, dev int, err error) {
	rest, ok := strings.CutPrefix(node, nodePrefix)
	busText, devText, found := strings.Cut(rest, "/")
	if !ok || !found {
		return 0, 0, fmt.Errorf("%w: node %q", errInvalid, node)
	}
	bus, busErr := strconv.Atoi(busText)
	dev, devErr := strconv.Atoi(devText)
	if busErr != nil || devErr != nil || bus < 1 || dev < 1 || bus > 999 || dev > 999 ||
		node != fmt.Sprintf(nodePrefix+"%03d/%03d", bus, dev) {
		return 0, 0, fmt.Errorf("%w: node %q", errInvalid, node)
	}
	return bus, dev, nil
}

// portName makes up the port a device is plugged into, which a host cannot
// tell. It comes from what the device is, so a reader keeps its identity when
// it is plugged in again, whichever port it goes into. taken holds the names
// already used, for two of the same device.
func portName(device *Device, taken map[string]struct{}) string {
	hash := fnv.New32a()
	_, _ = hash.Write(device.Descriptors[8:12])
	_, _ = hash.Write([]byte(device.Serial))
	port := int(hash.Sum32() % maxPorts)
	for {
		name := hostBus + "-" + strconv.Itoa(port+1)
		if _, used := taken[name]; !used {
			return name
		}
		port = (port + 1) % maxPorts
	}
}

// SetDevices replaces the devices the host offers.
func (b *Bus) SetDevices(devices []Device) error {
	if len(devices) > maxDevices {
		return fmt.Errorf("%w: %d devices", errInvalid, len(devices))
	}
	sorted := slices.Clone(devices)
	slices.SortFunc(sorted, func(x, y Device) int { return strings.Compare(x.Node, y.Node) })

	b.mu.Lock()
	defer b.mu.Unlock()

	fs := emptyTree()
	names := make(map[string]string, len(sorted))
	taken := make(map[string]struct{}, len(sorted))
	// A device that is still plugged in keeps its name when a second one of
	// the same kind arrives.
	for i := range sorted {
		if name, ok := b.names[sorted[i].Node]; ok {
			names[sorted[i].Node] = name
			taken[name] = struct{}{}
		}
	}
	for i := range sorted {
		device := &sorted[i]
		bus, dev, err := parseNode(device.Node)
		if err != nil {
			return err
		}
		if len(device.Descriptors) < 18 || len(device.Descriptors) > maxDescriptors {
			return fmt.Errorf("%w: %d bytes of descriptors", errInvalid, len(device.Descriptors))
		}
		name, ok := names[device.Node]
		if !ok {
			name = portName(device, taken)
			names[device.Node] = name
			taken[name] = struct{}{}
		}
		if err := writeDevice(fs, name, device, bus, dev); err != nil {
			return err
		}
	}

	b.version++
	for node := range b.plugs {
		if _, ok := names[node]; !ok {
			delete(b.plugs, node)
		}
	}
	for node := range names {
		if _, ok := b.plugs[node]; !ok {
			b.plugs[node] = b.version
		}
	}
	b.fs = fs
	b.names = names
	return nil
}

func writeDevice(fs afero.Fs, name string, device *Device, bus, dev int) error {
	for file, data := range map[string][]byte{
		"descriptors":         device.Descriptors,
		"busnum":              []byte(strconv.Itoa(bus)),
		"devnum":              []byte(strconv.Itoa(dev)),
		"bConfigurationValue": []byte("1"),
		"manufacturer":        []byte(bounded(device.Manufacturer)),
		"product":             []byte(bounded(device.Product)),
		"serial":              []byte(bounded(device.Serial)),
	} {
		if err := afero.WriteFile(fs, path.Join(sysfsUSBDevices, name, file), data, 0o600); err != nil {
			return fmt.Errorf("record host USB device: %w", err)
		}
	}
	return nil
}

func bounded(text string) string {
	if len(text) > maxString {
		text = text[:maxString]
	}
	return strings.ToValidUTF8(text, "")
}

// FS returns the devices as a sysfs tree. A tree does not change once
// returned; a later call returns the devices offered by then.
func (b *Bus) FS() afero.Fs {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.fs
}

// Open opens the device at node. The caller owns the file.
func (b *Bus) Open(node string) (*os.File, error) {
	b.mu.RLock()
	_, listed := b.names[node]
	b.mu.RUnlock()
	if !listed {
		return nil, fmt.Errorf("%w: %s", ErrGone, node)
	}
	// Not under the lock: the host may report a change before it answers.
	file, err := b.open(node)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrRefused, node, err)
	}
	return file, nil
}

// PlugID identifies the device at node for as long as it stays plugged in.
func (b *Bus) PlugID(node string) (string, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	plug, ok := b.plugs[node]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrGone, node)
	}
	return node + "#" + strconv.FormatUint(plug, 10), nil
}

// Token changes whenever the host offers a different set of devices.
func (b *Bus) Token() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return strconv.FormatUint(b.version, 10)
}
