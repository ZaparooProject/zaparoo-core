//go:build linux || darwin

/*
Zaparoo Core
Copyright (C) 2023, 2024 Callan Barrett

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package daemon

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/client"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/updater"
	"github.com/cespare/xxhash/v2"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

type ServiceEntry func() (*service.StartResult, error)

type Service struct {
	pl     platforms.Platform
	cfg    *config.Instance
	fs     afero.Fs
	start  ServiceEntry
	stop   func() error
	done   <-chan struct{}
	daemon bool
}

type ServiceArgs struct {
	Platform platforms.Platform
	Config   *config.Instance
	Entry    ServiceEntry
	NoDaemon bool
}

type processWaitFunc func(time.Duration) error

type commandWaiter struct {
	cmd  *exec.Cmd
	done chan error
	once sync.Once
}

type serviceBinaryManifest struct {
	SourcePath          string `json:"sourcePath"`
	SourceHash          string `json:"sourceHash"`
	ServicePath         string `json:"servicePath"`
	SourceSize          int64  `json:"sourceSize"`
	SourceModTimeNS     int64  `json:"sourceModTimeNs"`
	SourceChangeTimeNS  int64  `json:"sourceChangeTimeNs"`
	ServiceSize         int64  `json:"serviceSize"`
	ServiceModTimeNS    int64  `json:"serviceModTimeNs"`
	ServiceChangeTimeNS int64  `json:"serviceChangeTimeNs"`
}

type restartExecConfig struct {
	serviceBin string
	binPath    string
	args       []string
	env        []string
}

const (
	serviceStopTimeout        = 10 * time.Second
	serviceKillTimeout        = 3 * time.Second
	serviceStopPollInterval   = 100 * time.Millisecond
	servicePortReleaseTimeout = 3 * time.Second
	// apiPortProbeTimeout caps one dial while probing whether the API port is
	// still held, and apiPortMinProbeTimeout floors it. Both are independent of
	// the poll interval: how often to look and how long to wait for an answer are
	// different questions, and an interval short enough to poll responsively is
	// far too short to conclude anything from. Each probe is also clamped to the
	// time left before the caller's deadline, so waiting for an answer cannot
	// outlast the release timeout it belongs to; the floor keeps a probe long
	// enough to come back with a real answer rather than only ever timing out.
	apiPortProbeTimeout    = time.Second
	apiPortMinProbeTimeout = 25 * time.Millisecond
	daemonReadyTimeout     = 3 * time.Second
	serviceManifestName    = "service_manifest.json"
	serviceHashLength      = 16
	serviceCopiesToKeep    = 2
	// serviceBinaryCopyChunk is the size of each write that copies the
	// service binary; see copyServiceBinary.
	serviceBinaryCopyChunk = 8 << 20
	startGateLockFile      = "zaparoo.start.lock"
	// servicePidFileWaitTimeout only bounds a child that is still running:
	// waitForServicePidFile returns as soon as the child exits. At MiSTer boot
	// a healthy child took over 5s to write its pidfile, and giving up then
	// released the start gate to a second caller, which spawned a duplicate.
	servicePidFileWaitTimeout  = 30 * time.Second
	servicePidFilePollInterval = 50 * time.Millisecond
)

func NewService(args ServiceArgs) (*Service, error) {
	err := os.MkdirAll(args.Platform.Settings().TempDir, 0o750)
	if err != nil {
		return nil, fmt.Errorf("failed to create temp directory: %w", err)
	}

	return &Service{
		daemon: !args.NoDaemon,
		cfg:    args.Config,
		fs:     afero.NewOsFs(),
		start:  args.Entry,
		pl:     args.Platform,
	}, nil
}

func (s *Service) filesystem() afero.Fs {
	if s.fs != nil {
		return s.fs
	}
	return afero.NewOsFs()
}

// Create new PID file using current process PID.
func (s *Service) createPidFile() error {
	pidPath := filepath.Join(s.pl.Settings().TempDir, config.PidFile)
	pid := os.Getpid()
	//nolint:gosec // PID path is derived from the configured temp directory and fixed filename.
	file, err := os.OpenFile(
		pidPath,
		os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW,
		0o600,
	)
	if err != nil {
		return fmt.Errorf("failed to create PID file: %w", err)
	}
	defer func() { _ = file.Close() }()

	_, err = file.WriteString(strconv.Itoa(pid))
	if err != nil {
		return fmt.Errorf("failed to write PID file: %w", err)
	}

	return nil
}

func (s *Service) removePidFile() error {
	err := os.Remove(filepath.Join(s.pl.Settings().TempDir, config.PidFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("failed to remove PID file: %w", err)
	}
	return nil
}

// Pid returns the process ID of the current running service daemon.
func (s *Service) Pid() (int, error) {
	pid := 0
	pidPath := filepath.Join(s.pl.Settings().TempDir, config.PidFile)

	info, err := os.Lstat(pidPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return pid, nil
		}
		return pid, fmt.Errorf("error checking pid file: %w", err)
	}
	if validateErr := validatePIDFileInfo(info); validateErr != nil {
		return pid, validateErr
	}

	//nolint:gosec // Safe: PID file path is validated before reading
	pidFile, err := os.ReadFile(pidPath)
	if err != nil {
		return pid, fmt.Errorf("error reading pid file: %w", err)
	}

	pidInt, err := strconv.Atoi(strings.TrimSpace(string(pidFile)))
	if err != nil {
		return pid, fmt.Errorf("%w: %w", ErrUnreadablePIDFile, err)
	}

	pid = pidInt
	return pid, nil
}

// ErrUnreadablePIDFile reports a pid file whose contents are not a number:
// truncated to nothing by an interrupted write, or left as debris. It is
// handled like a stale file rather than as a fatal error - refusing to start
// because of it leaves the service permanently down with no way for a user to
// know why, and on platforms whose temp directory survives a reboot, not even
// restarting clears it.
var ErrUnreadablePIDFile = errors.New("pid file does not contain a pid")

func validatePIDFileInfo(info os.FileInfo) error {
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("pid file is a symlink")
	}
	if !info.Mode().IsRegular() {
		return errors.New("pid file is not a regular file")
	}
	if info.Mode().Perm()&0o022 != 0 {
		return errors.New("pid file is group or world writable")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if ok && int64(stat.Uid) != int64(os.Geteuid()) {
		return fmt.Errorf("pid file is owned by uid %d, expected %d", stat.Uid, os.Geteuid())
	}
	return nil
}

type servicePIDMismatchError struct {
	pid int
}

func (e *servicePIDMismatchError) Error() string {
	return fmt.Sprintf(
		"service PID file points to live process %d that does not match the Zaparoo service binary",
		e.pid,
	)
}

func servicePIDConflictError(pid int) error {
	return &servicePIDMismatchError{pid: pid}
}

// IsStalePIDConflict reports whether err is a PID-file fault that Start
// clears under the start gate: a reused PID, or a file that names no process
// at all. Callers that auto-start the service must treat it as "not running"
// and let Start recover it, otherwise the service is unstartable from the
// wrapper.
func IsStalePIDConflict(err error) bool {
	var conflict *servicePIDMismatchError
	return errors.As(err, &conflict) || errors.Is(err, ErrUnreadablePIDFile)
}

// RunningForAutoStart reports whether the service is already running, for a
// caller that will start it if not.
//
// It differs from Running in one way: a stale PID file, left by a reused PID or
// holding no PID at all, is reported as not running rather than as an error,
// because Start clears it under the start gate. Every platform wrapper checks this before auto-starting,
// and returning the error there left the service unstartable from the only
// entry point most users have. Any other error still stands.
func (s *Service) RunningForAutoStart() (bool, error) {
	running, err := s.Running()
	if err != nil && !IsStalePIDConflict(err) {
		return false, err
	}
	return running, nil
}

// Running returns true if the service is running.
func (s *Service) Running() (bool, error) {
	pid, err := s.Pid()
	if err != nil {
		return false, fmt.Errorf("error reading service PID: %w", err)
	}

	if pid == 0 {
		return false, nil
	}

	if pidRunning(pid) {
		matches, identityErr := s.serviceProcessIdentity(pid)
		if identityErr != nil {
			return false, fmt.Errorf("error identifying service PID %d: %w", pid, identityErr)
		}
		if matches {
			return true, nil
		}
		log.Warn().
			Int("pid", pid).
			Msg("service PID file points to live process that does not match service binary")
		return false, servicePIDConflictError(pid)
	}

	if rmErr := s.removePidFile(); rmErr != nil {
		log.Debug().Err(rmErr).Int("pid", pid).Msg("failed to remove stale service PID file")
	}
	return false, nil
}

func (s *Service) stopService() error {
	log.Info().Msgf("stopping service")

	err := s.stop()
	if err != nil {
		log.Error().Err(err).Msg("error stopping service")
		return err
	}

	err = s.removePidFile()
	if err != nil {
		log.Error().Err(err).Msgf("error removing pid file")
		return err
	}

	return nil
}

// serviceBinaryDir is where the service's own copy of the binary lives, and
// whether the platform chose it rather than it being DataDir.
func (s *Service) serviceBinaryDir() (dir string, custom bool) {
	if p, ok := s.pl.(platforms.ServiceBinaryDirProvider); ok {
		if dir := p.ServiceBinaryDir(); dir != "" {
			return dir, true
		}
	}
	return helpers.DataDir(s.pl), false
}

// errUntrustedBinaryDir is returned when the service binary directory could
// be changed by another user, who could then replace what the service runs.
var errUntrustedBinaryDir = errors.New("service binary directory is not private")

// ensurePrivateDir creates dir if needed and checks that only this user can
// change it. A platform's binary directory can sit in a shared place such as
// /tmp, where another user may have created it first.
func ensurePrivateDir(fs afero.Fs, dir string) error {
	if err := fs.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("error creating service binary directory: %w", err)
	}
	var info os.FileInfo
	var err error
	if lst, ok := fs.(afero.Lstater); ok {
		info, _, err = lst.LstatIfPossible(dir)
	} else {
		info, err = fs.Stat(dir)
	}
	if err != nil {
		return fmt.Errorf("error checking service binary directory: %w", err)
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("%w: %s is a symlink", errUntrustedBinaryDir, dir)
	case !info.IsDir():
		return fmt.Errorf("%w: %s is not a directory", errUntrustedBinaryDir, dir)
	case info.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("%w: %s is writable by others (%o)", errUntrustedBinaryDir, dir, info.Mode().Perm())
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%w: %s is owned by uid %d", errUntrustedBinaryDir, dir, st.Uid)
	}
	return nil
}

// prepareBinary keeps a persistent service binary cache in DataDir so the
// package-manager target can be replaced while the daemon is running.
func (s *Service) prepareBinary(binPath string) (string, error) {
	started := time.Now()
	fs := s.filesystem()
	dataDir, custom := s.serviceBinaryDir()
	if custom {
		if err := ensurePrivateDir(fs, dataDir); err != nil {
			return "", err
		}
	} else if err := fs.MkdirAll(dataDir, 0o750); err != nil {
		return "", fmt.Errorf("error creating data directory: %w", err)
	}

	sourceInfo, err := fs.Stat(binPath)
	if err != nil {
		return "", fmt.Errorf("error statting binary: %w", err)
	}
	sourceChangeTimeNS := fileChangeTimeNS(sourceInfo)

	manifest, manifestErr := readServiceBinaryManifest(fs, dataDir)
	if manifestErr != nil && !errors.Is(manifestErr, os.ErrNotExist) {
		log.Debug().Err(manifestErr).Msg("error reading service binary manifest")
	}
	if manifest != nil {
		if servicePath, ok, cacheErr := s.cachedServiceBinaryFromManifest(
			binPath,
			sourceInfo,
			sourceChangeTimeNS,
			manifest,
			started,
			true,
		); cacheErr != nil {
			return "", cacheErr
		} else if ok {
			s.cleanupServiceBinaries(servicePath, "")
			return servicePath, nil
		}
	}

	hashStarted := time.Now()
	sourceHash, err := hashFileContent(fs, binPath)
	if err != nil {
		return "", err
	}
	log.Debug().
		Dur("duration", time.Since(hashStarted)).
		Str("hash", shortServiceHash(sourceHash)).
		Msg("hashed service source binary")
	servicePath := serviceCachePath(dataDir, binPath, sourceHash)

	if existingInfo, statErr := fs.Stat(servicePath); statErr != nil {
		if !errors.Is(statErr, os.ErrNotExist) {
			return "", fmt.Errorf("error checking service binary: %w", statErr)
		}
		copyErr := copyServiceBinary(fs, binPath, servicePath, mountWritesSync(dataDir))
		if copyErr != nil {
			return "", copyErr
		}
	} else if manifest.describesCachedCopy(sourceHash, servicePath, existingInfo) {
		// The source changed on disk but not in content, and the copy is the
		// one the manifest recorded. Hashing it again only costs the time a
		// launch from cache would have saved.
		if chmodErr := ensureServiceBinaryExecutable(fs, servicePath); chmodErr != nil {
			return "", chmodErr
		}
		log.Debug().Str("path", servicePath).Msg("using existing hashed service binary recorded in manifest")
	} else {
		cachedHash, hashErr := hashFileContent(fs, servicePath)
		if hashErr != nil {
			return "", hashErr
		}
		if cachedHash != sourceHash {
			copyErr := copyServiceBinary(fs, binPath, servicePath, mountWritesSync(dataDir))
			if copyErr != nil {
				return "", copyErr
			}
		} else {
			if chmodErr := ensureServiceBinaryExecutable(fs, servicePath); chmodErr != nil {
				return "", chmodErr
			}
			log.Debug().Str("path", servicePath).Msg("using existing hashed service binary")
		}
	}

	serviceInfo, err := fs.Stat(servicePath)
	if err != nil {
		return "", fmt.Errorf("error statting service binary: %w", err)
	}

	newManifest := serviceBinaryManifest{
		SourcePath:          binPath,
		SourceSize:          sourceInfo.Size(),
		SourceModTimeNS:     sourceInfo.ModTime().UnixNano(),
		SourceChangeTimeNS:  sourceChangeTimeNS,
		SourceHash:          sourceHash,
		ServicePath:         servicePath,
		ServiceSize:         serviceInfo.Size(),
		ServiceModTimeNS:    serviceInfo.ModTime().UnixNano(),
		ServiceChangeTimeNS: fileChangeTimeNS(serviceInfo),
	}
	manifestWriteErr := writeServiceBinaryManifest(fs, dataDir, &newManifest)
	if manifestWriteErr != nil {
		return "", manifestWriteErr
	}

	previousPath := ""
	if manifest != nil {
		previousPath = manifest.ServicePath
	}
	s.cleanupServiceBinaries(servicePath, previousPath)

	log.Debug().Str("path", servicePath).Dur("duration", time.Since(started)).Msg("prepared service binary")
	return servicePath, nil
}

func (s *Service) cachedServiceBinaryFromManifest(
	binPath string,
	sourceInfo os.FileInfo,
	sourceChangeTimeNS int64,
	manifest *serviceBinaryManifest,
	started time.Time,
	launchValidation bool,
) (path string, ok bool, err error) {
	if manifest == nil || !manifest.matchesSourceMetadata(binPath, sourceInfo, sourceChangeTimeNS) {
		return "", false, nil
	}

	fs := s.filesystem()
	dataDir, _ := s.serviceBinaryDir()
	servicePath := serviceCachePath(dataDir, binPath, manifest.SourceHash)
	if filepath.Clean(manifest.ServicePath) != filepath.Clean(servicePath) ||
		!serviceCachePathValid(manifest.ServicePath, dataDir) {
		return "", false, nil
	}

	cachedInfo, statErr := fs.Stat(manifest.ServicePath)
	metadataMatches := false
	if statErr == nil {
		metadataMatches = manifest.matchesServiceMetadata(cachedInfo)
		if launchValidation {
			metadataMatches = manifest.matchesServiceMetadataForLaunch(cachedInfo)
		}
	}
	switch {
	case statErr == nil && metadataMatches:
		if chmodErr := ensureServiceBinaryExecutable(fs, manifest.ServicePath); chmodErr != nil {
			return "", false, chmodErr
		}
		log.Debug().
			Str("path", manifest.ServicePath).
			Dur("duration", time.Since(started)).
			Msg("using cached service binary from manifest")
		return manifest.ServicePath, true, nil
	case statErr != nil && !errors.Is(statErr, os.ErrNotExist):
		log.Debug().Err(statErr).Str("path", manifest.ServicePath).Msg("error checking cached service binary")
	case statErr == nil:
		log.Debug().
			Str("path", manifest.ServicePath).
			Int64("cachedSize", cachedInfo.Size()).
			Int64("cachedModTimeNs", cachedInfo.ModTime().UnixNano()).
			Int64("cachedChangeTimeNs", fileChangeTimeNS(cachedInfo)).
			Int64("manifestSize", manifest.ServiceSize).
			Int64("manifestModTimeNs", manifest.ServiceModTimeNS).
			Int64("manifestChangeTimeNs", manifest.ServiceChangeTimeNS).
			Msg("cached service binary metadata mismatch")
	}

	return "", false, nil
}

func ensureServiceBinaryExecutable(fs afero.Fs, servicePath string) error {
	if err := fs.Chmod(servicePath, 0o700); err != nil {
		return fmt.Errorf("error setting service binary permissions: %w", err)
	}
	return nil
}

// copyServiceBinary copies the launcher to servicePath through a temporary
// file. syncWrites says the destination is mounted sync; see mountWritesSync.
func copyServiceBinary(fs afero.Fs, binPath, servicePath string, syncWrites bool) error {
	ext := filepath.Ext(binPath)
	name := strings.TrimSuffix(filepath.Base(binPath), ext)

	binFile, err := fs.Open(binPath)
	if err != nil {
		return fmt.Errorf("error opening binary: %w", err)
	}
	defer func() { _ = binFile.Close() }()

	tmpFile, err := afero.TempFile(fs, filepath.Dir(servicePath), name+".*.tmp")
	if err != nil {
		return fmt.Errorf("error creating temporary service binary: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() { _ = fs.Remove(tmpPath) }()
	defer func() { _ = tmpFile.Close() }()

	chmodErr := fs.Chmod(tmpPath, 0o700)
	if chmodErr != nil {
		return fmt.Errorf("error setting service binary permissions: %w", chmodErr)
	}

	// MiSTer mounts its SD card sync, so every write call is flushed on its
	// own along with the file's allocation and size. io.Copy hands the copy to
	// the kernel, which writes a 50 MB binary 64 KiB at a time there; a few
	// large writes flush the same data in far fewer rounds. Elsewhere the
	// kernel's copy is the faster one.
	if syncWrites {
		buf := make([]byte, serviceBinaryCopyChunk)
		_, err = io.CopyBuffer(writerOnly{tmpFile}, readerOnly{binFile}, buf)
	} else {
		_, err = io.Copy(tmpFile, binFile)
	}
	if err != nil {
		return fmt.Errorf("error copying binary: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("error closing service binary: %w", err)
	}
	if err := fs.Rename(tmpPath, servicePath); err != nil {
		return fmt.Errorf("error replacing service binary: %w", err)
	}

	return nil
}

// writerOnly and readerOnly hide a file's ReadFrom and WriteTo, so io.CopyBuffer
// copies through its buffer instead of handing the copy to the kernel.
type writerOnly struct{ io.Writer }

type readerOnly struct{ io.Reader }

// cleanupServiceBinary is retained for older call paths. Cached service
// binaries are pruned by prepareBinary so normal restarts can reuse them.
func (*Service) cleanupServiceBinary() {
}

func readServiceBinaryManifest(fs afero.Fs, dataDir string) (*serviceBinaryManifest, error) {
	path := filepath.Join(dataDir, serviceManifestName)
	data, err := afero.ReadFile(fs, path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, fmt.Errorf("error reading service binary manifest: %w", err)
	}

	var manifest serviceBinaryManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("error parsing service binary manifest: %w", err)
	}
	return &manifest, nil
}

func writeServiceBinaryManifest(fs afero.Fs, dataDir string, manifest *serviceBinaryManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("error encoding service binary manifest: %w", err)
	}
	data = append(data, '\n')

	manifestPath := filepath.Join(dataDir, serviceManifestName)
	tmpFile, err := afero.TempFile(fs, dataDir, serviceManifestName+".*.tmp")
	if err != nil {
		return fmt.Errorf("error creating temporary service binary manifest: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() { _ = fs.Remove(tmpPath) }()
	defer func() { _ = tmpFile.Close() }()

	if _, err := tmpFile.Write(data); err != nil {
		return fmt.Errorf("error writing service binary manifest: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("error closing service binary manifest: %w", err)
	}
	if err := fs.Rename(tmpPath, manifestPath); err != nil {
		return fmt.Errorf("error replacing service binary manifest: %w", err)
	}
	return nil
}

func (m *serviceBinaryManifest) matchesSourceMetadata(binPath string, info os.FileInfo, changeTimeNS int64) bool {
	return m.SourcePath == binPath &&
		m.SourceSize == info.Size() &&
		m.SourceModTimeNS == info.ModTime().UnixNano() &&
		m.SourceChangeTimeNS != 0 &&
		sourceChangeTimeMatches(m.SourceChangeTimeNS, info.ModTime().UnixNano(), changeTimeNS) &&
		m.SourceHash != "" &&
		m.ServicePath != ""
}

// sourceChangeTimeMatches compares the recorded change time with the one seen
// now. exFAT and FAT store no change time: while the inode is cached the
// kernel tracks one, but once it is read back from disk, after a remount or a
// reboot, ctime is set to mtime. The manifest written on the first start after
// an update holds the cached value, so a strict comparison misses on every
// boot that follows. A change time equal to the matching mtime is what such a
// filesystem reports. A filesystem that does store it cannot be made to show
// that for a replaced file: setting the old mtime on it moves ctime to now.
func sourceChangeTimeMatches(recordedNS, modTimeNS, observedNS int64) bool {
	return recordedNS == observedNS || (observedNS != 0 && observedNS == modTimeNS)
}

// describesCachedCopy reports whether the manifest was written for the cached
// copy at servicePath of a source with this content hash, and the copy still
// has the size and mtime recorded then. That is the same check a launch from
// the manifest relies on.
func (m *serviceBinaryManifest) describesCachedCopy(sourceHash, servicePath string, info os.FileInfo) bool {
	return m != nil &&
		m.SourceHash != "" &&
		m.SourceHash == sourceHash &&
		m.ServiceModTimeNS != 0 &&
		filepath.Clean(m.ServicePath) == filepath.Clean(servicePath) &&
		m.matchesServiceMetadataForLaunch(info)
}

func (m *serviceBinaryManifest) matchesServiceMetadata(info os.FileInfo) bool {
	return m.ServiceSize == info.Size() &&
		m.ServiceModTimeNS == info.ModTime().UnixNano() &&
		m.ServiceChangeTimeNS != 0 &&
		m.ServiceChangeTimeNS == fileChangeTimeNS(info)
}

func (m *serviceBinaryManifest) matchesServiceMetadataForLaunch(info os.FileInfo) bool {
	if info == nil || m.ServiceSize != info.Size() {
		return false
	}
	return m.ServiceModTimeNS == 0 || m.ServiceModTimeNS == info.ModTime().UnixNano()
}

func fileChangeTimeNS(info os.FileInfo) int64 {
	if info == nil || info.Sys() == nil {
		return 0
	}

	sys := reflect.ValueOf(info.Sys())
	if sys.Kind() == reflect.Pointer {
		sys = sys.Elem()
	}
	if !sys.IsValid() || sys.Kind() != reflect.Struct {
		return 0
	}

	for _, name := range []string{"Ctim", "Ctimespec"} {
		if ns := timespecFieldNS(sys.FieldByName(name)); ns != 0 {
			return ns
		}
	}
	return 0
}

func timespecFieldNS(field reflect.Value) int64 {
	if !field.IsValid() || field.Kind() != reflect.Struct {
		return 0
	}
	sec := field.FieldByName("Sec")
	nsec := field.FieldByName("Nsec")
	if !sec.IsValid() || !nsec.IsValid() || !sec.CanInt() || !nsec.CanInt() {
		return 0
	}
	return sec.Int()*int64(time.Second) + nsec.Int()
}

func serviceCachePath(dataDir, binPath, sourceHash string) string {
	ext := ""
	if filepath.Ext(binPath) == ".sh" {
		ext = ".sh"
	}
	return filepath.Join(dataDir, "zaparoo."+shortServiceHash(sourceHash)+ext)
}

func shortServiceHash(sourceHash string) string {
	if len(sourceHash) <= serviceHashLength {
		return sourceHash
	}
	return sourceHash[:serviceHashLength]
}

// hashFileContent fingerprints a file with xxHash64 for the local
// service-binary cache. This hash is not security-relevant: the cache
// is written and read by this daemon process against local files, so
// strength against an adversary is moot. xxHash64 is ~50x faster than
// SHA-256 in pure Go on Cortex-A9 (MiSTer), which dominates this code
// path on the ~50 MB service binary. The 16-hex output is intentionally
// the same width as the previous SHA-256 truncation, so the manifest
// format and cache filenames are unchanged.
func hashFileContent(fs afero.Fs, path string) (string, error) {
	file, err := fs.Open(path)
	if err != nil {
		return "", fmt.Errorf("error opening binary for hash: %w", err)
	}
	defer func() { _ = file.Close() }()

	h := xxhash.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", fmt.Errorf("error hashing binary: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func serviceCachePathValid(path, dataDir string) bool {
	if path == "" {
		return false
	}
	cleanDataDir := filepath.Clean(dataDir)
	cleanPath := filepath.Clean(path)
	rel, err := filepath.Rel(cleanDataDir, cleanPath)
	if err != nil || rel == "." || filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") {
		return false
	}
	return filepath.Dir(rel) == "." && isServiceCacheFilename(filepath.Base(rel))
}

func isServiceCacheFilename(name string) bool {
	if name == "" || strings.Contains(name, string(filepath.Separator)) {
		return false
	}
	if name == "zaparoo.service" || name == "zaparoo.service.sh" {
		return true
	}

	const prefix = "zaparoo."
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	hash := strings.TrimPrefix(name, prefix)
	if strings.HasSuffix(hash, ".sh") {
		hash = strings.TrimSuffix(hash, ".sh")
	} else if strings.Contains(hash, ".") {
		return false
	}
	if len(hash) != serviceHashLength {
		return false
	}
	for _, c := range hash {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (s *Service) cleanupServiceBinaries(currentPath, previousPath string) {
	fs := s.filesystem()
	dataDir, _ := s.serviceBinaryDir()
	entries, err := afero.ReadDir(fs, dataDir)
	if err != nil {
		log.Debug().Err(err).Msg("error reading service binary cache directory")
		return
	}

	keep := map[string]struct{}{}
	for _, path := range []string{currentPath, previousPath} {
		if serviceCachePathValid(path, dataDir) {
			keep[filepath.Clean(path)] = struct{}{}
		}
	}

	candidates := make([]os.FileInfo, 0)
	for _, entry := range entries {
		if entry.IsDir() || !isServiceCacheFilename(entry.Name()) {
			continue
		}
		candidates = append(candidates, entry)
	}

	for len(keep) < serviceCopiesToKeep {
		newestPath := newestUnkeptServiceBinary(dataDir, candidates, keep)
		if newestPath == "" {
			break
		}
		keep[newestPath] = struct{}{}
	}

	for _, info := range candidates {
		path := filepath.Join(dataDir, info.Name())
		cleanPath := filepath.Clean(path)
		if _, ok := keep[cleanPath]; ok {
			continue
		}
		if s.isRunningServiceBinary(cleanPath) {
			log.Debug().Str("path", cleanPath).Msg("skipping cleanup of running service binary")
			continue
		}
		if err := fs.Remove(cleanPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Debug().Err(err).Str("path", cleanPath).Msg("error removing stale service binary")
		}
	}
}

func newestUnkeptServiceBinary(dataDir string, candidates []os.FileInfo, keep map[string]struct{}) string {
	newestPath := ""
	var newestModTime time.Time
	for _, info := range candidates {
		path := filepath.Clean(filepath.Join(dataDir, info.Name()))
		if _, ok := keep[path]; ok {
			continue
		}
		if newestPath == "" || info.ModTime().After(newestModTime) {
			newestPath = path
			newestModTime = info.ModTime()
		}
	}
	return newestPath
}

func (s *Service) isRunningServiceBinary(path string) bool {
	pid, err := s.Pid()
	if err != nil || pid <= 0 || runtime.GOOS != "linux" {
		return false
	}
	cleanPath := filepath.Clean(path)
	exePath, err := os.Readlink(filepath.Join(procDir(), strconv.Itoa(pid), "exe"))
	if err == nil && filepath.Clean(exePath) == cleanPath {
		return true
	}

	cmdlinePath := filepath.Join(procDir(), strconv.Itoa(pid), "cmdline")
	cmdline, err := os.ReadFile(cmdlinePath) //nolint:gosec // reads process status for service management
	if err != nil {
		return false
	}
	for _, arg := range strings.Split(string(cmdline), "\x00") {
		if filepath.Clean(arg) == cleanPath {
			return true
		}
	}
	return false
}

// filesEqual reports whether the files at pathA and pathB have identical
// contents. Returns false (not an error) if pathB does not exist. A size
// comparison is performed first as a fast pre-filter before streaming.
func filesEqual(pathA, pathB string) (bool, error) {
	infoA, err := os.Stat(pathA) //nolint:gosec // G703: paths from os.Executable() and internal DataDir
	if err != nil {
		return false, fmt.Errorf("error statting source: %w", err)
	}

	infoB, err := os.Stat(pathB) //nolint:gosec // G703: paths from os.Executable() and internal DataDir
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("error statting destination: %w", err)
	}

	if infoA.Size() != infoB.Size() {
		return false, nil
	}

	//nolint:gosec // G304: paths from os.Executable() and internal DataDir
	fa, err := os.Open(pathA)
	if err != nil {
		return false, fmt.Errorf("error opening source: %w", err)
	}
	defer func() { _ = fa.Close() }()

	//nolint:gosec // G304: paths from os.Executable() and internal DataDir
	fb, err := os.Open(pathB)
	if err != nil {
		return false, fmt.Errorf("error opening destination: %w", err)
	}
	defer func() { _ = fb.Close() }()

	bufA := make([]byte, 32*1024)
	bufB := make([]byte, 32*1024)
	for {
		nA, errA := fa.Read(bufA)
		nB, errB := fb.Read(bufB)

		if !bytes.Equal(bufA[:nA], bufB[:nB]) {
			return false, nil
		}

		if errA == io.EOF && errB == io.EOF {
			return true, nil
		}
		if errA != nil {
			return false, fmt.Errorf("error reading source: %w", errA)
		}
		if errB != nil {
			return false, fmt.Errorf("error reading destination: %w", errB)
		}
	}
}

// Set up signal handler to stop service on SIGINT or SIGTERM.
// Exits the application on signal.
func (s *Service) setupStopService() {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigs

		err := s.stopService()
		if err != nil {
			os.Exit(1)
		}

		os.Exit(0)
	}()
}

// Starts the service and blocks until the service is stopped.
func (s *Service) startService() {
	running, err := s.Running()
	if err != nil {
		log.Error().Err(err).Msg("service PID file conflict")
		os.Exit(1)
	}
	if running {
		log.Error().Msg("service already running")
		os.Exit(1)
	}

	log.Info().Msg("starting service")

	err = s.createPidFile()
	if err != nil {
		log.Error().Err(err).Msg("error creating pid file")
		os.Exit(1)
	}

	err = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 1)
	if err != nil {
		log.Error().Err(err).Msg("error setting nice level")
	}

	result, err := s.start()
	if err != nil {
		log.WithLevel(api.StartupFailureLevel(err)).Err(err).Msg("error starting service")

		if pidErr := s.removePidFile(); pidErr != nil {
			log.Error().Err(pidErr).Msg("error removing pid file")
		}

		// The previous version is back on disk but this process is still the
		// image that failed, and on these platforms nothing would start the
		// restored one. Re-exec instead of exiting: restartServiceBinary
		// re-prepares the binary from the source path, which is where the
		// rollback put it.
		if errors.Is(err, updater.ErrRolledBack) {
			targetPath, ok := updater.RollbackTargetPath(err)
			if !ok {
				log.Error().Err(err).Msg("rollback result did not include restored binary path")
			} else {
				execErr := s.restartServiceBinary(targetPath)
				log.Error().Err(execErr).Msg("failed to re-exec after rolling back an update")
			}
		}

		os.Exit(1)
	}

	s.setupStopService()
	s.stop = result.Stop
	s.done = result.Done

	if !s.daemon {
		if stopErr := s.stopService(); stopErr != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	<-result.Done
	log.Info().Msg("service shut down internally")

	err = s.removePidFile()
	if err != nil {
		log.Error().Err(err).Msg("error removing pid file")
	}

	if result.RestartRequested != nil && result.RestartRequested() {
		execErr := s.restartServiceBinary("")
		log.Error().Err(execErr).Msg("failed to re-exec for restart")
		os.Exit(1)
	}

	os.Exit(0)
}

func (s *Service) restartServiceBinary(sourcePath string) error {
	cfg, err := s.restartExecConfig(sourcePath, os.Args, os.Environ())
	if err != nil {
		return err
	}

	log.Info().
		Str("binary", cfg.serviceBin).
		Str("source", cfg.binPath).
		Strs("args", os.Args).
		Msg("restart requested, re-executing service binary")

	//nolint:gosec // Safe: serviceBin is prepared from os.Executable() or ZAPAROO_APP.
	err = syscall.Exec(cfg.serviceBin, cfg.args, cfg.env)
	return fmt.Errorf("exec failed: %w", err)
}

func (s *Service) restartExecConfig(
	sourcePath string,
	args []string,
	env []string,
) (restartExecConfig, error) {
	binPath := sourcePath
	if binPath == "" {
		var err error
		binPath, err = serviceSourceBinaryPath()
		if err != nil {
			return restartExecConfig{}, err
		}
	}
	serviceBin, err := s.prepareBinary(binPath)
	if err != nil {
		return restartExecConfig{}, err
	}
	log.Debug().Str("path", serviceBin).Msg("selected service binary for restart exec")
	return restartExecConfig{
		serviceBin: serviceBin,
		binPath:    binPath,
		args:       serviceExecArgs(serviceBin, args),
		env:        serviceExecEnv(env, binPath),
	}, nil
}

func serviceSourceBinaryPath() (string, error) {
	if appPath := os.Getenv(config.AppEnv); appPath != "" {
		return appPath, nil
	}
	exePath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("error getting absolute binary path: %w", err)
	}
	return exePath, nil
}

func serviceExecEnv(env []string, appPath string) []string {
	appEnv := fmt.Sprintf("%s=%s", config.AppEnv, appPath)
	for i, value := range env {
		if strings.HasPrefix(value, config.AppEnv+"=") {
			env[i] = appEnv
			return env
		}
	}
	return append(env, appEnv)
}

func serviceExecArgs(serviceBin string, args []string) []string {
	if len(args) == 0 {
		return []string{serviceBin}
	}
	execArgs := append([]string(nil), args...)
	execArgs[0] = serviceBin
	return execArgs
}

// acquireStartGate serializes Service.Start invocations across processes via
// a file lock. Concurrent wrappers (e.g. the launcher's invocation racing the
// MiSTer integration shell file) block here until the previous one finishes
// its check-and-start sequence, so only one of them actually exec's the
// service binary; the rest see Running()==true and exit fast.
func (s *Service) acquireStartGate() (func(), error) {
	lockPath := filepath.Join(s.pl.Settings().TempDir, startGateLockFile)
	//nolint:gosec // lock path is derived from configured temp directory.
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening start gate lock: %w", err)
	}
	//nolint:gosec // File descriptor fits in int on supported platforms.
	if flockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); flockErr != nil {
		_ = f.Close()
		return nil, fmt.Errorf("acquiring start gate lock: %w", flockErr)
	}
	return func() {
		//nolint:gosec // File descriptor fits in int on supported platforms.
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// waitForServicePidFile blocks until the spawned service writes its pidfile
// or expectedPID dies. Holding the gate until the pidfile exists guarantees
// the next wrapper invocation can see the running service via Running().
//
// createPidFile opens with O_CREATE|O_EXCL then writes the PID in a separate
// syscall, so reads here can see the file with 0 bytes (Atoi parse error) or
// — if a previous run's pidfile survived a crash — a different PID. Both are
// indistinguishable from a transient race at first sight, so we keep polling
// until the deadline rather than failing fast on a misleading error. Real
// failures (target process gone, deadline elapsed) still surface promptly.
func (s *Service) waitForServicePidFile(expectedPID int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastTransientErr error
	for {
		pid, err := s.Pid()
		switch {
		case err != nil && errors.Is(err, strconv.ErrSyntax):
			// Empty/partial pidfile mid-write — keep polling.
			lastTransientErr = err
		case err != nil:
			return fmt.Errorf("checking service pidfile: %w", err)
		case pid == expectedPID:
			if !pidRunning(expectedPID) {
				return fmt.Errorf("service process %d exited after writing pidfile", expectedPID)
			}
			if !s.pidMatchesService(expectedPID) {
				return fmt.Errorf("service process %d does not match the Zaparoo service binary", expectedPID)
			}
			return nil
		case pid != 0:
			// Stale pidfile from a prior crash, or mid-write race. Keep
			// polling: O_EXCL means the running service couldn't have
			// created the file, so it must converge or expectedPID will
			// die first.
			lastTransientErr = fmt.Errorf("pidfile contains PID %d, expected %d", pid, expectedPID)
		}
		if !pidRunning(expectedPID) {
			return fmt.Errorf("service process %d exited before writing pidfile", expectedPID)
		}
		if time.Now().After(deadline) {
			if lastTransientErr != nil {
				return fmt.Errorf("service did not write pidfile within %s: %w", timeout, lastTransientErr)
			}
			return fmt.Errorf("service did not write pidfile within %s", timeout)
		}
		time.Sleep(servicePidFilePollInterval)
	}
}

// maxServiceStderrSize is the size past which the next start moves the
// service stderr capture aside instead of appending to it.
const maxServiceStderrSize = 1 << 20

// openServiceStderr opens the file the service process's stdout and stderr are
// pointed at. It appends and stamps each start, because the interesting case is
// a service that keeps dying and the previous crash is worth keeping. It lives
// in LogDir so the log-download and upload paths can ship it with the log.
// Outside MiSTer LogDir is persistent storage, so once the file passes
// maxServiceStderrSize it is moved over the single previous generation.
func (s *Service) openServiceStderr() (*os.File, error) {
	logDir := s.pl.Settings().LogDir
	if logDir == "" {
		// filepath.Join would yield a bare filename and the capture would land
		// in whatever directory the service happened to start from.
		return nil, errors.New("no log directory configured")
	}
	path := filepath.Join(logDir, config.StderrFile)
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() > maxServiceStderrSize {
		// On failure keep appending: losing the cap is better than losing the
		// crash output the file holds.
		if err := os.Rename(path, filepath.Join(logDir, config.StderrPreviousFile)); err != nil {
			log.Warn().Err(err).Msg("error rotating service stderr file")
		}
	}
	//nolint:gosec // Path is derived from the configured temp directory and fixed filename.
	f, err := os.OpenFile(
		path,
		os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW,
		0o600,
	)
	if err != nil {
		return nil, fmt.Errorf("error opening service stderr file: %w", err)
	}
	if _, err := fmt.Fprintf(f, "=== service start %s ===\n",
		time.Now().Format(time.RFC3339)); err != nil {
		log.Debug().Err(err).Msg("error stamping service stderr file")
	}
	return f, nil
}

// Start a new service daemon in the background. If the service is already
// running (started by a peer wrapper invocation), Start returns nil without
// re-doing prep work.
func (s *Service) Start() error {
	started := time.Now()

	release, err := s.acquireStartGate()
	if err != nil {
		return err
	}
	defer release()

	running, err := s.Running()
	var conflict *servicePIDMismatchError
	if errors.As(err, &conflict) {
		// Only Start may recover a confirmed foreign PID, under the same gate
		// that protects PID publication. Never signal the unrelated process.
		pid, pidErr := s.Pid()
		if pidErr != nil {
			return pidErr
		}
		if pid != conflict.pid {
			return errors.New("service PID changed during start")
		}
		if removeErr := s.removePidFile(); removeErr != nil {
			return removeErr
		}
		log.Warn().Int("pid", pid).Msg("removed stale service PID file without signaling unrelated process")
		err = nil
	}
	if errors.Is(err, ErrUnreadablePIDFile) {
		// The file names no process, so there is nothing to signal. Under the
		// gate no start of ours can be midway through writing it.
		if removeErr := s.removePidFile(); removeErr != nil {
			return removeErr
		}
		log.Warn().Err(err).Msg("removed unreadable service PID file")
		err = nil
	}
	if err != nil {
		return err
	}
	if running {
		pid, _ := s.Pid()
		log.Info().Int("pid", pid).Msg("service already running, exiting")
		return nil
	}

	binPath, err := serviceSourceBinaryPath()
	if err != nil {
		return err
	}

	prepareStarted := time.Now()
	serviceBin, err := s.prepareBinary(binPath)
	if err != nil {
		return err
	}
	log.Debug().
		Str("path", serviceBin).
		Dur("duration", time.Since(prepareStarted)).
		Msg("service binary prepared")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	//nolint:gosec // Safe: executes copy of current binary for service restart
	cmd := exec.CommandContext(ctx, serviceBin, "-service", "exec")
	cmd.Env = serviceExecEnv(os.Environ(), binPath)

	// Detach from parent: create new session
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}

	// Without this the service's stdout and stderr go to /dev/null, so a panic
	// or a Go runtime fatal error leaves no trace at all: the process
	// disappears and core.log simply stops mid-session, which is
	// indistinguishable from a clean exit that forgot to log. Nothing routine
	// is written here, so the file stays empty unless something goes wrong.
	stderrFile, stderrErr := s.openServiceStderr()
	if stderrErr != nil {
		log.Warn().Err(stderrErr).Msg("service stderr will not be captured")
	} else {
		defer func() {
			if closeErr := stderrFile.Close(); closeErr != nil {
				log.Debug().Err(closeErr).Msg("error closing service stderr file")
			}
		}()
		cmd.Stdout = stderrFile
		cmd.Stderr = stderrFile
	}

	// point new binary to existing config file
	configPath := filepath.Join(helpers.ConfigDir(s.pl), config.CfgFile)

	if _, statErr := os.Stat(configPath); statErr == nil {
		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", config.CfgEnv, configPath))
	}

	cmdStarted := time.Now()
	err = cmd.Start()
	if err != nil {
		return fmt.Errorf("error starting service: %w", err)
	}
	pid := cmd.Process.Pid
	log.Debug().
		Int("pid", pid).
		Dur("duration", time.Since(cmdStarted)).
		Msg("service process start command completed")

	err = cmd.Process.Release()
	if err != nil {
		return fmt.Errorf("error releasing service process: %w", err)
	}

	if waitErr := s.waitForServicePidFile(pid, servicePidFileWaitTimeout); waitErr != nil {
		return fmt.Errorf("service process %d did not become ready: %w", pid, waitErr)
	}

	log.Info().Int("pid", pid).Dur("duration", time.Since(started)).Msg("service process started")
	return nil
}

// Stop the service daemon.
func (s *Service) Stop() error {
	pid, err := s.Pid()
	if err != nil {
		return err
	}
	if pid == 0 {
		return errors.New("service not running")
	}
	if !pidRunning(pid) {
		return s.removePidFile()
	}
	if !s.pidMatchesService(pid) {
		return fmt.Errorf("refusing to stop PID %d because it does not match the Zaparoo service binary", pid)
	}

	process, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("failed to find process: %w", err)
	}

	if err := stopProcess(process, pid, func(timeout time.Duration) error {
		return s.waitForServiceExit(pid, timeout)
	}); err != nil {
		return err
	}

	if err := s.removePidFile(); err != nil {
		return err
	}
	return waitForAPIPortRelease(s.cfg, servicePortReleaseTimeout, serviceStopPollInterval)
}

func (s *Service) waitForServiceExit(pid int, timeout time.Duration) error {
	pidPath := filepath.Join(s.pl.Settings().TempDir, config.PidFile)
	return waitForPIDExit(pid, timeout, serviceStopPollInterval, func(pid int) bool {
		if _, err := os.Stat(pidPath); errors.Is(err, os.ErrNotExist) {
			return false
		}
		return pidRunning(pid)
	})
}

func stopProcess(process *os.Process, pid int, wait processWaitFunc) error {
	if process == nil {
		return errors.New("process is nil")
	}

	if err := signalProcess(process, pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return fmt.Errorf("failed to send SIGTERM to process %d: %w", pid, err)
	}

	stopErr := wait(serviceStopTimeout)
	if stopErr == nil {
		return nil
	}
	log.Warn().Err(stopErr).Int("pid", pid).Msg("process did not stop after SIGTERM, sending SIGKILL")

	if err := signalProcess(process, pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("failed to send SIGKILL to process %d: %w", pid, err)
	}
	return wait(serviceKillTimeout)
}

func signalProcess(process *os.Process, pid int, sig syscall.Signal) error {
	if pid > 0 {
		if err := syscall.Kill(-pid, sig); err == nil {
			return nil
		} else if errors.Is(err, syscall.EPERM) {
			log.Debug().Err(err).Int("pid", pid).Msg("failed to signal process group, falling back to process signal")
		} else if !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("failed to signal process group %d: %w", pid, err)
		}
	}
	if err := process.Signal(sig); err != nil {
		return fmt.Errorf("failed to signal process %d: %w", pid, err)
	}
	return nil
}

func pidRunning(pid int) bool {
	if pid <= 0 {
		return false
	}

	err := syscall.Kill(pid, syscall.Signal(0))
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	return !pidIsZombie(pid)
}

func pidIsZombie(pid int) bool {
	statPath := filepath.Join(procDir(), strconv.Itoa(pid), "stat")
	data, err := os.ReadFile(statPath) //nolint:gosec // reads process status for service management
	if err != nil {
		return false
	}

	fieldsStart := strings.LastIndexByte(string(data), ')')
	if fieldsStart == -1 || fieldsStart+2 >= len(data) {
		return false
	}
	return data[fieldsStart+2] == 'Z'
}

func (s *Service) pidMatchesService(pid int) bool {
	matches, _ := s.serviceProcessIdentity(pid)
	return matches
}

// Unknown identity must not be treated as a confirmed PID reuse: removing its
// PID file could let Start create a second service when procfs is inaccessible.
func (s *Service) serviceProcessIdentity(pid int) (bool, error) {
	if runtime.GOOS != "linux" {
		return true, nil
	}

	dataDir, _ := s.serviceBinaryDir()
	exePath, exeErr := os.Readlink(filepath.Join(procDir(), strconv.Itoa(pid), "exe"))
	exePath = strings.TrimSuffix(exePath, " (deleted)")
	if exeErr == nil && pathLooksLikeServiceBinary(exePath, dataDir) {
		return true, nil
	}

	cmdlinePath := filepath.Join(procDir(), strconv.Itoa(pid), "cmdline")
	cmdline, err := os.ReadFile(cmdlinePath) //nolint:gosec // reads process status for service management
	if err != nil {
		return false, fmt.Errorf("reading process command line: %w", err)
	}
	if exeErr != nil {
		return false, fmt.Errorf("reading process executable: %w", exeErr)
	}
	return serviceScriptIdentity(exePath, cmdline, dataDir), nil
}

func serviceScriptIdentity(exePath string, cmdline []byte, dataDir string) bool {
	// A data argument to cat/tail/etc. is not service identity, so only a known
	// interpreter can vouch for a shell-backed cache.
	switch filepath.Base(exePath) {
	case "sh", "bash", "dash", "ash", "busybox", "ksh", "zsh":
	default:
		return false
	}
	// The kernel places the script after any shebang option, so the interpreted
	// script is the first argument that is not a flag. Misreading it as foreign
	// would let Start delete a live service's PID file and start a second one.
	for _, arg := range strings.Split(string(cmdline), "\x00")[1:] {
		if arg == "-c" || arg == "-s" {
			// The program text comes from the next argument or stdin, so a
			// matching path after this point is data rather than the script.
			return false
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return pathLooksLikeServiceBinary(arg, dataDir)
	}
	return false
}

func procDir() string {
	return string(filepath.Separator) + "proc"
}

func pathLooksLikeServiceBinary(path, dataDir string) bool {
	return serviceCachePathValid(path, dataDir)
}

func waitForPIDExit(
	pid int,
	timeout time.Duration,
	pollInterval time.Duration,
	isRunning func(int) bool,
) error {
	if pid <= 0 {
		return nil
	}

	deadline := time.Now().Add(timeout)
	for isRunning(pid) {
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout waiting for process %d to stop", pid)
		}
		time.Sleep(pollInterval)
	}

	return nil
}

// apiPortHeld reports whether something is still listening on addr.
//
// Only a refusal is evidence the port was released. A dial that gets no answer
// in time proves nothing, and it happens to a port that is very much still held
// whenever the machine is loaded, so a timeout counts as held and the caller
// keeps waiting. Any other error means the address cannot be reached at all — an
// IPv6 loopback on a host without one, say — and a port nothing can reach is not
// one worth waiting for.
func apiPortHeld(addr string, probeTimeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()

	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err == nil {
		_ = conn.Close()
		return true
	}

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func waitForAPIPortRelease(cfg *config.Instance, timeout, pollInterval time.Duration) error {
	return waitForPortRelease(cfg, timeout, pollInterval, apiPortHeld)
}

// waitForPortRelease polls held until no API address is held or timeout passes.
// Each probe is given no longer than the time left before the deadline.
func waitForPortRelease(
	cfg *config.Instance,
	timeout, pollInterval time.Duration,
	held func(addr string, probeTimeout time.Duration) bool,
) error {
	if cfg == nil || cfg.APIPort() == 0 {
		return nil
	}

	addrs := apiDialAddresses(cfg)
	deadline := time.Now().Add(timeout)
	for {
		probeTimeout := min(apiPortProbeTimeout, max(time.Until(deadline), apiPortMinProbeTimeout))

		stillHeld := false
		for _, addr := range addrs {
			if held(addr, probeTimeout) {
				stillHeld = true
				break
			}
		}
		if !stillHeld {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("timeout waiting for API port %s to release", strings.Join(addrs, ", "))
		}
		time.Sleep(pollInterval)
	}
}

func newCommandWaiter(cmd *exec.Cmd) *commandWaiter {
	return &commandWaiter{
		cmd:  cmd,
		done: make(chan error, 1),
	}
}

func (w *commandWaiter) wait(timeout time.Duration) error {
	w.once.Do(func() {
		go func() { w.done <- w.cmd.Wait() }()
	})

	select {
	case err := <-w.done:
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				return nil
			}
			return err
		}
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("timeout waiting for process %d to stop", w.cmd.Process.Pid)
	}
}

func apiDialAddresses(cfg *config.Instance) []string {
	host, port, err := net.SplitHostPort(cfg.APIListen())
	if err != nil {
		return []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.APIPort()))}
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		return []string{net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("::1", port)}
	}
	return []string{net.JoinHostPort(host, port)}
}

// Restart is intentionally idempotent: if Running reports no live PID, Stop and
// waitForPIDExit are skipped and Start is called directly. When a PID is still
// active, Restart follows the full Stop -> waitForPIDExit -> Start sequence so
// pidRunning has confirmed the old process is gone before the replacement starts.
func (s *Service) Restart() error {
	oldPID := 0
	running, err := s.Running()
	if errors.Is(err, ErrUnreadablePIDFile) {
		// The file names no process, so there is nothing to stop; Start
		// clears it under the start gate.
		running, err = false, nil
	}
	if err != nil {
		return err
	}
	if running {
		oldPID, err = s.Pid()
		if err != nil {
			return err
		}

		err = s.Stop()
		if err != nil {
			return err
		}
	}

	if waitErr := s.waitForServiceExit(oldPID, serviceStopTimeout); waitErr != nil {
		return waitErr
	}
	if waitErr := waitForAPIPortRelease(s.cfg, servicePortReleaseTimeout, serviceStopPollInterval); waitErr != nil {
		return waitErr
	}

	err = s.Start()
	if err != nil {
		return err
	}

	return nil
}

// WaitForAPI waits for the service API to become available with health monitoring.
// Returns nil if API became available, error if timeout or process crashed.
func (s *Service) WaitForAPI(cfg *config.Instance, maxWait, checkInterval time.Duration) error {
	if client.WaitForAPI(cfg, maxWait, checkInterval) {
		log.Info().Msg("API is now available")
		return nil
	}

	running, err := s.Running()
	if err != nil {
		log.Error().Err(err).Msg("service PID file conflict")
		return err
	}
	if !running {
		log.Error().Msg("service process is no longer running")
		return errors.New("service process crashed during startup")
	}

	log.Warn().Msg("service process is running but API is not responding")
	return errors.New("API did not become available within timeout")
}

// SpawnDaemon spawns a daemon subprocess for service isolation (e.g., TUI mode).
// It waits for the service API to become available and returns a cleanup function.
// The cleanup function sends SIGTERM and waits for graceful shutdown with timeout.
// Returns a no-op cleanup function if service was already running.
func SpawnDaemon(cfg *config.Instance) (cleanup func(), err error) {
	if client.IsServiceRunning(cfg) {
		log.Info().
			Int("port", cfg.APIPort()).
			Msg("connecting to existing service instance")
		return func() {}, nil // no-op cleanup when using existing service
	}

	// An instance that stopped on a startup problem stays alive holding the
	// port so it can report why. It does not answer the JSON-RPC route, so the
	// check above cannot see it, and spawning a second daemon on top of it
	// only produces a bind failure that says nothing about the real problem.
	if state, ok := client.ServiceState(cfg); ok && state != client.ServiceStateReady {
		log.Info().
			Int("port", cfg.APIPort()).
			Str("state", state).
			Msg("an existing service instance holds the port and is not ready")
		return func() {}, nil
	}

	log.Info().Msg("spawning daemon subprocess")

	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("failed to get executable path: %w", err)
	}

	//nolint:gosec // exe is from os.Executable()
	cmd := exec.CommandContext(context.Background(), exe, "-daemon")
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start daemon: %w", err)
	}
	waiter := newCommandWaiter(cmd)
	var cleanupOnce sync.Once
	log.Info().Int("pid", cmd.Process.Pid).Msg("daemon subprocess started")

	// Wait for service to be ready
	deadline := time.Now().Add(daemonReadyTimeout)
	for time.Now().Before(deadline) {
		if client.IsServiceRunning(cfg) {
			log.Info().Int("pid", cmd.Process.Pid).Msg("daemon API is ready")
			return func() {
				cleanupOnce.Do(func() {
					if cmd.Process == nil {
						return
					}

					process := cmd.Process
					pid := process.Pid
					defer func() { cmd.Process = nil }()

					log.Info().Int("pid", pid).Msg("stopping daemon subprocess")
					if err := stopProcess(process, pid, waiter.wait); err != nil {
						log.Error().Err(err).Int("pid", pid).Msg("error stopping daemon subprocess")
					}
					if err := waitForAPIPortRelease(
						cfg, servicePortReleaseTimeout, serviceStopPollInterval,
					); err != nil {
						log.Warn().Err(err).Msg("daemon subprocess stopped but API port is still in use")
					}
				})
			}, nil
		}
		time.Sleep(100 * time.Millisecond)
	}

	if err := stopProcess(cmd.Process, cmd.Process.Pid, waiter.wait); err != nil {
		log.Warn().
			Err(err).
			Int("pid", cmd.Process.Pid).
			Msg("failed to clean up daemon subprocess after startup timeout")
	}
	return nil, errors.New("daemon failed to start within 3 seconds")
}

// reportServiceCommandError records a service command failure in the log and
// on stderr. The log alone leaves the caller with a bare exit code: an
// unreadable PID file, for instance, makes every start fail with no output at
// all, and the user has no way to learn what to clear.
func reportServiceCommandError(err error, msg string) {
	log.Error().Err(err).Msg(msg)
	_, _ = fmt.Fprintf(os.Stderr, "%s: %v\n", msg, err)
}

func (s *Service) ServiceHandler(cmd *string) error {
	switch *cmd {
	case "exec":
		s.startService()
		return nil
	case "start":
		err := s.Start()
		if err != nil {
			reportServiceCommandError(err, "error starting service")
			os.Exit(1)
		}
		os.Exit(0)
	case "stop":
		err := s.Stop()
		if err != nil {
			reportServiceCommandError(err, "error stopping service")
			os.Exit(1)
		}
		os.Exit(0)
	case "restart":
		err := s.Restart()
		if err != nil {
			reportServiceCommandError(err, "error restarting service")
			os.Exit(1)
		}
		os.Exit(0)
	case "status":
		running, err := s.Running()
		if err != nil {
			reportServiceCommandError(err, "service PID file conflict")
			os.Exit(1)
		}
		if running {
			_, _ = fmt.Println("started")
			os.Exit(0)
		}
		_, _ = fmt.Println("stopped")
		os.Exit(1)
	case "":
		return nil // no command provided, do nothing
	default:
		return fmt.Errorf("unknown service argument: %s", *cmd)
	}
	return nil
}
