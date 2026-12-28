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

// Command arcadenames builds pkg/database/arcadenames/names.tsv.zst and
// details.tsv.zst from a MAME release's machine list, the mameNNNNlx.zip asset
// MAME publishes with every release (https://github.com/mamedev/mame/releases).
// It keeps only runnable arcade machines. The names file holds each set's
// description, year and manufacturer; the details file holds the set it is a
// clone of, its screen rotation, player count, controls, button count and
// MAME's driver status. Either file is left untouched when its contents have
// not changed, so regenerating from the same release changes nothing.
//
// Usage:
//
//	go run ./scripts/arcadenames mame0289lx.zip \
//		pkg/database/arcadenames/names.tsv.zst pkg/database/arcadenames/details.tsv.zst
package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/zstdembed"
)

type control struct {
	Type    string `xml:"type,attr"`
	Ways    string `xml:"ways,attr"`
	Buttons string `xml:"buttons,attr"`
}

type display struct {
	Rotate string `xml:"rotate,attr"`
}

type input struct {
	Players  string    `xml:"players,attr"`
	Controls []control `xml:"control"`
}

type driver struct {
	Status string `xml:"status,attr"`
}

// present counts an element without reading it.
type present struct{}

type machine struct {
	Name         string    `xml:"name,attr"`
	CloneOf      string    `xml:"cloneof,attr"`
	IsBIOS       string    `xml:"isbios,attr"`
	IsDevice     string    `xml:"isdevice,attr"`
	IsMechanical string    `xml:"ismechanical,attr"`
	Runnable     string    `xml:"runnable,attr"`
	Description  string    `xml:"description"`
	Year         string    `xml:"year"`
	Manufacturer string    `xml:"manufacturer"`
	Driver       driver    `xml:"driver"`
	Input        input     `xml:"input"`
	ROMs         []present `xml:"rom"`
	Disks        []present `xml:"disk"`
	Displays     []display `xml:"display"`
	SoftLists    []present `xml:"softwarelist"`
}

// arcade keeps machines a set archive can hold and that play like arcade
// games: not BIOS, device or mechanical entries, with ROMs and a display,
// and without the software lists or keyboards of consoles and computers.
func arcade(m *machine) bool {
	if m.IsBIOS == "yes" || m.IsDevice == "yes" || m.IsMechanical == "yes" || m.Runnable == "no" {
		return false
	}
	if len(m.ROMs) == 0 && len(m.Disks) == 0 || len(m.Displays) == 0 || len(m.SoftLists) > 0 {
		return false
	}
	for _, c := range m.Input.Controls {
		if c.Type == "keyboard" || c.Type == "keypad" {
			return false
		}
	}
	return true
}

func open(path string) (io.ReadCloser, error) {
	if !strings.HasSuffix(strings.ToLower(path), ".zip") {
		f, err := os.Open(path) //nolint:gosec // developer-supplied input path
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", path, err)
		}
		return f, nil
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	for _, file := range archive.File {
		if strings.HasSuffix(file.Name, ".xml") {
			r, openErr := file.Open()
			if openErr != nil {
				_ = archive.Close()
				return nil, fmt.Errorf("open %s in %s: %w", file.Name, path, openErr)
			}
			return struct {
				io.Reader
				io.Closer
			}{r, archive}, nil
		}
	}
	_ = archive.Close()
	return nil, fmt.Errorf("%s holds no .xml machine list", path)
}

func clean(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("\t", " ", "\n", " ").Replace(s)), " ")
}

// panelControls are control panels whose buttons are a keyboard's keys (a
// mahjong panel has over thirty) rather than the buttons a player fights with,
// so they never set the button count.
var panelControls = map[string]bool{"mahjong": true, "hanafuda": true, "gambling": true}

// controls lists a machine's control types once each, in the order MAME lists
// them, with a joystick's ways appended ("joy:8") because the throw is what
// tells one stick from another. Ways never hold a comma, so the list can be
// comma-joined.
func controls(m *machine) string {
	var tokens []string
	for _, c := range m.Input.Controls {
		token := clean(c.Type)
		if token == "" {
			continue
		}
		if ways := clean(c.Ways); ways != "" && (token == "joy" || token == "doublejoy") {
			token += ":" + ways
		}
		if !slices.Contains(tokens, token) {
			tokens = append(tokens, token)
		}
	}
	return strings.Join(tokens, ",")
}

