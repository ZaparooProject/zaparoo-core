//go:build linux && !android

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

package hoststatus

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/power"
	"github.com/godbus/dbus/v5"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBus answers system bus calls from a table keyed by service and the
// final argument-qualified method.
type fakeBus struct {
	replies map[string][]any
	calls   []string
}

func (b *fakeBus) call(
	_ context.Context,
	service string,
	_ dbus.ObjectPath,
	method string,
	args ...any,
) ([]any, error) {
	parts := []string{service, method}
	for _, arg := range args {
		if text, ok := arg.(string); ok {
			parts = append(parts, text)
		}
	}
	key := strings.Join(parts, " ")
	b.calls = append(b.calls, key)
	reply, ok := b.replies[key]
	if !ok {
		return nil, errNoService
	}
	return reply, nil
}

func variant(value any) []any { return []any{dbus.MakeVariant(value)} }

func writeFiles(t *testing.T, fs afero.Fs, files map[string]string) {
	t.Helper()
	for path, content := range files {
		require.NoError(t, fs.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, afero.WriteFile(fs, path, []byte(content), 0o644))
	}
}

func sys(parts ...string) string {
	return filepath.Join(append([]string{string(filepath.Separator), "sys"}, parts...)...)
}

func newNetworkReader(fs afero.Fs, bus busCaller, raw []RawInterface) *LinuxNetwork {
	return &LinuxNetwork{
		Fs:         fs,
		Interfaces: func() ([]RawInterface, error) { return raw, nil },
		bus:        bus,
		ProcRoute:  filepath.Join(string(filepath.Separator), "proc", "net", "route"),
		SysNet:     sys("class", "net"),
	}
}

func TestLinuxNetwork_Read(t *testing.T) {
	t.Parallel()

	raw := []RawInterface{
		{Name: "lo", Loopback: true, Up: true, Addresses: []net.IP{net.ParseIP("127.0.0.1")}},
		{Name: "wlan0", Up: true, Addresses: []net.IP{net.ParseIP("192.168.1.20"), net.ParseIP("fe80::1")}},
		{Name: "eth0", Up: false},
		{Name: "docker0", Up: true, Addresses: []net.IP{net.ParseIP("172.17.0.1")}},
	}
	fs := afero.NewMemMapFs()
	writeFiles(t, fs, map[string]string{
		filepath.Join(string(filepath.Separator), "proc", "net", "route"): routeHeader +
			"wlan0\t00000000\t0101A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n",
		sys("class", "net", "wlan0", "operstate"):     "up\n",
		sys("class", "net", "wlan0", "wireless", "x"): "",
		sys("class", "net", "wlan0", "type"):          "1\n",
		sys("class", "net", "eth0", "operstate"):      "down\n",
		sys("class", "net", "eth0", "type"):           "1\n",
		sys("class", "net", "eth0", "device", "x"):    "",
		sys("class", "net", "docker0", "operstate"):   "up\n",
		sys("class", "net", "docker0", "type"):        "1\n",
	})

	network, err := newNetworkReader(fs, nil, raw).Read()
	require.NoError(t, err)
	assert.Equal(t, Network{
		Type:      LinkWifi,
		Interface: "wlan0",
		Interfaces: []Interface{
			{Name: "eth0", Type: LinkWired, Up: false, Addresses: []string{}},
			{Name: "wlan0", Type: LinkWifi, Up: true, Addresses: []string{"192.168.1.20"}},
		},
	}, network)
}

func TestLinuxNetwork_NoDefaultRouteIsOffline(t *testing.T) {
	t.Parallel()

	raw := []RawInterface{{Name: "eth0", Up: false}}
	fs := afero.NewMemMapFs()
	writeFiles(t, fs, map[string]string{
		filepath.Join(string(filepath.Separator), "proc", "net", "route"): routeHeader,
		sys("class", "net", "eth0", "type"):                               "1\n",
		sys("class", "net", "eth0", "device", "x"):                        "",
	})

	network, err := newNetworkReader(fs, nil, raw).Read()
	require.NoError(t, err)
	assert.Equal(t, LinkNone, network.Type)
	assert.Equal(t, InternetNone, network.Internet)
	assert.True(t, network.InternetAuthoritative)
}

