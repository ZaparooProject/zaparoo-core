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

package pn532

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZaparooProject/go-pn532"
	"github.com/ZaparooProject/go-pn532/detection"
	_ "github.com/ZaparooProject/go-pn532/detection/i2c"
	_ "github.com/ZaparooProject/go-pn532/detection/uart"
	"github.com/ZaparooProject/go-pn532/polling"
	"github.com/ZaparooProject/go-pn532/tagops"
	"github.com/ZaparooProject/go-pn532/transport/i2c"
	"github.com/ZaparooProject/go-pn532/transport/spi"
	"github.com/ZaparooProject/go-pn532/transport/uart"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/nfctag"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/serialport"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbhost"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers/shared/usbserial"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.bug.st/serial"
)

const (
	quickDetectionTimeout = 15 * time.Second
	ndefReadTimeout       = 5 * time.Second
	writeTimeout          = config.ReaderWriteWait
	deviceTimeout         = 5 * time.Second
	writeRetryCount       = 3
)

// failedProbeEntry records a failed probe with the identity of the device
// file at the time. When the device file is recreated (unplug/replug or
// swap) the identity changes, letting us detect that the physical device
// changed even if the path (e.g. /dev/ttyUSB0) is reused.
type failedProbeEntry struct {
	retryAt time.Time
	nodeID  string
}

// failedProbeRetry is how long a port whose probe failed is skipped before it
// is probed again. A PN532 can miss a probe, for example while it is still
// busy with a command from before Core started, and is found on a later one.
const failedProbeRetry = 30 * time.Second

// maxFailedProbes is how many unanswered probes one device node gets before
// detection stops probing it, until it is unplugged and plugged back in (a
// new device node) or Core restarts. Every probe opens the port, which
// raises DTR and resets an Arduino-style board, and writes PN532 frames at
// whatever is there, so a USB serial device that is not a reader must not be
// probed on a timer for as long as it stays plugged in. The second probe,
// failedProbeRetry after the first, is kept for a PN532 that missed the
// first because it was still busy with a command from before Core started.
const maxFailedProbes = 2

// probeState is the PN532 detection and session bookkeeping that has to
// outlive a Reader. SupportedReaders builds a fresh Reader for every
// auto-detect tick and the reconnect loop builds one for every open, so
// NewReader gives every Reader the process-wide sharedProbeState; tests give
// each Reader its own.
type probeState struct {
	// failed holds ports whose probe failed. Entries last until
	// failedProbeRetry passes or the device file changes (identity differs)
	// or disappears, indicating a physical device change at that path.
	failed map[string]failedProbeEntry
	// counts counts unanswered probes per path for as long as the device
	// node stays the same one, outliving the retry windows in failed.
	counts map[string]failedProbeCount
	// unprobed holds guarded ports detection passed over, by path.
	unprobed map[string]unprobedEntry
	// sessionFailures holds device paths whose polling session has failed.
	// A reader that answers Init but then stops responding fails its
	// session the same way on every reconnect tick, so only the first
	// failure at a path is reported as an error. Entries are cleared once a
	// tag is read at that path again.
	sessionFailures map[string]struct{}
	// lastSummary is the last detection summary logged.
	lastSummary string
	mu          syncutil.RWMutex
	sessionMu   syncutil.Mutex
	summaryMu   syncutil.Mutex
}

func newProbeState() *probeState {
	return &probeState{
		failed:          make(map[string]failedProbeEntry),
		counts:          make(map[string]failedProbeCount),
		unprobed:        make(map[string]unprobedEntry),
		sessionFailures: make(map[string]struct{}),
	}
}

// sharedProbeState is the probeState every Reader from NewReader uses.
var sharedProbeState = newProbeState()

// unprobedRetry is how long a port detection passed over is kept out of
// detection before it is guarded and offered again. It matches how long
// go-pn532 serves a found reader from its cache without probing anything.
const unprobedRetry = 30 * time.Second

// unprobedEntry is a port detection passed over, with the device file's
// identity at the time and when to offer it again.
type unprobedEntry struct {
	retryAt time.Time
	nodeID  string
}

// probeNodeID, listProbePorts and guardProbes are indirected for tests.
var (
	probeNodeID      = serialport.NodeID
	probeClock       = clockwork.NewRealClock()
	listProbePorts   = serialport.USBPorts
	listDisplayPorts = displayPorts
	// listNonUSBPorts is never probed: on macOS it holds Bluetooth serial
	// ports, and opening one makes macOS connect to the paired device.
	listNonUSBPorts = serialport.NonUSBPorts
	guardProbes     = serialport.GuardProbes
)

// displayPorts returns the ports a Zaparoo display uses for its own protocol.
// The display can have a PN532 wired to it, on a second port of the same USB
// device, so its vendor ID cannot rule it out. Probing the display's own port
// would leave PN532 frames in front of the next command it is sent.
func displayPorts() []string {
	ports, err := helpers.GetUSBCDCDeviceList()
	if err != nil {
		log.Debug().Err(err).Msg("PN532: cannot list ports to look for a display")
		return nil
	}
	return slices.DeleteFunc(ports, func(path string) bool {
		return helpers.SerialDeviceInterface(path) != helpers.DisplayPortInterface
	})
}

// failedProbeCount is how many probes a device node has left unanswered.
type failedProbeCount struct {
	nodeID   string
	attempts int
}

// exhaustedProbes drops counts whose device node changed or went away and
// returns the paths that have used up maxFailedProbes.
// Must be called with s.mu held for writing.
func (s *probeState) exhaustedProbes() []string {
	var exhausted []string
	for path, count := range s.counts {
		nodeID, err := probeIdentity(path)
		if err != nil || nodeID != count.nodeID {
			delete(s.counts, path)
			continue
		}
		if count.attempts >= maxFailedProbes {
			exhausted = append(exhausted, path)
		}
	}
	return exhausted
}

// failedProbeWait is how long to wait before probing a port again after its
// attempts-th unanswered probe.
func failedProbeWait(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	return failedProbeRetry << min(attempts-1, maxFailedProbes)
}

// refreshFailedProbes removes entries that are due a retry or where the
// device file has changed (identity differs) or disappeared. This detects
// device swaps even when the same /dev/ttyUSB* path is reused by a different
// physical device.
// Must be called with s.mu held for writing.
func (s *probeState) refreshFailedProbes() {
	now := probeClock.Now()
	for path, entry := range s.failed {
		nodeID, err := probeIdentity(path)
		if err != nil || nodeID != entry.nodeID || !now.Before(entry.retryAt) {
			delete(s.failed, path)
		}
	}
}

