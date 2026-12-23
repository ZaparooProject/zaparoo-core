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

package config

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	zapscript "github.com/ZaparooProject/go-zapscript"
)

const (
	DefaultAPIPort = 7497
	MinAPIPort     = 1024
	MaxAPIPort     = 65535
)

func isValidAPIPort(port int) bool {
	return port >= MinAPIPort && port <= MaxAPIPort
}

//nolint:govet // Field order preserves stable, readable TOML serialization.
type Service struct {
	APIPort       *int          `toml:"api_port,omitempty"`
	Discovery     Discovery     `toml:"discovery,omitempty"`
	BLE           BLE           `toml:"ble,omitempty"`
	RemoteControl RemoteControl `toml:"remote_control,omitempty"`
	DeviceID      string        `toml:"device_id"`
	// OnlineBaseURL is the base URL of the Zaparoo Online service every
	// online feature talks to: account linking, cloud backup, play history
	// sync, Library sync and remote control. Empty means the official host.
	OnlineBaseURL string `toml:"online_base_url,omitempty"`
	APIListen     string `toml:"api_listen,omitempty"`
	OnBoot        string `toml:"on_boot,omitempty"`
	OnReady       string `toml:"on_ready,omitempty"`
	// OnClientConnect and OnClientDisconnect run when an API client's
	// session starts and ends, with the client in the hook's expression env.
	OnClientConnect    string `toml:"on_client_connect,omitempty"`
	OnClientDisconnect string `toml:"on_client_disconnect,omitempty"`
	// AllowRun is the list of allowed run patterns.
	AllowRun       []string `toml:"allow_run,omitempty,multiline"`
	allowRunRe     []*regexp.Regexp
	AllowedOrigins []string   `toml:"allowed_origins,omitempty"`
	AllowedIPs     []string   `toml:"allowed_ips,omitempty"`
	Publishers     Publishers `toml:"publishers,omitempty"`
	// Encryption enables PAKE pairing + AES-256-GCM on the WebSocket
	// transport. Nil inherits the platform default. An explicit false remains
	// serialized so platforms that default to encryption can preserve an opt-out.
	Encryption *bool `toml:"encryption,omitempty"`
	// InternetCheck lets Core probe public endpoints to learn whether the
	// device can reach the internet. Nil means on.
	InternetCheck *bool `toml:"internet_check,omitempty"`
}

type RemoteControl struct {
	Enabled *bool `toml:"enabled,omitempty"`
}

type Publishers struct {
	MQTT      []MQTTPublisher      `toml:"mqtt,omitempty"`
	PixelCade []PixelCadePublisher `toml:"pixelcade,omitempty"`
}

type MQTTPublisher struct {
	Enabled *bool    `toml:"enabled,omitempty"`
	Broker  string   `toml:"broker"`
	Topic   string   `toml:"topic"`
	Filter  []string `toml:"filter,omitempty,multiline"`
}

type PixelCadePublisher struct {
	Enabled *bool    `toml:"enabled,omitempty"`
	Host    string   `toml:"host"`
	Mode    string   `toml:"mode,omitempty"`
	Filter  []string `toml:"filter,omitempty,multiline"`
	Port    int      `toml:"port,omitempty"`
}

type Discovery struct {
	Enabled      *bool  `toml:"enabled,omitempty"`
	InstanceName string `toml:"instance_name,omitempty"`
}

// BLE configures the Bluetooth Low Energy API transport. It is on unless
// Enabled is set to false. A device without a usable Bluetooth adapter
// simply never advertises; one with an adapter is visible to everyone in
// radio range, and only paired clients get past the pairing methods.
type BLE struct {
	Enabled *bool  `toml:"enabled,omitempty"`
	Name    string `toml:"name,omitempty"`
}

func (c *Instance) APIPort() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.apiPortLocked()
}

func (c *Instance) ServiceOnBoot() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.OnBoot
}

func (c *Instance) ServiceOnReady() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.OnReady
}

func (c *Instance) ServiceOnClientConnect() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.OnClientConnect
}

func (c *Instance) ServiceOnClientDisconnect() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.OnClientDisconnect
}

// apiPortLocked returns the API port. Caller must hold mu.
// Port 0 is allowed when set programmatically (e.g. tests) to request an
// OS-assigned random port via net.Listen. It is rejected by SetAPIPort and
// isValidAPIPort so users cannot set it via config file or API.
func (c *Instance) apiPortLocked() int {
	if c.vals.Service.APIPort == nil {
		return DefaultAPIPort
	}
	port := *c.vals.Service.APIPort
	if port == 0 {
		return 0
	}
	if !isValidAPIPort(port) {
		return DefaultAPIPort
	}
	return port
}

func (c *Instance) SetAPIPort(port int) error {
	if !isValidAPIPort(port) {
		return fmt.Errorf("invalid API port %d: must be between %d and %d",
			port, MinAPIPort, MaxAPIPort)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Service.APIPort = &port
	return nil
}

func (c *Instance) AllowedOrigins() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.AllowedOrigins
}

