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

//go:build darwin

package ble

// The CoreBluetooth delegate's callbacks into Go. They run on the central
// manager's queue and hand each event to the cbSink behind the handle.

/*
#include <stdint.h>
*/
import "C"

import (
	"runtime/cgo"
	"unsafe"
)

func sinkFor(h C.uintptr_t) cbSink {
	sink, ok := cgo.Handle(h).Value().(cbSink)
	if !ok {
		return nil
	}
	return sink
}

func goErr(msg *C.char) error {
	return cbError(C.GoString(msg))
}

//export zpbleOnState
func zpbleOnState(h C.uintptr_t, state C.int) {
	if sink := sinkFor(h); sink != nil {
		sink.onState(cbStateFrom(int(state)))
	}
}

//export zpbleOnDiscover
func zpbleOnDiscover(h C.uintptr_t, id, name, services *C.char,
	manufacturer unsafe.Pointer, manufacturerLength C.int, serviceData *C.char, rssi C.int,
) {
	sink := sinkFor(h)
	if sink == nil {
		return
	}
	var mfr []byte
	if manufacturer != nil && manufacturerLength > 0 {
		mfr = C.GoBytes(manufacturer, manufacturerLength)
	}
	sink.onDiscover(cbScanResult(C.GoString(id), C.GoString(name), C.GoString(services),
		mfr, C.GoString(serviceData), int(rssi)))
}

//export zpbleOnConnect
func zpbleOnConnect(h C.uintptr_t, id *C.char) {
	if sink := sinkFor(h); sink != nil {
		sink.onConnect(C.GoString(id))
	}
}

//export zpbleOnConnectFail
func zpbleOnConnectFail(h C.uintptr_t, id, msg *C.char) {
	if sink := sinkFor(h); sink != nil {
		sink.onConnectFail(C.GoString(id), goErr(msg))
	}
}

//export zpbleOnDisconnect
func zpbleOnDisconnect(h C.uintptr_t, id, msg *C.char) {
	if sink := sinkFor(h); sink != nil {
		sink.onDisconnect(C.GoString(id), goErr(msg))
	}
}

//export zpbleOnServices
func zpbleOnServices(h C.uintptr_t, id, uuids, msg *C.char) {
	if sink := sinkFor(h); sink != nil {
		sink.onServices(C.GoString(id), cbUUIDList(C.GoString(uuids)), goErr(msg))
	}
}

//export zpbleOnCharacteristics
func zpbleOnCharacteristics(h C.uintptr_t, id, service, uuids, msg *C.char) {
	if sink := sinkFor(h); sink != nil {
		sink.onCharacteristics(C.GoString(id), cbUUIDIn(C.GoString(service)),
			cbUUIDList(C.GoString(uuids)), goErr(msg))
	}
}

//export zpbleOnNotifyState
func zpbleOnNotifyState(h C.uintptr_t, id, service, chr, msg *C.char) {
	if sink := sinkFor(h); sink != nil {
		sink.onNotifyState(C.GoString(id), cbUUIDIn(C.GoString(service)),
			cbUUIDIn(C.GoString(chr)), goErr(msg))
	}
}

//export zpbleOnValue
func zpbleOnValue(h C.uintptr_t, id, service, chr *C.char, value unsafe.Pointer, length C.int, msg *C.char) {
	sink := sinkFor(h)
	if sink == nil {
		return
	}
	var data []byte
	if value != nil && length > 0 {
		data = C.GoBytes(value, length)
	}
	sink.onValue(C.GoString(id), cbUUIDIn(C.GoString(service)), cbUUIDIn(C.GoString(chr)),
		data, goErr(msg))
}

//export zpbleOnWrite
func zpbleOnWrite(h C.uintptr_t, id, service, chr, msg *C.char) {
	if sink := sinkFor(h); sink != nil {
		sink.onWrite(C.GoString(id), cbUUIDIn(C.GoString(service)), cbUUIDIn(C.GoString(chr)), goErr(msg))
	}
}

//export zpbleOnReadyToWrite
func zpbleOnReadyToWrite(h C.uintptr_t, id *C.char) {
	if sink := sinkFor(h); sink != nil {
		sink.onReadyToWrite(C.GoString(id))
	}
}
