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

package retroarch

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/spf13/afero"
)

// RetroArch 1.20.0 through 1.22.2 crash on GET_STATUS while content is
// loaded with a core whose core info has no system id: the reply copies
// core_info->system_id without a NULL check. Earlier versions fall back to
// the core's library name, and the fix landed after 1.22.2. A git build of
// the fix still reports 1.22.2, so that version stays unsafe.
//
//nolint:gochecknoglobals // Fixed version bounds.
var (
	statusCrashFirst = [3]int{1, 20, 0}
	statusCrashLast  = [3]int{1, 22, 2}
)

const (
	commandVersion = "VERSION"

	coreInfoCacheFile    = "core_info.cache"
	coreInfoCacheVersion = "1.2"
	rzipMagic            = "#RZIPv\x01#"
	rzipHeaderSize       = 20

	maxCoreInfoCacheSize = 16 << 20
	maxCoreInfoCacheJSON = 64 << 20
	maxCoreInfoFileSize  = 1 << 20
	maxConfigFileSize    = 4 << 20

	versionQueryTimeout = 500 * time.Millisecond
)

// ErrStatusUnsafe is returned when asking RetroArch for its status could
// crash it: its version has the GET_STATUS crash and the running core's info
// does not prove it has a system id.
var ErrStatusUnsafe = errors.New("asking this RetroArch for its status could crash it")

// StatusGuardOptions describes where a StatusGuard finds RetroArch and the
// core info it reads.
type StatusGuardOptions struct {
	FS afero.Fs
	// Core returns the path or filename of the running core, or "" when it is
	// not known.
	Core func() string
	Addr string
	// ConfigPath is a retroarch.cfg whose libretro_info_path, when set, is the
	// only info directory checked.
	ConfigPath string
	// Home expands a "~" in ConfigPath's libretro_info_path.
	Home string
	// InfoDirs are where RetroArch reads core info when ConfigPath does not
	// name a directory.
	InfoDirs []string
}

// StatusGuard decides whether GET_STATUS is safe to send to RetroArch.
type StatusGuard struct {
	fs       afero.Fs
	core     func() string
	memo     map[string]infoVerdict
	addr     string
	config   string
	home     string
	infoDirs []string
	mu       syncutil.Mutex
}

type infoVerdict struct {
	signature string
	safe      bool
}

// NewStatusGuard returns a guard for the RetroArch at opts.Addr.
func NewStatusGuard(opts StatusGuardOptions) *StatusGuard { //nolint:gocritic // Value options API.
	fs := opts.FS
	if fs == nil {
		fs = afero.NewOsFs()
	}
	return &StatusGuard{
		fs:       fs,
		core:     opts.Core,
		addr:     opts.Addr,
		config:   opts.ConfigPath,
		home:     opts.Home,
		infoDirs: append([]string(nil), opts.InfoDirs...),
		memo:     make(map[string]infoVerdict),
	}
}

// Check returns nil when GET_STATUS cannot crash RetroArch. It returns an
// error wrapping ErrStatusUnsafe when it could, and another error when
// RetroArch does not answer and the core's info cannot settle it.
func (g *StatusGuard) Check(ctx context.Context) error {
	version, versionErr := queryVersion(ctx, g.addr)
	if versionErr == nil && !statusCrashes(version) {
		return nil
	}

	core := ""
	if g.core != nil {
		core = g.core()
	}
	if core != "" && g.coreHasSystemID(coreFileID(core)) {
		return nil
	}
	if versionErr != nil {
		return versionErr
	}
	if core == "" {
		return fmt.Errorf("%w: RetroArch %s with an unknown core", ErrStatusUnsafe, version)
	}
	return fmt.Errorf("%w: RetroArch %s with core %s, whose core info has no system id",
		ErrStatusUnsafe, version, filepath.Base(core))
}

// queryVersion asks the network command interface for VERSION.
func queryVersion(ctx context.Context, addr string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionQueryTimeout)
	defer cancel()

	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "udp", addr)
	if err != nil {
		return "", fmt.Errorf("dial retroarch network command interface: %w", err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return "", fmt.Errorf("set retroarch version deadline: %w", err)
	}
	if _, err = conn.Write([]byte(commandVersion)); err != nil {
		return "", fmt.Errorf("query retroarch version: %w", err)
	}
	var buf [256]byte
	n, err := conn.Read(buf[:])
	if err != nil {
		return "", fmt.Errorf("retroarch network command interface unavailable: %w", err)
	}
	return strings.TrimSpace(string(buf[:n])), nil
}