// buttons is the most buttons any one control gives a player, leaving out
// keyboard-like panels. Empty means none.
func buttons(m *machine) string {
	most := 0
	for _, c := range m.Input.Controls {
		if panelControls[c.Type] {
			continue
		}
		if n, err := strconv.Atoi(c.Buttons); err == nil && n > most {
			most = n
		}
	}
	if most == 0 {
		return ""
	}
	return strconv.Itoa(most)
}

// rotate is the first screen's rotation; MAME lists the main screen first.
func rotate(m *machine) string {
	if len(m.Displays) == 0 {
		return ""
	}
	return clean(m.Displays[0].Rotate)
}

func detailRow(m *machine) string {
	return strings.Join([]string{
		m.Name, clean(m.CloneOf), rotate(m), clean(m.Input.Players), controls(m), buttons(m),
		clean(m.Driver.Status),
	}, "\t")
}

// write compresses a catalog and writes it unless the file already holds the
// same contents. The compressor's output depends on its version, so comparing
// the decompressed text is what keeps a regeneration from the same release
// from rewriting checked-in data.
func write(path, version string, rows []string) (bool, error) {
	contents := fmt.Appendf(nil, "# MAME %s\n%s\n", version, strings.Join(rows, "\n"))
	if existing, err := os.ReadFile(path); err == nil { //nolint:gosec // developer-supplied output path
		if zr, zErr := zstdembed.NewReader(bytes.NewReader(existing)); zErr == nil {
			current, readErr := io.ReadAll(zr)
			_ = zr.Close()
			if readErr == nil && bytes.Equal(current, contents) {
				return false, nil
			}
		}
	}
	packed, err := zstdembed.Compress(contents)
	if err != nil {
		return false, fmt.Errorf("compress %s: %w", path, err)
	}
	if err := os.WriteFile(path, packed, 0o644); err != nil { //nolint:gosec // checked-in data file
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}

func run(in, namesOut, detailsOut string) error {
	src, err := open(in)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	version := "unknown"
	decoder := xml.NewDecoder(src)
	decoder.Strict = false
	var rows, details []string
	for {
		token, tokenErr := decoder.Token()
		if errors.Is(tokenErr, io.EOF) {
			break
		}
		if tokenErr != nil {
			return fmt.Errorf("parse %s: %w", in, tokenErr)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if start.Name.Local == "mame" {
			for _, attr := range start.Attr {
				if attr.Name.Local == "build" {
					version, _, _ = strings.Cut(attr.Value, " ")
				}
			}
			continue
		}
		if start.Name.Local != "machine" {
			continue
		}
		var m machine
		if decodeErr := decoder.DecodeElement(&m, &start); decodeErr != nil {
			return fmt.Errorf("parse machine: %w", decodeErr)
		}
		if !arcade(&m) || m.Name == "" || clean(m.Description) == "" {
			continue
		}
		rows = append(rows, strings.Join([]string{
			m.Name, clean(m.Description), clean(m.Year), clean(m.Manufacturer),
		}, "\t"))
		details = append(details, detailRow(&m))
	}
	slices.Sort(rows)
	slices.Sort(details)
	for _, out := range []struct {
		path string
		rows []string
	}{{namesOut, rows}, {detailsOut, details}} {
		written, err := write(out.path, version, out.rows)
		if err != nil {
			return err
		}
		verb := "unchanged"
		if written {
			verb = "wrote"
		}
		//nolint:forbidigo // CLI output
		_, _ = fmt.Printf("%s %s: %d arcade sets from MAME %s\n", verb, out.path, len(out.rows), version)
	}
	return nil
}

func main() {
	if len(os.Args) != 4 {
		_, _ = fmt.Fprintln(os.Stderr,
			"usage: arcadenames <mameNNNNlx.zip|mame.xml> <names.tsv.zst> <details.tsv.zst>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