func TestLinuxNetwork_DefaultRouteOnDownLinkIsOffline(t *testing.T) {
	t.Parallel()

	raw := []RawInterface{{Name: "eth0", Up: true}}
	fs := afero.NewMemMapFs()
	writeFiles(t, fs, map[string]string{
		filepath.Join(string(filepath.Separator), "proc", "net", "route"): routeHeader +
			"eth0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n",
		sys("class", "net", "eth0", "operstate"):   "down\n",
		sys("class", "net", "eth0", "type"):        "1\n",
		sys("class", "net", "eth0", "device", "x"): "",
	})

	network, err := newNetworkReader(fs, nil, raw).Read()
	require.NoError(t, err)
	assert.Equal(t, LinkNone, network.Type)
}

func TestLinuxNetwork_NetworkManager(t *testing.T) {
	t.Parallel()

	raw := []RawInterface{{Name: "eth0", Up: true}}
	prefix := nmService + " " + dbusPropertiesGet + " " + nmService + " "

	tests := []struct {
		replies       map[string][]any
		name          string
		want          InternetState
		authoritative bool
	}{
		{
			name: "full when it is checking",
			replies: map[string][]any{
				prefix + "ConnectivityCheckAvailable": variant(true),
				prefix + "ConnectivityCheckEnabled":   variant(true),
				prefix + "Connectivity":               variant(uint32(nmConnectivityFull)),
			},
			want: InternetFull, authoritative: true,
		},
		{
			name: "portal when it is checking",
			replies: map[string][]any{
				prefix + "ConnectivityCheckAvailable": variant(true),
				prefix + "ConnectivityCheckEnabled":   variant(true),
				prefix + "Connectivity":               variant(uint32(nmConnectivityPortal)),
			},
			want: InternetPortal, authoritative: true,
		},
		{
			name: "limited is no internet",
			replies: map[string][]any{
				prefix + "ConnectivityCheckAvailable": variant(true),
				prefix + "ConnectivityCheckEnabled":   variant(true),
				prefix + "Connectivity":               variant(uint32(nmConnectivityLimited)),
			},
			want: InternetNone, authoritative: true,
		},
		{
			name: "its guess is ignored when the check is disabled",
			replies: map[string][]any{
				prefix + "ConnectivityCheckAvailable": variant(true),
				prefix + "ConnectivityCheckEnabled":   variant(false),
				prefix + "Connectivity":               variant(uint32(nmConnectivityFull)),
			},
		},
		{
			name: "its guess is ignored when no check is configured",
			replies: map[string][]any{
				prefix + "ConnectivityCheckAvailable": variant(false),
				prefix + "Connectivity":               variant(uint32(nmConnectivityFull)),
			},
		},
		{
			name: "an unknown state is left to the probe",
			replies: map[string][]any{
				prefix + "ConnectivityCheckAvailable": variant(true),
				prefix + "ConnectivityCheckEnabled":   variant(true),
				prefix + "Connectivity":               variant(uint32(0)),
			},
		},
		{name: "not running", replies: map[string][]any{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fs := afero.NewMemMapFs()
			writeFiles(t, fs, map[string]string{
				filepath.Join(string(filepath.Separator), "proc", "net", "route"): routeHeader +
					"eth0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n",
				sys("class", "net", "eth0", "operstate"):   "up\n",
				sys("class", "net", "eth0", "type"):        "1\n",
				sys("class", "net", "eth0", "device", "x"): "",
			})
			network, err := newNetworkReader(fs, &fakeBus{replies: tt.replies}, raw).Read()
			require.NoError(t, err)
			assert.Equal(t, LinkWired, network.Type)
			assert.Equal(t, tt.want, network.Internet)
			assert.Equal(t, tt.authoritative, network.InternetAuthoritative)
		})
	}
}

