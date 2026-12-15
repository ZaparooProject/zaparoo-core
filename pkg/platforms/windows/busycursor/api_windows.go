//go:build windows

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

package busycursor

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"github.com/spf13/afero"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	idcArrow         = 32512
	idcAppStarting   = 32650
	ocrNormal        = 32512
	cursorShowing    = 0x1
	spiSetCursors    = 0x0057
	dibRGBColors     = 0
	biRGBCompression = 0
)

type cursorInfo struct {
	cbSize    uint32
	flags     uint32
	hCursor   uintptr
	ptScreenX int32
	ptScreenY int32
}

type iconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  uintptr
	hbmColor uintptr
}

// winBitmap mirrors the Win32 BITMAP layout; GetObjectW needs the full size,
// including the fields whose values are not used.
type winBitmap struct {
	bmType       int32
	bmWidth      int32
	bmHeight     int32
	bmWidthBytes int32
	bmPlanes     uint16
	bmBitsPixel  uint16
	bmBits       uintptr
}

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type rgbQuad struct {
	blue, green, red, reserved uint8
}

// bitmapInfo carries room for two RGBQUADs after the header, which a 1 bpp
// BITMAPINFO needs.
type bitmapInfo struct {
	header bitmapInfoHeader
	colors [2]rgbQuad
}

type windowsAPI struct{}

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	procGetCursorInfo         = user32.NewProc("GetCursorInfo")
	procLoadCursorW           = user32.NewProc("LoadCursorW")
	procGetIconInfo           = user32.NewProc("GetIconInfo")
	procLoadCursorFromFileW   = user32.NewProc("LoadCursorFromFileW")
	procCopyIcon              = user32.NewProc("CopyIcon")
	procSetSystemCursor       = user32.NewProc("SetSystemCursor")
	procDestroyCursor         = user32.NewProc("DestroyCursor")
	procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
	procGetDC                 = user32.NewProc("GetDC")
	procReleaseDC             = user32.NewProc("ReleaseDC")
	procGetObjectW            = gdi32.NewProc("GetObjectW")
	procGetDIBits             = gdi32.NewProc("GetDIBits")
	procDeleteObject          = gdi32.NewProc("DeleteObject")
)

// New creates a busy cursor that swaps the system arrow on Windows.
func New(fs afero.Fs, marker string) *Cursor {
	return newCursor(windowsAPI{}, fs, marker)
}

// pointerShowing reports whether the pointer is visible. GetCursorInfo
// also skips pointers hidden with SetCursor(NULL) or a NULL class cursor.
func (windowsAPI) pointerShowing() bool {
	var info cursorInfo
	info.cbSize = uint32(unsafe.Sizeof(info))
	//nolint:gosec // Win32 API writes the cursor state into the caller's struct.
	r, _, _ := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		return false
	}
	return info.flags&cursorShowing != 0
}

// arrowBlank reports whether the shared system arrow draws no pixels.
func (windowsAPI) arrowBlank() (bool, error) {
	hcur, _, err := procLoadCursorW.Call(0, idcArrow)
	if hcur == 0 {
		return false, fmt.Errorf("load the system arrow: %w", err)
	}

	var info iconInfo
	//nolint:gosec // Win32 API writes the icon bitmaps into the caller's struct.
	if r, _, iconErr := procGetIconInfo.Call(hcur, uintptr(unsafe.Pointer(&info))); r == 0 {
		return false, fmt.Errorf("get the arrow icon info: %w", iconErr)
	}
	if info.hbmMask != 0 {
		defer func() { _, _, _ = procDeleteObject.Call(info.hbmMask) }()
	}
	if info.hbmColor != 0 {
		defer func() { _, _, _ = procDeleteObject.Call(info.hbmColor) }()
	}

	mask, err := readDIBits(info.hbmMask, 1)
	if err != nil {
		return false, fmt.Errorf("read the arrow mask: %w", err)
	}
	if info.hbmColor == 0 {
		return monoBlank(mask), nil
	}
	color, err := readDIBits(info.hbmColor, 32)
	if err != nil {
		return false, fmt.Errorf("read the arrow color: %w", err)
	}
	return colorBlank(color, mask), nil
}