// recordFailedProbes marks ports whose probe got no PN532 answer, so later
// ticks skip them for failedProbeRetry or until the device file changes. A
// port detection reported anyway or one already connected is left alone. The
// device file's identity is stored so a device swap at the same path (the
// file is recreated on replug) is noticed.
func (s *probeState) recordFailedProbes(
	probes []detection.ProbeResult,
	devices []detection.DeviceInfo,
	connected map[string]bool,
) {
	detected := make(map[string]bool, len(devices))
	for _, device := range devices {
		detected[device.Path] = true
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, probe := range probes {
		if probe.Found || detected[probe.Path] || connected[probe.Path] {
			continue
		}
		if _, alreadyFailed := s.failed[probe.Path]; alreadyFailed {
			continue
		}
		nodeID, err := probeIdentity(probe.Path)
		if err != nil {
			continue
		}
		count := s.counts[probe.Path]
		if count.nodeID != nodeID {
			count = failedProbeCount{nodeID: nodeID}
		}
		count.attempts++
		s.counts[probe.Path] = count
		s.failed[probe.Path] = failedProbeEntry{
			nodeID:  nodeID,
			retryAt: probeClock.Now().Add(failedProbeWait(count.attempts)),
		}
		if count.attempts >= maxFailedProbes {
			log.Info().Str("path", probe.Path).Int("attempts", count.attempts).
				Msg("PN532: port never answered, no longer probing it until it is plugged in again")
			continue
		}
		log.Debug().Str("path", probe.Path).Int("attempts", count.attempts).
			Msg("PN532: marking port as failed probe")
	}
}

// probeIdentity identifies the device at path until it is unplugged. A
// usbserial port has no device file of its own, so its usbfs node stands in,
// identified by PlugID: its change time can move while a probe talks to the
// adapter, which would make every probe look like a new plug.
func probeIdentity(path string) (string, error) {
	if usbserial.IsPath(path) {
		return probeUSBNodeID(usbserial.DeviceNode(path))
	}
	return probeNodeID(path)
}

// probeUSBNodeID is serialport.PlugID, indirected for tests.
var probeUSBNodeID = serialport.PlugID

// clearFailedProbe removes the failed probe entry for a single path.
// Called when a reader disconnects so its port is re-probed on next cycle.
func (s *probeState) clearFailedProbe(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.failed, path)
	delete(s.counts, path)
}

// recordSessionFailure marks path as having a failed session and reports
// whether this is the first failure since the path last worked.
func (s *probeState) recordSessionFailure(path string) bool {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if _, failed := s.sessionFailures[path]; failed {
		return false
	}
	s.sessionFailures[path] = struct{}{}
	return true
}

// clearSessionFailure forgets an earlier session failure at path, so the next
// failure there is reported as an error again.
func (s *probeState) clearSessionFailure(path string) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	delete(s.sessionFailures, path)
}

// PN532Device abstracts the pn532.Device for testing.
type PN532Device interface {
	Init(ctx context.Context) error
	SetTimeout(timeout time.Duration) error
	SetReceiverGain(ctx context.Context, gain int) error
	Close() error
}

// PollingSession abstracts the polling.Session for testing.
type PollingSession interface {
	Start(ctx context.Context) error
	Close() error
	SetOnCardDetected(callback func(context.Context, *pn532.DetectedTag) error)
	SetOnCardRemoved(callback func())
	SetOnCardChanged(callback func(context.Context, *pn532.DetectedTag) error)
	SetOnFeliCaUnavailable(callback func(err error))
	WriteToNextTag(
		ctx, writeCtx context.Context,
		timeout time.Duration,
		writeFunc func(context.Context, pn532.Tag) error,
	) error
	WriteToNextTagWithRetry(
		ctx, writeCtx context.Context,
		timeout time.Duration,
		maxRetries int,
		writeFunc func(context.Context, pn532.Tag) error,
	) error
}

// TransportFactory creates a transport from device info.
type TransportFactory func(deviceInfo detection.DeviceInfo) (pn532.Transport, error)

// DeviceFactory creates a PN532 device from a transport.
type DeviceFactory func(transport pn532.Transport) (PN532Device, error)

// SessionFactory creates a polling session from a device.
type SessionFactory func(device PN532Device, sessionConfig *polling.Config) PollingSession

// DefaultTransportFactory creates a real transport.
func DefaultTransportFactory(deviceInfo detection.DeviceInfo) (pn532.Transport, error) {
	switch deviceInfo.Transport {
	case "uart":
		if usbserial.IsPath(deviceInfo.Path) {
			return newUSBSerialTransport(deviceInfo.Path)
		}
		transport, err := uart.New(deviceInfo.Path)
		if err != nil {
			return nil, fmt.Errorf("failed to create UART transport: %w", err)
		}
		return transport, nil
	case "i2c":
		transport, err := i2c.New(deviceInfo.Path)
		if err != nil {
			return nil, fmt.Errorf("failed to create I2C transport: %w", err)
		}
		return transport, nil
	case "spi":
		transport, err := spi.New(deviceInfo.Path)
		if err != nil {
			return nil, fmt.Errorf("failed to create SPI transport: %w", err)
		}
		return transport, nil
	default:
		return nil, fmt.Errorf("unsupported transport type: %s", deviceInfo.Transport)
	}
}

// openUSBSerialPort opens a usbserial port, indirected so tests can drive the
// UART transport without an adapter.
var openUSBSerialPort = serialport.OpenPort

// newUSBSerialTransport builds a UART transport over a CH34x or PL2303
// adapter served by the userspace USB serial driver. Reconnects reopen the
// adapter the same way.
func newUSBSerialTransport(path string) (*uart.Transport, error) {
	reopen := func(name string, mode *serial.Mode) (serial.Port, error) {
		return openUSBSerialPort(name, mode)
	}
	port, err := reopen(path, &serial.Mode{BaudRate: 115200})
	if err != nil {
		return nil, fmt.Errorf("failed to create UART transport: %w", err)
	}
	transport, err := uart.NewFromPort(port, path, reopen)
	if err != nil {
		return nil, fmt.Errorf("failed to create UART transport: %w", err)
	}
	return transport, nil
}

// DefaultDeviceFactory creates a real pn532.Device.
func DefaultDeviceFactory(transport pn532.Transport) (PN532Device, error) {
	device, err := pn532.New(transport)
	if err != nil {
		return nil, fmt.Errorf("failed to create PN532 device: %w", err)
	}
	return device, nil
}

// realSession wraps polling.Session to implement PollingSession interface.
type realSession struct {
	session *polling.Session
}

func (s *realSession) Start(ctx context.Context) error {
	if err := s.session.Start(ctx); err != nil {
		return fmt.Errorf("failed to start polling session: %w", err)
	}
	return nil
}

func (s *realSession) Close() error {
	if err := s.session.Close(); err != nil {
		return fmt.Errorf("failed to close polling session: %w", err)
	}
	return nil
}

func (s *realSession) SetOnCardDetected(callback func(context.Context, *pn532.DetectedTag) error) {
	s.session.SetOnCardDetected(callback)
}

func (s *realSession) SetOnCardRemoved(callback func()) {
	s.session.SetOnCardRemoved(callback)
}