func TestLinuxBluetooth_Read(t *testing.T) {
	t.Parallel()

	root := sys("class", "bluetooth")
	powered := bluezService + " " + dbusPropertiesGet + " " + bluezAdapter + " Powered"

	t.Run("no bluetooth class", func(t *testing.T) {
		t.Parallel()
		got, err := (&LinuxBluetooth{Fs: afero.NewMemMapFs(), SysRoot: root}).Read()
		require.NoError(t, err)
		assert.Equal(t, Bluetooth{}, got)
	})

	t.Run("connections are not adapters", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		writeFiles(t, fs, map[string]string{filepath.Join(root, "hci0:256", "x"): ""})
		got, err := (&LinuxBluetooth{Fs: fs, SysRoot: root}).Read()
		require.NoError(t, err)
		assert.False(t, got.Present)
	})

	t.Run("bluetoothd says powered", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		writeFiles(t, fs, map[string]string{filepath.Join(root, "hci0", "x"): ""})
		bus := &fakeBus{replies: map[string][]any{powered: variant(true)}}
		got, err := (&LinuxBluetooth{Fs: fs, bus: bus, SysRoot: root}).Read()
		require.NoError(t, err)
		assert.Equal(t, Bluetooth{Present: true, Powered: boolPtr(true)}, got)
	})

	t.Run("bluetoothd says off", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		writeFiles(t, fs, map[string]string{filepath.Join(root, "hci0", "x"): ""})
		bus := &fakeBus{replies: map[string][]any{powered: variant(false)}}
		got, err := (&LinuxBluetooth{Fs: fs, bus: bus, SysRoot: root}).Read()
		require.NoError(t, err)
		assert.Equal(t, Bluetooth{Present: true, Powered: boolPtr(false)}, got)
	})

	t.Run("a blocked radio without bluetoothd is off", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		writeFiles(t, fs, map[string]string{filepath.Join(root, "hci0", "rfkill3", "state"): "0\n"})
		got, err := (&LinuxBluetooth{Fs: fs, bus: &fakeBus{}, SysRoot: root}).Read()
		require.NoError(t, err)
		assert.Equal(t, Bluetooth{Present: true, Powered: boolPtr(false)}, got)
	})

	t.Run("an unblocked radio without bluetoothd is unknown", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		writeFiles(t, fs, map[string]string{filepath.Join(root, "hci0", "rfkill3", "state"): "1\n"})
		got, err := (&LinuxBluetooth{Fs: fs, SysRoot: root}).Read()
		require.NoError(t, err)
		assert.Equal(t, Bluetooth{Present: true}, got)
	})
}

func TestLinuxDisplay_Read(t *testing.T) {
	t.Parallel()

	root := sys("class", "drm")

	t.Run("no drm class is unsupported", func(t *testing.T) {
		t.Parallel()
		_, err := (&LinuxDisplay{Fs: afero.NewMemMapFs(), DRMRoot: root}).Read()
		require.ErrorIs(t, err, ErrUnsupported)
	})

	t.Run("a card with no connectors is unsupported", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		writeFiles(t, fs, map[string]string{filepath.Join(root, "card0", "dev"): "226:0\n"})
		_, err := (&LinuxDisplay{Fs: fs, DRMRoot: root}).Read()
		require.ErrorIs(t, err, ErrUnsupported)
	})

	t.Run("docked handheld", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		writeFiles(t, fs, map[string]string{
			filepath.Join(root, "card0-eDP-1", "status"):  "connected\n",
			filepath.Join(root, "card0-eDP-1", "enabled"): "disabled\n",
			filepath.Join(root, "card0-DP-1", "status"):   "connected\n",
			filepath.Join(root, "card0-DP-1", "enabled"):  "enabled\n",
			filepath.Join(root, "version"):                "drm 1.1.0\n",
		})
		got, err := (&LinuxDisplay{Fs: fs, DRMRoot: root}).Read()
		require.NoError(t, err)
		assert.Equal(t, Display{
			InternalPanel: true, ExternalConnected: true, ExternalActive: true, Docked: boolPtr(true),
		}, got)
	})
}

// An Xbox Wireless Controller over Bluetooth LE, as read on a
// MiSTer, 2026-11-07.
const xboxLEAlias = "input:b0005v045Ep0B13e0523-e0,1,3,4,15,kA7,130,131,132,133,134," +
	"135,136,137,138,139,13A,13B,13C,13D,13E,ra0,1,2,5,9,A,10,11,m4,lsf50,51,58,59,5A,60,w"

