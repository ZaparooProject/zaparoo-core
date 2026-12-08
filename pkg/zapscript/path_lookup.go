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

package zapscript

import (
	"os"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/spf13/afero"
)

// launchLookupFs remembers the stats and directory listings one launch
// command makes. A <system>/<title> card is looked for as a file under every
// games folder, then again under its system's folders, which are the same
// paths; the second pass is answered from memory. It lives only as long as
// the command, so nothing is held between launches.
type launchLookupFs struct {
	afero.Fs
	stats  map[string]lookupInfo
	lstats map[string]lookupInfo
	names  map[string]lookupNames
	mu     syncutil.Mutex
}

type lookupInfo struct {
	info os.FileInfo
	err  error
}

type lookupNames struct {
	err   error
	names []string
}

func newLaunchLookupFs(fs afero.Fs) *launchLookupFs {
	return &launchLookupFs{Fs: fs}
}

func (f *launchLookupFs) Stat(name string) (os.FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if got, ok := f.stats[name]; ok {
		return got.info, got.err
	}
	info, err := f.Fs.Stat(name)
	if f.stats == nil {
		f.stats = make(map[string]lookupInfo)
	}
	f.stats[name] = lookupInfo{info: info, err: err}
	return info, err //nolint:wrapcheck // a filesystem passes its errors through as afero does
}

func (f *launchLookupFs) LstatIfPossible(name string) (info os.FileInfo, lstatCalled bool, err error) {
	lstater, ok := f.Fs.(afero.Lstater)
	if !ok {
		info, err = f.Stat(name)
		return info, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if got, ok := f.lstats[name]; ok {
		return got.info, true, got.err
	}
	info, _, err = lstater.LstatIfPossible(name)
	if f.lstats == nil {
		f.lstats = make(map[string]lookupInfo)
	}
	f.lstats[name] = lookupInfo{info: info, err: err}
	return info, true, err //nolint:wrapcheck // a filesystem passes its errors through as afero does
}

func (f *launchLookupFs) readDirNames(dir string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if got, ok := f.names[dir]; ok {
		return got.names, got.err
	}
	names, err := listDirNames(f.Fs, dir)
	if f.names == nil {
		f.names = make(map[string]lookupNames)
	}
	f.names[dir] = lookupNames{names: names, err: err}
	return names, err
}

// dirFoldsCase reports whether names in dir are looked up without regard to
// case. There an entry a lookup did not find under one spelling is not there
// under any other, and the directory need not be read, entry by entry, to
// look for one. Only a filesystem that folds case everywhere is trusted: FAT
// and exFAT, which MiSTer's SD card and most USB drives use. A filesystem
// that folds case per directory, such as ext4 with casefold, is not, nor is
// anything but the operating system's own filesystem.
var dirFoldsCase = func(fs afero.Fs, dir string) bool {
	return onOSFilesystem(fs) && dirOnFoldingFilesystem(dir)
}

// onOSFilesystem reports whether fs is the operating system's filesystem,
// alone or behind a launch's lookup memo.
func onOSFilesystem(fs afero.Fs) bool {
	switch f := fs.(type) {
	case *afero.OsFs:
		return true
	case *launchLookupFs:
		return onOSFilesystem(f.Fs)
	default:
		return false
	}
}

// Filesystem type numbers statfs reports for FAT and exFAT.
const (
	msdosSuperMagic = 0x4d44
	exfatSuperMagic = 0x2011bab0
)

// foldingFilesystemType reports whether a statfs filesystem type always
// looks names up without regard to case.
func foldingFilesystemType(magic uint32) bool {
	return magic == msdosSuperMagic || magic == exfatSuperMagic
}
