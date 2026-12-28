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

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework CoreBluetooth -framework Foundation

#import <Foundation/Foundation.h>
#import <CoreBluetooth/CoreBluetooth.h>
#include <stdint.h>
#include <stdlib.h>
#include "corebluetooth_darwin.h"

extern void zpbleOnState(uintptr_t h, int state);
extern void zpbleOnDiscover(uintptr_t h, char *id, char *name, char *services,
	void *manufacturer, int manufacturerLength, char *serviceData, int rssi);
extern void zpbleOnConnect(uintptr_t h, char *id);
extern void zpbleOnConnectFail(uintptr_t h, char *id, char *err);
extern void zpbleOnDisconnect(uintptr_t h, char *id, char *err);
extern void zpbleOnServices(uintptr_t h, char *id, char *uuids, char *err);
extern void zpbleOnCharacteristics(uintptr_t h, char *id, char *service, char *uuids, char *err);
extern void zpbleOnNotifyState(uintptr_t h, char *id, char *service, char *chr, char *err);
extern void zpbleOnValue(uintptr_t h, char *id, char *service, char *chr,
	void *value, int length, char *err);
extern void zpbleOnWrite(uintptr_t h, char *id, char *service, char *chr, char *err);
extern void zpbleOnReadyToWrite(uintptr_t h, char *id);

static char *zpStr(NSString *s) {
	return s == nil ? "" : (char *)[s UTF8String];
}

static char *zpErr(NSError *err) {
	return err == nil ? "" : zpStr(err.localizedDescription);
}

static NSString *zpUUIDs(NSArray<CBUUID *> *uuids) {
	NSMutableArray<NSString *> *out = [NSMutableArray arrayWithCapacity:uuids.count];
	for (CBUUID *u in uuids) {
		[out addObject:u.UUIDString];
	}
	return [out componentsJoinedByString:@","];
}

static NSString *zpHex(NSData *data) {
	const unsigned char *b = data.bytes;
	NSMutableString *out = [NSMutableString stringWithCapacity:data.length * 2];
	for (NSUInteger i = 0; i < data.length; i++) {
		[out appendFormat:@"%02x", b[i]];
	}
	return out;
}

@interface ZPBLECentral : NSObject <CBCentralManagerDelegate, CBPeripheralDelegate>
@property(nonatomic) uintptr_t handle;
@property(nonatomic, strong) dispatch_queue_t queue;
@property(nonatomic, strong) CBCentralManager *manager;
// peripherals holds the peripherals Go works with, by identifier.
@property(nonatomic, strong) NSMutableDictionary<NSUUID *, CBPeripheral *> *peripherals;
// discovered holds what the running scan has heard, so a device heard but
// not yet known to the system can still be retrieved.
@property(nonatomic, strong) NSMutableDictionary<NSUUID *, CBPeripheral *> *discovered;
@property(nonatomic) BOOL closed;
@end

@implementation ZPBLECentral

- (CBPeripheral *)peripheral:(NSString *)ident {
	NSUUID *u = [[NSUUID alloc] initWithUUIDString:ident];
	return u == nil ? nil : self.peripherals[u];
}

- (CBService *)service:(NSString *)uuid of:(CBPeripheral *)p {
	CBUUID *want = [CBUUID UUIDWithString:uuid];
	for (CBService *s in p.services) {
		if ([s.UUID isEqual:want]) {
			return s;
		}
	}
	return nil;
}

- (CBCharacteristic *)characteristic:(NSString *)uuid of:(NSString *)service on:(CBPeripheral *)p {
	CBService *s = [self service:service of:p];
	if (s == nil) {
		return nil;
	}
	CBUUID *want = [CBUUID UUIDWithString:uuid];
	for (CBCharacteristic *c in s.characteristics) {
		if ([c.UUID isEqual:want]) {
			return c;
		}
	}
	return nil;
}