func TestLinuxControllers_Read(t *testing.T) {
	t.Parallel()

	inputRoot := sys("class", "input")
	powerRoot := sys("class", "power_supply")
	devices := sys("devices")
	padDevice := filepath.Join(devices, "pci0000:00", "usb1", "1-1", "0005:054C:0CE6.0003")

	fs := afero.NewMemMapFs()
	writeFiles(t, fs, map[string]string{
		// A Bluetooth pad with a battery.
		filepath.Join(inputRoot, "input17", "modalias"): dualSenseAlias + "\n",
		filepath.Join(inputRoot, "input17", "name"):     "DualSense Wireless Controller\n",
		filepath.Join(inputRoot, "input17", "uniq"):     "aa:bb:cc:dd:ee:ff\n",
		// The same pad's touchpad node.
		filepath.Join(inputRoot, "input18", "modalias"): touchpadAlias + "\n",
		filepath.Join(inputRoot, "input18", "name"):     "DualSense Wireless Controller Touchpad\n",
		// A wired pad with no battery, listed out of order.
		filepath.Join(inputRoot, "input5", "modalias"): xboxAlias + "\n",
		filepath.Join(inputRoot, "input5", "name"):     "Microsoft X-Box 360 pad\n",
		// An Xbox pad over Bluetooth LE, which BlueZ forwards through uhid.
		filepath.Join(inputRoot, "input23", "modalias"): xboxLEAlias + "\n",
		filepath.Join(inputRoot, "input23", "name"):     "Xbox Wireless Controller\n",
		filepath.Join(inputRoot, "input23", "uniq"):     "44:16:22:D0:7B:4D\n",
		// A keyboard.
		filepath.Join(inputRoot, "input2", "modalias"): keyboardAlias + "\n",
		filepath.Join(inputRoot, "input2", "name"):     "Keyboard\n",
		// Core's own virtual pad, and another program's.
		filepath.Join(inputRoot, "input30", "modalias"): "input:b0003v1234p5678e0000-e0,1,3,k130,131,ra0,1,mlsfw\n",
		filepath.Join(inputRoot, "input30", "name"):     "Zaparoo\n",
		filepath.Join(inputRoot, "input31", "modalias"): xboxAlias + "\n",
		filepath.Join(inputRoot, "input31", "name"):     "Microsoft X-Box 360 pad 0\n",
		// Not a device directory at all.
		filepath.Join(inputRoot, "event4", "dev"): "13:68\n",
		// The pad's battery, the machine's battery, and a mouse's.
		filepath.Join(powerRoot, "ps-controller-battery-aa:bb:cc:dd:ee:ff", "scope"):    "Device\n",
		filepath.Join(powerRoot, "ps-controller-battery-aa:bb:cc:dd:ee:ff", "capacity"): "80\n",
		filepath.Join(powerRoot, "ps-controller-battery-aa:bb:cc:dd:ee:ff", "status"):   "Charging\n",
		filepath.Join(powerRoot, "BAT0", "capacity"):                                    "50\n",
		filepath.Join(powerRoot, "hidpp_battery_0", "scope"):                            "Device\n",
		filepath.Join(powerRoot, "hidpp_battery_0", "capacity"):                         "10\n",
	})

	realPaths := map[string]string{
		filepath.Join(inputRoot, "input17"): filepath.Join(padDevice, "input", "input17"),
		filepath.Join(inputRoot, "input5"):  filepath.Join(devices, "pci0000:00", "usb1", "1-2", "input", "input5"),
		filepath.Join(inputRoot, "input30"): filepath.Join(devices, "virtual", "input", "input30"),
		filepath.Join(inputRoot, "input31"): filepath.Join(devices, "virtual", "input", "input31"),
		filepath.Join(inputRoot, "input23"): filepath.Join(
			devices, "virtual", "misc", "uhid", "0005:045E:0B13.0007", "input", "input23"),
		filepath.Join(powerRoot, "ps-controller-battery-aa:bb:cc:dd:ee:ff"): filepath.Join(
			padDevice, "power_supply", "ps-controller-battery-aa:bb:cc:dd:ee:ff"),
		filepath.Join(powerRoot, "hidpp_battery_0"): filepath.Join(
			devices, "pci0000:00", "usb1", "1-3", "power_supply", "hidpp_battery_0"),
	}
	reader := &LinuxControllers{
		Fs: fs,
		Resolve: func(path string) (string, error) {
			if target, ok := realPaths[path]; ok {
				return target, nil
			}
			return "", errors.New("not a link")
		},
		InputRoot:   inputRoot,
		PowerRoot:   powerRoot,
		VirtualName: "Zaparoo",
	}

	controllers, err := reader.Read()
	require.NoError(t, err)
	percent := 80
	assert.Equal(t, []Controller{
		{
			ID: "input5", Name: "Microsoft X-Box 360 pad", VendorID: "045e", ProductID: "028e",
			Connection: ConnectionUSB,
		},
		{
			ID: "input17", Name: "DualSense Wireless Controller", VendorID: "054c", ProductID: "0ce6",
			Connection: ConnectionBluetooth, Address: "aa:bb:cc:dd:ee:ff",
			Battery: &ControllerBattery{
				Percent: &percent, Level: BatteryLevelFull, ChargeState: power.ChargeCharging,
			},
		},
		{
			ID: "input23", Name: "Xbox Wireless Controller", VendorID: "045e", ProductID: "0b13",
			Connection: ConnectionBluetooth, Address: "44:16:22:d0:7b:4d",
		},
	}, controllers)
}

