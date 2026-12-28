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
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
)

var AppVersion = "DEVELOPMENT"

// PackageManaged marks a build that a system package manager installs and
// updates, such as a Linux distribution's. Packagers set it at build time:
//
//	-ldflags "-X github.com/ZaparooProject/zaparoo-core/v2/pkg/config.PackageManaged=true"
//
// Such a build reports itself as managed, so it does not offer to replace its
// own binary, which belongs to the package manager and may be read-only.
var PackageManaged = ""

// IsPackageManaged returns true if the build was marked with PackageManaged.
func IsPackageManaged() bool {
	return PackageManaged == "true"
}

// IsDevelopmentVersion returns true if AppVersion indicates a non-release build.
// This includes the literal "DEVELOPMENT" default and "<hash>-dev" builds.
func IsDevelopmentVersion() bool {
	return AppVersion == "DEVELOPMENT" || strings.HasSuffix(AppVersion, "-dev")
}

const (
	AppName     = "zaparoo"
	MediaDbFile = "media.db"
	UserDbFile  = "user.db"
	LogFile     = "core.log"
	// StderrFile holds panics and runtime fatal errors, which never reach zerolog.
	StderrFile           = "core.stderr.log"
	StderrPreviousFile   = "core.stderr.previous.log"
	PidFile              = "core.pid"
	CfgFile              = "config.toml"
	AuthFile             = "auth.toml"
	TUIFile              = "tui.toml"
	UserDir              = "user"
	LogsDir              = "logs"
	APIRequestTimeout    = 30 * time.Second
	SuccessSoundFilename = "success.ogg"
	FailSoundFilename    = "fail.ogg"
	LimitSoundFilename   = "limit.ogg"
	PendingSoundFilename = "pending.ogg"
	ReadySoundFilename   = "ready.ogg"
	AssetsDir            = "assets"
	MappingsDir          = "mappings"
	LaunchersDir         = "launchers"
	// ArcadeCardsDir holds the device copy of every arcade card, one file per
	// content hash.
	ArcadeCardsDir = "cards"
	MediaDir       = "media"
	ScriptsDir     = "scripts"
	CacheDir       = "cache"
	LogUploadURL   = "https://logs.zaparoo.org/"
	// LogUploadMaxBytes is the largest request logs.zaparoo.org accepts, and
	// it is a decimal megabyte rather than a mebibyte. The limit applies to
	// the whole request body, not the file part, so a bundle sent at exactly
	// this size comes back 413 once multipart framing is added around it.
	// Measured against the service: a 999,912 byte body is accepted and a
	// 1,000,112 byte body is rejected.
	LogUploadMaxBytes = 1_000_000
	// LogUploadEnvelopeReserve is headroom for that framing. The boundary and
	// part headers come to about 200 bytes; this is deliberately generous.
	LogUploadEnvelopeReserve = 4 * 1024
	// LogBundleMaxBytes is what a log bundle destined for upload may occupy.
	// Both the TUI upload and the download API budget against this, because
	// what the API hands back is what a client uploads.
	LogBundleMaxBytes = LogUploadMaxBytes - LogUploadEnvelopeReserve
	MinFreeDiskBytes  = 500 * 1024 * 1024 // 500 MB

	// VersionFlagName is the flag that prints VersionLine and exits. The
	// self-update probe passes it to a binary it has just downloaded, so the
	// name is part of the same frozen contract as the line itself.
	VersionFlagName = "version"
)

// VersionLine is the line the version flag prints, and the line the self-update
// probe looks for in a staged binary's output.
//
// It is a compatibility surface between releases, not a cosmetic string. The
// probe runs in the binary that is already installed and checks what the
// incoming one prints, so it is always the *older* build that decides whether a
// newer release is acceptable. Changing this text would make every device
// already in the field reject the release that changed it, and every release
// after that, with no way to fix it from the new release's side. Both the
// producer and the probe read it from here so they cannot drift, and the probe
// matches this as one line of output rather than the whole stream so that
// adding another line elsewhere stays harmless.
func VersionLine(version, platformID string) string {
	return fmt.Sprintf("Zaparoo v%s (%s)", version, platformID)
}

const (
	// ReaderWriteWait is how long a reader waits for a tag to be presented
	// for a write.
	ReaderWriteWait = 30 * time.Second
	// ReaderWriteRequestTimeout outlasts ReaderWriteWait plus the write
	// itself, so a write nobody tapped ends with the reader's "no tag"
	// result rather than the request deadline.
	ReaderWriteRequestTimeout = ReaderWriteWait + 15*time.Second
)

// APIRequestTimeoutFor is the whole-request deadline for an API method, and
// whether it has one at all. The server request context and the local client
// wait both use it so the two cannot disagree.
func APIRequestTimeoutFor(method string) (timeout time.Duration, bounded bool) {
	if models.MethodHasUnboundedRuntime(method) {
		return 0, false
	}
	if strings.EqualFold(method, models.MethodReadersWrite) {
		return ReaderWriteRequestTimeout, true
	}
	return APIRequestTimeout, true
}
