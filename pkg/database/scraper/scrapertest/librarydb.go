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

package scrapertest

import (
	"context"
	"slices"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// LibraryDB is a media database holding indexed rows by system, recording
// the scrape writes and fingerprints a library server scraper makes. Read
// its fields once the scrape has finished.
type LibraryDB struct {
	database.MediaDBI
	Media        map[string][]database.MediaWithFullPath
	Scraped      map[int64]struct{}
	RunDone      map[int64]struct{}
	Fingerprints map[string]string
	Scoped       []database.MediaFullRow
	Writes       []database.ScrapeWriteTarget
	mu           syncutil.Mutex
}

// NewLibraryDB returns an empty LibraryDB.
func NewLibraryDB() *LibraryDB {
	return &LibraryDB{
		Media: map[string][]database.MediaWithFullPath{}, Scraped: map[int64]struct{}{},
		Fingerprints: map[string]string{},
	}
}

// Add indexes a row; its title's ID is id + 1000.
func (db *LibraryDB) Add(systemID string, id int64, path string) {
	db.Media[systemID] = append(db.Media[systemID], database.MediaWithFullPath{
		DBID: id, MediaTitleDBID: id + 1000, Path: path, SystemID: systemID,
	})
}

// IndexedSystems lists the systems with rows.
func (db *LibraryDB) IndexedSystems() ([]string, error) {
	ids := make([]string, 0, len(db.Media))
	for id := range db.Media {
		ids = append(ids, id)
	}
	return ids, nil
}

// FindSystemBySystemID returns any system asked for.
func (*LibraryDB) FindSystemBySystemID(id string) (database.System, error) {
	return database.System{DBID: 7, SystemID: id}, nil
}

// GetMediaBySystemID returns a system's rows.
func (db *LibraryDB) GetMediaBySystemID(id string) ([]database.MediaWithFullPath, error) {
	return slices.Clone(db.Media[id]), nil
}

// GetScrapedMediaIDs returns the rows a write gave a sentinel.
func (db *LibraryDB) GetScrapedMediaIDs(context.Context, string, int64) (map[int64]struct{}, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	out := make(map[int64]struct{}, len(db.Scraped))
	for k := range db.Scraped {
		out[k] = struct{}{}
	}
	return out, nil
}

// GetScrapeRunMediaIDs returns RunDone, the rows an earlier attempt of the
// run wrote.
func (db *LibraryDB) GetScrapeRunMediaIDs(context.Context, string, string, int64) (map[int64]struct{}, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	out := make(map[int64]struct{}, len(db.RunDone))
	for k := range db.RunDone {
		out[k] = struct{}{}
	}
	return out, nil
}

// LibraryRevision is fixed.
func (*LibraryDB) LibraryRevision(context.Context, string) (int64, error) { return 3, nil }

// GetScrapeFingerprint returns a system's stored fingerprint.
func (db *LibraryDB) GetScrapeFingerprint(_ context.Context, _, systemID string) (string, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	return db.Fingerprints[systemID], nil
}

// SetScrapeFingerprint stores a system's fingerprint.
func (db *LibraryDB) SetScrapeFingerprint(_ context.Context, _, systemID, fp string) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.Fingerprints[systemID] = fp
	return nil
}

// GetScrapeMedia returns Scoped.
func (db *LibraryDB) GetScrapeMedia(context.Context, database.ScrapeScope) ([]database.MediaFullRow, error) {
	return db.Scoped, nil
}

// GetScopedScrapeMediaIDs returns nothing.
func (*LibraryDB) GetScopedScrapeMediaIDs(
	context.Context, database.ScrapeScope, string, string,
) (map[int64]struct{}, error) {
	return map[int64]struct{}{}, nil
}

// ApplyScrapeResult records a write.
func (db *LibraryDB) ApplyScrapeResult(_ context.Context, mediaID, titleID int64, write *database.ScrapeWrite) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.Writes = append(db.Writes, database.ScrapeWriteTarget{
		MediaDBID: mediaID, MediaTitleDBID: titleID, Write: write,
	})
	if write.Sentinel.Type != "" {
		db.Scraped[mediaID] = struct{}{}
	}
	return nil
}

// PropertyTextsWithPrefix returns the written media property texts with the
// prefix.
func (db *LibraryDB) PropertyTextsWithPrefix(_ context.Context, prefix string) ([]string, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	var out []string
	for _, w := range db.Writes {
		for _, p := range w.Write.MediaProps {
			if strings.HasPrefix(p.Text, prefix) {
				out = append(out, p.Text)
			}
		}
	}
	return out, nil
}

// ByMedia returns the last write for each row.
func (db *LibraryDB) ByMedia() map[int64]*database.ScrapeWrite {
	db.mu.Lock()
	defer db.mu.Unlock()
	out := map[int64]*database.ScrapeWrite{}
	for _, w := range db.Writes {
		out[w.MediaDBID] = w.Write
	}
	return out
}

// TitleTags lists a write's title tags of one type, in order.
func TitleTags(w *database.ScrapeWrite, tagType tags.TagType) []string {
	return tagsOf(w.TitleTags, tagType)
}

// MediaTags lists a write's media tags of one type, in order.
func MediaTags(w *database.ScrapeWrite, tagType tags.TagType) []string {
	return tagsOf(w.MediaTags, tagType)
}

func tagsOf(list []database.TagInfo, tagType tags.TagType) []string {
	var out []string
	for _, tag := range list {
		if tag.Type == string(tagType) {
			out = append(out, tag.Tag)
		}
	}
	return out
}

// PropText is the text of the first property of one kind, or "".
func PropText(props []database.MediaProperty, value tags.TagValue) string {
	for _, p := range props {
		if p.TypeTag == tags.PropertyTypeTag(value) {
			return p.Text
		}
	}
	return ""
}