func (s *realSession) SetOnCardChanged(callback func(context.Context, *pn532.DetectedTag) error) {
	s.session.SetOnCardChanged(callback)
}

func (s *realSession) SetOnFeliCaUnavailable(callback func(err error)) {
	s.session.SetOnFeliCaUnavailable(callback)
}

func (s *realSession) WriteToNextTag(
	ctx, writeCtx context.Context,
	timeout time.Duration,
	writeFunc func(context.Context, pn532.Tag) error,
) error {
	if err := s.session.WriteToNextTag(ctx, writeCtx, timeout, writeFunc); err != nil {
		return fmt.Errorf("failed to write to tag: %w", err)
	}
	return nil
}

func (s *realSession) WriteToNextTagWithRetry(
	ctx, writeCtx context.Context,
	timeout time.Duration,
	maxRetries int,
	writeFunc func(context.Context, pn532.Tag) error,
) error {
	if err := s.session.WriteToNextTagWithRetry(ctx, writeCtx, timeout, maxRetries, writeFunc); err != nil {
		return fmt.Errorf("failed to write to tag: %w", err)
	}
	return nil
}

// DefaultSessionFactory creates a real polling.Session.
func DefaultSessionFactory(device PN532Device, sessionConfig *polling.Config) PollingSession {
	// Cast back to *pn532.Device for the real session
	if dev, ok := device.(*pn532.Device); ok {
		return &realSession{session: polling.NewSession(dev, sessionConfig)}
	}
	return nil
}

// logTraceableError logs PN532 errors with wire trace data if available.
// This helps with debugging hardware communication issues by showing TX/RX data.
// Context cancellation errors are logged at Debug level since they're expected.
// Fatal hardware errors (device disconnected, etc.) are logged at Warn level
// since they represent expected physical conditions, not software bugs.
func logTraceableError(err error, operation string) {
	var event *zerolog.Event
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		event = log.Debug().Err(err).Str("operation", operation)
	case pn532.IsFatal(err):
		event = log.Warn().Err(err).Str("operation", operation)
	default:
		event = log.Error().Err(err).Str("operation", operation)
	}
	withTrace(event, err).Msg("PN532 error")
}

// logExpectedError logs a PN532 error that comes from an expected user or
// hardware condition at Warn, keeping any wire trace data.
func logExpectedError(err error, operation string) {
	withTrace(log.Warn().Err(err).Str("operation", operation), err).Msg("PN532 error")
}

// withTrace adds the wire trace data carried by err, if any, to event.
func withTrace(event *zerolog.Event, err error) *zerolog.Event {
	if trace := pn532.GetTrace(err); trace != nil {
		event = event.
			Str("transport", trace.Transport).
			Str("port", trace.Port).
			Str("wire_trace", trace.FormatTrace())
	}
	return event
}

func createVIDPIDBlocklist() []string {
	return []string{
		"16C0:0F38", // Sinden Lightgun
		"16C0:0F39", // Sinden Lightgun
		"16C0:0F01", // Sinden Lightgun
		"16C0:0F02", // Sinden Lightgun
		"16D0:0F38", // Sinden Lightgun
		"16D0:0F39", // Sinden Lightgun
		"16D0:0F01", // Sinden Lightgun
		"16D0:0F02", // Sinden Lightgun
		"16D0:1094", // Sinden Lightgun
		"16D0:1095", // Sinden Lightgun
		"16D0:1096", // Sinden Lightgun
		"16D0:1097", // Sinden Lightgun
		"16D0:1098", // Sinden Lightgun
		"16D0:1099", // Sinden Lightgun
		"16D0:109A", // Sinden Lightgun
		"16D0:109B", // Sinden Lightgun
		"16D0:109C", // Sinden Lightgun
		"16D0:109D", // Sinden Lightgun
		"1209:4D69", // Greaseweazle floppy controller
		"16D0:123D", // Epilogue GB Operator
		"16D0:123E", // Epilogue SN Operator
		"16D0:134D", // Epilogue 64 Operator
	}
}

type Reader struct {
	probes                    *probeState
	session                   PollingSession
	writeCtx                  context.Context
	device                    PN532Device
	ctx                       context.Context
	writeCancel               context.CancelFunc
	cfg                       *config.Instance
	lastToken                 *tokens.Token
	cancel                    context.CancelFunc
	realDevice                *pn532.Device
	tagOps                    tagReader
	scans                     *scanForwarder
	readFailUID               string
	readFailError             string
	transportFactory          TransportFactory
	deviceFactory             DeviceFactory
	sessionFactory            SessionFactory
	deviceInfo                config.ReadersConnect
	name                      string
	identity                  readers.USBReaderID
	readFailures              int
	wg                        sync.WaitGroup
	mutex                     syncutil.RWMutex
	writeMutex                syncutil.Mutex
	writeOperationMutex       syncutil.Mutex
	connected                 bool
	closing                   bool
	suppressScansUntilRemoval bool
	tagRemovedDuringWrite     bool
	writingTag                bool
}

func NewReader(cfg *config.Instance) *Reader {
	return &Reader{
		probes:           sharedProbeState,
		cfg:              cfg,
		transportFactory: DefaultTransportFactory,
		deviceFactory:    DefaultDeviceFactory,
		sessionFactory:   DefaultSessionFactory,
	}
}

// probeState returns the Reader's probe state. A Reader built without
// NewReader shares the process-wide state, the same as one built with it.
func (r *Reader) probeState() *probeState {
	if r.probes == nil {
		return sharedProbeState
	}
	return r.probes
}

func (*Reader) Metadata() readers.DriverMetadata {
	return readers.DriverMetadata{
		ID:                "pn532",
		DefaultEnabled:    true,
		DefaultAutoDetect: true,
		Description:       "PN532 NFC reader (UART/I2C/SPI)",
		PathKind:          readers.PathKindSerial,
		CanAutoDetect:     true,
	}
}

func (*Reader) IDs() []string {
	return []string{
		"pn532",
		"pn532uart",
		"pn532_uart",
		"pn532i2c",
		"pn532_i2c",
		"pn532spi",
		"pn532_spi",
	}
}

// applyReceiverGain sets the receiver gain the config gives this reader. The
// reader still works at its own gain, so a failure is only logged.
func (r *Reader) applyReceiverGain(ctx context.Context, path string) {
	if r.cfg == nil {
		return
	}
	gain := r.cfg.ReaderReceiverGain(readers.DriverIDs(r), path)
	if gain == 0 {
		return
	}
	if err := r.device.SetReceiverGain(ctx, gain); err != nil {
		log.Warn().Err(err).Str("reader", r.name).Int("gain", gain).Msg("PN532 receiver gain not set")
		return
	}
	log.Info().Str("reader", r.name).Int("gain", gain).Msg("PN532 receiver gain set")
}

