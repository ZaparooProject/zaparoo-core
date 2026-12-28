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
package lakka

import (
	"bufio"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/afero"
)

const procDir = "/proc"

// runningCore returns the libretro core a running RetroArch has loaded, read
// from its memory maps, or "" when none is found. It covers a game started
// from the RetroArch menu as well as one Core launched.
func runningCore(fs afero.Fs) string {
	entries, err := afero.ReadDir(fs, procDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil || !entry.IsDir() {
			continue
		}
		dir := filepath.Join(procDir, entry.Name())
		comm, err := afero.ReadFile(fs, filepath.Join(dir, "comm"))
		if err != nil || strings.TrimSpace(string(comm)) != "retroarch" {
			continue
		}
		if core := mappedCore(fs, filepath.Join(dir, "maps")); core != "" {
			return core
		}
	}
	return ""
}

// mappedCore finds a libretro core among the files in a /proc maps file.
func mappedCore(fs afero.Fs, path string) string {
	f, err := fs.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 4096), 64*1024)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 6 {
			continue
		}
		// The path is the sixth field onwards; it may contain spaces.
		mapped := strings.Join(fields[5:], " ")
		if strings.HasSuffix(mapped, "_libretro.so") {
			return mapped
		}
	}
	return ""
}
