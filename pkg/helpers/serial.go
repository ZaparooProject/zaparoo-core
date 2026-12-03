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

package helpers

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	"go.bug.st/serial"
	"go.bug.st/serial/enumerator"
)

type serialDevice struct {
	Vid string
	Pid string
}

var ignoreDevices = []serialDevice{
	// Sinden Lightgun
	{Vid: "16c0", Pid: "0f38"},
	{Vid: "16c0", Pid: "0f39"},
	{Vid: "16c0", Pid: "0f01"},
	{Vid: "16c0", Pid: "0f02"},
	{Vid: "16d0", Pid: "0f38"},
	{Vid: "16d0", Pid: "0f39"},
	{Vid: "16d0", Pid: "0f01"},
	{Vid: "16d0", Pid: "0f02"},
	{Vid: "16d0", Pid: "1094"},
	{Vid: "16d0", Pid: "1095"},
	{Vid: "16d0", Pid: "1096"},
	{Vid: "16d0", Pid: "1097"},
	{Vid: "16d0", Pid: "1098"},
	{Vid: "16d0", Pid: "1099"},
	{Vid: "16d0", Pid: "109a"},
	{Vid: "16d0", Pid: "109b"},
	{Vid: "16d0", Pid: "109c"},
	{Vid: "16d0", Pid: "109d"},
	// Epilogue Operator
	{Vid: "16d0", Pid: "123d"}, // GB Operator
	{Vid: "16d0", Pid: "123e"}, // SN Operator
	{Vid: "16d0", Pid: "134d"}, // 64 Operator
	// Greaseweazle floppy controller
	{Vid: "1209", Pid: "4d69"},
}

func ignoreSerialDevice(path string) bool {
	if _, err := os.Stat(path); err != nil { //nolint:gosec // G703: device path from OS
		return true
	}

	if _, err := os.Stat("/usr/bin/udevadm"); err != nil {
		log.Debug().Msgf("udevadm not found, skipping ignore list check")
		return false
	}

	// Validate device path to prevent command injection
	if !strings.HasPrefix(path, "/dev/") {
		log.Error().Str("path", path).Msg("invalid device path")
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	//nolint:gosec // Safe: path validated to start with /dev/, udevadm uses absolute path
	cmd := exec.CommandContext(ctx, "/usr/bin/udevadm", "info", "--name="+path)
	out, err := cmd.Output()
	if err != nil {
		// udevadm exits non-zero for a device it does not know and is killed
		// by the timeout on a slow system; both just skip the ignore list.
		log.Warn().Err(err).Str("path", path).Msg("udevadm failed")
		return false
	}

	vid := ""
	pid := ""
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "E: ID_VENDOR_ID=") {
			vid = strings.TrimPrefix(line, "E: ID_VENDOR_ID=")
		} else if strings.HasPrefix(line, "E: ID_MODEL_ID=") {
			pid = strings.TrimPrefix(line, "E: ID_MODEL_ID=")
		}
	}

	if vid == "" || pid == "" {
		return false
	}

	return ignoredSerialIDs(vid, pid)
}

func getLinuxList() ([]string, error) {
	path := "/dev"

	if _, err := os.Stat(path); os.IsNotExist(err) {
		return []string{}, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open /dev directory: %w", err)
	}
	defer func(f *os.File) {
		closeErr := f.Close()
		if closeErr != nil {
			log.Warn().Err(closeErr).Msg("failed to close serial device folder")
		}
	}(f)

	files, err := f.Readdir(0)
	if err != nil {
		return nil, fmt.Errorf("failed to read /dev directory: %w", err)
	}

	devices := make([]string, 0, len(files))

	for _, v := range files {
		if v.IsDir() {
			continue
		}

		if !strings.HasPrefix(v.Name(), "ttyUSB") && !strings.HasPrefix(v.Name(), "ttyACM") {
			continue
		}

		if ignoreSerialDevice(filepath.Join(path, v.Name())) {
			continue
		}

		devices = append(devices, filepath.Join(path, v.Name()))
	}

	return devices, nil
}

// ignoredSerialIDs reports whether a USB vendor and product ID pair is on the
// ignore list.
func ignoredSerialIDs(vid, pid string) bool {
	vid = strings.ToLower(vid)
	pid = strings.ToLower(pid)
	for _, v := range ignoreDevices {
		if vid == v.Vid && pid == v.Pid {
			return true
		}
	}
	return false
}

// filterDarwinPorts keeps the USB serial ports a reader can be on. macOS names
// them after the driver (usbserial, usbmodem, SLAB_USBtoUART, wchusbserial and
// others), so the USB flag decides rather than the name, which also drops the
// Bluetooth and debug console ports. The enumerator reports the /dev/cu.*
// callout node; the matching /dev/tty.* node is returned because that is the
// path Core has always used for these ports.
func filterDarwinPorts(details []*enumerator.PortDetails) []string {
	devices := make([]string, 0, len(details))
	for _, d := range details {
		if d == nil || !d.IsUSB {
			continue
		}
		if ignoredSerialIDs(d.VID, d.PID) {
			continue
		}
		name := d.Name
		if rest, ok := strings.CutPrefix(name, "/dev/cu."); ok {
			name = "/dev/tty." + rest
		}
		if !strings.HasPrefix(name, "/dev/tty.") {
			continue
		}
		devices = append(devices, name)
	}
	return devices
}

func GetSerialDeviceList() ([]string, error) {
	switch runtime.GOOS {
	case "linux":
		return getLinuxList()
	case "darwin":
		details, err := enumerator.GetDetailedPortsList()
		if err != nil {
			return nil, fmt.Errorf("failed to get serial ports list on darwin: %w", err)
		}
		return filterDarwinPorts(details), nil
	case "windows":
		devices := make([]string, 0)
		ports, err := serial.GetPortsList()
		if err != nil {
			return nil, fmt.Errorf("failed to get serial ports list on windows: %w", err)
		}

		for _, v := range ports {
			if !strings.HasPrefix(v, "COM") {
				continue
			}

			// TODO: check against ignore list

			devices = append(devices, v)
		}

		return devices, nil
	default:
		ports, err := serial.GetPortsList()
		if err != nil {
			return nil, fmt.Errorf("failed to get serial ports list: %w", err)
		}
		return ports, nil
	}
}
