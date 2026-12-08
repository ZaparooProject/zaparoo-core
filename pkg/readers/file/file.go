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

package file

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/fsnotify/fsnotify"
	"github.com/rs/zerolog/log"
)

const TokenType = "file"

const (
	// pollInterval is how often the file is read when it is not watched,
	// and while reading it fails.
	pollInterval = 100 * time.Millisecond
	// watchedRescanInterval is how often a watched file is read anyway, in
	// case a change event was missed.
	watchedRescanInterval = 5 * time.Second
	// watchSettle is how long a change event waits for the writer to finish
	// before the file is read, so a truncate-then-write is read once, whole,
	// rather than as an empty file and then a new token.
	watchSettle = 10 * time.Millisecond
)

// ReaderOptions customizes a file-backed reader for a specific bridge.
type ReaderOptions struct {
	IsAvailable    func() bool
	AutoDetectPath string
	IDs            []string
	Metadata       readers.DriverMetadata
	// Watch reads the file when inotify reports a change instead of polling
	// it ten times a second. Only for a file on a local filesystem, such as
	// tmpfs: network filesystems do not report changes. Polling is used
	// when a watch cannot be set up.
	Watch bool
}

type Reader struct {
	cfg            *config.Instance
	isAvailable    func() bool
	device         config.ReadersConnect
	path           string
	autoDetectPath string
	ids            []string
	stop           chan struct{}
	metadata       readers.DriverMetadata
	wg             sync.WaitGroup
	mu             syncutil.RWMutex
	polling        bool
	watch          bool
}

func defaultMetadata() readers.DriverMetadata {
	return readers.DriverMetadata{
		ID:                "file",
		DefaultEnabled:    true,
		DefaultAutoDetect: true,
		Description:       "File-based token reader",
		PathKind:          readers.PathKindText,
	}
}

func NewReader(cfg *config.Instance) *Reader {
	return NewReaderWithOptions(cfg, &ReaderOptions{
		Metadata: defaultMetadata(),
		IDs:      []string{"file"},
	})
}

// NewReaderWithOptions creates a file-backed reader with custom driver metadata and detection.
func NewReaderWithOptions(cfg *config.Instance, options *ReaderOptions) *Reader {
	return &Reader{
		cfg:            cfg,
		metadata:       options.Metadata,
		ids:            append([]string(nil), options.IDs...),
		autoDetectPath: options.AutoDetectPath,
		isAvailable:    options.IsAvailable,
		watch:          options.Watch,
	}
}

func (r *Reader) Metadata() readers.DriverMetadata {
	metadata := r.metadata
	if metadata.ID == "" {
		metadata = defaultMetadata()
	}
	if metadata.PathKind == "" {
		metadata.PathKind = readers.PathKindText
	}
	// Detect only ever finds the one path it was built to watch.
	metadata.CanAutoDetect = r.autoDetectPath != ""
	return metadata
}

func (r *Reader) IDs() []string {
	if len(r.ids) == 0 {
		return []string{r.Metadata().ID}
	}
	return append([]string(nil), r.ids...)
}

func (r *Reader) Open(
	device config.ReadersConnect, //nolint:gocritic // hugeParam
	iq chan<- readers.Scan,
	_ readers.OpenOpts,
) error {
	if !readers.MatchesDriverID(r.IDs(), device.Driver) {
		return errors.New("invalid reader id: " + device.Driver)
	}

	path := device.Path

	if !filepath.IsAbs(path) {
		return errors.New("invalid device path, must be absolute")
	}

	parent := filepath.Dir(path)
	if parent == "" {
		return errors.New("invalid device path")
	}

	if _, err := os.Stat(parent); err != nil {
		return fmt.Errorf("failed to stat parent directory: %w", err)
	}

	if _, err := os.Stat(path); err != nil {
		// attempt to create empty file
		//nolint:gosec // Safe: creates file reader token files in controlled directories
		f, err := os.Create(path)
		if err != nil {
			return fmt.Errorf("failed to create file: %w", err)
		}
		_ = f.Close()
	}

	r.device = device
	r.path = path
	stop := make(chan struct{})
	r.mu.Lock()
	r.polling = true
	r.stop = stop
	r.mu.Unlock()

	var watcher *fsnotify.Watcher
	if r.watch {
		watcher = watchFile(path)
	}

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		if watcher != nil {
			defer func() { _ = watcher.Close() }()
		}
		var token *tokens.Token
		var consecutiveErrors int
		const maxConsecutiveErrors = 10
		w := newFileWaiter(watcher, path, stop)
		first := true

		for {
			r.mu.RLock()
			polling := r.polling
			r.mu.RUnlock()
			if !polling {
				break
			}
			// The first read comes a poll interval in, as it always has,
			// to pick up what the file already holds.
			if !w.wait(first || consecutiveErrors > 0) {
				break
			}
			first = false

			contents, err := os.ReadFile(r.path)
			if err != nil {
				consecutiveErrors++
				if consecutiveErrors > maxConsecutiveErrors {
					log.Warn().Err(err).Msg("too many consecutive file read errors, stopping reader")
					// Send ReaderError scan if there was an active token
					if token != nil {
						iq <- readers.Scan{
							Source:      tokens.SourceReader,
							ReaderID:    r.ReaderID(),
							ReaderError: true,
						}
					}
					// Stop polling directly instead of calling Close() to avoid deadlock
					r.mu.Lock()
					r.polling = false
					r.mu.Unlock()
					break
				}
				iq <- readers.Scan{
					Source:   tokens.SourceReader,
					ReaderID: r.ReaderID(),
					Error:    err,
				}
				continue
			}
			consecutiveErrors = 0 // Reset on successful read

			text := strings.TrimSpace(string(contents))

			// "remove" the token if the file is now empty
			if text == "" && token != nil {
				log.Debug().Msg("file is empty, removing token")
				token = nil
				iq <- readers.Scan{
					Source:   tokens.SourceReader,
					ReaderID: r.ReaderID(),
					Token:    nil,
				}
				continue
			}

			if token != nil && token.Text == text {
				continue
			}

			if text == "" {
				continue
			}

			token = &tokens.Token{
				Type:     TokenType,
				Text:     text,
				Data:     hex.EncodeToString(contents),
				ScanTime: time.Now(),
				Source:   tokens.SourceReader,
				ReaderID: r.ReaderID(),
			}

			if e := log.Debug(); e.Enabled() {
				e.Msgf("new token: %s", zapscript.ForLog(token.Text))
			}
			iq <- readers.Scan{
				Source:   tokens.SourceReader,
				ReaderID: r.ReaderID(),
				Token:    token,
			}
		}
	}()

	return nil
}