- (void)centralManagerDidUpdateState:(CBCentralManager *)central {
	if (self.closed) {
		return;
	}
	if (central.state != CBManagerStatePoweredOn) {
		[self.discovered removeAllObjects];
	}
	zpbleOnState(self.handle, (int)central.state);
}

- (void)centralManager:(CBCentralManager *)central
	didDiscoverPeripheral:(CBPeripheral *)p
	    advertisementData:(NSDictionary<NSString *, id> *)ad
	                 RSSI:(NSNumber *)rssi {
	if (self.closed) {
		return;
	}
	self.discovered[p.identifier] = p;
	NSString *name = ad[CBAdvertisementDataLocalNameKey];
	if (name == nil) {
		name = p.name;
	}
	NSArray<CBUUID *> *services = ad[CBAdvertisementDataServiceUUIDsKey];
	NSData *manufacturer = ad[CBAdvertisementDataManufacturerDataKey];
	NSDictionary<CBUUID *, NSData *> *serviceData = ad[CBAdvertisementDataServiceDataKey];
	NSMutableArray<NSString *> *pairs = [NSMutableArray array];
	for (CBUUID *u in serviceData) {
		[pairs addObject:[NSString stringWithFormat:@"%@=%@", u.UUIDString, zpHex(serviceData[u])]];
	}
	zpbleOnDiscover(self.handle, zpStr(p.identifier.UUIDString), zpStr(name),
		zpStr(services == nil ? @"" : zpUUIDs(services)),
		(void *)manufacturer.bytes, (int)manufacturer.length,
		zpStr([pairs componentsJoinedByString:@","]),
		rssi == nil ? 127 : rssi.intValue);
}

- (void)centralManager:(CBCentralManager *)central didConnectPeripheral:(CBPeripheral *)p {
	if (!self.closed) {
		zpbleOnConnect(self.handle, zpStr(p.identifier.UUIDString));
	}
}

- (void)centralManager:(CBCentralManager *)central
	didFailToConnectPeripheral:(CBPeripheral *)p
	                     error:(NSError *)error {
	if (!self.closed) {
		zpbleOnConnectFail(self.handle, zpStr(p.identifier.UUIDString), zpErr(error));
	}
}

- (void)centralManager:(CBCentralManager *)central
	didDisconnectPeripheral:(CBPeripheral *)p
	                  error:(NSError *)error {
	if (!self.closed) {
		zpbleOnDisconnect(self.handle, zpStr(p.identifier.UUIDString), zpErr(error));
	}
}

- (void)peripheral:(CBPeripheral *)p didDiscoverServices:(NSError *)error {
	if (self.closed) {
		return;
	}
	NSMutableArray<CBUUID *> *uuids = [NSMutableArray array];
	for (CBService *s in p.services) {
		[uuids addObject:s.UUID];
	}
	zpbleOnServices(self.handle, zpStr(p.identifier.UUIDString), zpStr(zpUUIDs(uuids)), zpErr(error));
}

- (void)peripheral:(CBPeripheral *)p
	didDiscoverCharacteristicsForService:(CBService *)s
	                               error:(NSError *)error {
	if (self.closed) {
		return;
	}
	NSMutableArray<CBUUID *> *uuids = [NSMutableArray array];
	for (CBCharacteristic *c in s.characteristics) {
		[uuids addObject:c.UUID];
	}
	zpbleOnCharacteristics(self.handle, zpStr(p.identifier.UUIDString), zpStr(s.UUID.UUIDString),
		zpStr(zpUUIDs(uuids)), zpErr(error));
}

- (void)peripheral:(CBPeripheral *)p
	didUpdateNotificationStateForCharacteristic:(CBCharacteristic *)c
	                                      error:(NSError *)error {
	if (!self.closed) {
		zpbleOnNotifyState(self.handle, zpStr(p.identifier.UUIDString),
			zpStr(c.service.UUID.UUIDString), zpStr(c.UUID.UUIDString), zpErr(error));
	}
}

