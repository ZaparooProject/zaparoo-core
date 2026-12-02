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
	"encoding/xml"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBundleVersion(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"2.23.0":           "2.23.0",
		"v2.23.0":          "2.23.0",
		"2.23.0-beta.1":    "2.23.0",
		"2.23.0+build.5":   "2.23.0",
		"2.23":             "2.23",
		"abc1234-dev":      "0.0.0",
		"0.0.0-buildcheck": "0.0.0",
		"1.2.3.4":          "0.0.0",
		"":                 "0.0.0",
		"2..0":             "0.0.0",
		"2.-1.0":           "0.0.0",
	} {
		assert.Equal(t, want, bundleVersion(in), in)
	}
}

type plistItem struct {
	XMLName xml.Name
	Value   string `xml:",chardata"`
}

type plistItems struct {
	Items []plistItem `xml:",any"`
}

type plistDoc struct {
	Dict plistItems `xml:"dict"`
}

// plistDict reads the top-level dict of a plist into key to element, where
// the element is the value's tag name and its text.
func plistDict(t *testing.T, body []byte) map[string][2]string {
	t.Helper()
	var doc plistDoc
	require.NoError(t, xml.Unmarshal(body, &doc))
	out := make(map[string][2]string)
	items := doc.Dict.Items
	require.Zero(t, len(items)%2, "every key has a value")
	for i := 0; i < len(items); i += 2 {
		require.Equal(t, "key", items[i].XMLName.Local)
		out[items[i].Value] = [2]string{items[i+1].XMLName.Local, items[i+1].Value}
	}
	return out
}

func TestRender_RealTemplate(t *testing.T) {
	t.Parallel()

	tmpl, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "cmd", "mac", "app", "Info.plist.tmpl"))
	require.NoError(t, err)

	body, err := render(string(tmpl), "2.23.0-beta.1", 2026)
	require.NoError(t, err)
	d := plistDict(t, body)

	assert.Equal(t, [2]string{"string", "org.zaparoo.core"}, d["CFBundleIdentifier"])
	assert.Equal(t, [2]string{"string", "Zaparoo Core"}, d["CFBundleExecutable"])
	assert.Equal(t, [2]string{"string", "icon.icns"}, d["CFBundleIconFile"])
	assert.Equal(t, [2]string{"string", "2.23.0"}, d["CFBundleVersion"])
	assert.Equal(t, [2]string{"string", "2.23.0"}, d["CFBundleShortVersionString"])
	assert.Equal(t, [2]string{"string", "13.0"}, d["LSMinimumSystemVersion"])
	assert.Equal(t, [2]string{"true", ""}, d["LSUIElement"])
	assert.Equal(t, [2]string{"true", ""}, d["LSMultipleInstancesProhibited"])
	assert.Equal(t, "string", d["NSBluetoothAlwaysUsageDescription"][0])
	assert.NotEmpty(t, d["NSBluetoothAlwaysUsageDescription"][1])
	assert.Contains(t, d["NSHumanReadableCopyright"][1], "2026")
}

func TestRender_BadTemplate(t *testing.T) {
	t.Parallel()

	_, err := render("{{.Missing}}", "1.0.0", 2026)
	require.Error(t, err)
	_, err = render("{{", "1.0.0", 2026)
	require.Error(t, err)
}