func (r *Reader) Open(
	device config.ReadersConnect, //nolint:gocritic // hugeParam
	iq chan<- readers.Scan,
	opts readers.OpenOpts,
) error {
	if !readers.MatchesDriverID(r.IDs(), device.Driver) {
		return errors.New("invalid reader id: " + device.Driver)
	}

	r.mutex.Lock()
	defer r.mutex.Unlock()

	// Parse device path to determine transport and path
	var transport pn532.Transport
	var err error

	// Manual device specification. The transport is the part of the driver ID
	// after the "pn532" prefix, read from the normalized form so every spelling
	// the driver accepts names the same transport: "pn532_i2c", "pn532i2c" and
	// "PN532_I2C" are all i2c. Reading the raw string would silently fall back
	// to uart for any spelling it did not expect.
	normalizedDriver := readers.NormalizeDriverID(device.Driver)
	transportType := strings.TrimPrefix(normalizedDriver, "pn532")
	if transportType == "" || transportType == normalizedDriver {
		transportType = "uart"
	}

	deviceInfo := detection.DeviceInfo{
		Transport: transportType,
		Path:      device.Path,
	}

	transport, err = r.transportFactory(deviceInfo)
	if err != nil {
		return fmt.Errorf("failed to create transport: %w", err)
	}

	r.name = device.ConnectionString()
	log.Debug().Msgf("opening PN532 device: %s", r.name)

	// When debug logging is enabled, forward go-pn532's raw tag byte dumps
	// (readNDEFHeader / TLV scan output) into Core's log for diagnosing NDEF
	// read failures. Safe to call repeatedly; installs the writer once.
	if r.cfg != nil && r.cfg.DebugLogging() {
		enablePN532DebugLogging()
	}

	// Create PN532 device
	r.device, err = r.deviceFactory(transport)
	if err != nil {
		if transport != nil {
			_ = transport.Close()
		}
		return fmt.Errorf("failed to create PN532 device: %w", err)
	}

	// Store real device if it's a *pn532.Device (for tag operations)
	if realDev, ok := r.device.(*pn532.Device); ok {
		r.realDevice = realDev
		r.tagOps = tagops.New(realDev)
	}

	// Initialize device
	initCtx, initCancel := context.WithTimeout(context.Background(), deviceTimeout)
	defer initCancel()
	err = r.device.Init(initCtx)
	if err != nil {
		if opts.Probing {
			log.Trace().Err(err).Str("operation", "device init").Msg("PN532 probe failed")
		} else {
			log.Warn().Err(err).Str("operation", "device init").Msg("PN532 device init failed")
		}
		_ = r.device.Close()
		return fmt.Errorf("failed to initialize PN532 device: %w", err)
	}

	// Set timeout to match cmd/reader behavior (prevents constant LED blinking)
	err = r.device.SetTimeout(deviceTimeout)
	if err != nil {
		if opts.Probing {
			log.Trace().Err(err).Str("operation", "set timeout").Msg("PN532 probe failed")
		} else {
			log.Warn().Err(err).Str("operation", "set timeout").Msg("PN532 device init failed")
		}
		_ = r.device.Close()
		return fmt.Errorf("failed to set device timeout: %w", err)
	}

	r.applyReceiverGain(initCtx, device.Path)

	r.deviceInfo = device
	r.ctx, r.cancel = context.WithCancel(context.Background())

	// Create session configuration
	sessionConfig := polling.DefaultConfig()
	feliCa := r.cfg != nil &&
		r.cfg.HasReaderFeature(readers.DriverIDs(r), device.Path, config.ReaderFeatureFeliCa)
	sessionConfig.FeliCa = feliCa

	// Create session with callbacks
	r.session = r.sessionFactory(r.device, sessionConfig)
	if r.session == nil {
		_ = r.device.Close()
		return errors.New("failed to create polling session: session factory returned nil")
	}

	// The callbacks run inside the go-pn532 polling cycle, which a write waits
	// for, so they hand scans to the forwarder instead of blocking on iq.
	scans := newScanForwarder(iq)
	r.scans = scans
	send := scans.send

	// Set up callbacks
	r.session.SetOnCardDetected(func(ctx context.Context, detectedTag *pn532.DetectedTag) error {
		return r.handleTagDetected(ctx, detectedTag, send)
	})

	r.session.SetOnCardRemoved(func() {
		r.handleTagRemoved(send)
	})

	r.session.SetOnCardChanged(func(ctx context.Context, detectedTag *pn532.DetectedTag) error {
		return r.handleTagDetected(ctx, detectedTag, send)
	})

	if feliCa {
		readerName := r.name
		log.Info().Str("reader", readerName).Msg("PN532 FeliCa polling enabled")
		r.session.SetOnFeliCaUnavailable(func(err error) {
			log.Warn().Err(err).Str("reader", readerName).
				Msg("PN532 FeliCa polling failed repeatedly, disabled until the reader reconnects")
		})
	}

	r.writeMutex.Lock()
	r.closing = false
	r.writeMutex.Unlock()

	// Start session
	r.connected = true
	r.wg.Add(1)
	devicePath := device.Path
	sessionCtx := r.ctx
	go func() {
		defer r.wg.Done()
		defer func() {
			r.mutex.Lock()
			r.connected = false
			r.mutex.Unlock()
		}()
		if err := r.session.Start(sessionCtx); err != nil {
			if !errors.Is(err, context.Canceled) {
				// The connect loop reopens the reader every tick and a reader
				// in this state fails the same way each time, so only the
				// first failure at this path is an error.
				if r.probeState().recordSessionFailure(devicePath) {
					logTraceableError(err, "session polling")
				} else {
					logExpectedError(err, "session polling")
				}

				readerID := r.ReaderID()
				log.Warn().Msg("reader session error, sending error signal")
				// The reader reads as connected until the service has the
				// error, so it is not pruned with the scan still queued.
				scans.sendWait(sessionCtx, readers.Scan{
					Source:      tokens.SourceReader,
					ReaderID:    readerID,
					Token:       nil,
					ReaderError: true,
				})
				r.mutex.Lock()
				r.lastToken = nil
				r.mutex.Unlock()
			}
		}
	}()

	log.Info().Msgf("PN532 reader opened: %s", r.name)
	return nil
}

func (r *Reader) suppressingTagScans() bool {
	r.writeMutex.Lock()
	defer r.writeMutex.Unlock()
	return r.writeCtx != nil || r.suppressScansUntilRemoval
}

func (r *Reader) handleTagDetected(ctx context.Context, detectedTag *pn532.DetectedTag, send func(readers.Scan)) error {
	log.Info().Msgf("new tag detected: %s (%s)", detectedTag.Type, detectedTag.UID)
	r.probeState().clearSessionFailure(r.Path())
	if r.suppressingTagScans() {
		log.Info().Msg("suppressing PN532 scan during or immediately after tag write")
		return nil
	}
	return r.processNewTag(ctx, detectedTag, send)
}

