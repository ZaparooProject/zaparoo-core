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
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/arcadenames"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
	"github.com/stretchr/testify/assert"
)

func TestTitleValuesMapsEveryField(t *testing.T) {
	t.Parallel()
	values, unknown := titleValues(&arcadenames.Details{
		Players: 2, Controls: []string{"joy:8", "dial"}, Buttons: 6, Rotate: 90,
	})
	assert.Equal(t, []typedValue{
		{Type: tags.TagTypePlayers, Value: "2"},
		{Type: tags.TagTypeInput, Value: tags.TagInputJoystick8},
		{Type: tags.TagTypeInput, Value: tags.TagInputDial},
		{Type: tags.TagTypeInput, Value: "buttons:6"},
		{Type: tags.TagTypeSearch, Value: tags.TagSearchTateCW},
	}, values)
	assert.Empty(t, unknown)
}

func TestTitleValuesReadsJoystickWays(t *testing.T) {
	t.Parallel()
	cases := map[string][]tags.TagValue{
		"joy:4":         {tags.TagInputJoystick4},
		"joy:2":         {tags.TagInputJoystick2H},
		"joy:vertical2": {tags.TagInputJoystick2V},
		"joy:3 (half4)": {tags.TagInputJoystick3},
		"joy:16":        {tags.TagInputJoystick16},
		"joy:5 (half8)": {tags.TagInputJoystick5},
		"joy:strange2":  {tags.TagInputJoystick},
		"joy:1":         {},
		"joy":           {tags.TagInputJoystick},
		"doublejoy:8":   {tags.TagInputJoystickDouble, tags.TagInputJoystick8},
		"doublejoy:16":  {tags.TagInputJoystickDouble, tags.TagInputJoystick16},
		"doublejoy:odd": {tags.TagInputJoystickDouble},
		"mouse":         {tags.TagInputMouse},
		"hanafuda":      {tags.TagInputKeyboardHanafuda},
		"gambling":      {tags.TagInputKeyboardGambling},
	}
	for control, want := range cases {
		values, unknown := titleValues(&arcadenames.Details{Controls: []string{control}})
		got := make([]tags.TagValue, 0, len(values))
		for _, v := range values {
			got = append(got, v.Value)
		}
		assert.Equal(t, want, got, control)
		assert.Empty(t, unknown, control)
	}
}

func TestTitleValuesReportsUnknownControlsAndSkipsIgnoredOnes(t *testing.T) {
	t.Parallel()
	values, unknown := titleValues(&arcadenames.Details{
		Controls: []string{"only_buttons", "keyboard"},
	})
	assert.Empty(t, values)
	assert.Equal(t, []typedValue{{Type: tags.TagTypeInput, Value: "keyboard"}}, unknown)
}

func TestTitleValuesRotation(t *testing.T) {
	t.Parallel()
	for rotate, want := range map[int][]typedValue{
		0:   nil,
		90:  {{Type: tags.TagTypeSearch, Value: tags.TagSearchTateCW}},
		180: nil,
		270: {{Type: tags.TagTypeSearch, Value: tags.TagSearchTateCCW}},
	} {
		values, _ := titleValues(&arcadenames.Details{Rotate: rotate})
		assert.Equal(t, want, values, rotate)
	}
}

func TestEveryMappedValueIsInTheVocabulary(t *testing.T) {
	t.Parallel()
	for ways, value := range joystickWays {
		if value == "" {
			continue // ways that write no joystick
		}
		assert.True(t, tags.IsValidTagValue(tags.TagTypeInput, string(value)), ways)
	}
	for control, value := range controlValues {
		assert.True(t, tags.IsValidTagValue(tags.TagTypeInput, string(value)), control)
	}
	for status, value := range statusValues {
		assert.True(t, tags.IsValidTagValue(tags.TagTypeMameStatus, string(value)), status)
	}
}

func TestEmbeddedCatalogMapsCleanly(t *testing.T) {
	t.Parallel()
	details, _, err := arcadenames.LoadDetails()
	if err != nil {
		t.Fatal(err)
	}
	// Every control type, button count and status MAME uses either maps, is
	// deliberately ignored or is listed here.
	known := map[typedValue]struct{}{}
	unmapped := &scraper.UnmappedValues{}
	for set := range details {
		d := details[set]
		values, unknown := titleValues(&d)
		for _, v := range values {
			assert.True(t, tags.IsValidTagValue(v.Type, string(v.Value)), "%s: %s:%s", set, v.Type, v.Value)
		}
		for _, v := range unknown {
			known[v] = struct{}{}
		}
		if d.Status != "" {
			_, ok := statusValues[d.Status]
			assert.True(t, ok, "%s: status %q", set, d.Status)
		}
		newWriteBuilder("", unmapped).addSet(set, &d, true)
	}
	assert.Empty(t, known, "controls with no mapping")
	assert.Zero(t, unmapped.Count(tags.TagTypeMameParent), "every parent is a valid set name")
}

func TestAddSetWritesStatusOnlyForArchives(t *testing.T) {
	t.Parallel()
	d := &arcadenames.Details{Parent: "puckman", Status: "imperfect"}

	archive := newWriteBuilder("", nil)
	archive.addSet("pacman", d, true)
	assert.Equal(t, "pacman", archive.write.MediaProps[0].Text)
	assert.Equal(t, []string{"mameparent:puckman", "mamestatus:imperfect"}, tagStrings(archive.write.MediaTags))

	descriptor := newWriteBuilder("", nil)
	descriptor.addSet("pacman", d, false)
	assert.Equal(t, []string{"mameparent:puckman"}, tagStrings(descriptor.write.MediaTags))

	unmapped := &scraper.UnmappedValues{}
	odd := newWriteBuilder("", unmapped)
	odd.addSet("pacman", &arcadenames.Details{Status: "broken"}, true)
	assert.Empty(t, odd.write.MediaTags)
	assert.Equal(t, 1, unmapped.Count(tags.TagTypeMameStatus))
}
