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
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/zstdembed"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArcadeKeepsOnlyRunnableArcadeMachines(t *testing.T) {
	t.Parallel()
	base := machine{Runnable: "yes", ROMs: []present{{}}, Displays: []display{{}}}
	tests := []struct {
		edit func(*machine)
		name string
		want bool
	}{
		{name: "a plain arcade set", edit: func(*machine) {}, want: true},
		{name: "a set with a joystick control", edit: func(m *machine) {
			m.Input.Controls = []control{{Type: "joy"}}
		}, want: true},
		{name: "a BIOS entry", edit: func(m *machine) { m.IsBIOS = "yes" }, want: false},
		{name: "a device entry", edit: func(m *machine) { m.IsDevice = "yes" }, want: false},
		{name: "a mechanical machine", edit: func(m *machine) { m.IsMechanical = "yes" }, want: false},
		{name: "a non-runnable machine", edit: func(m *machine) { m.Runnable = "no" }, want: false},
		{name: "no ROMs or disks", edit: func(m *machine) { m.ROMs = nil }, want: false},
		{name: "a disk instead of ROMs", edit: func(m *machine) {
			m.ROMs = nil
			m.Disks = []present{{}}
		}, want: true},
		{name: "no display", edit: func(m *machine) { m.Displays = nil }, want: false},
		{name: "a software list, like a console", edit: func(m *machine) {
			m.SoftLists = []present{{}}
		}, want: false},
		{name: "a keyboard control, like a computer", edit: func(m *machine) {
			m.Input.Controls = []control{{Type: "keyboard"}}
		}, want: false},
		{name: "a keypad control", edit: func(m *machine) {
			m.Input.Controls = []control{{Type: "keypad"}}
		}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := base
			tt.edit(&m)
			assert.Equal(t, tt.want, arcade(&m))
		})
	}
}

func TestCleanCollapsesWhitespace(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "Donkey Kong", clean("Donkey Kong"))
	assert.Equal(t, "US set 1", clean("US\tset\n1"))
	assert.Equal(t, "a b", clean("  a   b  "))
	assert.Empty(t, clean("\t\n "))
}

func TestOpenReadsPlainAndZippedMachineLists(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	plain := filepath.Join(dir, "mame.xml")
	require.NoError(t, os.WriteFile(plain, []byte("<mame/>"), 0o600))
	r, err := open(plain)
	require.NoError(t, err)
	data, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, "<mame/>", string(data))
	require.NoError(t, r.Close())

	zipped := filepath.Join(dir, "mame0289lx.zip")
	writeZip(t, zipped, map[string]string{"mame0289.xml": "<mame/>"})
	r, err = open(zipped)
	require.NoError(t, err)
	data, err = io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, "<mame/>", string(data))
	require.NoError(t, r.Close())

	noXML := filepath.Join(dir, "empty.zip")
	writeZip(t, noXML, map[string]string{"readme.txt": "hi"})
	_, err = open(noXML)
	require.ErrorContains(t, err, "no .xml machine list")

	_, err = open(filepath.Join(dir, "missing.zip"))
	require.Error(t, err)
	_, err = open(filepath.Join(dir, "missing.xml"))
	require.Error(t, err)
}

func writeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path) //nolint:gosec // test fixture path
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	for name, contents := range files {
		w, createErr := zw.Create(name)
		require.NoError(t, createErr)
		_, writeErr := w.Write([]byte(contents))
		require.NoError(t, writeErr)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
}

const testMachineList = `<?xml version="1.0"?>
<mame build="0.267 (mame4all)">
	<machine name="dkong" runnable="yes">
		<description>Donkey Kong (US set 1)</description>
		<year>1981</year>
		<manufacturer>Nintendo of America</manufacturer>
		<rom/>
		<display/>
	</machine>
	<machine name="neogeo" isbios="yes" runnable="yes">
		<description>Neo-Geo</description>
		<year>1990</year>
		<manufacturer>SNK</manufacturer>
		<rom/>
		<display/>
	</machine>
	<machine name="pacman" cloneof="puckman" runnable="yes">
		<description>	Pac-Man  </description>
		<year>1980</year>
		<manufacturer>Namco</manufacturer>
		<rom/>
		<display rotate="90"/>
		<display rotate="0"/>
		<input players="2">
			<control type="joy" player="1" ways="4"/>
			<control type="joy" player="2" ways="4"/>
		</input>
		<driver status="good" emulation="good"/>
	</machine>
	<machine name="apple2" runnable="yes">
		<description>Apple II</description>
		<year>1977</year>
		<manufacturer>Apple</manufacturer>
		<rom/>
		<display/>
		<softwarelist name="apple2_flop"/>
	</machine>
	<machine name="nodesc" runnable="yes">
		<description>   </description>
		<year>1999</year>
		<manufacturer>Nobody</manufacturer>
		<rom/>
		<display/>
	</machine>
</mame>
`