func (r *Reader) handleTagRemoved(send func(readers.Scan)) {
	log.Info().Msg("tag removed")
	r.writeMutex.Lock()
	writtenTagRemoved := r.suppressScansUntilRemoval
	if r.writingTag {
		r.tagRemovedDuringWrite = true
	}
	r.suppressScansUntilRemoval = false
	r.writeMutex.Unlock()
	send(readers.Scan{
		Source:            tokens.SourceReader,
		ReaderID:          r.ReaderID(),
		Token:             nil,
		WrittenTagRemoved: writtenTagRemoved,
	})

	r.mutex.Lock()
	r.lastToken = nil
	r.resetTagReadFailures()
	r.mutex.Unlock()
}

// maxTagReadAttempts is how many times in a row a tag has to fail the same way
// before it is reported with what could be read.
const maxTagReadAttempts = 3

// processNewTag reads a detected tag and sends its token.
//
// A tag that could not be read, usually one flicked across the reader or held
// at the edge of its range, gives no token: the error goes back to go-pn532,
// which reads the tag again if it is still there. A tag that fails the same
// way maxTagReadAttempts times in a row is reported with what could be read,
// so a tag go-pn532 cannot read still works by its UID. A tag that is not
// answering is never reported that way.
func (r *Reader) processNewTag(ctx context.Context, detectedTag *pn532.DetectedTag, send func(readers.Scan)) error {
	read := r.readTag(ctx, detectedTag)

	if read.err != nil && r.retryTagRead(detectedTag.UID, read.err) {
		log.Info().Err(read.err).Str("uid", detectedTag.UID).Msg("tag read failed, reading it again")
		r.mutex.Lock()
		previous := r.lastToken
		r.lastToken = nil
		r.mutex.Unlock()
		if previous != nil {
			// go-pn532 reports a change of card here, and does not report a
			// removal for a card whose read failed. The card the service
			// knows about is gone either way.
			send(readers.Scan{
				Source:   tokens.SourceReader,
				ReaderID: r.ReaderID(),
				Token:    nil,
			})
		}
		return fmt.Errorf("read tag %s: %w", detectedTag.UID, read.err)
	}

	token := &tokens.Token{
		Type:         read.tokenType,
		UID:          detectedTag.UID,
		Text:         read.text,
		Data:         hex.EncodeToString(read.data),
		ScanTime:     time.Now(),
		Source:       tokens.SourceReader,
		ReaderID:     r.ReaderID(),
		ReaderTraits: read.traits,
	}

	log.Info().Msgf("detected %s tag: %s", token.Type, token.UID)
	if token.Text != "" {
		if e := log.Debug(); e.Enabled() {
			e.Msgf("NDEF text: %s", zapscript.ForLog(token.Text))
		}
	}

	send(readers.Scan{
		Source:   tokens.SourceReader,
		ReaderID: r.ReaderID(),
		Token:    token,
	})

	r.mutex.Lock()
	r.lastToken = token
	r.resetTagReadFailures()
	r.mutex.Unlock()
	return nil
}

// retryTagRead records a failed read of the tag with uid and reports whether
// it should be read again. Only the same error from the same tag counts
// towards the limit, and once the count runs out it resets for the tag's next
// scan.
func (r *Reader) retryTagRead(uid string, err error) bool {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if isTagNotAnswering(err) {
		r.resetTagReadFailures()
		return true
	}
	if r.readFailUID != uid || r.readFailError != err.Error() {
		r.readFailUID = uid
		r.readFailError = err.Error()
		r.readFailures = 0
	}
	r.readFailures++
	if r.readFailures < maxTagReadAttempts {
		return true
	}
	r.resetTagReadFailures()
	return false
}

// resetTagReadFailures forgets the failed reads. r.mutex must be held.
func (r *Reader) resetTagReadFailures() {
	r.readFailUID = ""
	r.readFailError = ""
	r.readFailures = 0
}

// isTagNotAnswering reports whether a read failed because nothing answered in
// time, which says nothing about whether the tag can be read.
func isTagNotAnswering(err error) bool {
	return pn532.IsPN532TimeoutError(err) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, pn532.ErrTransportTimeout) ||
		errors.Is(err, pn532.ErrNoACK)
}

func (r *Reader) Close() error {
	// Always clear caches so the port can be re-probed on reconnection,
	// even if session or device close fails.
	defer detection.ClearDetectionCache()
	defer r.probeState().clearFailedProbe(r.deviceInfo.Path)

	r.mutex.Lock()

	r.connected = false
	scans := r.scans
	r.scans = nil
	if scans != nil {
		// Runs after the session goroutine has exited, so nothing sends to
		// the forwarder once it stops.
		defer scans.close()
	}

	if r.cancel != nil {
		r.cancel()
	}

	if r.session != nil {
		err := r.session.Close()
		if err != nil {
			r.mutex.Unlock()
			return fmt.Errorf("failed to close PN532 session: %w", err)
		}
	}

	r.mutex.Unlock()

	// Wait for session goroutine to complete outside of lock to avoid deadlock.
	// The goroutines may need to acquire the mutex before they can exit.
	r.wg.Wait()

	// A write runs on its own context, so cancelling the session does not stop
	// it. Cancel it and wait for it to return before the port is closed under
	// it. No other lock is held here: the write takes the lifecycle lock and
	// writeMutex while it holds writeOperationMutex.
	r.writeMutex.Lock()
	r.closing = true
	if r.writeCancel != nil {
		r.writeCancel()
	}
	r.writeMutex.Unlock()
	r.writeOperationMutex.Lock()
	r.writeOperationMutex.Unlock() //nolint:gocritic,staticcheck // only waits for an in-flight write

	r.mutex.Lock()
	defer r.mutex.Unlock()

	// Close the underlying device to release hardware resources
	if r.device != nil {
		err := r.device.Close()
		if err != nil {
			return fmt.Errorf("failed to close PN532 device: %w", err)
		}
	}

	return nil
}

// detectAll is detection.DetectAll, indirected so tests can drive Detect
// without enumerating the host's hardware.
var detectAll = detection.DetectAll