// Steam Deck, 2026-10-26: device.status counted no controllers. With Steam
// running, the kernel shows the built-in controller only as its lizard-mode
// keyboard and mouse, and the gamepad is Steam's virtual one.
// The Steam Deck controller's lizard-mode keyboard and mouse interfaces.
const (
	deckKeyboardAlias = "input:b0003v28DEp1205e0111-e0,1,4,14,k77,7D,7E,7F,ram4,lsfw\n"
	deckMouseAlias    = "input:b0003v28DEp1205e0111-e0,1,2,4,k110,111,r0,1,6,8,B,C,am4,lsfw\n"
)

func TestLinuxControllers_SteamDeckBuiltInController(t *testing.T) {
	t.Parallel()

	inputRoot := sys("class", "input")
	powerRoot := sys("class", "power_supply")
	deck := filepath.Join(sys("devices"), "pci0000:00", "usb3", "3-3")
	fs := afero.NewMemMapFs()
	writeFiles(t, fs, map[string]string{
		filepath.Join(inputRoot, "input6", "modalias"):  deckKeyboardAlias,
		filepath.Join(inputRoot, "input6", "name"):      "Valve Software Steam Deck Controller\n",
		filepath.Join(inputRoot, "input11", "modalias"): deckMouseAlias,
		filepath.Join(inputRoot, "input11", "name"):     "Valve Software Steam Deck Controller\n",
		filepath.Join(inputRoot, "input31", "modalias"): xboxAlias + "\n",
		filepath.Join(inputRoot, "input31", "name"):     "Microsoft X-Box 360 pad 0\n",
	})
	realPaths := map[string]string{
		filepath.Join(inputRoot, "input6"):  filepath.Join(deck, "3-3:1.0", "input", "input6"),
		filepath.Join(inputRoot, "input11"): filepath.Join(deck, "3-3:1.1", "input", "input11"),
		filepath.Join(inputRoot, "input31"): filepath.Join(sys("devices"), "virtual", "input", "input31"),
	}
	reader := &LinuxControllers{
		Fs: fs,
		Resolve: func(path string) (string, error) {
			if target, ok := realPaths[path]; ok {
				return target, nil
			}
			return "", errors.New("not a link")
		},
		InputRoot: inputRoot,
		PowerRoot: powerRoot,
	}

	controllers, err := reader.Read()

	require.NoError(t, err)
	require.Len(t, controllers, 1, "one built-in controller, not its interfaces or Steam's virtual pad")
	assert.Equal(t, "Valve Software Steam Deck Controller", controllers[0].Name)
	assert.Equal(t, "28de", controllers[0].VendorID)
	assert.Equal(t, "1205", controllers[0].ProductID)
}

func TestLinuxControllers_BatteryMatchedByAddress(t *testing.T) {
	t.Parallel()

	inputRoot := sys("class", "input")
	powerRoot := sys("class", "power_supply")
	fs := afero.NewMemMapFs()
	writeFiles(t, fs, map[string]string{
		filepath.Join(inputRoot, "input3", "modalias"):                                  dualSenseAlias,
		filepath.Join(inputRoot, "input3", "name"):                                      "Pad",
		filepath.Join(inputRoot, "input3", "uniq"):                                      "AA:BB:CC:DD:EE:FF",
		filepath.Join(powerRoot, "ps-controller-battery-aa:bb:cc:dd:ee:ff", "scope"):    "Device",
		filepath.Join(powerRoot, "ps-controller-battery-aa:bb:cc:dd:ee:ff", "capacity"): "12",
	})
	reader := &LinuxControllers{
		Fs:        fs,
		Resolve:   func(string) (string, error) { return "", errors.New("no links here") },
		InputRoot: inputRoot,
		PowerRoot: powerRoot,
	}

	controllers, err := reader.Read()
	require.NoError(t, err)
	require.Len(t, controllers, 1)
	require.NotNil(t, controllers[0].Battery)
	assert.Equal(t, 12, *controllers[0].Battery.Percent)
	assert.Equal(t, BatteryLevelEmpty, controllers[0].Battery.Level)
	assert.Empty(t, controllers[0].Battery.ChargeState, "no status file is an unknown charge state")
}

