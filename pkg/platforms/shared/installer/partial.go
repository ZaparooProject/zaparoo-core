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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// A download in progress is kept as a .part file beside a small JSON
// sidecar naming what it is a part of. Both come back on the next attempt
// at the same destination, which resumes the download when the sidecar
// still matches the URL and the server's validator; anything else is
// discarded and the download starts over.

const (
	// sidecarSuffix is added to a partial download's name for its sidecar.
	sidecarSuffix = ".json"
	// partSuffix ends the name of every partial download.
	partSuffix = ".part"
	// sidecarVersion is the sidecar format. A sidecar of another version is
	// not trusted to describe its partial.
	sidecarVersion = 1
	// maxSidecarSize bounds how much of a sidecar is read. One is a few
	// hundred bytes; the file sits in a folder anyone may write to.
	maxSidecarSize = 4096
	// maxValidatorLen bounds an ETag or Last-Modified kept for resuming.
	maxValidatorLen = 256
	// maxDownloadSize is the largest size a header may claim. Media is
	// gigabytes; a claim past a terabyte is a broken or hostile server.
	maxDownloadSize = int64(1) << 40
	// partialMaxAge is how long an abandoned partial download is kept for
	// resuming before a later download in the same folder deletes it.
	partialMaxAge = 7 * 24 * time.Hour
)

// validator identifies one version of a remote file, so a resumed download
// appends to bytes of the same file rather than a changed one.
type validator struct {
	ETag         string
	LastModified string
}

// resumable reports whether v can guard a range request. A weak ETag cannot
// be used in If-Range, so only a strong one or a Last-Modified date can.
func (v validator) resumable() bool {
	return strongETag(v.ETag) || v.LastModified != ""
}

// ifRange is the If-Range value for v, preferring the ETag.
func (v validator) ifRange() string {
	if strongETag(v.ETag) {
		return v.ETag
	}
	return v.LastModified
}

// contradictedBy reports whether got, a response's validator, names another
// version of the file than v: a validator both carry differs.
func (v validator) contradictedBy(got validator) bool {
	return (got.ETag != "" && v.ETag != "" && got.ETag != v.ETag) ||
		(got.LastModified != "" && v.LastModified != "" && got.LastModified != v.LastModified)
}