func (r *Reader) Detect(ignore []string) string {
	state := r.probeState()
	ignorePaths := make([]string, 0, len(ignore))
	for _, path := range ignore {
		if path != "" {
			ignorePaths = append(ignorePaths, path)
		}
	}

	// Build set of connected paths for quick lookup
	connectedPathSet := make(map[string]bool, len(ignorePaths))
	for _, p := range ignorePaths {
		connectedPathSet[p] = true
	}

	// Refresh failed probes: remove entries where the device file changed
	// (unplugged, replugged, or swapped with a different device).
	state.mu.Lock()
	state.refreshFailedProbes()
	for path := range state.failed {
		ignorePaths = append(ignorePaths, path)
	}
	ignorePaths = append(ignorePaths, state.exhaustedProbes()...)
	state.mu.Unlock()
	if usbhost.Current() != nil {
		return r.detectHostUSB(ignore, ignorePaths)
	}
	nonUSB, err := listNonUSBPorts()
	if err != nil {
		// Without the list, a Bluetooth port could be probed, and opening
		// one connects the paired device behind it.
		log.Debug().Err(err).Msg("PN532: skipping detection, non-USB serial ports unknown")
		return ""
	}
	ignorePaths = append(ignorePaths, nonUSB...)
	ignorePaths = append(ignorePaths, listDisplayPorts()...)

	// Ports another program has open are left alone, and the rest get their
	// settings put back once probing shows they are not a PN532.
	guarded, deferred := state.guardablePorts(listProbePorts(), ignorePaths)
	guard := guardProbes(guarded)
	ignorePaths = append(ignorePaths, guard.BusyPaths()...)
	ignorePaths = append(ignorePaths, deferred...)

	log.Trace().Msgf("PN532: ignoring paths: %v", ignorePaths)

	// go-pn532 reports each port it probes, so the failed-probe bookkeeping
	// below works from what detection actually tried instead of a second
	// enumeration of the serial ports on every tick. Detectors probe in
	// parallel and can still report after a timed-out DetectAll returns, so
	// the results are collected under a lock and copied once it has.
	var probesMu syncutil.Mutex
	var probes []detection.ProbeResult
	opts := newDetectionOptions(ignorePaths)
	opts.OnProbe = func(result detection.ProbeResult) {
		probesMu.Lock()
		probes = append(probes, result)
		probesMu.Unlock()
	}

	ctx, cancel := context.WithTimeout(context.Background(), quickDetectionTimeout)
	defer cancel()
	devices, err := detectAll(ctx, &opts)
	probesMu.Lock()
	probed := slices.Clone(probes)
	probesMu.Unlock()
	if usbDevices, usbProbes := detectUSBSerial(ctx, ignorePaths); len(usbProbes) > 0 {
		probed = append(probed, usbProbes...)
		if len(usbDevices) > 0 {
			devices = append(devices, usbDevices...)
			if isExpectedDetectionMiss(err) {
				err = nil
			}
		}
	}
	foundPaths := make([]string, 0, len(devices))
	for _, device := range devices {
		foundPaths = append(foundPaths, device.Path)
	}
	guard.Release(foundPaths...)
	state.recordUnprobedPorts(guarded, guard, probed)
	state.logDetectionSummary(probed, ignorePaths, devices, err)
	// Recorded before the error check: DetectAll reports ErrNoDevicesFound
	// whenever every probe went unanswered, which is exactly when the
	// unanswered ports need recording, or they are probed again every tick.
	state.recordFailedProbes(probed, devices, connectedPathSet)
	if err != nil {
		if isExpectedDetectionMiss(err) {
			log.Trace().Msg("no PN532 devices found during detection")
		} else {
			log.Warn().Err(err).Msg("PN532 detection returned unexpected error")
		}
		return ""
	}
	if len(devices) > 0 {
		for _, d := range devices {
			log.Trace().
				Str("transport", d.Transport).
				Str("path", d.Path).
				Str("name", d.Name).
				Msg("PN532 detection found device")
		}
	}

	if len(devices) == 0 {
		return ""
	}

	// Check each detected device to find one not already connected
	for _, device := range devices {
		deviceStr := fmt.Sprintf("pn532_%s:%s", device.Transport, device.Path)

		// Check if this device path is already in use by any connected reader
		deviceInUse := false
		if slices.Contains(ignore, device.Path) {
			log.Trace().
				Str("device_path", device.Path).
				Str("attempted_as", deviceStr).
				Msg("pn532: device already connected, skipping")
			deviceInUse = true
		}

		if !deviceInUse {
			log.Trace().Msgf("detected PN532 device: %s", deviceStr)
			return deviceStr
		}
	}

	// All detected devices are already in use
	log.Trace().Msg("pn532: all detected devices are already connected")
	return ""
}

// detectHostUSB looks for a PN532 on the USB serial adapters a host
// application offers. The host has no serial ports Core could open besides, so
// nothing else is probed.
func (r *Reader) detectHostUSB(connected, ignorePaths []string) string {
	ctx, cancel := context.WithTimeout(context.Background(), quickDetectionTimeout)
	defer cancel()
	devices, probes := detectUSBSerial(ctx, ignorePaths)
	state := r.probeState()
	state.logDetectionSummary(probes, ignorePaths, devices, nil)
	state.recordFailedProbes(probes, devices, nil)
	for _, device := range devices {
		if !slices.Contains(connected, device.Path) {
			return fmt.Sprintf("pn532_%s:%s", device.Transport, device.Path)
		}
	}
	return ""
}

// listUSBSerial and probeUSBSerial are the usbserial enumeration and PN532
// probe, indirected so tests can drive Detect without hardware.
var (
	listUSBSerial  = usbserial.List
	probeUSBSerial = probeUSBSerialPort
)

// usbSerialProbeTimeout bounds the PN532 probe of one usbserial adapter. It
// matches go-pn532's serial port probe, which leaves room for a PN532 that
// first has to drop a command left over from before Core started.
const usbSerialProbeTimeout = 1500 * time.Millisecond

// detectUSBSerial probes the CH34x and PL2303 adapters that have no kernel
// driver, which go-pn532's detection cannot see because they have no serial
// device node. Adapters on the VID:PID blocklist or in ignorePaths are left
// alone, the same as detection does for OS serial ports.
func detectUSBSerial(
	ctx context.Context,
	ignorePaths []string,
) ([]detection.DeviceInfo, []detection.ProbeResult) {
	ports, err := listUSBSerial()
	if err != nil {
		log.Debug().Err(err).Msg("PN532: listing USB serial adapters failed")
		return nil, nil
	}
	blocklist := createVIDPIDBlocklist()
	var devices []detection.DeviceInfo
	var probes []detection.ProbeResult
	for i := range ports {
		info := &ports[i]
		if slices.Contains(ignorePaths, info.Path) {
			continue
		}
		if detection.IsBlocked(info.VIDPID(), blocklist) {
			log.Trace().Str("path", info.Path).Str("vidpid", info.VIDPID()).
				Msg("PN532: skipping blocklisted USB serial adapter")
			continue
		}
		if ctx.Err() != nil {
			break
		}
		probeCtx, cancel := context.WithTimeout(ctx, usbSerialProbeTimeout)
		found, probed := probeUSBSerial(probeCtx, info.Path)
		cancel()
		if !probed {
			continue
		}
		probes = append(probes, detection.ProbeResult{
			Transport: detection.TransportUART,
			Path:      info.Path,
			Found:     found,
		})
		if found {
			devices = append(devices, detection.DeviceInfo{
				Transport: detection.TransportUART,
				Path:      info.Path,
				Name:      info.Name,
			})
		}
	}
	return devices, probes
}