func TestLinuxControllers_BatteryFromBlueZ(t *testing.T) {
	t.Parallel()

	inputRoot := sys("class", "input")
	powerRoot := sys("class", "power_supply")
	fs := afero.NewMemMapFs()
	writeFiles(t, fs, map[string]string{
		filepath.Join(inputRoot, "input3", "modalias"):                                  dualSenseAlias,
		filepath.Join(inputRoot, "input3", "name"):                                      "Kernel battery",
		filepath.Join(inputRoot, "input3", "uniq"):                                      "AA:BB:CC:DD:EE:FF",
		filepath.Join(powerRoot, "ps-controller-battery-aa:bb:cc:dd:ee:ff", "scope"):    "Device",
		filepath.Join(powerRoot, "ps-controller-battery-aa:bb:cc:dd:ee:ff", "capacity"): "12",
		filepath.Join(inputRoot, "input4", "modalias"):                                  dualSenseAlias,
		filepath.Join(inputRoot, "input4", "name"):                                      "BlueZ battery",
		filepath.Join(inputRoot, "input4", "uniq"):                                      "44:16:22:D0:7B:4D",
		filepath.Join(inputRoot, "input5", "modalias"):                                  dualSenseAlias,
		filepath.Join(inputRoot, "input5", "name"):                                      "No battery",
		filepath.Join(inputRoot, "input5", "uniq"):                                      "11:22:33:44:55:66",
	})
	reads := 0
	reader := &LinuxControllers{
		Fs:        fs,
		Resolve:   func(string) (string, error) { return "", errors.New("no links here") },
		InputRoot: inputRoot,
		PowerRoot: powerRoot,
		Batteries: func() map[string]int {
			reads++
			return map[string]int{"aa:bb:cc:dd:ee:ff": 90, "44:16:22:d0:7b:4d": 83}
		},
	}

	controllers, err := reader.Read()
	require.NoError(t, err)
	require.Len(t, controllers, 3)
	require.NotNil(t, controllers[0].Battery)
	assert.Equal(t, 12, *controllers[0].Battery.Percent, "the kernel's reading wins")
	require.NotNil(t, controllers[1].Battery)
	assert.Equal(t, 83, *controllers[1].Battery.Percent)
	assert.Equal(t, BatteryLevelFull, controllers[1].Battery.Level)
	assert.Empty(t, controllers[1].Battery.ChargeState, "BlueZ has no charge state")
	assert.Nil(t, controllers[2].Battery)
	assert.Equal(t, 1, reads, "BlueZ is read once per pass")
}

func TestLinuxControllers_BatteryChargeState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		status string
		want   power.ChargeState
	}{
		{status: "Charging\n", want: power.ChargeCharging},
		{status: "Discharging\n", want: power.ChargeDischarging},
		{status: "Full\n", want: power.ChargeFull},
		{status: "Not charging\n", want: power.ChargeNotCharging},
		{status: "Unknown\n", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			t.Parallel()
			inputRoot := sys("class", "input")
			powerRoot := sys("class", "power_supply")
			supply := filepath.Join(powerRoot, "ps-controller-battery-aa:bb:cc:dd:ee:ff")
			fs := afero.NewMemMapFs()
			writeFiles(t, fs, map[string]string{
				filepath.Join(inputRoot, "input3", "modalias"): dualSenseAlias,
				filepath.Join(inputRoot, "input3", "uniq"):     "aa:bb:cc:dd:ee:ff",
				filepath.Join(supply, "scope"):                 "Device",
				filepath.Join(supply, "capacity"):              "100",
				filepath.Join(supply, "status"):                tt.status,
			})
			reader := &LinuxControllers{
				Fs:        fs,
				Resolve:   func(string) (string, error) { return "", errors.New("no links here") },
				InputRoot: inputRoot,
				PowerRoot: powerRoot,
			}

			controllers, err := reader.Read()
			require.NoError(t, err)
			require.Len(t, controllers, 1)
			require.NotNil(t, controllers[0].Battery)
			assert.Equal(t, tt.want, controllers[0].Battery.ChargeState)
		})
	}
}