// IsRunAllowed checks whether a ZapScript text is permitted by the allow_run
// patterns. Each command in the script is parsed and checked individually
// against the patterns — all commands must match for the text to be allowed.
// Returns false when allow_run is empty (not configured).
func (c *Instance) IsRunAllowed(s string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.vals.Service.AllowRun) == 0 {
		return false
	}
	reader := zapscript.NewParser(s)
	script, err := reader.ParseScript()
	if err != nil || len(script.Cmds) == 0 {
		return false
	}
	for _, cmd := range script.Cmds {
		if !checkAllow(c.vals.Service.AllowRun, c.vals.Service.allowRunRe, cmd.String()) {
			return false
		}
	}
	return true
}

// HasAllowRun returns true if the allow_run list is configured (non-empty).
func (c *Instance) HasAllowRun() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.vals.Service.AllowRun) > 0
}

func (c *Instance) GetMQTTPublishers() []MQTTPublisher {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.Publishers.MQTT
}

func (c *Instance) GetPixelCadePublishers() []PixelCadePublisher {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.Publishers.PixelCade
}

func (c *Instance) APIListen() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.apiListenLocked()
}

// apiListenLocked returns the full listen address. Caller must hold mu.
func (c *Instance) apiListenLocked() string {
	port := strconv.Itoa(c.apiPortLocked())

	if c.vals.Service.APIListen == "" {
		return ":" + port
	}

	if _, _, err := net.SplitHostPort(c.vals.Service.APIListen); err == nil {
		return ":" + port
	}

	return net.JoinHostPort(c.vals.Service.APIListen, port)
}

func (c *Instance) AllowedIPs() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.AllowedIPs
}

func (c *Instance) DeviceID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.DeviceID
}

func (c *Instance) DiscoveryEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.Service.Discovery.Enabled == nil {
		return true
	}
	return *c.vals.Service.Discovery.Enabled
}

// InternetCheckEnabled reports whether Core may probe public endpoints to
// learn whether the device can reach the internet.
func (c *Instance) InternetCheckEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.Service.InternetCheck == nil {
		return true
	}
	return *c.vals.Service.InternetCheck
}

func (c *Instance) SetDiscoveryEnabled(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Service.Discovery.Enabled = &enabled
}

func (c *Instance) DiscoveryInstanceName() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.Discovery.InstanceName
}

func (c *Instance) SetDiscoveryInstanceName(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Service.Discovery.InstanceName = name
}

// BLEEnabled reports whether the Bluetooth Low Energy API transport should
// advertise. It defaults to true.
func (c *Instance) BLEEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.BLE.Enabled == nil || *c.vals.Service.BLE.Enabled
}

func (c *Instance) SetBLEEnabled(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Service.BLE.Enabled = &enabled
}

// BLEName returns the configured Bluetooth local name, or an empty string
// when the transport should fall back to the discovery instance name.
func (c *Instance) BLEName() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.BLE.Name
}

func (c *Instance) SetBLEName(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Service.BLE.Name = name
}

// RemoteControlEnabled reports whether device owner explicitly consented to
// typed remote operations. Linking an account alone never grants consent.
func (c *Instance) RemoteControlEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals.Service.RemoteControl.Enabled != nil && *c.vals.Service.RemoteControl.Enabled
}

// SetRemoteControl enables or disables typed remote operations.
func (c *Instance) SetRemoteControl(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Service.RemoteControl.Enabled = &enabled
}

// OnlineBaseURL returns the base URL of the Zaparoo Online service every
// online feature uses, or the official host when none is configured.
func (c *Instance) OnlineBaseURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.vals.Service.OnlineBaseURL == "" {
		return DefaultOnlineBaseURL
	}
	return c.vals.Service.OnlineBaseURL
}

// SetOnlineBaseURL validates, normalizes, and stores the Zaparoo Online base
// URL.
func (c *Instance) SetOnlineBaseURL(rawURL string) error {
	if err := ValidateOnlineBaseURL(rawURL); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.vals.Service.OnlineBaseURL = normalizeRemoteBaseURL(rawURL)
	return nil
}

// ValidateOnlineBaseURL reports whether rawURL may serve as the Zaparoo
// Online base URL: https to any host, or http to localhost or a private IP
// literal for a locally run server.
func ValidateOnlineBaseURL(rawURL string) error {
	return validateRemoteBaseURL(rawURL, "online")
}

// ResetOnlineConsent clears every Online feature's explicit consent flag:
// remote control, cloud backup, play history sync and Library sync. Call this whenever
// the linked credential changes (a fresh claim, or unlink) since that is a
// new "who is on the other end" event, and every consent must be
// re-approved explicitly rather than silently carrying over to whoever
// holds the credential next.
func (c *Instance) ResetOnlineConsent() {
	c.SetRemoteControl(false)
	c.SetBackupRemoteEnabled(false)
	c.SetPlaytimeSync(false)
	c.SetLibrarySync(false)
}

// RedactBroker strips credentials and paths from an MQTT broker address so
// it can be logged or shown.
func RedactBroker(broker string) string {
	if broker == "" {
		return broker
	}

	if strings.Contains(broker, "://") {
		parsed, err := url.Parse(broker)
		if err == nil && parsed.Host != "" {
			if parsed.Scheme != "" {
				return parsed.Scheme + "://" + parsed.Host
			}
			return parsed.Host
		}
	}

	// Everything up to the last @ is credentials, even with no host after it.
	if at := strings.LastIndex(broker, "@"); at >= 0 {
		return broker[at+1:]
	}

	return broker
}