func (r *Reader) Close() error {
	r.mu.Lock()
	r.polling = false
	if r.stop != nil {
		close(r.stop)
		r.stop = nil
	}
	r.mu.Unlock()

	// Wait for the polling goroutine to exit
	r.wg.Wait()

	return nil
}

func (r *Reader) Detect(excluded []string) string {
	if r.autoDetectPath == "" || !r.available() || isPathExcluded(r.autoDetectPath, excluded) {
		return ""
	}
	return r.Metadata().ID + ":" + r.autoDetectPath
}

func (r *Reader) available() bool {
	return r.isAvailable == nil || r.isAvailable()
}

func isPathExcluded(path string, excluded []string) bool {
	for _, connection := range excluded {
		if connection == path {
			return true
		}
		_, connectedPath, found := strings.Cut(connection, ":")
		if found && connectedPath == path {
			return true
		}
	}
	return false
}

func (r *Reader) Path() string {
	return r.path
}

func (r *Reader) ReaderID() string {
	return readers.GenerateReaderID(r.Metadata().ID, r.path)
}

func (r *Reader) Connected() bool {
	r.mu.RLock()
	polling := r.polling
	r.mu.RUnlock()
	return polling && r.available()
}

func (r *Reader) Info() string {
	return r.path
}

func (*Reader) Write(_ string) (*tokens.Token, error) {
	return nil, errors.New("writing not supported on this reader")
}

func (*Reader) CancelWrite() {
	// no-op, writing not supported
}

func (*Reader) Capabilities() []readers.Capability {
	return []readers.Capability{readers.CapabilityRemovable}
}

func (*Reader) OnMediaChange(*models.ActiveMedia) error {
	return nil
}

// watchFile watches the directory holding path, so the file being created,
// replaced or removed is seen as well as written. It returns nil when no
// watch can be set up, and the reader polls instead.
func watchFile(path string) *fsnotify.Watcher {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Debug().Err(err).Str("path", path).Msg("file reader: no inotify, polling instead")
		return nil
	}
	if err := watcher.Add(filepath.Dir(path)); err != nil {
		_ = watcher.Close()
		log.Debug().Err(err).Str("path", path).Msg("file reader: cannot watch, polling instead")
		return nil
	}
	return watcher
}

// fileWaiter paces reads of the token file: every pollInterval without a
// watcher, and on a change event, or every watchedRescanInterval, with one.
type fileWaiter struct {
	watcher *fsnotify.Watcher
	stop    <-chan struct{}
	path    string
}

func newFileWaiter(watcher *fsnotify.Watcher, path string, stop <-chan struct{}) *fileWaiter {
	return &fileWaiter{watcher: watcher, path: filepath.Clean(path), stop: stop}
}

// wait blocks until the file should be read again, and reports false once
// the reader is closing. poll waits pollInterval even with a watcher: for
// the first read, and so a file that cannot be read is retried as often as
// it always was.
func (w *fileWaiter) wait(poll bool) bool {
	if w.watcher == nil || poll {
		select {
		case <-w.stop:
			return false
		case <-time.After(pollInterval):
			return true
		}
	}
	rescan := time.NewTimer(watchedRescanInterval)
	defer rescan.Stop()
	for {
		select {
		case <-w.stop:
			return false
		case <-rescan.C:
			return true
		case event, ok := <-w.watcher.Events:
			if !ok {
				w.watcher = nil
				return true
			}
			if filepath.Clean(event.Name) != w.path {
				continue
			}
			return w.settle()
		case err, ok := <-w.watcher.Errors:
			if ok {
				log.Debug().Err(err).Str("path", w.path).Msg("file reader: watch failed, polling instead")
			}
			_ = w.watcher.Close()
			w.watcher = nil
			return true
		}
	}
}

// settle lets a writer finish before the file is read, absorbing the
// further events its write makes.
func (w *fileWaiter) settle() bool {
	timer := time.NewTimer(watchSettle)
	defer timer.Stop()
	for {
		select {
		case <-w.stop:
			return false
		case <-timer.C:
			return true
		case _, ok := <-w.watcher.Events:
			if !ok {
				w.watcher = nil
				return true
			}
		}
	}
}
