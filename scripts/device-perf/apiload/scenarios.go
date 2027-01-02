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

package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/rs/zerolog/log"
)

// The cover types the MiSTer frontend asks for, in its order of preference.
var coverTypes = []string{"boxart", "image", "thumbnail", "boxart3d", "screenshot"}

const (
	favoriteTag = "user:favorite"
	dislikedTag = "user:disliked"
)

type mediaRef struct {
	system   string
	path     string
	name     string
	id       int64
	hasCover bool
}

type folder struct {
	system string
	path   string
	files  int
}

type env struct {
	rng      *rand.Rand
	pickRng  *rand.Rand
	rec      *recorder
	url      string
	key      string
	socket   string
	delivery string
	systems  []string
	folders  []folder
	media    []mediaRef
	covers   []mediaRef
	// usedCovers are covers an earlier run fetched; Core has their
	// thumbnails, so they cannot be cold again.
	usedCovers map[int64]bool
	// fetchedCovers are the covers this run fetched, to add to usedCovers.
	fetchedCovers []mediaRef
	queries       []string
	timeout       time.Duration
	rngMu         syncutil.Mutex
}

func (e *env) intn(n int) int {
	e.rngMu.Lock()
	defer e.rngMu.Unlock()
	return e.rng.IntN(n)
}

func (e *env) dial(ctx context.Context) (*client, error) {
	return dial(ctx, e.url, e.key, e.socket, e.rec, e.timeout)
}

func ptr[T any](v T) *T { return &v }

// discover picks the largest systems and walks into their biggest folders,
// collecting the folders and media every other scenario works on. Its own
// calls are recorded under "discover".
func discover(ctx context.Context, c *client, e *env, nSystems, wantCovers int) error {
	var systems models.SystemsResponse
	if _, err := c.call(ctx, "discover", "systems", map[string]any{}, &systems); err != nil {
		return err
	}
	list := slices.Clone(systems.Systems)
	slices.SortFunc(list, func(a, b models.System) int { return count(&b) - count(&a) })
	for i := range list {
		if len(e.systems) == nSystems || count(&list[i]) == 0 {
			break
		}
		e.systems = append(e.systems, list[i].ID)
	}
	if len(e.systems) == 0 {
		return errors.New("no system has indexed media")
	}

	for _, sys := range e.systems {
		var root models.BrowseResults
		params := models.BrowseParams{Systems: &[]string{sys}, MaxResults: ptr(200)}
		if _, err := c.call(ctx, "discover", "media.browse", params, &root); err != nil {
			return fmt.Errorf("browse %s: %w", sys, err)
		}
		e.collect(sys, root.Entries)
		// Walk down through the biggest folder until one holds media, the
		// folder a user ends up scrolling.
		entries := root.Entries
		for range 4 {
			best := biggestDir(entries)
			if best == nil {
				break
			}
			e.folders = append(e.folders, folder{system: sys, path: best.Path, files: deref(best.FileCount)})
			var page models.BrowseResults
			params := models.BrowseParams{Systems: &[]string{sys}, Path: &best.Path, MaxResults: ptr(400)}
			if _, err := c.call(ctx, "discover", "media.browse", params, &page); err != nil {
				return fmt.Errorf("browse %s %s: %w", sys, best.Path, err)
			}
			e.collect(sys, page.Entries)
			entries = page.Entries
		}
	}
	if len(e.media) == 0 {
		return errors.New("discovery found no media")
	}
	for _, m := range e.media {
		if m.hasCover && m.id != 0 && !e.usedCovers[m.id] {
			e.covers = append(e.covers, m)
		}
	}
	if err := e.collectCovers(ctx, c, wantCovers); err != nil {
		return err
	}
	e.queries = buildQueries(e.media, e.rng)
	return nil
}

type artworkItem struct {
	Name   string        `json:"name"`
	Path   string        `json:"path"`
	System models.System `json:"system"`
	ID     int64         `json:"mediaId"`
}

