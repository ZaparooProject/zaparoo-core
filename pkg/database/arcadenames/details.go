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

package arcadenames

import (
	"bufio"
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/zstdembed"
)

//go:embed details.tsv.zst
var embeddedDetails []byte

// Details is what MAME's machine list says about a set beyond its name,
// in MAME's own terms: mapping them to tags is the caller's job.
type Details struct {
	// Parent is the set this one is a clone of; empty for a parent.
	Parent string
	// Status is MAME's driver status: good, imperfect or preliminary.
	Status string
	// Controls are MAME's control types, once each, a joystick's with its
	// ways appended after a colon ("joy:8", "doublejoy:4", "dial").
	Controls []string
	// Rotate is the main screen's rotation in degrees: 0, 90, 180 or 270.
	Rotate int
	// Players is how many players the machine seats; 0 when MAME says none.
	Players int
	// Buttons is the most buttons one control gives a player, not counting
	// mahjong, hanafuda and gambling panels; 0 for none.
	Buttons int
}

// LoadDetails reads every set's details, keyed by lower-case set name, with
// the MAME release they came from. Each call decodes the embedded catalog
// afresh and nothing is kept afterwards, so a caller that only needs it for
// one run does not hold its memory for the life of the process.
func LoadDetails() (details map[string]Details, mameVersion string, err error) {
	return readDetails(bytes.NewReader(embeddedDetails))
}

func readDetails(r io.Reader) (details map[string]Details, mameVersion string, err error) {
	zr, err := zstdembed.NewReader(r)
	if err != nil {
		return nil, "", fmt.Errorf("open arcade details: %w", err)
	}
	defer func() { _ = zr.Close() }()
	details = make(map[string]Details, 19000)
	scanner := bufio.NewScanner(zr)
	for scanner.Scan() {
		line := scanner.Text()
		if rest, ok := strings.CutPrefix(line, "# MAME "); ok {
			mameVersion = rest
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 7 || fields[0] == "" {
			continue
		}
		entry := Details{
			Parent:  strings.ToLower(fields[1]),
			Rotate:  atoi(fields[2]),
			Players: atoi(fields[3]),
			Buttons: atoi(fields[5]),
			Status:  fields[6],
		}
		if fields[4] != "" {
			entry.Controls = strings.Split(fields[4], ",")
		}
		details[strings.ToLower(fields[0])] = entry
	}
	if err := scanner.Err(); err != nil {
		return nil, "", fmt.Errorf("read arcade details: %w", err)
	}
	return details, mameVersion, nil
}

// atoi reads a catalog number; a missing or malformed one is 0, which every
// field treats as "MAME says nothing".
func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
