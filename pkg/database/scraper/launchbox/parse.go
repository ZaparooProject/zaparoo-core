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

package launchbox

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	// metadataFile, filesFile and mameFile are the archive's members.
	metadataFile = "Metadata.xml"
	filesFile    = "Files.xml"
	mameFile     = "Mame.xml"
	// elementMaxBytes bounds the bytes one top-level element may span, so a
	// malformed archive cannot make the decoder hold an unbounded element.
	elementMaxBytes = 16 << 20
	// memberMaxBytes bounds one uncompressed member.
	memberMaxBytes = 4 << 30
	// ctxCheckEvery is how many elements pass between context checks.
	ctxCheckEvery = 4096
)

var (
	// errElementTooLarge means one element spanned more than
	// elementMaxBytes.
	errElementTooLarge = errors.New("launchbox: archive element too large")
	// errMissingMember means the archive lacks a file it must have.
	errMissingMember = errors.New("launchbox: archive is missing a file")
)

// gameRec is one Game element of Metadata.xml.
type gameRec struct {
	Name                 string `xml:"Name"`
	ReleaseDate          string `xml:"ReleaseDate"`
	ReleaseYear          string `xml:"ReleaseYear"`
	Overview             string `xml:"Overview"`
	MaxPlayers           string `xml:"MaxPlayers"`
	ReleaseType          string `xml:"ReleaseType"`
	Cooperative          string `xml:"Cooperative"`
	DatabaseID           string `xml:"DatabaseID"`
	CommunityRating      string `xml:"CommunityRating"`
	CommunityRatingCount string `xml:"CommunityRatingCount"`
	Platform             string `xml:"Platform"`
	WikipediaURL         string `xml:"WikipediaURL"`
	ESRB                 string `xml:"ESRB"`
	Genres               string `xml:"Genres"`
	Developer            string `xml:"Developer"`
	Publisher            string `xml:"Publisher"`
	SteamAppID           string `xml:"SteamAppId"`
	// TODO: VideoURL, and the DOSBox fields (DOS, StartupFile, StartupParameters,
	// SetupFile), are not imported.
}

// altNameRec is one GameAlternateName element.
type altNameRec struct {
	AlternateName string `xml:"AlternateName"`
	DatabaseID    string `xml:"DatabaseID"`
	Region        string `xml:"Region"`
}

// imageRec is one GameImage element.
type imageRec struct {
	DatabaseID string `xml:"DatabaseID"`
	FileName   string `xml:"FileName"`
	Type       string `xml:"Type"`
	Region     string `xml:"Region"`
	CRC32      string `xml:"CRC32"`
}

// fileRec is one File element of Files.xml: a dump's filename, without its
// extension, and the game LaunchBox files it under.
type fileRec struct {
	Platform string `xml:"Platform"`
	FileName string `xml:"FileName"`
	GameName string `xml:"GameName"`
}

// mameRec is one MameFile element of Mame.xml.
//
// TODO: MameListItem lists and the platform specifications in Platforms.xml
// are not imported.
type mameRec struct {
	FileName    string `xml:"FileName"`
	Name        string `xml:"Name"`
	Status      string `xml:"Status"`
	Developer   string `xml:"Developer"`
	Publisher   string `xml:"Publisher"`
	Year        string `xml:"Year"`
	CloneOf     string `xml:"CloneOf"`
	IsBootleg   string `xml:"IsBootleg"`
	IsHack      string `xml:"IsHack"`
	IsMature    string `xml:"IsMature"`
	Genre       string `xml:"Genre"`
	PlayMode    string `xml:"PlayMode"`
	Language    string `xml:"Language"`
	Series      string `xml:"Series"`
	controllers []string
}

// controllerRec is one ControllerSupport element of Mame.xml.
type controllerRec struct {
	ControllerName string `xml:"ControllerName"`
	FileName       string `xml:"FileName"`
}

// image is a kept GameImage.
type image struct {
	fileName string
	kind     string
	region   string
	crc      string
}

// game is a kept Game.
type game struct {
	rec gameRec
	id  int64
}

// wants is what the library asks of the archive.
type wants struct {
	// keys are platform+"\x00"+title slug pairs a row could match.
	keys map[string]struct{}
	// slugger slugs a title the way each platform's systems slug filenames.
	slugger *slugger
	// stems are lowercased filename stems of the rows, Files.xml's key.
	stems map[string]struct{}
	// sets are the MAME set names of arcade rows.
	sets map[string]struct{}
	// platforms are the LaunchBox platforms the library's systems use.
	platforms map[string]struct{}
}