type artworkSample struct {
	Items []artworkItem `json:"items"`
}

// collectCovers tops the cover list up from media.artwork.random when the
// folders walked have little art, as on a library where only some systems
// are scraped. Its calls are recorded under "discover".
func (e *env) collectCovers(ctx context.Context, c *client, want int) error {
	seen := make(map[int64]bool, len(e.covers)+len(e.usedCovers))
	for _, m := range e.covers {
		seen[m.id] = true
	}
	for id := range e.usedCovers {
		seen[id] = true
	}
	for range 20 {
		if len(e.covers) >= want {
			return nil
		}
		exclude := make([]int64, 0, min(len(seen), 500))
		for id := range seen {
			if len(exclude) == 500 {
				break
			}
			exclude = append(exclude, id)
		}
		var res artworkSample
		params := models.MediaArtworkRandomParams{Limit: ptr(50), ImageTypes: coverTypes, ExcludeIDs: exclude}
		if _, err := c.call(ctx, "discover", "media.artwork.random", params, &res); err != nil {
			return fmt.Errorf("artwork.random: %w", err)
		}
		added := 0
		for i := range res.Items {
			it := &res.Items[i]
			if it.ID == 0 || seen[it.ID] {
				continue
			}
			seen[it.ID] = true
			added++
			e.covers = append(e.covers, mediaRef{
				system: it.System.ID, path: it.Path, name: it.Name, id: it.ID, hasCover: true,
			})
		}
		if added == 0 {
			return nil
		}
	}
	return nil
}

func count(s *models.System) int { return deref(s.MediaCount) }