// probeUSBSerialPort reports whether a PN532 answers a firmware version
// request on the usbserial adapter at path. probed is false when another
// program has the adapter, which says nothing about what is behind it.
func probeUSBSerialPort(ctx context.Context, path string) (found, probed bool) {
	transport, err := newUSBSerialTransport(path)
	if err != nil {
		log.Debug().Err(err).Str("path", path).Msg("PN532: opening USB serial adapter failed")
		return false, !errors.Is(err, usbserial.ErrDriverBound)
	}
	defer func() { _ = transport.Close() }()
	device, err := pn532.New(transport)
	if err != nil {
		return false, true
	}
	_, err = device.GetFirmwareVersion(ctx)
	return err == nil, true
}

// logDetectionSummary reports the state of PN532 auto-detect once per change.
//
// A user log of a reader that auto-detect never found had nothing in it to work
// from: the ports detection probed, the paths it had been told to skip, and
// what the probe returned were all trace-level or absent, so "the reader was
// never probed" and "the reader was probed and did not answer" looked
// identical. This logs at info, because someone reporting a reader that is not
// detected has no reason to have enabled debug logging first, and only when the
// picture changes, so the 1 Hz tick still costs a handful of lines per session.
func (s *probeState) logDetectionSummary(
	probes []detection.ProbeResult,
	ignored []string,
	devices []detection.DeviceInfo,
	detectErr error,
) {
	// Sorted: ignored is built from map iteration, and probes arrive in the
	// order detectors finished, so an unsorted summary would report a change
	// on ticks where nothing actually changed.
	probed := make([]string, 0, len(probes))
	for _, probe := range probes {
		probed = append(probed, probe.Transport+":"+probe.Path)
	}
	slices.Sort(probed)
	sortedIgnored := slices.Clone(ignored)
	slices.Sort(sortedIgnored)

	detected := make([]string, 0, len(devices))
	for _, d := range devices {
		detected = append(detected, d.Transport+":"+d.Path)
	}
	slices.Sort(detected)

	summary := fmt.Sprintf("probed:%s ignored:%s detected:%s err:%v",
		strings.Join(probed, ","),
		strings.Join(sortedIgnored, ","),
		strings.Join(detected, ","),
		detectErr)

	s.summaryMu.Lock()
	changed := summary != s.lastSummary
	s.lastSummary = summary
	s.summaryMu.Unlock()
	if !changed {
		return
	}

	event := log.Info().Strs("probed", probed)
	if len(sortedIgnored) > 0 {
		event = event.Strs("ignored", sortedIgnored)
	}
	if len(detected) > 0 {
		event = event.Strs("detected", detected)
	}
	if detectErr != nil && !isExpectedDetectionMiss(detectErr) {
		event = event.Err(detectErr)
	}
	event.Msg("PN532 auto-detect")
}

// isExpectedDetectionMiss reports whether a detection error is the normal
// "nothing there" answer. A timeout is not: go-pn532 bounds each port's probe
// on its own, so the pass only runs out of time when something on the bus has
// parked a probe in the kernel, and that is worth reporting.
func isExpectedDetectionMiss(err error) bool {
	return errors.Is(err, detection.ErrNoDevicesFound)
}

// defaultDetectionTransports limits PN532 auto-detect to transports safe for
// broad desktop scans. I2C is still available through explicit reader config,
// but active auto-probing every /dev/i2c-* bus can wedge in kernel ioctls.
func defaultDetectionTransports() []string {
	return []string{detection.TransportUART}
}

// guardablePorts splits the ports detection could reach into those to guard
// and probe now, and those deferred because detection passed over them a
// moment ago. Ignored ports and ports on the VID:PID blocklist are neither:
// detection does not open them, so nor should a guard.
func (s *probeState) guardablePorts(
	ports []serialport.USBPort,
	ignorePaths []string,
) (guarded, deferred []string) {
	blocklist := createVIDPIDBlocklist()
	now := probeClock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for path, entry := range s.unprobed {
		nodeID, err := probeNodeID(path)
		if err != nil || nodeID != entry.nodeID || !now.Before(entry.retryAt) {
			delete(s.unprobed, path)
		}
	}
	guarded = make([]string, 0, len(ports))
	for _, port := range ports {
		if slices.Contains(ignorePaths, port.Path) {
			continue
		}
		if port.VIDPID != "" && detection.IsBlocked(port.VIDPID, blocklist) {
			continue
		}
		if _, unprobed := s.unprobed[port.Path]; unprobed {
			deferred = append(deferred, port.Path)
			continue
		}
		guarded = append(guarded, port.Path)
	}
	return guarded, deferred
}

// recordUnprobedPorts defers guarded ports that detection did not probe, as
// happens while it serves a found reader from its cache. Guarding opens the
// port, so without this such a port would be opened on every tick. A deferred
// port is kept out of detection altogether until it is guarded again, so it
// is never probed without its settings saved or while another program has it.
func (s *probeState) recordUnprobedPorts(
	guarded []string,
	guard *serialport.ProbeGuard,
	probes []detection.ProbeResult,
) {
	retryAt := probeClock.Now().Add(unprobedRetry)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, path := range guarded {
		if guard.Busy(path) || slices.ContainsFunc(probes, func(p detection.ProbeResult) bool {
			return p.Path == path
		}) {
			continue
		}
		if nodeID, err := probeNodeID(path); err == nil {
			s.unprobed[path] = unprobedEntry{nodeID: nodeID, retryAt: retryAt}
		}
	}
}

func newDetectionOptions(ignorePaths []string) detection.Options {
	opts := detection.DefaultOptions()
	opts.Timeout = quickDetectionTimeout
	opts.Mode = detection.Safe
	opts.Blocklist = createVIDPIDBlocklist()
	opts.IgnorePaths = ignorePaths
	opts.Transports = defaultDetectionTransports()
	return opts
}

func (r *Reader) Path() string {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.deviceInfo.Path
}

func (r *Reader) ReaderID() string {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.readerIDLocked()
}

func (r *Reader) readerIDLocked() string {
	return r.identity.ID(
		r.Metadata().ID,
		serialport.TopologyPath(r.deviceInfo.Path),
		r.deviceInfo.ConnectionString(),
	)
}

func (r *Reader) Connected() bool {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return r.connected && r.device != nil
}

func (r *Reader) Info() string {
	r.mutex.RLock()
	defer r.mutex.RUnlock()
	return "PN532 (" + r.name + ")"
}

func (r *Reader) Write(text string) (*tokens.Token, error) {
	return r.WriteTarget(context.Background(), text, readers.WriteOptions{})
}

func (r *Reader) WriteWithContext(ctx context.Context, text string) (*tokens.Token, error) {
	return r.WriteTarget(ctx, text, readers.WriteOptions{})
}

