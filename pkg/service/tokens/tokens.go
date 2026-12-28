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

package tokens

import (
	"time"

	gozapscript "github.com/ZaparooProject/go-zapscript"
)

const (
	TypeNTAG           = "NTAG"
	TypeMifare         = "MIFARE"
	TypeAmiibo         = "Amiibo"
	TypeLegoDimensions = "LegoDimensions"
	TypeSkylanders     = "Skylanders"
	TypeDisneyInfinity = "DisneyInfinity"
	TypeFeliCa         = "FeliCa"
	TypeBarcode        = "Barcode"
	TypeUnknown        = "Unknown"
)

// Source constants for token origins.
const (
	SourceReader   = "Reader"   // Hardware reader (NFC, barcode, etc.)
	SourceAPI      = "API"      // JSON-RPC or REST run API
	SourcePlaylist = "Playlist" // Playlist-triggered launch
	SourceHook     = "Hook"     // Hook-generated token
	SourceGMC      = "GMC"      // Groovy Media Center proxy
	SourceControl  = "Control"  // Config-defined control script
	SourceRemote   = "Remote"   // Allowlisted Zaparoo Online remote operation
)

// Metadata is the display information a token carries for the media it
// launches. Every field is optional. ImagePath is an absolute path under
// ImageRoot, or under the token's PathRoot when ImageRoot is empty, already
// checked to be a regular file reached without a link.
type Metadata struct {
	Name        string
	Description string
	ImagePath   string
	// ImageRoot is the directory holding ImagePath when the image does not
	// live under the token's PathRoot, such as a cover copied off a disc.
	ImageRoot string
	// MediaPrefix scopes the metadata to media whose path starts with it,
	// such as the launch path of the disc in a drive. When empty the
	// metadata applies to media under the token's PathRoot.
	MediaPrefix string
}

//nolint:govet // Field order groups token identity and structural command source.
type Token struct {
	ScanTime time.Time
	// Commands bypass text parsing and mappings for trusted structural callers.
	// Remote operations use this only after deny-by-default verb validation.
	Commands []gozapscript.Command
	Type     string
	UID      string
	Text     string
	Data     string
	Source   string
	ReaderID string // Deterministic ID of the source reader
	// PathRoot is an optional filesystem root used to resolve relative paths
	// originating from source-backed tokens such as external drives.
	PathRoot string
	// Metadata labels the media this token launches from under PathRoot,
	// such as the name and cover an external drive declares for the game it
	// carries. It never decides what runs.
	Metadata *Metadata
	// ReaderTraits are the traits the reader read off the physical object,
	// such as a toy-to-life figure's name and series, keyed by the names in
	// package toys. They are set where the token is read, never changed after,
	// and are what traits mappings match against.
	ReaderTraits map[string]any
	// Traits is the set of traits this token carries: its ReaderTraits and
	// what its ZapScript declared, resolved once where the token entered the
	// system. Tokens derived from this one, such as playlist tracks and hook
	// scripts, inherit it rather than resolving their own.
	Traits Traits
	Unsafe bool
	// AllowedCommands bounds which ZapScript commands this token may run.
	// The zero value is unrestricted. Tokens derived from this one, such as
	// playlist tracks, inherit it, so an indirection cannot shed the bound
	// set where the token entered the system.
	AllowedCommands CommandPolicy
	// LaunchGuardGeneration is assigned by the reader manager when confirmation
	// should resume a resolved launch instead of re-running text. Zero keeps
	// whole-token confirmation; the generation rejects stale resolutions.
	LaunchGuardGeneration uint64
	// Completion, when non-nil, receives the terminal result of processing
	// this token exactly once. Only callers that wait on execution set it.
	Completion *Completion
}