func deref(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func biggestDir(entries []models.BrowseEntry) *models.BrowseEntry {
	var best *models.BrowseEntry
	for i := range entries {
		en := &entries[i]
		if en.Type != "directory" && en.Type != "root" {
			continue
		}
		if best == nil || deref(en.FileCount) > deref(best.FileCount) {
			best = en
		}
	}
	return best
}

func (e *env) collect(sys string, entries []models.BrowseEntry) {
	for i := range entries {
		en := &entries[i]
		if en.Type != "media" {
			continue
		}
		e.media = append(e.media, mediaRef{
			system: sys, path: en.Path, name: en.Name, id: en.MediaID, hasCover: en.HasCover,
		})
	}
}

// buildQueries takes search terms from real titles plus a few short,
// broad ones that match much of a library.
func buildQueries(media []mediaRef, rng *rand.Rand) []string {
	qs := []string{"super", "the", "mar", "x"}
	seen := map[string]bool{}
	for _, q := range qs {
		seen[q] = true
	}
	for _, i := range rng.Perm(len(media)) {
		if len(qs) >= 10 {
			break
		}
		words := strings.Fields(strings.ToLower(media[i].name))
		if len(words) == 0 {
			continue
		}
		q := words[0]
		if len(words) > 1 {
			q += " " + words[1]
		}
		if len(q) < 4 || seen[q] {
			continue
		}
		seen[q] = true
		qs = append(qs, q)
	}
	return qs
}

func (e *env) pickMedia(n int, needCover bool) []mediaRef {
	var out []mediaRef
	for _, i := range e.perm(len(e.media)) {
		if len(out) == n {
			break
		}
		m := e.media[i]
		if m.id == 0 || (needCover && !m.hasCover) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// perm orders items for the image and detail passes. It has its own seed so
// two runs can share queries and folders but fetch covers neither has asked
// for, which keeps the cold pass cold.
func (e *env) pickCovers(n int) []mediaRef {
	out := make([]mediaRef, 0, n)
	for _, i := range e.perm(len(e.covers)) {
		if len(out) == n {
			break
		}
		out = append(out, e.covers[i])
	}
	return out
}

func (e *env) perm(n int) []int {
	e.rngMu.Lock()
	defer e.rngMu.Unlock()
	return e.pickRng.Perm(n)
}

// boot is what both clients send at once on connect, and again on every
// reconnect.
func boot(ctx context.Context, c *client, rounds int) {
	calls := []struct {
		params any
		method string
	}{
		{method: "version"},
		{method: "systems", params: map[string]any{}},
		{method: "launchers", params: map[string]any{}},
		{method: "settings", params: map[string]any{}},
		{method: "media", params: map[string]any{}},
		{method: "media.history.latest", params: map[string]any{}},
		{method: "media.history", params: models.MediaHistoryParams{Limit: ptr(100), DistinctMedia: ptr(true)}},
		{method: "media.history.top", params: models.MediaHistoryTopParams{Limit: ptr(100)}},
		{method: "media.recommended", params: models.MediaRecommendedParams{MaxResults: ptr(30)}},
		{method: "decks", params: map[string]any{}},
		{method: "media.tags", params: map[string]any{}},
	}
	for range rounds {
		var wg sync.WaitGroup
		for _, call := range calls {
			wg.Go(func() { _, _ = c.call(ctx, "boot", call.method, call.params, nil) })
		}
		wg.Wait()
	}
}

// storm is the refetch every client fires together when an index finishes,
// media stops or tags change.
func storm(ctx context.Context, c *client, e *env, rounds int) {
	for r := range rounds {
		f := e.folders[r%len(e.folders)]
		sys := []string{f.system}
		var wg sync.WaitGroup
		run := func(method string, params any) {
			wg.Go(func() { _, _ = c.call(ctx, "storm", method, params, nil) })
		}
		run("systems", map[string]any{})
		run("media.browse", models.BrowseParams{Systems: &sys, Path: &f.path, MaxResults: ptr(100)})
		run("media.browse.index", models.BrowseParams{Systems: &sys, Path: &f.path})
		run("media.history", models.MediaHistoryParams{Limit: ptr(100), DistinctMedia: ptr(true)})
		run("media.history.top", models.MediaHistoryTopParams{Limit: ptr(100)})
		run("media.recommended", models.MediaRecommendedParams{MaxResults: ptr(30)})
		run("media.search", models.SearchParams{
			Query: ptr(""), Tags: &[]string{favoriteTag}, MaxResults: ptr(100),
		})
		wg.Wait()
	}
}

// browse opens each system and its big folders the way the frontend does:
// a first page sized to its look-ahead, the letter index right after, then
// serial paging, held page moves, jumps and a restore by anchor.
func browse(ctx context.Context, c *client, e *env) {
	for _, sys := range e.systems {
		systems := []string{sys}
		_, _ = c.call(ctx, "browse/system-root", "media.browse",
			models.BrowseParams{Systems: &systems, MaxResults: ptr(100)}, nil)
		_, _ = c.call(ctx, "browse/system-root-index", "media.browse.index",
			models.BrowseParams{Systems: &systems}, nil)
	}
	for _, f := range e.folders {
		browseFolder(ctx, c, f)
	}
}

func browseFolder(ctx context.Context, c *client, f folder) {
	systems := []string{f.system}
	base := func() models.BrowseParams {
		return models.BrowseParams{Systems: &systems, Path: ptr(f.path)}
	}

	p := base()
	p.MaxResults = ptr(100)
	var first models.BrowseResults
	if _, err := c.call(ctx, "browse/folder-open", "media.browse", p, &first); err != nil {
		return
	}
	var index models.BrowseIndexResults
	_, _ = c.call(ctx, "browse/folder-index", "media.browse.index", base(), &index)

	// Serial paging, each reply asking for the next, as a list scroll does.
	cursor := first.Pagination
	for range 10 {
		if cursor == nil || !cursor.HasNextPage || cursor.NextCursor == nil {
			break
		}
		next := base()
		next.MaxResults = ptr(50)
		next.Cursor = cursor.NextCursor
		var page models.BrowseResults
		if _, err := c.call(ctx, "browse/page-cursor", "media.browse", next, &page); err != nil {
			break
		}
		cursor = page.Pagination
	}

	total := first.TotalFiles + first.TotalDirs
	for i := range 3 {
		held := base()
		held.MaxResults = ptr(300)
		held.Offset = ptr(min(total, 300*(i+1)))
		_, _ = c.call(ctx, "browse/page-held-300", "media.browse", held, nil)
	}

	p = base()
	p.MaxResults = ptr(50)
	p.Offset = ptr(total / 2)
	_, _ = c.call(ctx, "browse/offset-mid", "media.browse", p, nil)

	p = base()
	p.MaxResults = ptr(50)
	p.Offset = ptr(max(total-50, 0))
	var last models.BrowseResults
	_, _ = c.call(ctx, "browse/offset-last", "media.browse", p, &last)

	for i, g := range index.Groups {
		if i%max(len(index.Groups)/3, 1) != 0 || g.Cursor == "" {
			continue
		}
		jump := base()
		jump.MaxResults = ptr(50)
		jump.Cursor = ptr(g.Cursor)
		_, _ = c.call(ctx, "browse/letter-jump", "media.browse", jump, nil)
	}

	if n := len(last.Entries); n > 0 {
		restore := base()
		restore.MaxResults = ptr(50)
		restore.AnchorPath = ptr(last.Entries[n/2].Path)
		_, _ = c.call(ctx, "browse/anchor-restore", "media.browse", restore, nil)
	}

	p = base()
	p.MaxResults = ptr(100)
	p.Sort = ptr("name-desc")
	_, _ = c.call(ctx, "browse/folder-open-desc", "media.browse", p, nil)

	p = base()
	p.MaxResults = ptr(1000)
	_, _ = c.call(ctx, "browse/folder-open-1000", "media.browse", p, nil)
}

// tagFilters are the filters filteredBrowse opens: one that matches much of a
// library, a narrow one, a combination, and an exclusion that leaves nearly
// everything and so makes the longest list.
var tagFilters = [][]string{
	{"region:us"},
	{"genre:shmup"},
	{"~genre:action", "~genre:action:platformer", "players:2"},
	{"-unlicensed:hack"},
}

// filteredBrowse opens each system as a flat tag-filtered list and moves
// through it as browseFolder does a folder. A list is read whole on its first
// open, so that open has its own label, as has the one after a tag edit, which
// drops every filtered list Core holds. It toggles a favourite to make the
// edits and leaves it as it found it.
func filteredBrowse(ctx context.Context, c *client, e *env) (err error) {
	target, err := unratedMedia(ctx, c, e, "filtered/check")
	if err != nil {
		return err
	}
	// Whatever the last call was: an edit that reports a failure may still
	// have been made.
	defer func() {
		_, cleanupErr := c.call(context.WithoutCancel(ctx), "filtered/cleanup", "media.tags.update",
			models.MediaTagsUpdateParams{MediaID: ptr(target.id), Remove: []string{favoriteTag}}, nil)
		if cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf(
				"filtered-browse: media %d may still be a favourite: %w", target.id, cleanupErr))
		}
	}()
	favorite := false
	toggle := func() error {
		params := models.MediaTagsUpdateParams{MediaID: ptr(target.id)}
		if favorite {
			params.Remove = []string{favoriteTag}
		} else {
			params.Add = []string{favoriteTag}
		}
		if _, callErr := c.call(ctx, "filtered/tag-edit", "media.tags.update", params, nil); callErr != nil {
			return fmt.Errorf("filtered-browse: edit media %d: %w", target.id, callErr)
		}
		favorite = !favorite
		return nil
	}

	for _, sys := range e.systems {
		for _, tags := range tagFilters {
			filteredList(ctx, c, sys, tags)
			if err := toggle(); err != nil {
				return err
			}
			p := filteredParams(sys, tags)
			p.MaxResults = ptr(100)
			_, _ = c.call(ctx, "filtered/open-after-edit", "media.browse", p, nil)
		}
	}
	return nil
}

func filteredParams(system string, tags []string) models.BrowseParams {
	return models.BrowseParams{
		Systems: &[]string{system}, Tags: &tags, RootView: ptr("contents"), Recursive: true,
	}
}

func filteredList(ctx context.Context, c *client, system string, tags []string) {
	base := func(size int) models.BrowseParams {
		p := filteredParams(system, tags)
		p.MaxResults = ptr(size)
		return p
	}
	var first models.BrowseResults
	if _, err := c.call(ctx, "filtered/open-first", "media.browse", base(100), &first); err != nil {
		return
	}
	var index models.BrowseIndexResults
	_, _ = c.call(ctx, "filtered/index", "media.browse.index", filteredParams(system, tags), &index)
	_, _ = c.call(ctx, "filtered/open-again", "media.browse", base(100), nil)

	cursor := first.Pagination
	for range 5 {
		if cursor == nil || !cursor.HasNextPage || cursor.NextCursor == nil {
			break
		}
		next := base(50)
		next.Cursor = cursor.NextCursor
		var page models.BrowseResults
		if _, err := c.call(ctx, "filtered/page-cursor", "media.browse", next, &page); err != nil {
			break
		}
		cursor = page.Pagination
	}

	total := first.TotalFiles + first.TotalDirs
	p := base(50)
	p.Offset = ptr(max(total-50, 0))
	var last models.BrowseResults
	_, _ = c.call(ctx, "filtered/offset-last", "media.browse", p, &last)

	for i, g := range index.Groups {
		if i%max(len(index.Groups)/3, 1) != 0 || g.Cursor == "" {
			continue
		}
		jump := base(50)
		jump.Cursor = ptr(g.Cursor)
		_, _ = c.call(ctx, "filtered/letter-jump", "media.browse", jump, nil)
	}

	if n := len(last.Entries); n > 0 {
		restore := base(50)
		restore.AnchorPath = ptr(last.Entries[n/2].Path)
		_, _ = c.call(ctx, "filtered/anchor-restore", "media.browse", restore, nil)
	}
}

// search types each query a key at a time. With the frontend's 250 ms
// debounce a typist slower than that sends every prefix; requests are not
// awaited before the next key, so slow replies overlap as they do on device.
func search(ctx context.Context, c *client, e *env, keyGap time.Duration) {
	for _, q := range e.queries {
		var wg sync.WaitGroup
		runes := []rune(q)
		for i := 1; i <= len(runes); i++ {
			prefix := string(runes[:i])
			if strings.HasSuffix(prefix, " ") {
				continue
			}
			wg.Go(func() {
				_, _ = c.call(ctx, "search/keystroke", "media.search", models.SearchParams{
					Query: ptr(prefix), MaxResults: ptr(100), Sort: ptr("name-asc"),
				}, nil)
			})
			select {
			case <-ctx.Done():
				wg.Wait()
				return
			case <-time.After(keyGap):
			}
		}
		wg.Wait()
		_, _ = c.call(ctx, "search/final", "media.search",
			models.SearchParams{Query: ptr(q), MaxResults: ptr(100), Sort: ptr("name-asc")}, nil)
		_, _ = c.call(ctx, "search/final-system", "media.search", models.SearchParams{
			Query: ptr(q), Systems: &[]string{e.systems[0]}, MaxResults: ptr(100), Sort: ptr("name-asc"),
		}, nil)
		_, _ = c.call(ctx, "search/grouped", "media.search", models.SearchParams{
			Query: ptr(q), MaxResults: ptr(100), GroupBy: ptr("title"),
		}, nil)
	}
	_, _ = c.call(ctx, "search/favorites", "media.search", models.SearchParams{
		Query: ptr(""), Tags: &[]string{favoriteTag}, MaxResults: ptr(100),
	}, nil)
	_, _ = c.call(ctx, "search/favorites-added", "media.search", models.SearchParams{
		Query: ptr(""), Tags: &[]string{favoriteTag}, MaxResults: ptr(100), Sort: ptr("added-desc"),
	}, nil)
}

// images fetches covers with the frontend's four requests in flight: a
// 32 px colour preview, then the grid cover, first for covers nothing has
// asked for yet and then the same set again warm.
func images(ctx context.Context, c *client, e *env, n, size int) error {
	refs := e.pickCovers(n)
	if len(refs) == 0 {
		if len(e.usedCovers) > 0 {
			return errors.New("no covers left that an earlier run has not fetched; " +
				"clear the -used-covers file after resetting Core's thumbnail cache")
		}
		log.Warn().Msg("no media with covers: skipping images")
		return nil
	}
	if len(refs) < n {
		return fmt.Errorf("only %d covers are left that an earlier run has not fetched, %d asked for; "+
			"lower -images or reset Core's thumbnail cache and clear the -used-covers file", len(refs), n)
	}
	pass := func(label string, sizes []int) {
		work := make(chan mediaRef)
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for m := range work {
					for _, s := range sizes {
						_, _ = c.call(ctx, fmt.Sprintf("%s-%d", label, s), "media.image", models.MediaImageParams{
							MediaID: ptr(m.id), MaxSize: ptr(int32(s)), //nolint:gosec // a cover size, a few hundred
							ImageTypes: coverTypes, Delivery: e.delivery,
						}, nil)
					}
				}
			})
		}
		for _, m := range refs {
			work <- m
		}
		close(work)
		wg.Wait()
	}
	pass("images/cold", []int{32, size})
	pass("images/warm", []int{32, size})
	for _, m := range refs[:min(len(refs), 10)] {
		_, _ = c.call(ctx, "images/detail-512", "media.image", models.MediaImageParams{
			MediaID: ptr(m.id), MaxSize: ptr(int32(512)), ImageTypes: coverTypes[:1], Delivery: e.delivery,
		}, nil)
	}
	e.fetchedCovers = append(e.fetchedCovers, refs...)
	return nil
}