func TestLinuxControllers_BlueZBatteryKeepsSysfsChargeState(t *testing.T) {
	t.Parallel()

	inputRoot := sys("class", "input")
	powerRoot := sys("class", "power_supply")
	supply := filepath.Join(powerRoot, "ps-controller-battery-aa:bb:cc:dd:ee:ff")
	fs := afero.NewMemMapFs()
	writeFiles(t, fs, map[string]string{
		filepath.Join(inputRoot, "input3", "modalias"): dualSenseAlias,
		filepath.Join(inputRoot, "input3", "uniq"):     "aa:bb:cc:dd:ee:ff",
		filepath.Join(supply, "scope"):                 "Device",
		filepath.Join(supply, "capacity"):              "unknown",
		filepath.Join(supply, "status"):                "Charging\n",
	})
	reader := &LinuxControllers{
		Fs:        fs,
		Resolve:   func(string) (string, error) { return "", errors.New("no links here") },
		InputRoot: inputRoot,
		PowerRoot: powerRoot,
		Batteries: func() map[string]int { return map[string]int{"aa:bb:cc:dd:ee:ff": 40} },
	}

	controllers, err := reader.Read()
	require.NoError(t, err)
	require.Len(t, controllers, 1)
	require.NotNil(t, controllers[0].Battery)
	assert.Equal(t, 40, *controllers[0].Battery.Percent)
	assert.Equal(t, power.ChargeCharging, controllers[0].Battery.ChargeState)
}

// switchProAlias is a Switch Pro Controller over Bluetooth, as an 8BitDo pad
// in Switch mode presents itself.
const switchProAlias = "input:b0005v057Ep2009e8011-e0,1,3,15,k130,131,133,134,136,137,138,139,13A,13B,13C,13D,13E," +
	"ra0,1,3,4,10,11,mlsf50,51,58,59,5A,60,w"

// switchProControllers builds a reader over a Switch Pro Controller whose
// hid-nintendo power supply has the given files. hid-nintendo names the supply
// after the HID device, not the pad's address, so it is matched by device path.
func switchProControllers(
	t *testing.T, supplyFiles map[string]string, batteries func() map[string]int,
) *LinuxControllers {
	t.Helper()
	inputRoot := sys("class", "input")
	powerRoot := sys("class", "power_supply")
	padDevice := filepath.Join(sys("devices"), "soc", "usb1", "1-1", "1-1:1.0", "bluetooth", "hci0",
		"hci0:256", "0005:057E:2009.0003")
	supplyName := "nintendo_switch_controller_battery_0005:057E:2009.0003"
	files := map[string]string{
		filepath.Join(inputRoot, "input7", "modalias"): switchProAlias + "\n",
		filepath.Join(inputRoot, "input7", "name"):     "Nintendo Switch Pro Controller\n",
		filepath.Join(inputRoot, "input7", "uniq"):     "E4:17:D8:12:34:56\n",
		filepath.Join(powerRoot, supplyName, "scope"):  "Device\n",
	}
	for name, content := range supplyFiles {
		files[filepath.Join(powerRoot, supplyName, name)] = content
	}
	fs := afero.NewMemMapFs()
	writeFiles(t, fs, files)
	realPaths := map[string]string{
		filepath.Join(inputRoot, "input7"):   filepath.Join(padDevice, "input", "input7"),
		filepath.Join(powerRoot, supplyName): filepath.Join(padDevice, "power_supply", supplyName),
	}
	return &LinuxControllers{
		Fs: fs,
		Resolve: func(path string) (string, error) {
			if target, ok := realPaths[path]; ok {
				return target, nil
			}
			return "", errors.New("not a link")
		},
		InputRoot: inputRoot,
		PowerRoot: powerRoot,
		Batteries: batteries,
	}
}