// sidecar is the JSON kept beside a partial download.
type sidecar struct {
	Updated time.Time `json:"updated"`
	// URLHash is the SHA-256 of the URL rather than the URL itself, which
	// can carry a token in its query and lands in a game folder.
	URLHash      string `json:"urlHash"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
	// Total is the full size of the file, -1 when the server did not say.
	Total   int64 `json:"total"`
	Version int   `json:"v"`
	// Complete marks a partial holding the whole file, kept for a later
	// step such as extraction.
	Complete bool `json:"complete,omitempty"`
}

func urlHash(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return hex.EncodeToString(sum[:])
}

func sidecarPath(partPath string) string {
	return partPath + sidecarSuffix
}

// parseSidecar decodes and checks a sidecar. Its contents are untrusted: the
// file sits in a folder other programs write to.
func parseSidecar(data []byte) (*sidecar, error) {
	if len(data) > maxSidecarSize {
		return nil, errors.New("sidecar too large")
	}
	var sc sidecar
	if err := json.Unmarshal(data, &sc); err != nil {
		return nil, fmt.Errorf("decode sidecar: %w", err)
	}
	if sc.Version != sidecarVersion {
		return nil, fmt.Errorf("sidecar version %d", sc.Version)
	}
	if len(sc.URLHash) != sha256.Size*2 {
		return nil, errors.New("sidecar url hash malformed")
	}
	if _, err := hex.DecodeString(sc.URLHash); err != nil {
		return nil, errors.New("sidecar url hash malformed")
	}
	if sc.Total < -1 || sc.Total > maxDownloadSize {
		return nil, fmt.Errorf("sidecar total %d out of range", sc.Total)
	}
	if sc.ETag != "" && !validETag(sc.ETag) {
		return nil, errors.New("sidecar etag malformed")
	}
	if sc.LastModified != "" && !validLastModified(sc.LastModified) {
		return nil, errors.New("sidecar last-modified malformed")
	}
	if sc.Updated.IsZero() {
		return nil, errors.New("sidecar has no update time")
	}
	return &sc, nil
}

func readSidecar(path string) (*sidecar, error) {
	f, err := os.Open(path) //nolint:gosec // derived from the checked partial path
	if err != nil {
		return nil, fmt.Errorf("open sidecar: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxSidecarSize+1))
	if err != nil {
		return nil, fmt.Errorf("read sidecar: %w", err)
	}
	return parseSidecar(data)
}

func writeSidecar(path string, sc *sidecar) error {
	data, err := json.Marshal(sc)
	if err != nil {
		return fmt.Errorf("encode sidecar: %w", err)
	}
	tmp := path + ".tmp"
	//nolint:gosec // Safe: sits beside media other processes may read
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write sidecar: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace sidecar: %w", err)
	}
	return nil
}

// validETag reports whether s is an entity tag as RFC 9110 writes one,
// strong or weak, short enough to keep.
func validETag(s string) bool {
	if len(s) > maxValidatorLen {
		return false
	}
	s = strings.TrimPrefix(s, "W/")
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return false
	}
	for i := 1; i < len(s)-1; i++ {
		c := s[i]
		if c == '"' || c < 0x21 || c == 0x7f {
			return false
		}
	}
	return true
}

func strongETag(s string) bool {
	return validETag(s) && !strings.HasPrefix(s, "W/")
}

func validLastModified(s string) bool {
	if len(s) > maxValidatorLen {
		return false
	}
	_, err := http.ParseTime(s)
	return err == nil
}

// responseValidator takes the validators a response carries, dropping any
// that are malformed so they are never sent back or stored.
func responseValidator(h http.Header) validator {
	var v validator
	if etag := strings.TrimSpace(h.Get("ETag")); validETag(etag) {
		v.ETag = etag
	}
	if lm := strings.TrimSpace(h.Get("Last-Modified")); validLastModified(lm) && strongDate(lm, h.Get("Date")) {
		v.LastModified = lm
	}
	return v
}

// strongDate reports whether a Last-Modified date can stand as a strong
// validator: RFC 9110 allows it only when it is at least a second older than
// the response's Date, since a file changed twice within one second keeps
// the same date.
func strongDate(lastModified, date string) bool {
	lm, err := http.ParseTime(lastModified)
	if err != nil {
		return false
	}
	sent, err := http.ParseTime(strings.TrimSpace(date))
	if err != nil {
		return false
	}
	return sent.Sub(lm) >= time.Second
}

// maxRangeDigits bounds a byte position in a Content-Range header. Thirteen
// digits already pass maxDownloadSize.
const maxRangeDigits = 15

var errBadContentRange = errors.New("malformed Content-Range")

func parseRangeNumber(s string) (int64, error) {
	if s == "" || len(s) > maxRangeDigits {
		return 0, errBadContentRange
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, errBadContentRange
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n > maxDownloadSize {
		return 0, errBadContentRange
	}
	return n, nil
}

// contentRange is the span a 206 carries, and the size of the whole file,
// -1 when the server sent "*".
type contentRange struct {
	first    int64
	last     int64
	complete int64
}

// parseContentRange reads the "bytes first-last/complete" header of a 206.
func parseContentRange(s string) (contentRange, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), "bytes ")
	if !ok {
		return contentRange{}, errBadContentRange
	}
	span, total, ok := strings.Cut(rest, "/")
	if !ok {
		return contentRange{}, errBadContentRange
	}
	firstText, lastText, ok := strings.Cut(span, "-")
	if !ok {
		return contentRange{}, errBadContentRange
	}
	var r contentRange
	var err error
	if r.first, err = parseRangeNumber(firstText); err != nil {
		return contentRange{}, err
	}
	if r.last, err = parseRangeNumber(lastText); err != nil {
		return contentRange{}, err
	}
	if r.last < r.first {
		return contentRange{}, errBadContentRange
	}
	if total == "*" {
		r.complete = -1
		return r, nil
	}
	if r.complete, err = parseRangeNumber(total); err != nil {
		return contentRange{}, err
	}
	if r.last >= r.complete {
		return contentRange{}, errBadContentRange
	}
	return r, nil
}

// parseUnsatisfiedRange reads the "bytes */complete" header of a 416.
func parseUnsatisfiedRange(s string) (int64, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), "bytes */")
	if !ok {
		return 0, errBadContentRange
	}
	return parseRangeNumber(rest)
}

// partial is the state of one destination's partial download.
type partial struct {
	// check is the running digest of the bytes on disk, nil when the
	// source published none.
	check    *hashCheck
	v        validator
	path     string
	urlHash  string
	offset   int64
	total    int64
	complete bool
	// spliced is set when the bytes on disk came from more than one
	// attempt.
	spliced bool
}

// loadPartial returns what a download into partPath can resume from. A
// partial that does not match rawURL, or lacks a sidecar that says what it
// is, is deleted with its sidecar.
func loadPartial(partPath, rawURL string) *partial {
	p := &partial{path: partPath, urlHash: urlHash(rawURL), total: -1}
	info, err := os.Lstat(partPath)
	if errors.Is(err, fs.ErrNotExist) {
		p.discardSidecar()
		return p
	}
	if err != nil || !info.Mode().IsRegular() {
		// Something else sits under the partial's name. It is left alone;
		// creating the partial then fails rather than deleting it.
		p.discardSidecar()
		return p
	}
	sc, err := readSidecar(sidecarPath(partPath))
	switch {
	case err != nil:
		p.discard(err.Error())
		return p
	case sc.URLHash != p.urlHash:
		p.discard("sidecar is for another URL")
		return p
	case !(validator{ETag: sc.ETag, LastModified: sc.LastModified}).resumable():
		p.discard("no validator to resume against")
		return p
	case sc.Total >= 0 && info.Size() > sc.Total:
		p.discard("partial is larger than the file")
		return p
	}
	p.v = validator{ETag: sc.ETag, LastModified: sc.LastModified}
	p.offset = info.Size()
	p.total = sc.Total
	p.complete = sc.Complete && sc.Total == info.Size()
	p.spliced = p.offset > 0
	log.Info().Int64("offset", p.offset).Int64("total", p.total).
		Msgf("resuming partial download: %s", partPath)
	return p
}

// discard deletes the partial and its sidecar and resets the state to a
// fresh start.
func (p *partial) discard(reason string) {
	if _, err := os.Lstat(p.path); err == nil {
		// Never RemoveAll: a folder that happens to carry the partial's
		// name is not the download's to delete.
		if rmErr := os.Remove(p.path); rmErr != nil {
			log.Warn().Err(rmErr).Msgf("error removing partial download: %s", p.path)
		} else {
			log.Info().Str("reason", reason).Msgf("discarding partial download: %s", p.path)
		}
	}
	p.discardSidecar()
	p.offset = 0
	p.total = -1
	p.v = validator{}
	p.complete = false
	p.spliced = false
}

func (p *partial) discardSidecar() {
	sc := sidecarPath(p.path)
	if err := os.Remove(sc); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Warn().Err(err).Msgf("error removing download sidecar: %s", sc)
	}
}

// save records the partial's sidecar as of now. Without a validator the
// partial could never be resumed, so no sidecar is written.
func (p *partial) save(now time.Time) {
	if !p.v.resumable() {
		p.discardSidecar()
		return
	}
	err := writeSidecar(sidecarPath(p.path), &sidecar{
		Version:      sidecarVersion,
		URLHash:      p.urlHash,
		ETag:         p.v.ETag,
		LastModified: p.v.LastModified,
		Total:        p.total,
		Updated:      now.UTC(),
		Complete:     p.complete,
	})
	if err != nil {
		log.Warn().Err(err).Msgf("error saving download state for %s", p.path)
	}
}

// keepOrDiscard is called when a download stops short: a partial that can be
// resumed keeps its bytes for the next attempt, any other is deleted.
func (p *partial) keepOrDiscard(now time.Time) {
	if _, err := os.Lstat(p.path); err != nil {
		// Nothing was written, so there is nothing to describe.
		p.discardSidecar()
		return
	}
	if p.v.resumable() {
		p.save(now)
		log.Info().Int64("offset", p.offset).Int64("total", p.total).
			Msgf("keeping partial download to resume: %s", p.path)
		return
	}
	p.discard("server gave nothing to resume it against")
}

// cleanAbandonedPartials deletes the partial downloads in dir whose sidecar
// was last updated more than partialMaxAge ago, except keep. Only files named
// like a partial with a sidecar are touched.
func cleanAbandonedPartials(dir, keep string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Debug().Err(err).Msgf("error listing %s for abandoned downloads", dir)
		return
	}
	for _, e := range entries {
		name := e.Name()
		partName, ok := strings.CutSuffix(name, sidecarSuffix)
		if !ok || !strings.HasSuffix(partName, partSuffix) || !e.Type().IsRegular() {
			continue
		}
		scPath, err := joinWithin(dir, name)
		if err != nil {
			continue
		}
		partPath, err := joinWithin(dir, partName)
		if err != nil || partPath == keep {
			continue
		}
		removeIfAbandoned(partPath, scPath, now)
	}
}

// removeIfAbandoned deletes the partial at partPath and its sidecar at scPath
// when the sidecar is older than partialMaxAge. It holds the destinations the
// partial belongs to throughout, so a download starting on it waits rather
// than having it deleted underneath, and skips one a download already holds.
func removeIfAbandoned(partPath, scPath string, now time.Time) {
	release, ok := reservePartial(partPath)
	if !ok {
		return
	}
	defer release()
	// Only a sidecar that reads as one of ours says what its partial is;
	// anything else is someone else's file.
	sc, err := readSidecar(scPath)
	if err != nil || now.Sub(sc.Updated) <= partialMaxAge {
		return
	}
	if info, statErr := os.Lstat(partPath); statErr == nil && info.Mode().IsRegular() {
		if rmErr := os.Remove(partPath); rmErr != nil {
			log.Warn().Err(rmErr).Msgf("error removing abandoned download: %s", partPath)
			return
		}
	}
	if rmErr := os.Remove(scPath); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
		log.Warn().Err(rmErr).Msgf("error removing abandoned download state: %s", scPath)
		return
	}
	log.Info().Msgf("removed abandoned partial download: %s", partPath)
}

// reservePartial takes every destination the partial at partPath may belong
// to, a file's or an archive's, without waiting. It returns false, holding
// nothing, when a download holds any of them.
func reservePartial(partPath string) (release func(), ok bool) {
	dir, name := filepath.Split(partPath)
	name = strings.TrimSuffix(name, partSuffix)
	candidates := []string{filepath.Join(dir, name)}
	if archive, ok := strings.CutSuffix(strings.TrimPrefix(name, "."), ".zip"); ok && strings.HasPrefix(name, ".") {
		candidates = append(candidates, filepath.Join(dir, archive))
	}
	return tryLockPaths(candidates)
}