// details walks a list with the detail pane open: meta for each focused
// item, then the version count, and similar titles for a few.
func details(ctx context.Context, c *client, e *env, n int) {
	refs := e.pickMedia(n, false)
	if len(refs) == 0 {
		return
	}
	for i, m := range refs {
		_, _ = c.call(ctx, "details/meta", "media.meta", models.MediaMetaParams{MediaID: ptr(m.id)}, nil)
		_, _ = c.call(ctx, "details/versions-count", "media.versions",
			models.MediaVersionsParams{MediaID: ptr(m.id), MaxResults: ptr(1)}, nil)
		if i < 10 {
			_, _ = c.call(ctx, "details/similar", "media.similar",
				models.MediaSimilarParams{MediaID: ptr(m.id), MaxResults: ptr(20)}, nil)
		}
	}
	_, _ = c.call(ctx, "details/lookup", "media.lookup", models.MediaLookupParams{
		System: refs[0].system, Name: refs[0].name,
	}, nil)
}

// stress runs `clients` connections, each looping a random mix of the
// browser's calls until the duration ends.
func stress(ctx context.Context, e *env, prefix string, clients int, d time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	label := fmt.Sprintf("%s-%d", prefix, clients)
	conns := make([]*client, 0, clients)
	defer func() {
		for _, c := range conns {
			c.close()
		}
	}()
	for range clients {
		c, err := e.dial(ctx)
		if err != nil {
			return err
		}
		conns = append(conns, c)
	}
	var wg sync.WaitGroup
	for _, c := range conns {
		wg.Go(func() {
			for ctx.Err() == nil {
				randomOp(ctx, c, e, label)
			}
		})
	}
	wg.Wait()
	return nil
}