// readDIBits reads a bitmap's pixels top-down at the given bits per pixel.
func readDIBits(hbm uintptr, bpp uint16) ([]byte, error) {
	if hbm == 0 {
		return nil, errors.New("bitmap handle is null")
	}

	var bm winBitmap
	//nolint:gosec // Win32 API writes the bitmap dimensions into the caller's struct.
	if r, _, err := procGetObjectW.Call(hbm, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm))); r == 0 {
		return nil, fmt.Errorf("get the bitmap object: %w", err)
	}
	w, h := bm.bmWidth, bm.bmHeight
	if w <= 0 || h <= 0 {
		return nil, errors.New("bitmap has no pixels")
	}

	hdc, _, err := procGetDC.Call(0)
	if hdc == 0 {
		return nil, fmt.Errorf("get a device context: %w", err)
	}
	defer func() { _, _, _ = procReleaseDC.Call(0, hdc) }()

	stride := (int(w)*int(bpp) + 31) / 32 * 4
	buf := make([]byte, stride*int(h))
	bi := bitmapInfo{header: bitmapInfoHeader{
		biSize:        40,
		biWidth:       w,
		biHeight:      -h,
		biPlanes:      1,
		biBitCount:    bpp,
		biCompression: biRGBCompression,
	}}
	//nolint:gosec // Win32 API writes the bitmap pixels into the caller's buffer.
	r, _, err := procGetDIBits.Call(
		hdc, hbm, 0, uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bi)), dibRGBColors,
	)
	if r == 0 {
		return nil, fmt.Errorf("read the bitmap bits: %w", err)
	}
	return buf, nil
}

// setArrowBusy replaces the system arrow with the user's busy cursor.
// SetSystemCursor destroys the cursor it is given on success.
func (windowsAPI) setArrowBusy() error {
	hcur := loadBusyCursor()
	if hcur == 0 {
		return errors.New("no busy cursor is available")
	}
	if r, _, err := procSetSystemCursor.Call(hcur, ocrNormal); r == 0 {
		if errors.Is(err, syscall.Errno(0)) {
			err = syscall.EINVAL
		}
		_, _, _ = procDestroyCursor.Call(hcur)
		return fmt.Errorf("swap the system arrow: %w", err)
	}
	return nil
}

// loadBusyCursor loads the user's AppStarting cursor, falling back to a copy
// of the shared busy arrow. It returns 0 when neither is available.
func loadBusyCursor() uintptr {
	if path := userBusyCursorPath(); path != "" {
		if p, err := windows.UTF16PtrFromString(path); err == nil {
			//nolint:gosec // The pointer comes from UTF16PtrFromString and is passed to Win32 synchronously.
			if h, _, _ := procLoadCursorFromFileW.Call(uintptr(unsafe.Pointer(p))); h != 0 {
				return h
			}
		}
	}
	shared, _, _ := procLoadCursorW.Call(0, idcAppStarting)
	if shared == 0 {
		return 0
	}
	h, _, _ := procCopyIcon.Call(shared)
	return h
}

// userBusyCursorPath returns the user's AppStarting cursor path from the
// registry, or "" when it is unset or unreadable.
func userBusyCursorPath() string {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Control Panel\Cursors`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer func() { _ = key.Close() }()

	value, _, err := key.GetStringValue("AppStarting")
	if err != nil {
		return ""
	}
	expanded, err := registry.ExpandString(value)
	if err != nil {
		return value
	}
	return expanded
}

// restoreCursors reloads all system cursors from the user's scheme.
func (windowsAPI) restoreCursors() error {
	if r, _, err := procSystemParametersInfoW.Call(spiSetCursors, 0, 0, 0); r == 0 {
		if errors.Is(err, syscall.Errno(0)) {
			err = syscall.EINVAL
		}
		return fmt.Errorf("reload the system cursors: %w", err)
	}
	return nil
}
