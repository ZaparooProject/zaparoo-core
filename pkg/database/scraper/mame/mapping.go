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

package mame

import (
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/arcadenames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// joystickWays maps a MAME joystick's ways to the input value naming that
// throw. Ways with no value here, such as "strange2" (two directions that are
// not opposite), write a plain joystick. MAME writes "1" when a game reads a
// single direction, as guitar, drum and gear-lever games do; that is no
// joystick, so it writes nothing.
var joystickWays = map[string]tags.TagValue{ //nolint:gochecknoglobals // Static mapping table.
	"16":        tags.TagInputJoystick16,
	"8":         tags.TagInputJoystick8,
	"5 (half8)": tags.TagInputJoystick5,
	"4":         tags.TagInputJoystick4,
	"3 (half4)": tags.TagInputJoystick3,
	"2":         tags.TagInputJoystick2H,
	"vertical2": tags.TagInputJoystick2V,
	"1":         "",
}

// controlValues maps MAME's other control types to input values.
var controlValues = map[string]tags.TagValue{ //nolint:gochecknoglobals // Static mapping table.
	"stick":      tags.TagInputStick,
	"paddle":     tags.TagInputPaddle,
	"dial":       tags.TagInputDial,
	"trackball":  tags.TagInputTrackball,
	"lightgun":   tags.TagInputLightgun,
	"pedal":      tags.TagInputPedals1,
	"positional": tags.TagInputPositional,
	"mahjong":    tags.TagInputKeyboardMahjong,
	"hanafuda":   tags.TagInputKeyboardHanafuda,
	"gambling":   tags.TagInputKeyboardGambling,
	"mouse":      tags.TagInputMouse,
}

// ignoredControls are MAME control types that deliberately write nothing.
// only_buttons says the machine has no stick, which the button count already
// covers.
var ignoredControls = map[string]struct{}{ //nolint:gochecknoglobals // Static lookup set.
	"only_buttons": {},
}

// statusValues maps MAME's driver status to its mamestatus value.
var statusValues = map[string]tags.TagValue{ //nolint:gochecknoglobals // Static mapping table.
	"good":        tags.TagMameStatusGood,
	"imperfect":   tags.TagMameStatusImperfect,
	"preliminary": tags.TagMameStatusPreliminary,
}

// typedValue is one tag before it is written.
type typedValue struct {
	Type  tags.TagType
	Value tags.TagValue
}

// titleValues lists what a set says about its game: the players it seats, its
// controls and button count, and whether its screen is turned on its side.
// unknown holds the values MAME gave that have no mapping.
func titleValues(d *arcadenames.Details) (values, unknown []typedValue) {
	add := func(tagType tags.TagType, value tags.TagValue) {
		values = append(values, typedValue{Type: tagType, Value: value})
	}
	if d.Players > 0 {
		add(tags.TagTypePlayers, tags.TagValue(strconv.Itoa(d.Players)))
	}
	for _, control := range d.Controls {
		kind, ways, _ := strings.Cut(control, ":")
		switch kind {
		case "joy", "doublejoy":
			if kind == "doublejoy" {
				add(tags.TagTypeInput, tags.TagInputJoystickDouble)
			}
			if value, ok := joystickWays[ways]; ok {
				if value != "" {
					add(tags.TagTypeInput, value)
				}
			} else if kind == "joy" {
				add(tags.TagTypeInput, tags.TagInputJoystick)
			}
			continue
		}
		if value, ok := controlValues[kind]; ok {
			add(tags.TagTypeInput, value)
			continue
		}
		if _, ignored := ignoredControls[kind]; !ignored {
			unknown = append(unknown, typedValue{Type: tags.TagTypeInput, Value: tags.TagValue(control)})
		}
	}
	if d.Buttons > 0 {
		add(tags.TagTypeInput, tags.TagValue("buttons:"+strconv.Itoa(d.Buttons)))
	}
	// MAME rotates a screen clockwise by 90 degrees and anticlockwise by 270.
	// A 180-degree screen is a horizontal monitor mounted upside down, which
	// emulators turn back, so it writes nothing.
	switch d.Rotate {
	case 90:
		add(tags.TagTypeSearch, tags.TagSearchTateCW)
	case 270:
		add(tags.TagTypeSearch, tags.TagSearchTateCCW)
	}
	return values, unknown
}

// writeBuilder accumulates one media row's write, keeping each tag distinct.
// A value the vocabulary would refuse is reported rather than written.
type writeBuilder struct {
	write    *database.ScrapeWrite
	seen     map[typedValue]struct{}
	unmapped *scraper.UnmappedValues
}

func newWriteBuilder(runID string, unmapped *scraper.UnmappedValues) *writeBuilder {
	b := &writeBuilder{
		write:    &database.ScrapeWrite{Sentinel: scraper.SentinelTagInfo(scraperID), TagSource: scraperID},
		seen:     make(map[typedValue]struct{}),
		unmapped: unmapped,
	}
	if runID != "" {
		b.write.MediaTags = append(b.write.MediaTags, scraper.RunTagInfo(scraperID, runID))
	}
	return b
}

func (b *writeBuilder) note(tagType tags.TagType, raw string) {
	if b.unmapped != nil {
		b.unmapped.Note(scraperID, tagType, raw)
	}
}

func (b *writeBuilder) add(target *[]database.TagInfo, value typedValue) {
	if value.Value == "" {
		return
	}
	if !tags.IsValidTagValue(value.Type, string(value.Value)) {
		b.note(value.Type, string(value.Value))
		return
	}
	if _, dup := b.seen[value]; dup {
		return
	}
	b.seen[value] = struct{}{}
	*target = append(*target, database.TagInfo{Type: string(value.Type), Tag: string(value.Value)})
}

// addTitle writes what the set says about its game to the title.
func (b *writeBuilder) addTitle(d *arcadenames.Details) {
	values, unknown := titleValues(d)
	for _, value := range values {
		b.add(&b.write.TitleTags, value)
	}
	for _, value := range unknown {
		b.note(value.Type, string(value.Value))
	}
}

// addSet writes the set's identity to the media row it matched: its set name,
// the set it is a clone of and, for a set archive MAME runs, how well MAME
// emulates it. A MiSTer descriptor names the set its core recreates, which
// MAME's driver status says nothing about.
func (b *writeBuilder) addSet(setName string, d *arcadenames.Details, archive bool) {
	b.write.MediaProps = append(b.write.MediaProps, database.MediaProperty{
		TypeTag: tags.PropertyTypeTag(tags.TagPropertyMAMESetName),
		Text:    setName,
	})
	if d.Parent != "" && d.Parent != setName {
		b.add(&b.write.MediaTags, typedValue{Type: tags.TagTypeMameParent, Value: tags.TagValue(d.Parent)})
	}
	if !archive || d.Status == "" {
		return
	}
	if value, ok := statusValues[d.Status]; ok {
		b.add(&b.write.MediaTags, typedValue{Type: tags.TagTypeMameStatus, Value: value})
	} else {
		b.note(tags.TagTypeMameStatus, d.Status)
	}
}