// randomPrefix is a prefix of q that typing it would produce: whole runes.
func randomPrefix(q string, intn func(int) int) string {
	runes := []rune(q)
	if len(runes) == 0 {
		return q
	}
	return string(runes[:1+intn(len(runes))])
}

func randomOp(ctx context.Context, c *client, e *env, label string) {
	switch e.intn(5) {
	case 0:
		f := e.folders[e.intn(len(e.folders))]
		_, _ = c.call(ctx, label, "media.browse", models.BrowseParams{
			Systems: &[]string{f.system}, Path: ptr(f.path), MaxResults: ptr(100),
			Offset: ptr(e.intn(max(f.files, 1))),
		}, nil)
	case 1:
		q := e.queries[e.intn(len(e.queries))]
		_, _ = c.call(ctx, label, "media.search", models.SearchParams{
			Query: ptr(randomPrefix(q, e.intn)), MaxResults: ptr(100), Sort: ptr("name-asc"),
		}, nil)
	case 2, 3:
		if len(e.covers) == 0 {
			return
		}
		m := e.covers[e.intn(len(e.covers))]
		_, _ = c.call(ctx, label, "media.image", models.MediaImageParams{
			MediaID: ptr(m.id), MaxSize: ptr(int32(128)), ImageTypes: coverTypes, Delivery: e.delivery,
		}, nil)
	default:
		m := e.media[e.intn(len(e.media))]
		_, _ = c.call(ctx, label, "media.meta", models.MediaMetaParams{MediaID: ptr(m.id)}, nil)
	}
}