// catalog is what one run reads from the archive.
type catalog struct {
	// games are the Game records some row may match, by ID.
	games map[int64]*game
	// names and alts map platform+"\x00"+slug to the IDs of games with that
	// name or alternate name.
	names map[string][]int64
	alts  map[string][]int64
	// altIDs are the games an alternate name matched.
	altIDs map[int64]struct{}
	// images are the kept games' images, in archive order.
	images map[int64][]image
	// files maps platform+"\x00"+lowercased stem to Files.xml's game name.
	files map[string]string
	// mame holds the wanted sets' records.
	mame map[string]*mameRec
}

func key(platform, slug string) string {
	return platform + "\x00" + slug
}

// budget is a reader that fails once one element has read more than its
// allowance since the last reset.
type budget struct {
	r    io.Reader
	left int64
}

func (b *budget) reset() { b.left = elementMaxBytes }

func (b *budget) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, errElementTooLarge
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.r.Read(p)
	b.left -= int64(n)
	return n, err //nolint:wrapcheck // passed through to the decoder
}

// member opens one file of the archive.
func member(zr *zip.Reader, name string) (io.ReadCloser, error) {
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		if f.UncompressedSize64 > memberMaxBytes {
			return nil, fmt.Errorf("%w (%s)", errTooLarge, name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("launchbox: open %s: %w", name, err)
		}
		return rc, nil
	}
	return nil, fmt.Errorf("%w: %s", errMissingMember, name)
}

// walk streams a member's top-level elements to visit, which decodes the
// ones it wants and skips the rest. visit returning false stops the walk.
func walk(
	ctx context.Context, zr *zip.Reader, name string,
	visit func(d *xml.Decoder, start *xml.StartElement) (bool, error),
) error {
	rc, err := member(zr, name)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	b := &budget{r: io.LimitReader(rc, memberMaxBytes)}
	b.reset()
	d := xml.NewDecoder(b)
	depth := 0
	for n := 0; ; n++ {
		if n%ctxCheckEvery == 0 {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("launchbox: %w", err)
			}
		}
		b.reset()
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("launchbox: read %s: %w", name, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				depth++
				continue
			}
			more, err := visit(d, &t)
			if err != nil {
				return fmt.Errorf("launchbox: read %s: %w", name, err)
			}
			if !more {
				return nil
			}
		case xml.EndElement:
			depth--
		}
	}
}

// databaseID parses a positive LaunchBox ID.
func databaseID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	return id, err == nil && id > 0
}

// readFiles reads the Files.xml entries of the rows' stems on the wanted
// platforms, and adds the slugs of their game names to the wanted keys.
func readFiles(ctx context.Context, zr *zip.Reader, w *wants) (map[string]string, error) {
	files := make(map[string]string)
	err := walk(ctx, zr, filesFile, func(d *xml.Decoder, start *xml.StartElement) (bool, error) {
		if start.Name.Local != "File" {
			return true, d.Skip() //nolint:wrapcheck // labelled by walk
		}
		var f fileRec
		if decErr := d.DecodeElement(&f, start); decErr != nil {
			return false, decErr //nolint:wrapcheck // labelled by walk
		}
		if _, ok := w.platforms[f.Platform]; !ok {
			return true, nil
		}
		stem := strings.ToLower(strings.TrimSpace(f.FileName))
		if _, ok := w.stems[stem]; !ok {
			return true, nil
		}
		name := strings.TrimSpace(f.GameName)
		if name == "" {
			return true, nil
		}
		files[key(f.Platform, stem)] = name
		for _, slug := range w.slugger.slugs(f.Platform, name) {
			w.keys[key(f.Platform, slug)] = struct{}{}
		}
		return true, nil
	})
	if errors.Is(err, errMissingMember) {
		// An archive without the file still matches by title.
		return files, nil
	}
	return files, err
}

// readMetadata reads the Game records, alternate names and images the rows
// could use. Metadata.xml lists every Game, then the alternate names, then
// the images, so one pass decides which games are wanted and collects their
// images; a game first seen through an alternate name needs a second pass
// for its record. An archive out of that order is read again with every
// game's platform already known.
func readMetadata(ctx context.Context, zr *zip.Reader, w *wants, cat *catalog) error {
	platformOf := make(map[int64]string)
	ordered, err := scanMetadata(ctx, zr, w, cat, platformOf, true)
	if err != nil {
		return err
	}
	if !ordered {
		cat.resetMetadata()
		if _, err := scanMetadata(ctx, zr, w, cat, platformOf, false); err != nil {
			return err
		}
	}
	missing := make(map[int64]struct{})
	for id := range cat.altIDs {
		if _, ok := cat.games[id]; !ok {
			missing[id] = struct{}{}
		}
	}
	if len(missing) == 0 && ordered {
		return nil
	}
	return readMissing(ctx, zr, cat, missing, !ordered)
}

