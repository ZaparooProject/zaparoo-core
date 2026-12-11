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

package installer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/cloudsoda/go-smb2"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
)

// DownloadSMBFile downloads opts.url from an SMB share, resuming a matching
// partial download by reading from where it stopped.
func DownloadSMBFile(opts DownloaderArgs) error {
	return fetch(&opts, &smbSource{url: opts.url})
}

type smbTarget struct {
	server    string
	shareName string
	filePath  string
}

func parseSMBURL(rawURL string) (smbTarget, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return smbTarget{}, fmt.Errorf("error parsing url: %w", err)
	}
	server := u.Host
	if _, _, splitErr := net.SplitHostPort(server); splitErr != nil {
		server = net.JoinHostPort(server, "445")
	}
	normalizedPath := strings.ReplaceAll(u.Path, "\\", "/")
	parts := strings.Split(strings.TrimPrefix(normalizedPath, "/"), "/")
	if len(parts) < 2 {
		return smbTarget{}, fmt.Errorf("invalid SMB path format: %s", u.Path)
	}
	return smbTarget{server: server, shareName: parts[0], filePath: strings.Join(parts[1:], "/")}, nil
}

// smbValidator identifies one version of a file on a share by its size and
// modification time. It is shaped as a strong ETag so it is stored and
// compared like an HTTP one.
func smbValidator(size int64, modTime time.Time) validator {
	return validator{ETag: fmt.Sprintf(`"smb-%x-%x"`, size, modTime.UnixNano())}
}

// smbResumeStart is where a read of a file of size with validator current
// starts: offset when the partial came from this same version of the file,
// else 0.
func smbResumeStart(offset int64, stored, current validator, size int64) int64 {
	if offset > 0 && offset <= size && stored.ETag != "" && stored.ETag == current.ETag {
		return offset
	}
	return 0
}

type smbSource struct {
	url string
}

// smbCleanupTimeout bounds closing the file, the share and the session. Each
// waits on the server, and a silent one would otherwise hold the download,
// and the lock on its destination, forever.
const smbCleanupTimeout = 10 * time.Second

// smbBody reads the remote file and tears the session down when closed.
// Every request it makes, the teardown's included, ends with ctx.
type smbBody struct {
	ctx       context.Context
	clock     clockwork.Clock
	cancel    context.CancelFunc
	file      *smb2.File
	closeFile func() error
	umount    func() error
	logoff    func() error
}

func (b *smbBody) Read(p []byte) (int, error) {
	n, err := b.file.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, fmt.Errorf("read SMB file: %w", err)
	}
	return n, err //nolint:wrapcheck // io.EOF must reach the copy unwrapped
}

func (b *smbBody) Close() error {
	timeout := b.clock.AfterFunc(smbCleanupTimeout, b.cancel)
	defer timeout.Stop()
	defer b.cancel()
	// Logoff closes the connection however its request turns out, so it
	// runs even when the steps before it failed.
	steps := []struct {
		fn   func() error
		what string
	}{
		{fn: b.closeFile, what: "closing SMB file"},
		{fn: b.umount, what: "unmounting SMB share"},
		{fn: b.logoff, what: "logging off SMB session"},
	}
	for _, step := range steps {
		if step.fn == nil {
			continue
		}
		if err := step.fn(); err != nil {
			if b.ctx.Err() != nil {
				log.Debug().Err(err).Msgf("error %s after the download stopped", step.what)
			} else {
				log.Warn().Err(err).Msgf("error %s", step.what)
			}
		}
	}
	return nil
}

func (s *smbSource) open(ctx context.Context, offset int64, v validator) (*opened, error) {
	target, err := parseSMBURL(s.url)
	if err != nil {
		return nil, err
	}

	username := ""
	password := ""
	creds := config.LookupAuth(config.GetAuthCfg(), s.url)
	if creds != nil {
		username = creds.Username
		password = creds.Password
	}

	d := &smb2.Dialer{
		Initiator: &smb2.NTLMInitiator{
			User:     username,
			Password: password,
		},
	}

	bodyCtx, cancel := context.WithCancel(ctx)
	body := &smbBody{ctx: bodyCtx, cancel: cancel, clock: clockwork.NewRealClock()}
	ok := false
	defer func() {
		if !ok {
			_ = body.Close()
		}
	}()

	// go-smb2 gives a session and a share a background context whatever Dial
	// was given, so each is bound to bodyCtx before it is used: a request to
	// a dead server then ends when the attempt is cancelled or stalls.
	dialed, err := d.Dial(bodyCtx, target.server)
	if err != nil {
		return nil, transient(ctx, fmt.Errorf("error dialing SMB server: %w", err))
	}
	session := dialed.WithContext(bodyCtx)
	body.logoff = session.Logoff
	mounted, err := session.Mount(target.shareName)
	if err != nil {
		return nil, transient(ctx, fmt.Errorf("error mounting SMB share: %w", err))
	}
	share := mounted.WithContext(bodyCtx)
	body.umount = share.Umount
	body.file, err = share.Open(target.filePath)
	if err != nil {
		return nil, transient(ctx, fmt.Errorf("error opening SMB file: %w", err))
	}
	body.closeFile = body.file.Close
	info, err := body.file.Stat()
	if err != nil {
		return nil, transient(ctx, fmt.Errorf("error reading SMB file size: %w", err))
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("SMB path is not a file: %s", target.filePath)
	}
	current := smbValidator(info.Size(), info.ModTime())
	start := smbResumeStart(offset, v, current, info.Size())
	if start > 0 {
		if _, err := body.file.Seek(start, io.SeekStart); err != nil {
			return nil, transient(ctx, fmt.Errorf("error seeking SMB file: %w", err))
		}
	}
	ok = true
	return &opened{body: body, start: start, total: info.Size(), v: current}, nil
}