// unratedMedia picks an item for a scenario that toggles a favourite: one that
// is not a favourite, nor disliked, which adding the favourite would clear.
func unratedMedia(ctx context.Context, c *client, e *env, label string) (*mediaRef, error) {
	for _, m := range e.pickMedia(20, false) {
		var meta models.MediaMetaResponse
		params := models.MediaMetaParams{MediaID: ptr(m.id)}
		if _, err := c.call(ctx, label, "media.meta", params, &meta); err != nil {
			continue
		}
		if !slices.ContainsFunc(meta.Media.Tags, func(t database.TagInfo) bool {
			tag := t.Type + ":" + t.Tag
			return tag == favoriteTag || tag == dislikedTag
		}) {
			return &m, nil
		}
	}
	return nil, errors.New("no item without a favourite or dislike to toggle")
}

// writes toggles a favourite on and off while two clients browse and
// search, to see what a tag write does to readers. It only uses an item
// that is not already a favourite and leaves it as it found it.
func writes(ctx context.Context, c *client, e *env, d time.Duration) error {
	target, err := unratedMedia(ctx, c, e, "writes/check")
	if err != nil {
		return err
	}

	sctx, cancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() { errc <- stress(sctx, e, "writes/readers", 2, d) }()
	deadline := time.Now().Add(d)
	add := true
	for time.Now().Before(deadline) && ctx.Err() == nil {
		params := models.MediaTagsUpdateParams{MediaID: ptr(target.id)}
		if add {
			params.Add = []string{favoriteTag}
		} else {
			params.Remove = []string{favoriteTag}
		}
		_, _ = c.call(ctx, "writes", "media.tags.update", params, nil)
		add = !add
		time.Sleep(500 * time.Millisecond)
	}
	// The target was not a favourite, so it ends as one only if a removal
	// failed: remove once more whatever the last call was.
	_, cleanupErr := c.call(context.WithoutCancel(ctx), "writes/cleanup", "media.tags.update",
		models.MediaTagsUpdateParams{MediaID: ptr(target.id), Remove: []string{favoriteTag}}, nil)
	err = <-errc
	cancel()
	if cleanupErr != nil {
		return fmt.Errorf("writes: media %d may still be a favourite: %w", target.id, cleanupErr)
	}
	return err
}
