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

// Command toys builds pkg/toys/toys.tsv.zst, the names Core gives
// toy-to-life figures, from the upstream files listed in pkg/toys/LICENSE:
//
//   - AmiiboAPI's database/amiibo.json
//   - Dolphin's Skylanders/Skylander.cpp and Infinity.cpp
//   - Cemu's nsyshid/Dimensions.cpp
//
// Each row is a table name, a key and that table's fields, separated by tabs.
//
// Usage:
//
//	go run ./scripts/toys amiibo.json Skylander.cpp Infinity.cpp Dimensions.cpp pkg/toys/toys.tsv.zst
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/zstdembed"
)

// amiiboDatabase is AmiiboAPI's amiibo.json, whose keys are snake_case.
//
//nolint:tagliatelle // field names are the upstream file's
type amiiboDatabase struct {
	Amiibos map[string]struct {
		Name string `json:"name"`
	} `json:"amiibos"`
	AmiiboSeries map[string]string `json:"amiibo_series"`
	Characters   map[string]string `json:"characters"`
	GameSeries   map[string]string `json:"game_series"`
	Types        map[string]string `json:"types"`
}

// amiiboKeyDigits is the hex width of each AmiiboAPI table's keys.
var amiiboKeyDigits = map[string]int{
	"amiibo":             16,
	"amiibo_series":      2,
	"amiibo_character":   4,
	"amiibo_game_series": 3,
	"amiibo_type":        2,
}

var (
	skylanderEntry = regexp.MustCompile(
		`\{\{(\d+),\s*0x([0-9A-Fa-f]{1,4})\},\s*\{"([^"\\]*)",\s*Game::(\w+),\s*Element::(\w+),\s*Type::(\w+)\}\}`)
	infinityEntry   = regexp.MustCompile(`\{+"([^"\\]*)",\s*0x([0-9A-Fa-f]{1,6})\}`)
	dimensionsEntry = regexp.MustCompile(`(?m)^\s*\{(\d+),\s*"([^"\\]*)"\}`)
)

// Display names for Dolphin's Skylanders enums. An enum missing here fails
// the build, so a new upstream value is named on purpose.
var (
	skylanderGames = map[string]string{
		"SpyrosAdv":     "Spyro's Adventure",
		"Giants":        "Giants",
		"SwapForce":     "Swap Force",
		"TrapTeam":      "Trap Team",
		"Superchargers": "SuperChargers",
		"Imaginators":   "Imaginators",
	}
	skylanderElements = map[string]string{
		"Air": "Air", "Dark": "Dark", "Earth": "Earth", "Fire": "Fire", "Life": "Life",
		"Light": "Light", "Magic": "Magic", "Tech": "Tech", "Undead": "Undead", "Water": "Water",
		"Other": "",
	}
	skylanderTypes = map[string]string{
		"Skylander": "Skylander", "Giant": "Giant", "Swapper": "Swapper", "Trap": "Trap",
		"TrapMaster": "Trap Master", "Mini": "Mini", "Item": "Magic Item", "Vehicle": "Vehicle",
		"Trophy": "Trophy", "Unknown": "",
	}
)

func clean(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func row(fields ...string) string {
	for i, f := range fields {
		fields[i] = clean(f)
	}
	return strings.Join(fields, "\t")
}

func readFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path) //nolint:gosec // developer-supplied input path
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}

func amiiboRows(data []byte) ([]string, error) {
	var db amiiboDatabase
	if err := json.Unmarshal(data, &db); err != nil {
		return nil, fmt.Errorf("parse amiibo database: %w", err)
	}
	names := make(map[string]string, len(db.Amiibos))
	for id, entry := range db.Amiibos {
		names[id] = entry.Name
	}
	tables := map[string]map[string]string{
		"amiibo":             names,
		"amiibo_series":      db.AmiiboSeries,
		"amiibo_character":   db.Characters,
		"amiibo_game_series": db.GameSeries,
		"amiibo_type":        db.Types,
	}
	var rows []string
	for table, entries := range tables {
		if len(entries) == 0 {
			return nil, fmt.Errorf("amiibo database has no %s entries", table)
		}
		for key, name := range entries {
			hex := strings.ToLower(strings.TrimPrefix(key, "0x"))
			if len(hex) != amiiboKeyDigits[table] {
				return nil, fmt.Errorf("%s key %q is not %d hex digits", table, key, amiiboKeyDigits[table])
			}
			if _, err := strconv.ParseUint(hex, 16, 64); err != nil {
				return nil, fmt.Errorf("%s key %q is not hex: %w", table, key, err)
			}
			if clean(name) == "" {
				continue
			}
			rows = append(rows, row(table, hex, name))
		}
	}
	return rows, nil
}