- (void)peripheral:(CBPeripheral *)p
	didUpdateValueForCharacteristic:(CBCharacteristic *)c
	                          error:(NSError *)error {
	if (self.closed) {
		return;
	}
	NSData *value = c.value;
	zpbleOnValue(self.handle, zpStr(p.identifier.UUIDString),
		zpStr(c.service.UUID.UUIDString), zpStr(c.UUID.UUIDString),
		(void *)value.bytes, (int)value.length, zpErr(error));
}

- (void)peripheral:(CBPeripheral *)p
	didWriteValueForCharacteristic:(CBCharacteristic *)c
	                         error:(NSError *)error {
	if (!self.closed) {
		zpbleOnWrite(self.handle, zpStr(p.identifier.UUIDString),
			zpStr(c.service.UUID.UUIDString), zpStr(c.UUID.UUIDString), zpErr(error));
	}
}

- (void)peripheralIsReadyToSendWriteWithoutResponse:(CBPeripheral *)p {
	if (!self.closed) {
		zpbleOnReadyToWrite(self.handle, zpStr(p.identifier.UUIDString));
	}
}

@end

static ZPBLECentral *zpCentral(void *central) {
	return (__bridge ZPBLECentral *)central;
}

void *zpbleNew(uintptr_t handle, int *status) {
	@autoreleasepool {
		// Creating a central manager is what asks the user for access, and
		// a process without a usage description is killed for asking.
		CBManagerAuthorization auth = CBManager.authorization;
		if (auth == CBManagerAuthorizationRestricted || auth == CBManagerAuthorizationDenied) {
			*status = ZPBLE_DENIED;
			return NULL;
		}
		if (auth == CBManagerAuthorizationNotDetermined &&
		    [[NSBundle mainBundle] objectForInfoDictionaryKey:@"NSBluetoothAlwaysUsageDescription"] == nil) {
			*status = ZPBLE_NO_USAGE_DESCRIPTION;
			return NULL;
		}
		ZPBLECentral *c = [[ZPBLECentral alloc] init];
		c.handle = handle;
		c.peripherals = [NSMutableDictionary dictionary];
		c.discovered = [NSMutableDictionary dictionary];
		// A queue of its own: the main thread runs the tray icon's loop.
		c.queue = dispatch_queue_create("org.zaparoo.core.bluetooth", DISPATCH_QUEUE_SERIAL);
		// Never ask the user to switch Bluetooth on.
		c.manager = [[CBCentralManager alloc] initWithDelegate:c
		                                                 queue:c.queue
		                                               options:@{CBCentralManagerOptionShowPowerAlertKey: @NO}];
		*status = ZPBLE_OK;
		return (__bridge_retained void *)c;
	}
}

void zpbleClose(void *central) {
	@autoreleasepool {
		ZPBLECentral *c = (__bridge_transfer ZPBLECentral *)central;
		dispatch_sync(c.queue, ^{
			c.closed = YES;
			if (c.manager.state == CBManagerStatePoweredOn) {
				[c.manager stopScan];
				for (CBPeripheral *p in c.peripherals.allValues) {
					[c.manager cancelPeripheralConnection:p];
				}
			}
			for (CBPeripheral *p in c.peripherals.allValues) {
				p.delegate = nil;
			}
			[c.peripherals removeAllObjects];
			[c.discovered removeAllObjects];
			c.manager.delegate = nil;
		});
	}
}

void zpbleStartScan(void *central, const char *services) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSMutableArray<CBUUID *> *uuids = nil;
		if (services != NULL && services[0] != '\0') {
			uuids = [NSMutableArray array];
			for (NSString *u in [@(services) componentsSeparatedByString:@","]) {
				[uuids addObject:[CBUUID UUIDWithString:u]];
			}
		}
		dispatch_async(c.queue, ^{
			if (c.closed || c.manager.state != CBManagerStatePoweredOn) {
				return;
			}
			[c.manager stopScan];
			// Every advertisement is reported; the Go side drops repeats.
			[c.manager scanForPeripheralsWithServices:uuids
			                                  options:@{CBCentralManagerScanOptionAllowDuplicatesKey: @YES}];
		});
	}
}

