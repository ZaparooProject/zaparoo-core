//go:build linux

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

package ble

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// appReply builds the GetManagedObjects reply godbus hands the outgoing
// interceptor: the signature header is already set from the map.
func appReply(objs appObjects) *dbus.Message {
	return &dbus.Message{
		Type: dbus.TypeMethodReply,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldReplySerial: dbus.MakeVariant(uint32(1)),
			dbus.FieldSignature:   dbus.MakeVariant(dbus.SignatureOf(objs)),
		},
		Body: []any{objs},
	}
}

func encodeReply(t *testing.T, msg *dbus.Message) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, msg.EncodeTo(&buf, binary.LittleEndian))
	return buf.Bytes()
}

// replyBody is the body of an encoded little-endian message. godbus writes
// header fields in map order, so only the body compares byte for byte.
func replyBody(wire []byte) []byte {
	fields := int(binary.LittleEndian.Uint32(wire[12:16]))
	start := (16 + fields + 7) &^ 7
	return wire[start:]
}

// wirePath is how an object path appears in the encoded reply: its length,
// the path, then a NUL.
func wirePath(p dbus.ObjectPath) []byte {
	b := binary.LittleEndian.AppendUint32(nil, uint32(len(p))) //nolint:gosec // short test path
	b = append(b, p...)
	return append(b, 0)
}

func testAppObjects() (appObjects, []dbus.ObjectPath) {
	const root = dbus.ObjectPath("/org/zaparoo/app")
	svc := root + "/service0"
	objs := appObjects{svc: {gattServiceIface: {"UUID": dbus.MakeVariant("svc")}}}
	order := []dbus.ObjectPath{svc}
	for i := range 12 {
		char := dbus.ObjectPath(fmt.Sprintf("%s/char%d", svc, i))
		objs[char] = map[string]map[string]dbus.Variant{gattCharIface: {
			"UUID":    dbus.MakeVariant(fmt.Sprintf("char-%d", i)),
			"Service": dbus.MakeVariant(svc),
		}}
		order = append(order, char)
		if i == 2 {
			desc := char + "/desc0"
			objs[desc] = map[string]map[string]dbus.Variant{"org.bluez.GattDescriptor1": {
				"UUID":           dbus.MakeVariant("desc"),
				"Characteristic": dbus.MakeVariant(char),
			}}
			order = append(order, desc)
		}
	}
	return objs, order
}

// bluetoothd gives attributes their handles in the order the reply lists
// them, so the reply must list them in declaration order on every start.
func TestOrderAppObjectsSendsDeclarationOrder(t *testing.T) {
	t.Parallel()
	objs, order := testAppObjects()

	// A plain map reply comes out in a different order run to run, which is
	// what moved the handles under a bonded phone.
	for range 20 {
		msg := appReply(objs)
		orderAppObjects(msg)
		wire := encodeReply(t, msg)

		last := -1
		for _, p := range order {
			at := bytes.Index(wire, wirePath(p))
			require.GreaterOrEqual(t, at, 0, "%s missing from the reply", p)
			require.Greater(t, at, last, "%s is out of declaration order", p)
			last = at
		}

		// bluetoothd still reads a dict with the same contents.
		decoded, err := dbus.DecodeMessage(bytes.NewReader(wire))
		require.NoError(t, err)
		var got managedObjects
		require.NoError(t, dbus.Store(decoded.Body, &got))
		assert.Equal(t, managedObjects(objs), got)
	}
}

func TestOrderAppObjectsMatchesDictEncoding(t *testing.T) {
	t.Parallel()
	// One key at every level, so the plain map has only one encoding.
	objs := appObjects{"/org/zaparoo/app/service0": {gattServiceIface: {
		"UUID": dbus.MakeVariant("svc"),
	}}}
	plain := replyBody(encodeReply(t, appReply(objs)))
	msg := appReply(objs)
	orderAppObjects(msg)
	assert.Equal(t, plain, replyBody(encodeReply(t, msg)))
}

func TestOrderAppObjectsLeavesOtherMessages(t *testing.T) {
	t.Parallel()
	objs, _ := testAppObjects()

	call := appReply(objs)
	call.Type = dbus.TypeMethodCall
	orderAppObjects(call)
	assert.IsType(t, appObjects{}, call.Body[0])

	other := appReply(objs)
	other.Body = []any{managedObjects(objs)}
	orderAppObjects(other)
	assert.IsType(t, managedObjects{}, other.Body[0])
}

func TestCompareObjectPaths(t *testing.T) {
	t.Parallel()
	tests := []struct {
		a, b dbus.ObjectPath
		want int
	}{
		{"/app/service0", "/app/service0/char0", -1},
		{"/app/service0/char9", "/app/service0/char10", -1},
		{"/app/service0/char2/desc0", "/app/service0/char3", -1},
		{"/app/service1", "/app/service0/char5", 1},
		{"/app/service0/char1", "/app/service0/char1", 0},
		{"/app/service0/char", "/app/service0/char0", -1},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, compareObjectPaths(tt.a, tt.b), "%s vs %s", tt.a, tt.b)
		assert.Equal(t, -tt.want, compareObjectPaths(tt.b, tt.a), "%s vs %s", tt.b, tt.a)
	}
}
