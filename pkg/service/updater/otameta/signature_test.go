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
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/mldsa"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mldsaSignedManifest is signedManifest for an ML-DSA-65 key.
func mldsaSignedManifest(t testing.TB, body string) (data, sig []byte, priv *mldsa.PrivateKey) {
	t.Helper()

	priv, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)

	data = []byte(body)
	sig, err = priv.Sign(nil, data, nil)
	require.NoError(t, err)
	return data, sig, priv
}

// mldsaLookup resolves testKeyID to priv's public key and nothing else.
func mldsaLookup(priv *mldsa.PrivateKey) func(string) (crypto.PublicKey, error) {
	return func(id string) (crypto.PublicKey, error) {
		if id != testKeyID {
			return nil, fmt.Errorf("%w: %q", ErrUnknownKeyID, id)
		}
		return priv.PublicKey(), nil
	}
}

func TestVerify_MLDSAValidSignature(t *testing.T) {
	t.Parallel()

	data, sig, priv := mldsaSignedManifest(t, manifestBody(testKeyID, 412, 1))
	lookup := mldsaLookup(priv)
	require.Len(t, sig, mldsa.MLDSA65SignatureSize)

	m, err := VerifyWith(data, sig, lookup)
	require.NoError(t, err)
	assert.Equal(t, int64(412), m.Generation)
	assert.Equal(t, testKeyID, m.KeyID)
}

func TestVerify_MLDSATamperedBody(t *testing.T) {
	t.Parallel()

	data, sig, priv := mldsaSignedManifest(t, manifestBody(testKeyID, 412, 1))
	lookup := mldsaLookup(priv)
	tampered := []byte(strings.Replace(string(data), "generation: 412", "generation: 411", 1))

	_, err := VerifyWith(tampered, sig, lookup)
	require.ErrorIs(t, err, ErrBadSignature)
}

func TestVerify_MLDSAWrongKey(t *testing.T) {
	t.Parallel()

	data, sig, _ := mldsaSignedManifest(t, manifestBody(testKeyID, 412, 1))
	other, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)

	_, err = VerifyWith(data, sig, func(string) (crypto.PublicKey, error) { return other.PublicKey(), nil })
	require.ErrorIs(t, err, ErrBadSignature)
}

func TestVerify_MLDSATruncatedSignature(t *testing.T) {
	t.Parallel()

	data, sig, priv := mldsaSignedManifest(t, manifestBody(testKeyID, 412, 1))
	lookup := mldsaLookup(priv)

	_, err := VerifyWith(data, sig[:len(sig)-1], lookup)
	require.ErrorIs(t, err, ErrBadSignature)
}

func TestVerify_OversizedSignature(t *testing.T) {
	t.Parallel()

	data, sig, priv := mldsaSignedManifest(t, manifestBody(testKeyID, 412, 1))
	lookup := mldsaLookup(priv)
	padded := slices.Concat(sig, make([]byte, MaxSignatureSize))

	_, err := VerifyWith(data, padded, lookup)
	require.ErrorIs(t, err, ErrBadSignature)
}

// The key type comes from our embedded key, never from the signature, so an
// ed25519 signature presented for a manifest naming an ML-DSA key fails even
// when it is a perfectly good signature from some other key.
func TestVerify_AlgorithmComesFromKey(t *testing.T) {
	t.Parallel()

	data, _, priv := mldsaSignedManifest(t, manifestBody(testKeyID, 412, 1))
	lookup := mldsaLookup(priv)
	_, edPriv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)

	_, err = VerifyWith(data, ed25519.Sign(edPriv, data), lookup)
	require.ErrorIs(t, err, ErrBadSignature)
}

// The publisher signs with an empty ML-DSA context. Pinning that here means a
// signer that starts setting one fails in tests rather than across the fleet.
func TestVerify_MLDSAContextMustBeEmpty(t *testing.T) {
	t.Parallel()

	data, _, priv := mldsaSignedManifest(t, manifestBody(testKeyID, 412, 1))
	lookup := mldsaLookup(priv)
	sig, err := priv.Sign(nil, data, &mldsa.Options{Context: "zaparoo"})
	require.NoError(t, err)

	_, err = VerifyWith(data, sig, lookup)
	require.ErrorIs(t, err, ErrBadSignature)
}

// A signature of the right length that is not valid fails with every
// embedded key, and the length check is per key type.
func TestVerifySignature_EmbeddedKeys(t *testing.T) {
	t.Parallel()

	data := []byte("checksums\n")
	for _, id := range []string{"k1", "k2"} {
		key, err := PublicKey(id)
		require.NoError(t, err)
		size, err := SignatureSize(key)
		require.NoError(t, err)

		require.ErrorIsf(t, VerifySignature(key, data, make([]byte, size)), ErrBadSignature, "key %q", id)
		require.ErrorIsf(t, VerifySignature(key, data, make([]byte, size+1)), ErrBadSignature, "key %q", id)
	}
}

// Verify resolves the key from the embedded set: a manifest naming k2 is held
// to an ML-DSA-65 signature, and one naming a key no client has is refused.
func TestVerify_EmbeddedKeys(t *testing.T) {
	t.Parallel()

	k2 := []byte(manifestBody("k2", 412, 1))
	_, err := Verify(k2, make([]byte, mldsa.MLDSA65SignatureSize))
	require.ErrorIs(t, err, ErrBadSignature)
	_, err = Verify(k2, make([]byte, ed25519.SignatureSize))
	require.ErrorIs(t, err, ErrBadSignature)

	_, err = Verify([]byte(manifestBody("k99", 412, 1)), make([]byte, ed25519.SignatureSize))
	require.ErrorIs(t, err, ErrUnknownKeyID)
}

func TestVerifySignature_UnsupportedKey(t *testing.T) {
	t.Parallel()

	err := VerifySignature("not a key", []byte("data"), make([]byte, ed25519.SignatureSize))
	require.ErrorIs(t, err, ErrBadSignature)
}

// FuzzVerify feeds arbitrary manifests and signatures through verification
// against an ML-DSA and an ed25519 key. Whatever the input, the only thing that
// may verify is the exact document that was signed.
func FuzzVerify(f *testing.F) {
	body := manifestBody(testKeyID, 412, 1)
	data, mlSig, priv := mldsaSignedManifest(f, body)
	mlLookup := mldsaLookup(priv)

	edPub, edPriv, err := ed25519.GenerateKey(nil)
	require.NoError(f, err)
	edSig := ed25519.Sign(edPriv, data)
	edLookup := func(id string) (crypto.PublicKey, error) {
		if id != testKeyID {
			return nil, fmt.Errorf("%w: %q", ErrUnknownKeyID, id)
		}
		return edPub, nil
	}

	f.Add(data, mlSig)
	f.Add(data, edSig)
	f.Add(data, mlSig[:len(mlSig)-1])
	f.Add([]byte("key_id: "+testKeyID+"\n"), edSig)
	f.Add([]byte(nil), []byte(nil))

	f.Fuzz(func(t *testing.T, gotData, gotSig []byte) {
		for _, lookup := range []func(string) (crypto.PublicKey, error){mlLookup, edLookup} {
			m, verifyErr := VerifyWith(gotData, gotSig, lookup)
			if verifyErr != nil {
				require.Nil(t, m)
				continue
			}
			require.True(t, bytes.Equal(gotData, data), "a document that was never signed verified")
		}
	})
}
