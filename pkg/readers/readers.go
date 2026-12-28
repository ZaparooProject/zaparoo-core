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

package readers

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
)

// ErrTagNotDetected and ErrUnsupportedTagType are expected user conditions
// during a tag write (no tag was presented, or an unsupported tag was). Reader
// drivers return these so the write path can log them at Warn rather than Error,
// keeping them out of Sentry while genuine hardware failures remain at Error.
//
// ErrReaderDisconnected is returned when the reader itself went away during a
// write, as when it is unplugged. It is a physical condition, not a fault.
//
// ErrTagRemoved is returned when the tag left the reader part-way through a
// write, so the reader lost contact with it.
var (
	ErrTagNotDetected     = errors.New("could not detect a tag")
	ErrUnsupportedTagType = errors.New("unsupported tag type")
	ErrReaderDisconnected = errors.New("reader disconnected")
	ErrTagRemoved         = errors.New("tag removed during write")
)

type Capability string

const (
	CapabilityWrite     Capability = "write"
	CapabilityDisplay   Capability = "display"
	CapabilityRemovable Capability = "removable"
)

// PathKind is what a manual connection's path names for a driver.
type PathKind string

const (
	// PathKindSerial is a serial port, as listed by ListPorts.
	PathKindSerial PathKind = "serial"
	// PathKindDevice is a device node the driver lists itself.
	PathKindDevice PathKind = "device"
	// PathKindText is free text, such as a file path or a broker address.
	PathKindText PathKind = "text"
	// PathKindNone means the driver takes no path.
	PathKindNone PathKind = "none"
)

type DriverMetadata struct {
	ID          string
	Description string
	// PathKind is what a readers.connect path names for this driver.
	PathKind PathKind
	// IDSources are the id_source values a connection may choose from.
	IDSources         []string
	DefaultEnabled    bool
	DefaultAutoDetect bool
	// CanAutoDetect reports whether Detect can ever find a device, so
	// auto-detect is a real choice for this driver.
	CanAutoDetect bool
}

// Port is a candidate path for a manual connection.
type Port struct {
	Path        string
	Description string
}

// PortLister is implemented by drivers whose paths are device nodes they
// list themselves, rather than serial ports.
type PortLister interface {
	ListPorts() ([]Port, error)
}

// Scan properties an optical drive reports about the disc in it. They are
// unscoped and never stored.
const (
	// PropertyDiscKind is "data", "audio" or "dvd".
	PropertyDiscKind = "disc.kind"
	// PropertyDiscSystem is the system ID the disc's boot sectors name.
	PropertyDiscSystem = "disc.system"
	// PropertyDiscDrive is the drive's device name, such as "sr0".
	PropertyDiscDrive = "disc.drive"

	DiscKindData  = "data"
	DiscKindAudio = "audio"
	DiscKindDVD   = "dvd"

	// PhysicalDiscScheme is the launch path scheme for the disc in a drive,
	// as in physicaldisc://sr0/PSX.
	PhysicalDiscScheme = "physicaldisc"
	// CDAudioScheme is the launch path scheme for an audio CD in a drive,
	// as in cdaudio://sr0 or cdaudio://sr0/3 for one track.
	CDAudioScheme = "cdaudio"
)

// ScanProperty is typed metadata a reader identified about a scanned object.
// It has the same key/value shape as a stored media property.
type ScanProperty struct {
	System string `json:"system,omitempty"` // optional scope; empty means unscoped
	Name   string `json:"name"`
	Value  string `json:"value"`
}

type Scan struct {
	Error             error
	Token             *tokens.Token
	Source            string
	ReaderID          string
	Properties        []ScanProperty
	ReaderError       bool // True when Token is nil due to reader error/disconnect vs normal token removal
	WrittenTagRemoved bool // True when a successful write's physical tag has left the reader
}

type WriteOptions struct {
	TargetUID  string
	ExcludeUID string
}

type TargetWriter interface {
	WriteTarget(context.Context, string, WriteOptions) (*tokens.Token, error)
}

// OpenOpts provides options for opening a reader connection.
type OpenOpts struct {
	// Probing indicates this is an auto-detection probe. Readers should
	// log connection failures at Trace level instead of Error since
	// failures are expected when probing devices without a matching reader.
	Probing bool
}

// ErrNoArtwork is returned by an ArtworkSource when a media item has no usable
// artwork. Display drivers treat it as an ordinary outcome and render without a
// cover rather than failing the whole update.
var ErrNoArtwork = errors.New("no artwork available")

// MediaArtwork is cover art for a media item, resolved from Core's own stored
// metadata rather than from a driver-specific asset pack.
type MediaArtwork struct {
	// ContentType names the encoding of Data: whatever Core's artwork
	// pipeline produced, which is PNG, JPEG or WebP.
	ContentType string
	// TypeTag records the property the image came from, for example
	// "property:image-boxart".
	TypeTag string
	Data    []byte
}

// ArtworkSource resolves cover art for a media item. Display drivers that
// render Core's stored artwork are handed one when they are registered, so they
// do not need a database handle of their own.
//
// Media is addressed by system ID and path because ActiveMedia carries no media
// ID in-process; only API handlers populate that field.
//
// maxSize is a hint for the longest edge in pixels. Core snaps it onto a
// standard thumbnail tier, so the image may come back larger than requested and
// callers should scale to their own dimensions.
type ArtworkSource interface {
	Artwork(ctx context.Context, systemID, path string, maxSize int) (*MediaArtwork, error)
	// Details returns what is known about the same media item. Any field may be
	// empty, and all of them are for media that was never scraped.
	Details(ctx context.Context, systemID, path string) (*MediaDetails, error)
	// PlayStats returns the active profile's play of a media item that has been
	// running since started.
	PlayStats(ctx context.Context, systemID, path string, started time.Time) (*PlayStats, error)
	// RecentMedia returns what the active profile played last, newest first.
	RecentMedia(ctx context.Context, limit int) ([]MediaRef, error)
}

