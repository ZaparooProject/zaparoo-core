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

package retroachievements

import (
	"context"
	"path"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/scraper/filehash"
	"github.com/spf13/afero"
)

// locate finds the file a row's path names, and the stat a stored hash is
// reused for. ok is false when there is no file to hash.
func (r *run) locate(ctx context.Context, p string, method hashMethod) (t filehash.Target, stat string, ok bool) {
	t, ok = r.files.Locate(ctx, p)
	if !ok || t.Dir || t.Size == 0 {
		return filehash.Target{}, "", false
	}
	stat = t.Stat
	switch t.Kind {
	case filehash.KindSource:
		// Only the start of a served file can be read, so a disc image,
		// which is read at random offsets, is not hashed. Nor is a game
		// whose hash reads files beside it, which a served file has none of.
		ext := strings.ToLower(path.Ext(t.Name))
		if discMethod(method, ext, t.Size) || method == hashMSDOS || (method == hashZeebo && ext != ".zip") {
			return filehash.Target{}, "", false
		}
	case filehash.KindFile:
		if readsBeside(method) {
			// The hash can read the files a playlist, cue sheet or GDI file
			// names, so a change to any of them must not reuse it.
			deps, err := discFiles(r.fs, p, method)
			if err != nil {
				return filehash.Target{}, "", false
			}
			var sb strings.Builder
			sb.WriteString(stat)
			for _, dep := range deps {
				sb.WriteString("|")
				if st, err := r.fs.Stat(dep); err == nil && !st.IsDir() {
					sb.WriteString(filehash.StatText(st))
				} else {
					sb.WriteString("-")
				}
			}
			stat = sb.String()
			break
		}
		if companions, ok := companionFiles(r.fs, p, method); ok {
			// Files beside this one are read too, so a change to one must
			// not reuse the hash.
			stat += companionStat(r.fs, companions)
			break
		}
		if !strings.EqualFold(path.Ext(p), ".cue") {
			break
		}
		// The hash comes from the track the sheet names, so a changed track
		// must not reuse it.
		_, dataPath, err := cueData(r.fs, p)
		if err != nil {
			return filehash.Target{}, "", false
		}
		dst, err := r.fs.Stat(dataPath)
		if err != nil || dst.IsDir() {
			return filehash.Target{}, "", false
		}
		stat += "|" + filehash.StatText(dst)
	case filehash.KindZipMember:
		// The archive's size and modification time stand for the member's
		// and for a cue sheet's track beside it.
	}
	return t, stat, true
}

// discMethod reports whether a file is hashed as a disc, which reads it
// at random offsets or reads the files beside it.
func discMethod(method hashMethod, ext string, size int64) bool {
	switch method {
	case hashPSX, hashPS2, hashSegaCD, hashNeoGeoCD, hashPCECD, hashPCFX, hash3DO, hashDreamcast,
		hashJaguarCD, hashPS3, hashWii:
		return true
	case hashPSP:
		return ext != ".pbp"
	case hashFMTowns:
		return ext != ".hdm" && ext != ".d88" && (ext != ".bin" || size < 0 || size >= 2<<20)
	default:
		return false
	}
}

// companionFiles are the files besides p that a console's hash reads. ok is
// false when the console's hash reads none.
func companionFiles(fs afero.Fs, p string, method hashMethod) (paths []string, ok bool) {
	switch {
	case method == hashMSDOS:
		return msDOSCompanions(fs, p), true
	case method == hashZeebo && !strings.EqualFold(path.Ext(p), ".zip"):
		if _, manifest := zeeboManifest(p); manifest != "" {
			return []string{manifest}, true
		}
		return nil, true
	default:
		return nil, false
	}
}