// Issue #2031: 8BitDo pads in Switch mode on MiSTer showed no battery, because
// hid-nintendo reports only capacity_level.
func TestLinuxControllers_BatteryCapacityLevel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		level string
		want  string
	}{
		{level: "Critical", want: BatteryLevelEmpty},
		{level: "Low", want: BatteryLevelLow},
		{level: "Normal", want: BatteryLevelMedium},
		{level: "High", want: BatteryLevelFull},
		{level: "Full", want: BatteryLevelFull},
	}
	for _, tt := range tests {
		t.Run(tt.level, func(t *testing.T) {
			t.Parallel()
			reader := switchProControllers(t, map[string]string{
				"capacity_level": tt.level + "\n",
				"status":         "Charging\n",
			}, func() map[string]int {
				t.Error("BlueZ is not read when the kernel reports a level")
				return nil
			})

			controllers, err := reader.Read()
			require.NoError(t, err)
			require.Len(t, controllers, 1)
			assert.Equal(t, &ControllerBattery{
				Level: tt.want, ChargeState: power.ChargeCharging,
			}, controllers[0].Battery)
		})
	}
}

func TestLinuxControllers_UnknownCapacityLevelFallsBackToBlueZ(t *testing.T) {
	t.Parallel()

	reader := switchProControllers(t, map[string]string{
		"capacity_level": "Unknown\n",
		"status":         "Discharging\n",
	}, func() map[string]int { return map[string]int{"e4:17:d8:12:34:56": 55} })

	controllers, err := reader.Read()
	require.NoError(t, err)
	require.Len(t, controllers, 1)
	percent := 55
	assert.Equal(t, &ControllerBattery{
		Percent: &percent, Level: BatteryLevelMedium, ChargeState: power.ChargeDischarging,
	}, controllers[0].Battery)
}

func TestLinuxControllers_UnknownCapacityLevelIsNoBattery(t *testing.T) {
	t.Parallel()

	reader := switchProControllers(t, map[string]string{"capacity_level": "Unknown\n"}, nil)

	controllers, err := reader.Read()
	require.NoError(t, err)
	require.Len(t, controllers, 1)
	assert.Nil(t, controllers[0].Battery)
}

func TestLinuxControllers_CapacityBeatsCapacityLevel(t *testing.T) {
	t.Parallel()

	reader := switchProControllers(t, map[string]string{
		"capacity":       "30\n",
		"capacity_level": "Full\n",
	}, nil)

	controllers, err := reader.Read()
	require.NoError(t, err)
	require.Len(t, controllers, 1)
	require.NotNil(t, controllers[0].Battery)
	require.NotNil(t, controllers[0].Battery.Percent)
	assert.Equal(t, 30, *controllers[0].Battery.Percent)
	assert.Equal(t, BatteryLevelLow, controllers[0].Battery.Level)
}

func TestLinuxControllers_NoInputClass(t *testing.T) {
	t.Parallel()

	reader := &LinuxControllers{Fs: afero.NewMemMapFs(), InputRoot: sys("class", "input")}
	_, err := reader.Read()
	require.ErrorIs(t, err, ErrUnsupported)
}

func TestLinuxSystem_Read(t *testing.T) {
	t.Parallel()

	deviceTree := sys("firmware", "devicetree", "base", "model")
	dmi := sys("class", "dmi", "id", "product_name")
	hostname := func() (string, error) { return "handheld", nil }

	t.Run("device tree model", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		writeFiles(t, fs, map[string]string{deviceTree: "Raspberry Pi 5 Model B Rev 1.0\x00"})
		got, err := (&LinuxSystem{Fs: fs, Hostname: hostname, ModelPaths: []string{deviceTree, dmi}}).Read()
		require.NoError(t, err)
		assert.Equal(t, System{Hostname: "handheld", Model: "Raspberry Pi 5 Model B Rev 1.0"}, got)
	})

	t.Run("firmware placeholder is not a model", func(t *testing.T) {
		t.Parallel()
		fs := afero.NewMemMapFs()
		writeFiles(t, fs, map[string]string{dmi: "To Be Filled By O.E.M.\n"})
		got, err := (&LinuxSystem{Fs: fs, Hostname: hostname, ModelPaths: []string{deviceTree, dmi}}).Read()
		require.NoError(t, err)
		assert.Equal(t, System{Hostname: "handheld"}, got)
	})

	t.Run("hostname failure leaves it empty", func(t *testing.T) {
		t.Parallel()
		failing := func() (string, error) { return "", errors.New("no hostname") }
		got, err := (&LinuxSystem{Fs: afero.NewMemMapFs(), Hostname: failing}).Read()
		require.NoError(t, err)
		assert.Equal(t, System{}, got)
	})
}
