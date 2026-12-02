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

// The C side of the CoreBluetooth central, implemented in
// corebluetooth_bridge_darwin.go. Identifiers and UUIDs are NUL-terminated
// strings; UUID lists are comma-separated. Callbacks reach Go through the
// zpble* functions exported by corebluetooth_darwin.go, tagged with the
// handle given to zpbleNew.

#ifndef ZAPAROO_CORE_BLUETOOTH_H
#define ZAPAROO_CORE_BLUETOOTH_H

#include <stdint.h>

// zpbleNew outcomes.
#define ZPBLE_OK 0
// The user or a policy refused Core Bluetooth access.
#define ZPBLE_DENIED 1
// Bluetooth access was never decided and the process has no usage
// description, so asking would get it killed.
#define ZPBLE_NO_USAGE_DESCRIPTION 2

void *zpbleNew(uintptr_t handle, int *status);
void zpbleClose(void *central);

void zpbleStartScan(void *central, const char *services);
void zpbleStopScan(void *central);

int zpbleRetrieve(void *central, const char *id);
void zpbleForget(void *central, const char *id);
void zpbleConnect(void *central, const char *id);
void zpbleCancelConnection(void *central, const char *id);
void zpbleDiscoverServices(void *central, const char *id);
void zpbleDiscoverCharacteristics(void *central, const char *id, const char *service);
void zpbleSetNotify(void *central, const char *id, const char *service, const char *chr, int on);
void zpbleRead(void *central, const char *id, const char *service, const char *chr);
void zpbleWrite(void *central, const char *id, const char *service, const char *chr,
                const void *value, int length, int withResponse);
int zpbleCanSendWriteWithoutResponse(void *central, const char *id);
int zpbleMaxWriteLength(void *central, const char *id);

#endif
