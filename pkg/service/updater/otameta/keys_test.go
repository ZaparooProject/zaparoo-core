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

package otameta

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublicKey_DefaultKeyIsEmbedded(t *testing.T) {
	t.Parallel()

	key, err := PublicKey(DefaultKeyID)
	require.NoError(t, err)
	assert.IsType(t, ed25519.PublicKey{}, key)
}

// k2 is the post-quantum key the fleet has to trust before signing can move to
// it. Losing it from the build, or embedding a different parameter set than
// the signing secret, would only show up on the day signing switches.
func TestPublicKey_K2IsMLDSA65(t *testing.T) {
	t.Parallel()

	key, err := PublicKey("k2")
	require.NoError(t, err)
	mk, ok := key.(*mldsa.PublicKey)
	require.True(t, ok, "k2 is %T", key)
	assert.Equal(t, mldsa.MLDSA65(), mk.Parameters())

	size, err := SignatureSize(key)
	require.NoError(t, err)
	assert.Equal(t, mldsa.MLDSA65SignatureSize, size)
	assert.LessOrEqual(t, size, MaxSignatureSize)
}

// k1 has to stay byte-identical: it is the key every release before this one
// trusts, and checksums.txt is still signed with it for clients older than
// v2.17.0.
func TestPublicKey_K1Unchanged(t *testing.T) {
	t.Parallel()

	key, err := PublicKey("k1")
	require.NoError(t, err)
	assert.Equal(t, "/Lk2OtGRI9eAaQ+F+Nuwk4k0bSmWfhVsNUGm159QkJg=",
		base64.StdEncoding.EncodeToString(key.(ed25519.PublicKey)))

	size, err := SignatureSize(key)
	require.NoError(t, err)
	assert.Equal(t, ed25519.SignatureSize, size)
}

func TestPublicKey_UnknownKeyID(t *testing.T) {
	t.Parallel()

	_, err := PublicKey("nosuchkey")
	require.ErrorIs(t, err, ErrUnknownKeyID)
}

// An empty key id must not resolve to anything. It is what a manifest with no
// key_id would produce if the pre-parse check were ever removed.
func TestPublicKey_EmptyKeyID(t *testing.T) {
	t.Parallel()

	_, err := PublicKey("")
	require.ErrorIs(t, err, ErrUnknownKeyID)
}

func TestKeyIDs_IncludesDefault(t *testing.T) {
	t.Parallel()

	ids, err := KeyIDs()
	require.NoError(t, err)
	require.NotEmpty(t, ids)
	assert.Contains(t, ids, DefaultKeyID)
}

// Every embedded key must be a usable public key of a supported type. A
// malformed one is a build mistake that would otherwise only surface on a
// device mid-rotation.
func TestKeyIDs_AllEmbeddedKeysAreValid(t *testing.T) {
	t.Parallel()

	ids, err := KeyIDs()
	require.NoError(t, err)

	for _, id := range ids {
		key, keyErr := PublicKey(id)
		require.NoErrorf(t, keyErr, "key %q", id)
		switch k := key.(type) {
		case ed25519.PublicKey:
			assert.Lenf(t, []byte(k), ed25519.PublicKeySize, "key %q", id)
		case *mldsa.PublicKey:
			assert.Lenf(t, k.Bytes(), k.Parameters().PublicKeySize(), "key %q", id)
		default:
			t.Errorf("key %q has unsupported type %T", id, key)
		}
	}
}

func pemPublicKey(t *testing.T, pub any) []byte {
	t.Helper()

	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func TestParsePublicKey(t *testing.T) {
	t.Parallel()

	edPub, _, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	mlPriv, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	t.Run("bare base64 ed25519", func(t *testing.T) {
		t.Parallel()
		key, parseErr := parsePublicKey([]byte(base64.StdEncoding.EncodeToString(edPub) + "\n"))
		require.NoError(t, parseErr)
		assert.Equal(t, edPub, key)
	})

	t.Run("bare base64 wrong length", func(t *testing.T) {
		t.Parallel()
		_, parseErr := parsePublicKey([]byte(base64.StdEncoding.EncodeToString(edPub[:31])))
		require.Error(t, parseErr)
	})

	t.Run("bare base64 garbage", func(t *testing.T) {
		t.Parallel()
		_, parseErr := parsePublicKey([]byte("not base64!"))
		require.Error(t, parseErr)
	})

	t.Run("PEM ed25519", func(t *testing.T) {
		t.Parallel()
		key, parseErr := parsePublicKey(pemPublicKey(t, edPub))
		require.NoError(t, parseErr)
		assert.Equal(t, edPub, key)
	})

	t.Run("PEM ML-DSA", func(t *testing.T) {
		t.Parallel()
		key, parseErr := parsePublicKey(pemPublicKey(t, mlPriv.PublicKey()))
		require.NoError(t, parseErr)
		assert.True(t, mlPriv.PublicKey().Equal(key))
	})

	// A P-256 key is exactly what this rotation moves away from, so it must
	// not be accepted just because x509 can parse it.
	t.Run("PEM ECDSA rejected", func(t *testing.T) {
		t.Parallel()
		_, parseErr := parsePublicKey(pemPublicKey(t, &ecPriv.PublicKey))
		require.ErrorContains(t, parseErr, "unsupported key type")
	})

	t.Run("PEM private key rejected", func(t *testing.T) {
		t.Parallel()
		der, marshalErr := x509.MarshalPKCS8PrivateKey(mlPriv)
		require.NoError(t, marshalErr)
		_, parseErr := parsePublicKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
		require.ErrorContains(t, parseErr, "want PUBLIC KEY")
	})

	t.Run("trailing data after PEM rejected", func(t *testing.T) {
		t.Parallel()
		raw := append(pemPublicKey(t, edPub), pemPublicKey(t, mlPriv.PublicKey())...)
		_, parseErr := parsePublicKey(raw)
		require.ErrorContains(t, parseErr, "unexpected data")
	})
}