func TestRunWritesSortedArcadeCatalog(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := filepath.Join(dir, "mame.xml")
	require.NoError(t, os.WriteFile(in, []byte(testMachineList), 0o600))
	out := filepath.Join(dir, "names.tsv.zst")
	detailsOut := filepath.Join(dir, "details.tsv.zst")

	require.NoError(t, run(in, out, detailsOut))

	rows := readCatalog(t, out)
	require.Len(t, rows, 3, "the header plus only runnable arcade sets with a description")
	assert.Equal(t, "# MAME 0.267", rows[0], "the build's version, not its full string")
	assert.Equal(t, "dkong\tDonkey Kong (US set 1)\t1981\tNintendo of America", rows[1])
	// pacman sorts after dkong and its description is trimmed and collapsed.
	assert.Equal(t, "pacman\tPac-Man\t1980\tNamco", rows[2])

	assert.Equal(t, []string{
		"# MAME 0.267",
		"dkong\t\t\t\t\t\t",
		// The first screen's rotation, and each control type once.
		"pacman\tpuckman\t90\t2\tjoy:4\t\tgood",
	}, readCatalog(t, detailsOut), "the same sets as the names catalog")
}

func TestRunLeavesUnchangedCatalogsAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := filepath.Join(dir, "mame.xml")
	require.NoError(t, os.WriteFile(in, []byte(testMachineList), 0o600))
	out := filepath.Join(dir, "names.tsv.zst")
	detailsOut := filepath.Join(dir, "details.tsv.zst")
	require.NoError(t, run(in, out, detailsOut))

	// Stand-in bytes that decompress to the same text but differ from what
	// this compressor writes, as a catalog packed by an older one would.
	rows := readCatalog(t, out)
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderCRC(false))
	require.NoError(t, err)
	marked := enc.EncodeAll([]byte(strings.Join(rows, "\n")+"\n"), nil)
	require.NoError(t, enc.Close())
	fresh, err := zstdembed.Compress([]byte(strings.Join(rows, "\n") + "\n"))
	require.NoError(t, err)
	require.NotEqual(t, fresh, marked)
	require.NoError(t, os.WriteFile(out, marked, 0o600))

	require.NoError(t, run(in, out, detailsOut))

	data, err := os.ReadFile(out) //nolint:gosec // test fixture path
	require.NoError(t, err)
	assert.Equal(t, marked, data, "same contents, so the file is not rewritten")

	require.NoError(t, os.WriteFile(in, []byte(strings.Replace(testMachineList, "1981", "1982", 1)), 0o600))
	require.NoError(t, run(in, out, detailsOut))
	assert.Equal(t, "dkong\tDonkey Kong (US set 1)\t1982\tNintendo of America", readCatalog(t, out)[1])
}

func TestControlsListsEachTypeOnceWithItsWays(t *testing.T) {
	t.Parallel()
	m := machine{Input: input{Controls: []control{
		{Type: "joy", Ways: "8"},
		{Type: "joy", Ways: "8"},
		{Type: "doublejoy", Ways: "4"},
		{Type: "joy", Ways: "5 (half8)"},
		{Type: "dial", Ways: "ignored"},
		{Type: " "},
		{Type: "pedal"},
	}}}
	assert.Equal(t, "joy:8,doublejoy:4,joy:5 (half8),dial,pedal", controls(&m))
	assert.Empty(t, controls(&machine{}))
}

func TestButtonsIgnoresKeyboardLikePanels(t *testing.T) {
	t.Parallel()
	m := machine{Input: input{Controls: []control{
		{Type: "joy", Buttons: "3"},
		{Type: "mahjong", Buttons: "40"},
		{Type: "hanafuda", Buttons: "20"},
		{Type: "gambling", Buttons: "30"},
		{Type: "dial", Buttons: "x"},
		{Type: "only_buttons", Buttons: "4"},
	}}}
	assert.Equal(t, "4", buttons(&m))
	assert.Empty(t, buttons(&machine{Input: input{Controls: []control{{Type: "mahjong", Buttons: "40"}}}}))
}

func TestRotateReadsTheFirstScreen(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "270", rotate(&machine{Displays: []display{{Rotate: "270"}, {Rotate: "0"}}}))
	assert.Empty(t, rotate(&machine{}))
}

func readCatalog(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test fixture path
	require.NoError(t, err)
	zr, err := zstdembed.NewReader(bytes.NewReader(data))
	require.NoError(t, err)
	t.Cleanup(func() { _ = zr.Close() })
	contents, err := io.ReadAll(zr)
	require.NoError(t, err)
	return strings.Split(strings.TrimRight(string(contents), "\n"), "\n")
}

func TestRunReportsAnUnreadableInput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := filepath.Join(dir, "names.tsv.zst")

	err := run(filepath.Join(dir, "missing.xml"), out, filepath.Join(dir, "details.tsv.zst"))

	require.Error(t, err)
	_, statErr := os.Stat(out)
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestRunReportsUnparsableXML(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	in := filepath.Join(dir, "mame.xml")
	require.NoError(t, os.WriteFile(in, []byte("<mame><machine name=\"x\">"), 0o600))
	out := filepath.Join(dir, "names.tsv.zst")

	err := run(in, out, filepath.Join(dir, "details.tsv.zst"))

	require.Error(t, err)
	_, statErr := os.Stat(out)
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}