// Phases of Metadata.xml, in the order it lists them.
const (
	phaseGames = iota
	phaseAlts
	phaseImages
)

// scanMetadata is one pass over Metadata.xml. platformOf is filled with the
// platform of every game on a wanted platform; when a pass finds it already
// filled, alternate names of games listed later still resolve. ordered is
// false when the archive was not in its usual order.
func scanMetadata(
	ctx context.Context, zr *zip.Reader, w *wants, cat *catalog, platformOf map[int64]string, images bool,
) (ordered bool, err error) {
	ordered = true
	phase := phaseGames
	enter := func(p int) {
		if p < phase {
			ordered = false
		}
		phase = max(phase, p)
	}
	err = walk(ctx, zr, metadataFile, func(d *xml.Decoder, start *xml.StartElement) (bool, error) {
		switch start.Name.Local {
		case "Game":
			enter(phaseGames)
			var g gameRec
			if decErr := d.DecodeElement(&g, start); decErr != nil {
				return false, decErr //nolint:wrapcheck // labelled by walk
			}
			id, ok := databaseID(g.DatabaseID)
			if !ok {
				return true, nil
			}
			if _, ok := w.platforms[g.Platform]; !ok {
				return true, nil
			}
			platformOf[id] = g.Platform
			cat.keepByName(w, id, &g)
		case "GameAlternateName":
			enter(phaseAlts)
			var a altNameRec
			if decErr := d.DecodeElement(&a, start); decErr != nil {
				return false, decErr //nolint:wrapcheck // labelled by walk
			}
			id, ok := databaseID(a.DatabaseID)
			if !ok {
				return true, nil
			}
			if platform, ok := platformOf[id]; ok {
				cat.addAlt(w, id, platform, a.AlternateName)
			}
		case "GameImage":
			enter(phaseImages)
			if !images {
				return true, d.Skip() //nolint:wrapcheck // labelled by walk
			}
			var im imageRec
			if decErr := d.DecodeElement(&im, start); decErr != nil {
				return false, decErr //nolint:wrapcheck // labelled by walk
			}
			if id, ok := databaseID(im.DatabaseID); ok && cat.wanted(id) {
				cat.addImage(id, &im)
			}
		default:
			return true, d.Skip() //nolint:wrapcheck // labelled by walk
		}
		return true, nil
	})
	return ordered, err
}

// readMissing reads the Game records of games matched only by an alternate
// name, and, when images is true, every wanted game's images.
func readMissing(
	ctx context.Context, zr *zip.Reader, cat *catalog, missing map[int64]struct{}, images bool,
) error {
	wanted := make(map[int64]struct{}, len(cat.games)+len(missing))
	for id := range cat.games {
		wanted[id] = struct{}{}
	}
	for id := range missing {
		wanted[id] = struct{}{}
	}
	if images {
		cat.images = make(map[int64][]image)
	}
	return walk(ctx, zr, metadataFile, func(d *xml.Decoder, start *xml.StartElement) (bool, error) {
		if !images && len(missing) == 0 {
			return false, nil
		}
		switch start.Name.Local {
		case "Game":
			if len(missing) == 0 {
				return true, d.Skip() //nolint:wrapcheck // labelled by walk
			}
			var g gameRec
			if decErr := d.DecodeElement(&g, start); decErr != nil {
				return false, decErr //nolint:wrapcheck // labelled by walk
			}
			id, ok := databaseID(g.DatabaseID)
			if !ok {
				return true, nil
			}
			if _, want := missing[id]; want {
				delete(missing, id)
				cat.keep(id, &g)
			}
		case "GameImage":
			if !images {
				if len(missing) == 0 {
					return false, nil
				}
				return true, d.Skip() //nolint:wrapcheck // labelled by walk
			}
			var im imageRec
			if decErr := d.DecodeElement(&im, start); decErr != nil {
				return false, decErr //nolint:wrapcheck // labelled by walk
			}
			id, ok := databaseID(im.DatabaseID)
			if !ok {
				return true, nil
			}
			if _, want := wanted[id]; want {
				cat.addImage(id, &im)
			}
		default:
			return true, d.Skip() //nolint:wrapcheck // labelled by walk
		}
		return true, nil
	})
}

