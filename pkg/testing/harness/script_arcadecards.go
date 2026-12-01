//go:build linux && !android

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

package harness

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/rogpeppe/go-internal/testscript"
)

// cmdArcadeCard sets an environment variable to the card memory value of an
// arcade card holding size copies of one byte.
//
//	arcade-card [-revision N] [-ref] NAME FAMILY SIZE BYTE
func cmdArcadeCard(ts *testscript.TestScript, neg bool, args []string) {
	noNeg(ts, neg, "arcade-card")
	fs := scriptFlags(ts, "arcade-card")
	revision := fs.Uint64("revision", 1, "the card's revision")
	ref := fs.Bool("ref", false, "a reference to a device copy instead of inline data")
	parse(ts, fs, args)
	if fs.NArg() != 4 {
		ts.Fatalf("usage: arcade-card [-revision N] [-ref] NAME FAMILY SIZE BYTE")
	}
	family, ok := arcadecard.FamilyByID(fs.Arg(1))
	if !ok {
		ts.Fatalf("arcade-card: unknown family %q", fs.Arg(1))
	}
	data := fillBytes(ts, fs.Arg(2), fs.Arg(3))
	card := arcadecard.NewCard(family, data, *revision)
	if *ref {
		card = arcadecard.NewReference(family, data, *revision)
	}
	text, err := arcadecard.Encode(&card)
	ts.Check(err)
	ts.Setenv(fs.Arg(0), text)
}

// cmdCardFile writes, or with -check asserts, a run of one byte in a card
// file, as the emulator would.
//
//	card-file [-check] [-offset N] [-file-size N] PATH SIZE BYTE
func cmdCardFile(ts *testscript.TestScript, neg bool, args []string) {
	fs := scriptFlags(ts, "card-file")
	check := fs.Bool("check", false, "assert the bytes instead of writing them")
	offset := fs.Int("offset", 0, "where the bytes start")
	fileSize := fs.Int("file-size", 0, "the smallest size of a file written")
	timeout := fs.Duration("timeout", ScriptWaitTimeout, "how long -check waits")
	parse(ts, fs, args)
	if fs.NArg() != 3 {
		ts.Fatalf("usage: card-file [-check] [-offset N] [-file-size N] PATH SIZE BYTE")
	}
	path := fs.Arg(0)
	want := fillBytes(ts, fs.Arg(1), fs.Arg(2))
	if !*check {
		noNeg(ts, neg, "card-file")
		data, err := os.ReadFile(path) //nolint:gosec // a test path
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			ts.Fatalf("card-file: %v", err)
		}
		size := max(*fileSize, *offset+len(want), len(data))
		out := make([]byte, size)
		copy(out, data)
		copy(out[*offset:], want)
		ts.Check(os.MkdirAll(filepath.Dir(path), 0o750))
		ts.Check(os.WriteFile(path, out, 0o600)) //nolint:gosec // a test path
		return
	}
	matches := func() bool {
		data, err := os.ReadFile(path) //nolint:gosec // a test path
		if err != nil || len(data) < *offset+len(want) {
			return false
		}
		return bytes.Equal(data[*offset:*offset+len(want)], want)
	}
	deadline := time.Now().Add(*timeout)
	for !matches() {
		if neg || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	switch got := matches(); {
	case neg && got:
		ts.Fatalf("card-file: %s holds the bytes", path)
	case !neg && !got:
		ts.Fatalf("card-file: %s does not hold %d bytes of %s at %d", path, len(want), fs.Arg(2), *offset)
	}
}

// cmdCardText waits for the reader to write a card whose arcade card for
// FAMILY holds SIZE copies of BYTE, then sets NAME to the written text so a
// later tap can present it.
//
//	card-text [-reader R] [-ref] NAME FAMILY SIZE BYTE
func cmdCardText(ts *testscript.TestScript, neg bool, args []string) {
	noNeg(ts, neg, "card-text")
	st := running(ts)
	fs := scriptFlags(ts, "card-text")
	reader := fs.String("reader", "", "sim reader (default: the first)")
	ref := fs.Bool("ref", false, "the card holds a reference, not the data")
	timeout := fs.Duration("timeout", ScriptWaitTimeout, "how long to wait")
	parse(ts, fs, args)
	if fs.NArg() != 4 {
		ts.Fatalf("usage: card-text [-reader R] [-ref] NAME FAMILY SIZE BYTE")
	}
	family, ok := arcadecard.FamilyByID(fs.Arg(1))
	if !ok {
		ts.Fatalf("card-text: unknown family %q", fs.Arg(1))
	}
	want := fillBytes(ts, fs.Arg(2), fs.Arg(3))
	dev, err := st.in.Reader(*reader)
	ts.Check(err)

	holds := func(text string) bool {
		script, err := zapscript.NewParser(text).ParseScript()
		if err != nil {
			return false
		}
		slot, err := arcadecard.Select(script.Memory, family)
		if err != nil || slot.Blank || slot.Card.Reference != *ref {
			return false
		}
		if *ref {
			return slot.Card.Hash == sha256.Sum256(want) && slot.Card.Size == uint64(len(want))
		}
		return bytes.Equal(slot.Card.Data, want)
	}
	deadline := time.Now().Add(*timeout)
	seen := []string{}
	for {
		writes := dev.Status().Writes
		for i := len(writes) - 1; i >= 0; i-- {
			if writes[i].Error == "" && holds(writes[i].Text) {
				ts.Setenv(fs.Arg(0), writes[i].Text)
				return
			}
		}
		if time.Now().After(deadline) {
			for _, w := range writes {
				seen = append(seen, w.Text+" "+w.Error)
			}
			ts.Fatalf("card-text: no write holds the card; writes: %q", seen)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// cmdCardGone waits for Core to remove a card file it placed.
//
//	card-gone [-timeout D] PATH
func cmdCardGone(ts *testscript.TestScript, neg bool, args []string) {
	noNeg(ts, neg, "card-gone")
	fs := scriptFlags(ts, "card-gone")
	timeout := fs.Duration("timeout", ScriptWaitTimeout, "how long to wait")
	parse(ts, fs, args)
	if fs.NArg() != 1 {
		ts.Fatalf("usage: card-gone [-timeout D] PATH")
	}
	deadline := time.Now().Add(*timeout)
	for {
		_, err := os.Stat(fs.Arg(0))
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		if time.Now().After(deadline) {
			ts.Fatalf("card-gone: %s still exists after %s", fs.Arg(0), *timeout)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func fillBytes(ts *testscript.TestScript, size, value string) []byte {
	n, err := strconv.Atoi(size)
	if err != nil || n < 0 {
		ts.Fatalf("bad size %q", size)
	}
	b, err := strconv.ParseUint(value, 0, 8)
	if err != nil {
		ts.Fatalf("bad byte %q", value)
	}
	return bytes.Repeat([]byte{byte(b)}, n)
}