void zpbleStopScan(void *central) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		dispatch_async(c.queue, ^{
			if (c.closed) {
				return;
			}
			if (c.manager.state == CBManagerStatePoweredOn) {
				[c.manager stopScan];
			}
			[c.discovered removeAllObjects];
		});
	}
}

int zpbleRetrieve(void *central, const char *ident) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSUUID *u = [[NSUUID alloc] initWithUUIDString:@(ident)];
		if (u == nil) {
			return 0;
		}
		__block int found = 0;
		dispatch_sync(c.queue, ^{
			if (c.closed) {
				return;
			}
			CBPeripheral *p = [c.manager retrievePeripheralsWithIdentifiers:@[u]].firstObject;
			if (p == nil) {
				p = c.discovered[u];
			}
			if (p != nil) {
				p.delegate = c;
				c.peripherals[u] = p;
				found = 1;
			}
		});
		return found;
	}
}

void zpbleForget(void *central, const char *ident) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSUUID *u = [[NSUUID alloc] initWithUUIDString:@(ident)];
		if (u == nil) {
			return;
		}
		dispatch_async(c.queue, ^{
			c.peripherals[u].delegate = nil;
			[c.peripherals removeObjectForKey:u];
		});
	}
}

void zpbleConnect(void *central, const char *ident) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSString *i = @(ident);
		dispatch_async(c.queue, ^{
			if (c.closed) {
				return;
			}
			CBPeripheral *p = [c peripheral:i];
			if (p == nil) {
				zpbleOnConnectFail(c.handle, zpStr(i), "not found");
				return;
			}
			[c.manager connectPeripheral:p options:nil];
		});
	}
}

void zpbleCancelConnection(void *central, const char *ident) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSString *i = @(ident);
		dispatch_async(c.queue, ^{
			if (c.closed) {
				return;
			}
			CBPeripheral *p = [c peripheral:i];
			if (p != nil && c.manager.state == CBManagerStatePoweredOn) {
				[c.manager cancelPeripheralConnection:p];
			}
		});
	}
}

void zpbleDiscoverServices(void *central, const char *ident) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSString *i = @(ident);
		dispatch_async(c.queue, ^{
			if (c.closed) {
				return;
			}
			CBPeripheral *p = [c peripheral:i];
			if (p == nil) {
				zpbleOnServices(c.handle, zpStr(i), "", "not found");
				return;
			}
			[p discoverServices:nil];
		});
	}
}

void zpbleDiscoverCharacteristics(void *central, const char *ident, const char *service) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSString *i = @(ident);
		NSString *svc = @(service);
		dispatch_async(c.queue, ^{
			if (c.closed) {
				return;
			}
			CBPeripheral *p = [c peripheral:i];
			CBService *s = p == nil ? nil : [c service:svc of:p];
			if (s == nil) {
				zpbleOnCharacteristics(c.handle, zpStr(i), zpStr(svc), "", "not found");
				return;
			}
			[p discoverCharacteristics:nil forService:s];
		});
	}
}

void zpbleSetNotify(void *central, const char *ident, const char *service, const char *chr, int on) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSString *i = @(ident);
		NSString *svc = @(service);
		NSString *ch = @(chr);
		dispatch_async(c.queue, ^{
			if (c.closed) {
				return;
			}
			CBPeripheral *p = [c peripheral:i];
			CBCharacteristic *k = p == nil ? nil : [c characteristic:ch of:svc on:p];
			if (k == nil) {
				zpbleOnNotifyState(c.handle, zpStr(i), zpStr(svc), zpStr(ch), "not found");
				return;
			}
			[p setNotifyValue:(on != 0) forCharacteristic:k];
		});
	}
}