// statusCrashes reports whether a VERSION reply is a RetroArch whose
// GET_STATUS can crash. A reply that is not a version is treated as one.
func statusCrashes(version string) bool {
	v, ok := parseVersion(version)
	if !ok {
		return true
	}
	return compareVersion(v, statusCrashFirst) >= 0 && compareVersion(v, statusCrashLast) <= 0
}

func parseVersion(s string) ([3]int, bool) {
	var v [3]int
	parts := strings.SplitN(s, ".", 3)
	if len(parts) < 2 {
		return v, false
	}
	for i, part := range parts {
		end := 0
		for end < len(part) && part[end] >= '0' && part[end] <= '9' {
			end++
		}
		// Only the last part may carry a suffix such as "-git".
		if end == 0 || (end != len(part) && i != len(parts)-1) {
			return v, false
		}
		n, err := strconv.Atoi(part[:end])
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func compareVersion(a, b [3]int) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// coreFileID is RetroArch's id for a core: its filename without extension.
func coreFileID(core string) string {
	name := filepath.Base(core)
	return strings.TrimSuffix(name, filepath.Ext(name))
}

// coreHasSystemID reports whether every core info source RetroArch may use
// for the core gives it a system id. The core info cache and the core's .info
// file are both checked, since which one RetroArch read depends on settings
// Core cannot see; nothing found counts as no system id.
func (g *StatusGuard) coreHasSystemID(id string) bool {
	if id == "" {
		return false
	}
	dirs := g.coreInfoDirs()
	files := make([]string, 0, 2*len(dirs))
	for _, dir := range dirs {
		files = append(files, filepath.Join(dir, coreInfoCacheFile), filepath.Join(dir, id+".info"))
	}
	signature := g.signature(files)

	g.mu.Lock()
	verdict, ok := g.memo[id]
	g.mu.Unlock()
	if ok && verdict.signature == signature {
		return verdict.safe
	}

	found, safe := false, true
	for _, dir := range dirs {
		if has, ok := g.cacheSystemID(filepath.Join(dir, coreInfoCacheFile), id); ok {
			found = true
			safe = safe && has
		}
		if has, ok := g.infoFileSystemID(filepath.Join(dir, id+".info")); ok {
			found = true
			safe = safe && has
		}
	}
	safe = safe && found

	g.mu.Lock()
	g.memo[id] = infoVerdict{signature: signature, safe: safe}
	g.mu.Unlock()
	return safe
}

// coreInfoDirs returns the configured libretro_info_path, or the guard's
// candidate directories when there is none.
func (g *StatusGuard) coreInfoDirs() []string {
	if g.config != "" {
		if dir := g.configInfoDir(); dir != "" {
			return []string{dir}
		}
	}
	return g.infoDirs
}

func (g *StatusGuard) configInfoDir() string {
	data, err := readCapped(g.fs, g.config, maxConfigFileSize)
	if err != nil {
		return ""
	}
	dir := configValue(string(data), "libretro_info_path")
	switch {
	case dir == "" || dir == "default" || strings.HasPrefix(dir, ":"):
		return ""
	case dir == "~" || strings.HasPrefix(dir, "~/"):
		home := g.home
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home == "" {
			return ""
		}
		return filepath.Join(home, strings.TrimPrefix(dir, "~"))
	default:
		return dir
	}
}

// signature identifies the state of the files a verdict was read from, so a
// changed or new file is read again.
func (g *StatusGuard) signature(files []string) string {
	var b strings.Builder
	if g.config != "" {
		files = append([]string{g.config}, files...)
	}
	for _, file := range files {
		b.WriteString(file)
		if info, err := g.fs.Stat(file); err == nil {
			fmt.Fprintf(&b, ":%d:%d", info.Size(), info.ModTime().UnixNano())
		}
		b.WriteByte(0)
	}
	return b.String()
}

// infoFileSystemID reads a core's .info file. ok is false when there is no
// readable file.
func (g *StatusGuard) infoFileSystemID(path string) (hasSystemID, ok bool) {
	data, err := readCapped(g.fs, path, maxCoreInfoFileSize)
	if err != nil {
		return false, false
	}
	return configValue(string(data), "systemid") != "", true
}

// cacheSystemID reads the core's entry in a core_info.cache. ok is false when
// there is no readable cache of the version RetroArch reads, or it has no
// entry for the core.
func (g *StatusGuard) cacheSystemID(path, id string) (hasSystemID, ok bool) {
	data, err := readCapped(g.fs, path, maxCoreInfoCacheSize)
	if err != nil {
		return false, false
	}
	if bytes.HasPrefix(data, []byte(rzipMagic)) {
		data, err = decodeRZIP(data, maxCoreInfoCacheJSON)
		if err != nil {
			return false, false
		}
	}

	var cache coreInfoCache
	if err := json.Unmarshal(data, &cache); err != nil || cache.Version != coreInfoCacheVersion {
		return false, false
	}
	for i := range cache.Items {
		if cacheFileID(cache.Items[i].CoreFileID) != id {
			continue
		}
		systemID := cache.Items[i].SystemID
		return systemID != nil && *systemID != "", true
	}
	return false, false
}

// coreInfoCache is the part of RetroArch's core_info.cache Core reads.
type coreInfoCache struct {
	Version string              `json:"version"`
	Items   []coreInfoCacheItem `json:"items"`
}

type coreInfoCacheItem struct {
	SystemID   *string         `json:"system_id"`    //nolint:tagliatelle // RetroArch's field name.
	CoreFileID json.RawMessage `json:"core_file_id"` //nolint:tagliatelle // RetroArch's field name.
}

// cacheFileID reads core_file_id, which RetroArch writes as {"str": id, ...}.
func cacheFileID(raw json.RawMessage) string {
	var id struct {
		Str string `json:"str"`
	}
	if err := json.Unmarshal(raw, &id); err == nil && id.Str != "" {
		return id.Str
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return ""
}

// decodeRZIP decodes RetroArch's chunked zlib format: a 20-byte header
// holding the chunk size and the uncompressed size, then chunks that each
// start with their 4-byte little-endian compressed size.
func decodeRZIP(data []byte, limit int64) ([]byte, error) {
	if len(data) < rzipHeaderSize {
		return nil, errors.New("rzip header is truncated")
	}
	size := binary.LittleEndian.Uint64(data[12:20])
	if size == 0 || size > uint64(limit) { //nolint:gosec // limit is a positive constant.
		return nil, fmt.Errorf("rzip size %d is out of range", size)
	}
	out := bytes.NewBuffer(make([]byte, 0, size))
	rest := data[rzipHeaderSize:]
	for len(rest) > 0 && uint64(out.Len()) < size { //nolint:gosec // A buffer length is never negative.
		if len(rest) < 4 {
			return nil, errors.New("rzip chunk header is truncated")
		}
		n := binary.LittleEndian.Uint32(rest[:4])
		rest = rest[4:]
		if uint64(n) > uint64(len(rest)) {
			return nil, errors.New("rzip chunk is truncated")
		}
		zr, err := zlib.NewReader(bytes.NewReader(rest[:n]))
		if err != nil {
			return nil, fmt.Errorf("open rzip chunk: %w", err)
		}
		remaining := int64(size) - int64(out.Len()) //nolint:gosec // size is capped by limit.
		_, err = io.Copy(out, io.LimitReader(zr, remaining+1))
		_ = zr.Close()
		if err != nil {
			return nil, fmt.Errorf("inflate rzip chunk: %w", err)
		}
		rest = rest[n:]
	}
	if uint64(out.Len()) != size { //nolint:gosec // A buffer length is never negative.
		return nil, fmt.Errorf("rzip holds %d bytes, header says %d", out.Len(), size)
	}
	return out.Bytes(), nil
}

// configValue returns the last value set for key in RetroArch config text.
// Like RetroArch, it reads a quoted value up to its closing quote and an
// unquoted one up to the first whitespace, so a trailing "# comment" is not
// part of the value.
func configValue(cfg, key string) string {
	value := ""
	for line := range strings.SplitSeq(cfg, "\n") {
		k, v, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(k) != key {
			continue
		}
		value = parseConfigValue(strings.TrimSpace(v))
	}
	return value
}

func parseConfigValue(v string) string {
	if quoted, ok := strings.CutPrefix(v, `"`); ok {
		value, _, _ := strings.Cut(quoted, `"`)
		return value
	}
	if strings.HasPrefix(v, "#") {
		return ""
	}
	value, _, _ := strings.Cut(v, "#")
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func readCapped(fs afero.Fs, path string, limit int64) ([]byte, error) {
	f, err := fs.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, limit)
	}
	return data, nil
}