// MediaRef addresses a media item the way ArtworkSource looks it up.
type MediaRef struct {
	SystemID string
	Path     string
}

// PlayStats is what a player's history says about the media they are playing.
type PlayStats struct {
	// Today is the time played today across all media, including the running
	// session. It is nil when the clock cannot be trusted to know what today is.
	Today *time.Duration
	// Player is the active profile's name, empty when there is none.
	Player string
	// PlayCount is how many times this media has been played, counting now.
	PlayCount int
}

// MediaDetails is catalogue information about a media item, ready to show.
type MediaDetails struct {
	Year      string
	Developer string
	Genre     string
	// Players is a count or a range, such as "1" or "1-4".
	Players string
}

// NoticeConsumer is implemented by display drivers that can put a short message
// over whatever they are showing. ShowNotice must not block, and may drop the
// message if the display is busy or gone.
type NoticeConsumer interface {
	ShowNotice(text string, duration time.Duration)
}

// ArtworkConsumer is implemented by display drivers that render Core's stored
// artwork. Core calls SetArtworkSource once, when the reader is registered, and
// a driver must cope with never being called at all.
type ArtworkConsumer interface {
	SetArtworkSource(ArtworkSource)
}

type Reader interface {
	// Metadata returns static configuration for this driver.
	Metadata() DriverMetadata
	// IDs returns the device string prefixes supported by this reader.
	IDs() []string
	// Open any necessary connections to the device and start polling.
	// Takes a device connection string and a channel to send scanned tokens.
	Open(config.ReadersConnect, chan<- Scan, OpenOpts) error
	// Close any open connections to the device and stop polling.
	Close() error
	// Detect attempts to search for a connected device and returns the device
	// connection string. If no device is found, an empty string is returned.
	// Takes the device paths to leave alone: the Path of every connected
	// reader, whatever its driver, and paths whose open recently failed. A
	// pathless connected reader contributes an empty path.
	Detect(ignorePaths []string) string
	// Path returns the connection path used to open this reader.
	// This is the physical resource identifier (e.g., "/dev/ttyUSB0", PCSC
	// reader name, MQTT broker URL) used to prevent multiple drivers from
	// competing for the same device.
	Path() string
	// Connected returns true if the device is connected and active.
	Connected() bool
	// Info returns a string with information about the connected device.
	Info() string
	// Write sends a string to the device to be written to a token, if
	// that device supports writing. Blocks until completion or timeout.
	Write(string) (*tokens.Token, error)
	// CancelWrite sends a request to cancel an active write request.
	CancelWrite()
	// Capabilities returns the list of capabilities supported by this reader.
	Capabilities() []Capability
	// OnMediaChange is called when the active media changes.
	OnMediaChange(*models.ActiveMedia) error
	// ReaderID returns a deterministic identifier for this reader instance.
	// The ID is stable across service restarts when the hardware stays in
	// the same port. Format: "{driver}-{hash16}" where hash16 is derived
	// from stable hardware attributes like USB topology path.
	ReaderID() string
}

// NormalizeDriverID returns a driver ID in the form driver IDs are compared in.
//
// Underscores are dropped for backwards compatibility with the legacy format,
// so "simple_serial" and "simpleserial" work interchangeably, and case is
// folded because a driver ID is something a user types into a config file:
// "PN532" and "pn532" name the same driver.
//
// config.normalizeDriverID applies the same rule for [[readers.connect]] and
// [readers.drivers.<id>]; pkg/config cannot import this package, so the two
// must be kept in step.
func NormalizeDriverID(id string) string {
	return strings.ToLower(strings.ReplaceAll(id, "_", ""))
}

// DriverIDs returns every driver ID a reader answers to, canonical ID first.
//
// A reader opens under whichever spelling the config used (Open checks
// MatchesDriverID against IDs), so anything looking that reader's settings up
// in config has to try the whole set or an entry written with an alias is
// silently ignored. IDs alone is not enough: libnfc in ACR122 mode reports a
// canonical ID of "libnfcacr122" that its IDs list does not contain.
func DriverIDs(r Reader) []string {
	if r == nil {
		return nil
	}

	aliases := r.IDs()
	ids := make([]string, 0, len(aliases)+1)
	seen := make(map[string]struct{}, len(aliases)+1)
	for _, id := range append([]string{r.Metadata().ID}, aliases...) {
		if id == "" {
			continue
		}
		normalized := NormalizeDriverID(id)
		if _, dup := seen[normalized]; dup {
			continue
		}
		seen[normalized] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

// MatchesDriverID reports whether driver names one of ids, comparing them the
// way NormalizeDriverID does. Drivers use this to check the ID a config entry
// asked for against the IDs they answer to, so a reader configured as "PN532"
// or "simple_serial" opens rather than being silently skipped.
func MatchesDriverID(ids []string, driver string) bool {
	normalized := NormalizeDriverID(driver)
	for _, id := range ids {
		if NormalizeDriverID(id) == normalized {
			return true
		}
	}
	return false
}