void zpbleRead(void *central, const char *ident, const char *service, const char *chr) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSString *i = @(ident);
		NSString *svc = @(service);
		NSString *ch = @(chr);
		dispatch_async(c.queue, ^{
			if (c.closed) {
				return;
			}
			CBPeripheral *p = [c peripheral:i];
			CBCharacteristic *k = p == nil ? nil : [c characteristic:ch of:svc on:p];
			if (k == nil) {
				zpbleOnValue(c.handle, zpStr(i), zpStr(svc), zpStr(ch), NULL, 0, "not found");
				return;
			}
			[p readValueForCharacteristic:k];
		});
	}
}

void zpbleWrite(void *central, const char *ident, const char *service, const char *chr,
                const void *value, int length, int withResponse) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSString *i = @(ident);
		NSString *svc = @(service);
		NSString *ch = @(chr);
		NSData *data = [NSData dataWithBytes:value length:(NSUInteger)length];
		dispatch_async(c.queue, ^{
			if (c.closed) {
				return;
			}
			CBPeripheral *p = [c peripheral:i];
			CBCharacteristic *k = p == nil ? nil : [c characteristic:ch of:svc on:p];
			if (k == nil) {
				if (withResponse) {
					zpbleOnWrite(c.handle, zpStr(i), zpStr(svc), zpStr(ch), "not found");
				}
				return;
			}
			[p writeValue:data
			    forCharacteristic:k
			                 type:withResponse ? CBCharacteristicWriteWithResponse
			                                   : CBCharacteristicWriteWithoutResponse];
		});
	}
}

int zpbleCanSendWriteWithoutResponse(void *central, const char *ident) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSString *i = @(ident);
		__block int ok = 0;
		dispatch_sync(c.queue, ^{
			CBPeripheral *p = c.closed ? nil : [c peripheral:i];
			ok = p != nil && p.canSendWriteWithoutResponse;
		});
		return ok;
	}
}

int zpbleMaxWriteLength(void *central, const char *ident) {
	@autoreleasepool {
		ZPBLECentral *c = zpCentral(central);
		NSString *i = @(ident);
		__block int n = 0;
		dispatch_sync(c.queue, ^{
			CBPeripheral *p = c.closed ? nil : [c peripheral:i];
			if (p != nil && p.state == CBPeripheralStateConnected) {
				n = (int)[p maximumWriteValueLengthForType:CBCharacteristicWriteWithoutResponse];
			}
		});
		return n;
	}
}
*/
import "C"

import (
	"context"
	"fmt"
	"runtime/cgo"
	"strings"
	"unsafe"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
)

// Open returns the CoreBluetooth adapter. Nothing touches Bluetooth until
// its central is asked for.
func Open(_ context.Context, opts ...Option) (Adapter, error) {
	o := applyOptions(opts)
	return newCBAdapter(newDarwinHost, o.callTimeout), nil
}

// darwinHost is the cbHost over a CBCentralManager. Calls racing close
// are dropped rather than reaching a released manager.
type darwinHost struct {
	central unsafe.Pointer
	handle  cgo.Handle
	mu      syncutil.RWMutex
	closed  bool
}

// call runs fn with the manager unless the host is closed.
func (h *darwinHost) call(fn func(central unsafe.Pointer)) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if !h.closed {
		fn(h.central)
	}
}

func newDarwinHost(sink cbSink) (cbHost, error) {
	handle := cgo.NewHandle(sink)
	var status C.int
	central := C.zpbleNew(C.uintptr_t(handle), &status)
	switch status {
	case C.ZPBLE_OK:
		return &darwinHost{central: central, handle: handle}, nil
	case C.ZPBLE_DENIED:
		handle.Delete()
		return nil, fmt.Errorf("%w: Core is not allowed to use Bluetooth; "+
			"allow it in System Settings, Privacy & Security, Bluetooth", ErrUnavailable)
	case C.ZPBLE_NO_USAGE_DESCRIPTION:
		handle.Delete()
		return nil, fmt.Errorf("%w: run Core from its app bundle to use Bluetooth; "+
			"macOS only lets an app with a Bluetooth usage description ask for access", ErrUnavailable)
	default:
		handle.Delete()
		return nil, fmt.Errorf("%w: creating the bluetooth central failed", ErrUnavailable)
	}
}