func skylanderRows(src []byte) ([]string, error) {
	matches := skylanderEntry.FindAllSubmatch(src, -1)
	if len(matches) == 0 {
		return nil, errors.New("no Skylanders entries found")
	}
	rows := make([]string, 0, len(matches))
	for _, m := range matches {
		game, ok := skylanderGames[string(m[4])]
		if !ok {
			return nil, fmt.Errorf("unknown Skylanders game %q", m[4])
		}
		element, ok := skylanderElements[string(m[5])]
		if !ok {
			return nil, fmt.Errorf("unknown Skylanders element %q", m[5])
		}
		kind, ok := skylanderTypes[string(m[6])]
		if !ok {
			return nil, fmt.Errorf("unknown Skylanders type %q", m[6])
		}
		variant, err := strconv.ParseUint(string(m[2]), 16, 16)
		if err != nil {
			return nil, fmt.Errorf("parse Skylanders variant %q: %w", m[2], err)
		}
		key := fmt.Sprintf("%s:%04x", m[1], variant)
		rows = append(rows, row("skylander", key, string(m[3]), game, element, kind))
	}
	return rows, nil
}

func infinityRows(src []byte) ([]string, error) {
	matches := infinityEntry.FindAllSubmatch(src, -1)
	if len(matches) == 0 {
		return nil, errors.New("no Disney Infinity entries found")
	}
	rows := make([]string, 0, len(matches))
	for _, m := range matches {
		number, err := strconv.ParseUint(string(m[2]), 16, 32)
		if err != nil {
			return nil, fmt.Errorf("parse Disney Infinity number %q: %w", m[2], err)
		}
		rows = append(rows, row("infinity", strconv.FormatUint(number, 10), string(m[1])))
	}
	return rows, nil
}

func dimensionsRows(src []byte) ([]string, error) {
	matches := dimensionsEntry.FindAllSubmatch(src, -1)
	if len(matches) == 0 {
		return nil, errors.New("no LEGO Dimensions entries found")
	}
	rows := make([]string, 0, len(matches))
	for _, m := range matches {
		name := clean(string(m[2]))
		// Placeholders for unused IDs and the blank tag carry no name.
		if name == "" || name == "Unknown" || name == "Blank Tag" {
			continue
		}
		rows = append(rows, row("dimensions", string(m[1]), name))
	}
	return rows, nil
}

func run(amiiboPath, skylanderPath, infinityPath, dimensionsPath, out string) error {
	sources := []struct {
		parse func([]byte) ([]string, error)
		path  string
	}{
		{amiiboRows, amiiboPath},
		{skylanderRows, skylanderPath},
		{infinityRows, infinityPath},
		{dimensionsRows, dimensionsPath},
	}
	var rows []string
	for _, source := range sources {
		data, err := readFile(source.path)
		if err != nil {
			return err
		}
		parsed, err := source.parse(data)
		if err != nil {
			return fmt.Errorf("%s: %w", source.path, err)
		}
		rows = append(rows, parsed...)
	}
	slices.Sort(rows)
	rows = slices.Compact(rows)

	packed, err := zstdembed.Compress([]byte(strings.Join(rows, "\n") + "\n"))
	if err != nil {
		return fmt.Errorf("compress toy names: %w", err)
	}
	if err := os.WriteFile(out, packed, 0o644); err != nil { //nolint:gosec // checked-in data file
		return fmt.Errorf("write %s: %w", out, err)
	}
	//nolint:forbidigo // CLI output
	_, _ = fmt.Printf("wrote %d toy names to %s\n", len(rows), out)
	return nil
}

func main() {
	if len(os.Args) != 6 {
		_, _ = fmt.Fprintln(os.Stderr,
			"usage: toys <amiibo.json> <Skylander.cpp> <Infinity.cpp> <Dimensions.cpp> <toys.tsv.zst>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2], os.Args[3], os.Args[4], os.Args[5]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