func (r *Reader) WriteTarget(ctx context.Context, text string, opts readers.WriteOptions) (*tokens.Token, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if text == "" {
		return nil, errors.New("text cannot be empty")
	}

	r.writeOperationMutex.Lock()
	defer r.writeOperationMutex.Unlock()

	// Snapshot lifecycle state without holding the lifecycle lock through the
	// blocking write. Removal callbacks need the same lock for reader identity
	// and last-token cleanup.
	r.mutex.RLock()
	session := r.session
	readerID := r.readerIDLocked()
	r.mutex.RUnlock()
	if session == nil {
		return nil, errors.New("session not initialized")
	}

	// Create cancellable context for this write operation under writeMutex.
	r.writeMutex.Lock()
	if r.closing {
		r.writeMutex.Unlock()
		return nil, errors.New("reader is closing")
	}
	r.writeCtx, r.writeCancel = context.WithCancel(ctx)
	r.tagRemovedDuringWrite = false
	r.writingTag = false
	writeCtx := r.writeCtx
	r.writeMutex.Unlock()

	// Ensure cleanup
	defer func() {
		r.writeMutex.Lock()
		if r.writeCancel != nil {
			r.writeCancel()
			r.writeCancel = nil
			r.writeCtx = nil
		}
		r.tagRemovedDuringWrite = false
		r.writingTag = false
		r.writeMutex.Unlock()
	}()

	var resultToken *tokens.Token
	var writeErr error

	err := session.WriteToNextTagWithRetry(
		ctx, writeCtx, writeTimeout, writeRetryCount,
		func(writeCtx context.Context, tag pn532.Tag) error {
			uid := tag.UID()
			if opts.ExcludeUID != "" && uid == opts.ExcludeUID {
				writeErr = fmt.Errorf("refusing to write excluded tag: %s", uid)
				return writeErr
			}
			if opts.TargetUID != "" && uid != opts.TargetUID {
				writeErr = fmt.Errorf("refusing to write wrong tag: got %s want %s", uid, opts.TargetUID)
				return writeErr
			}

			// Create NDEF message with text record
			ndefMessage := &pn532.NDEFMessage{
				Records: []pn532.NDEFRecord{{
					Type: pn532.NDEFTypeText,
					Text: text,
				}},
			}

			// Track only the physical write phase. A removal while waiting for a
			// target belongs to earlier polling state and must not affect this tag.
			r.writeMutex.Lock()
			r.tagRemovedDuringWrite = false
			r.writingTag = true
			r.writeMutex.Unlock()

			// Write NDEF message to tag (includes automatic verification).
			writeNDEFErr := tag.WriteNDEF(writeCtx, ndefMessage)

			// Polling may report card-changed after WriteNDEF but before the API
			// records wroteToken. Suppress callbacks until this physical tag leaves,
			// unless its removal arrived during the physical write.
			r.writeMutex.Lock()
			tagRemovedDuringWrite := r.tagRemovedDuringWrite
			r.tagRemovedDuringWrite = false
			r.writingTag = false
			if writeNDEFErr == nil && !tagRemovedDuringWrite {
				r.suppressScansUntilRemoval = true
			}
			r.writeMutex.Unlock()

			if writeNDEFErr != nil {
				writeErr = fmt.Errorf("failed to write NDEF to tag: %w", writeNDEFErr)
				return writeErr
			}

			log.Info().Msg("successfully wrote text to PN532 tag")
			if e := log.Debug(); e.Enabled() {
				e.Msgf("wrote NDEF text: %s", zapscript.ForLog(text))
			}

			// Create result token with UID from the tag
			tagType := tag.Type()
			resultToken = &tokens.Token{
				UID:      uid,
				Text:     text,
				Type:     r.convertTagType(tagType),
				ScanTime: time.Now(),
				Source:   tokens.SourceReader,
				ReaderID: readerID,
			}

			return nil
		})
	if err != nil {
		// Logged once here rather than per attempt: the session retries the
		// callback, and the error still carries the wire trace of the attempt
		// that failed last.
		logWriteFailure(err)
		// A write cancelled during its retry delay returns the context error,
		// which says nothing of the failure that is returned below.
		if writeErr != nil && !errors.Is(err, writeErr) {
			logWriteFailure(writeErr)
		}
		if writeErr != nil {
			return nil, classifyWriteError(writeErr)
		}
		return nil, fmt.Errorf("failed to write to tag: %w", classifyWriteError(err))
	}

	return resultToken, nil
}

// logWriteFailure logs a failed write once, below Error when it is a user
// condition rather than a reader fault. It keeps any wire trace.
func logWriteFailure(err error) {
	classified := classifyWriteError(err)
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		logTraceableError(err, "write to next tag")
	case errors.Is(classified, readers.ErrTagNotDetected),
		errors.Is(classified, readers.ErrUnsupportedTagType),
		errors.Is(classified, readers.ErrTagRemoved):
		logExpectedError(err, "write to next tag")
	default:
		logTraceableError(err, "write to next tag")
	}
}

// writeWaitTimeout is the text of the error go-pn532 returns when no tag was
// presented in time. It has no exported value to compare against. When the
// time runs out during a poll instead of between two, go-pn532 returns that
// poll's deadline error, so both mean the same thing.
const writeWaitTimeout = "timeout waiting for tag"

// classifyWriteError marks the two write failures that are the user's doing,
// not the reader's, so they are logged the same way on every driver: no tag
// presented, and a tag that cannot be written.
func classifyWriteError(err error) error {
	switch {
	case errors.Is(err, pn532.ErrDataTooLarge):
		return fmt.Errorf("%w: %w", nfctag.ErrTooLarge, err)
	case errors.Is(err, pn532.ErrInvalidTag):
		return fmt.Errorf("%w: %w", readers.ErrUnsupportedTagType, err)
	case strings.Contains(err.Error(), writeWaitTimeout), errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: %w", readers.ErrTagNotDetected, err)
	case tagLeftField(err):
		return fmt.Errorf("%w: %w", readers.ErrTagRemoved, err)
	default:
		return err
	}
}

// tagLeftField reports the chip losing a tag it was already exchanging data
// with: no answer or an RF error from a tag command means the tag left the
// field, as when it is pulled away too soon. Detection never sends these
// commands, so a tag that was never presented is not counted as removed.
func tagLeftField(err error) bool {
	var chipErr *pn532.PN532Error
	if !errors.As(err, &chipErr) {
		return false
	}
	if chipErr.Command != "InDataExchange" && chipErr.Command != "InCommunicateThru" {
		return false
	}
	return chipErr.IsTimeoutError() || chipErr.IsRFError()
}

func (r *Reader) CancelWrite() {
	r.writeMutex.Lock()
	defer r.writeMutex.Unlock()

	if r.writeCancel != nil {
		log.Debug().Msg("cancelling ongoing write operation")
		r.writeCancel()
	}
}

func (*Reader) Capabilities() []readers.Capability {
	return []readers.Capability{readers.CapabilityWrite, readers.CapabilityRemovable}
}

func (*Reader) OnMediaChange(*models.ActiveMedia) error {
	return nil
}