// cString is a C copy of s for the length of one call.
func cString(s string, use func(*C.char)) {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	use(cs)
}

func (h *darwinHost) startScan(serviceUUIDs []string) {
	out := make([]string, 0, len(serviceUUIDs))
	for _, u := range serviceUUIDs {
		out = append(out, cbUUIDOut(u))
	}
	cString(strings.Join(out, ","), func(s *C.char) {
		h.call(func(c unsafe.Pointer) { C.zpbleStartScan(c, s) })
	})
}

func (h *darwinHost) stopScan() {
	h.call(func(c unsafe.Pointer) { C.zpbleStopScan(c) })
}

func (h *darwinHost) retrieve(id string) bool {
	var found C.int
	cString(id, func(s *C.char) { h.call(func(c unsafe.Pointer) { found = C.zpbleRetrieve(c, s) }) })
	return found != 0
}

func (h *darwinHost) forget(id string) {
	cString(id, func(s *C.char) {
		h.call(func(c unsafe.Pointer) { C.zpbleForget(c, s) })
	})
}

func (h *darwinHost) connect(id string) {
	cString(id, func(s *C.char) {
		h.call(func(c unsafe.Pointer) { C.zpbleConnect(c, s) })
	})
}

func (h *darwinHost) cancelConnection(id string) {
	cString(id, func(s *C.char) {
		h.call(func(c unsafe.Pointer) { C.zpbleCancelConnection(c, s) })
	})
}

func (h *darwinHost) discoverServices(id string) {
	cString(id, func(s *C.char) {
		h.call(func(c unsafe.Pointer) { C.zpbleDiscoverServices(c, s) })
	})
}

func (h *darwinHost) discoverCharacteristics(id, service string) {
	cString(id, func(i *C.char) {
		cString(cbUUIDOut(service), func(svc *C.char) {
			h.call(func(c unsafe.Pointer) { C.zpbleDiscoverCharacteristics(c, i, svc) })
		})
	})
}

// withChar calls use with C copies of a characteristic's names.
func withChar(id, service, char string, use func(i, svc, chr *C.char)) {
	cString(id, func(i *C.char) {
		cString(cbUUIDOut(service), func(svc *C.char) {
			cString(cbUUIDOut(char), func(chr *C.char) { use(i, svc, chr) })
		})
	})
}

func cBool(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

func (h *darwinHost) setNotify(id, service, char string, on bool) {
	withChar(id, service, char, func(i, svc, chr *C.char) {
		h.call(func(c unsafe.Pointer) { C.zpbleSetNotify(c, i, svc, chr, cBool(on)) })
	})
}

func (h *darwinHost) read(id, service, char string) {
	withChar(id, service, char, func(i, svc, chr *C.char) {
		h.call(func(c unsafe.Pointer) { C.zpbleRead(c, i, svc, chr) })
	})
}

func (h *darwinHost) write(id, service, char string, value []byte, withResponse bool) {
	data := C.CBytes(value)
	defer C.free(data)
	withChar(id, service, char, func(i, svc, chr *C.char) {
		h.call(func(c unsafe.Pointer) {
			C.zpbleWrite(c, i, svc, chr, data, C.int(len(value)), cBool(withResponse))
		})
	})
}

func (h *darwinHost) canSendWriteWithoutResponse(id string) bool {
	var ok C.int
	cString(id, func(s *C.char) { h.call(func(c unsafe.Pointer) { ok = C.zpbleCanSendWriteWithoutResponse(c, s) }) })
	return ok != 0
}

func (h *darwinHost) maxWriteLength(id string) int {
	var n C.int
	cString(id, func(s *C.char) { h.call(func(c unsafe.Pointer) { n = C.zpbleMaxWriteLength(c, s) }) })
	return int(n)
}

// close stops every callback before the handle they reach Go through is
// released.
func (h *darwinHost) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	C.zpbleClose(h.central)
	h.central = nil
	h.handle.Delete()
}