// readMame reads the wanted sets' records and their controllers.
func readMame(ctx context.Context, zr *zip.Reader, sets map[string]struct{}) (map[string]*mameRec, error) {
	out := make(map[string]*mameRec)
	if len(sets) == 0 {
		return out, nil
	}
	err := walk(ctx, zr, mameFile, func(d *xml.Decoder, start *xml.StartElement) (bool, error) {
		switch start.Name.Local {
		case "MameFile":
			var m mameRec
			if decErr := d.DecodeElement(&m, start); decErr != nil {
				return false, decErr //nolint:wrapcheck // labelled by walk
			}
			set := strings.ToLower(strings.TrimSpace(m.FileName))
			if _, ok := sets[set]; ok {
				if prev, dup := out[set]; dup {
					m.controllers = prev.controllers
				}
				out[set] = &m
			}
		case "ControllerSupport":
			var c controllerRec
			if decErr := d.DecodeElement(&c, start); decErr != nil {
				return false, decErr //nolint:wrapcheck // labelled by walk
			}
			set := strings.ToLower(strings.TrimSpace(c.FileName))
			if _, ok := sets[set]; !ok {
				return true, nil
			}
			m, ok := out[set]
			if !ok {
				m = &mameRec{FileName: set}
				out[set] = m
			}
			m.controllers = appendUnique(m.controllers, strings.TrimSpace(c.ControllerName))
		default:
			return true, d.Skip() //nolint:wrapcheck // labelled by walk
		}
		return true, nil
	})
	if errors.Is(err, errMissingMember) {
		return out, nil
	}
	return out, err
}

func newCatalog() *catalog {
	return &catalog{
		games:  make(map[int64]*game),
		names:  make(map[string][]int64),
		alts:   make(map[string][]int64),
		altIDs: make(map[int64]struct{}),
		images: make(map[int64][]image),
		files:  make(map[string]string),
		mame:   make(map[string]*mameRec),
	}
}

// resetMetadata drops what a Metadata.xml pass collected.
func (c *catalog) resetMetadata() {
	c.games = make(map[int64]*game)
	c.names = make(map[string][]int64)
	c.alts = make(map[string][]int64)
	c.altIDs = make(map[int64]struct{})
	c.images = make(map[int64][]image)
}

// keepByName keeps a Game whose name some row could match.
func (c *catalog) keepByName(w *wants, id int64, g *gameRec) {
	kept := false
	for _, slug := range w.slugger.slugs(g.Platform, g.Name) {
		k := key(g.Platform, slug)
		if _, want := w.keys[k]; !want {
			continue
		}
		c.names[k] = appendUnique(c.names[k], id)
		kept = true
	}
	if kept {
		c.keep(id, g)
	}
}

// addAlt records an alternate name some row could match.
func (c *catalog) addAlt(w *wants, id int64, platform, name string) {
	for _, slug := range w.slugger.slugs(platform, name) {
		k := key(platform, slug)
		if _, want := w.keys[k]; want {
			c.alts[k] = appendUnique(c.alts[k], id)
			c.altIDs[id] = struct{}{}
		}
	}
}

func (c *catalog) keep(id int64, g *gameRec) {
	if _, ok := c.games[id]; ok {
		return
	}
	rec := *g
	rec.Overview = truncateRunes(strings.TrimSpace(rec.Overview), maxDescriptionLength)
	c.games[id] = &game{id: id, rec: rec}
}

// wanted reports whether a game's images are kept: its name or an alternate
// name matched.
func (c *catalog) wanted(id int64) bool {
	if _, ok := c.games[id]; ok {
		return true
	}
	_, ok := c.altIDs[id]
	return ok
}

func (c *catalog) addImage(id int64, im *imageRec) {
	c.images[id] = append(c.images[id], image{
		fileName: strings.TrimSpace(im.FileName),
		kind:     strings.TrimSpace(im.Type),
		region:   strings.TrimSpace(im.Region),
		crc:      strings.TrimSpace(im.CRC32),
	})
}

func appendUnique[T comparable](list []T, v T) []T {
	for _, have := range list {
		if have == v {
			return list
		}
	}
	return append(list, v)
}

// truncateRunes cuts s to at most n runes.
func truncateRunes(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return strings.TrimSpace(s[:i])
		}
		count++
	}
	return s
}
