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
	"crypto/x509"
	"embed"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
)

// DefaultKeyID is the key the publisher signs with unless told otherwise. It
// exists so tooling has a default to pass around; verification always uses the
// key named by the manifest, never this one.
const DefaultKeyID = "k1"

// MaxSignatureSize bounds a detached signature from any key type this package
// accepts, so a signature can be read with a fixed limit before the key that
// should have made it is known.
const MaxSignatureSize = mldsa.MLDSA87SignatureSize

// keyFS holds the public keys update metadata may be signed with, one per file,
// named after its key id. A file is either a bare base64 ed25519 key or a PEM
// "PUBLIC KEY" block holding an ed25519 or ML-DSA key. The matching private
// keys live in the ota-publish GitHub Environment. Adding or removing a key
// changes what the fleet will trust, so the directory is owned by
// @ZaparooProject/admins via CODEOWNERS.
//
// Rotation is additive: ship a release embedding both the old and the new key,
// wait for it to reach the fleet, then start signing with the new one. Devices
// that never took the intermediate release stop updating rather than accept a
// key they do not know, so the middle step cannot be rushed.
//
//go:embed keys/*.pub
var keyFS embed.FS

// ErrUnknownKeyID is returned for a key id with no embedded public key. It is
// deliberately fatal rather than a prompt to try the other keys: trying every
// key would mean a revoked key still verifies, which defeats revocation.
var ErrUnknownKeyID = errors.New("unknown update signing key id")

// keyset parses the embedded keys once. A malformed key is a build-time
// mistake, so the error is carried rather than swallowed.
var keyset = sync.OnceValues(loadKeys)

func loadKeys() (map[string]crypto.PublicKey, error) {
	entries, err := keyFS.ReadDir("keys")
	if err != nil {
		return nil, fmt.Errorf("reading embedded key directory: %w", err)
	}

	keys := make(map[string]crypto.PublicKey, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".pub") {
			continue
		}

		raw, readErr := keyFS.ReadFile(path.Join("keys", name))
		if readErr != nil {
			return nil, fmt.Errorf("reading embedded key %q: %w", name, readErr)
		}

		key, parseErr := parsePublicKey(raw)
		if parseErr != nil {
			return nil, fmt.Errorf("embedded key %q: %w", name, parseErr)
		}
		keys[strings.TrimSuffix(name, ".pub")] = key
	}

	if len(keys) == 0 {
		return nil, errors.New("no update signing keys are embedded")
	}
	return keys, nil
}

// parsePublicKey reads one key file. The bare base64 form is what k1 shipped
// as; PEM carries its own algorithm identifier, which is what lets a key of a
// different type sit alongside it.
func parsePublicKey(raw []byte) (crypto.PublicKey, error) {
	trimmed := bytes.TrimSpace(raw)

	block, rest := pem.Decode(trimmed)
	if block == nil {
		decoded, err := base64.StdEncoding.DecodeString(string(trimmed))
		if err != nil {
			return nil, fmt.Errorf("decoding base64 key: %w", err)
		}
		if len(decoded) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("base64 key is %d bytes, want %d", len(decoded), ed25519.PublicKeySize)
		}
		return ed25519.PublicKey(decoded), nil
	}

	if block.Type != "PUBLIC KEY" {
		return nil, fmt.Errorf("PEM block is %q, want PUBLIC KEY", block.Type)
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("unexpected data after the PEM block")
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parsing PEM key: %w", err)
	}
	switch key := pub.(type) {
	case ed25519.PublicKey, *mldsa.PublicKey:
		return key, nil
	default:
		return nil, fmt.Errorf("unsupported key type %T", pub)
	}
}

// PublicKey returns the embedded verification key for a key id: an
// ed25519.PublicKey or an *mldsa.PublicKey.
func PublicKey(keyID string) (crypto.PublicKey, error) {
	keys, err := keyset()
	if err != nil {
		return nil, err
	}

	key, ok := keys[keyID]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownKeyID, keyID)
	}
	return key, nil
}

// SignatureSize returns the size of the signatures key produces.
func SignatureSize(key crypto.PublicKey) (int, error) {
	switch k := key.(type) {
	case ed25519.PublicKey:
		return ed25519.SignatureSize, nil
	case *mldsa.PublicKey:
		return k.Parameters().SignatureSize(), nil
	default:
		return 0, fmt.Errorf("unsupported key type %T", key)
	}
}

// VerifySignature checks a detached signature over data. The algorithm comes
// from the key, which is always one of ours and never anything read from the
// signed document. ML-DSA is verified with an empty context, matching what the
// publisher signs with.
//
// It is for files that do not name their own key; a manifest goes through
// Verify, which takes the key from the manifest itself.
func VerifySignature(key crypto.PublicKey, data, sig []byte) error {
	want, err := SignatureSize(key)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadSignature, err)
	}
	if len(sig) != want {
		return fmt.Errorf("%w: signature is %d bytes, want %d", ErrBadSignature, len(sig), want)
	}

	switch k := key.(type) {
	case ed25519.PublicKey:
		if !ed25519.Verify(k, data, sig) {
			return ErrBadSignature
		}
	case *mldsa.PublicKey:
		if verifyErr := mldsa.Verify(k, data, sig, nil); verifyErr != nil {
			return fmt.Errorf("%w: %w", ErrBadSignature, verifyErr)
		}
	}
	return nil
}

// KeyIDs returns every embedded key id, for diagnostics and tests.
func KeyIDs() ([]string, error) {
	keys, err := keyset()
	if err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(keys))
	for id := range keys {
		ids = append(ids, id)
	}
	return ids, nil
}
