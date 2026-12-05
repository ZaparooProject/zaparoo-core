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

package main

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/updater/otameta"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testKeyring stands in for the embedded keys: an ed25519 k1 and an ML-DSA-65
// k2, with the PEM private keys CI would hold for each.
type testKeyring struct {
	public map[string]crypto.PublicKey
	pem    map[string][]byte
}

func newTestKeyring(t *testing.T) *testKeyring {
	t.Helper()

	edPub, edPriv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	mlPriv, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)

	return &testKeyring{
		public: map[string]crypto.PublicKey{"k1": edPub, "k2": mlPriv.PublicKey()},
		pem:    map[string][]byte{"k1": privatePEM(t, edPriv), "k2": privatePEM(t, mlPriv)},
	}
}

func privatePEM(t *testing.T, key any) []byte {
	t.Helper()

	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func (k *testKeyring) lookup(id string) (crypto.PublicKey, error) {
	key, ok := k.public[id]
	if !ok {
		return nil, fmt.Errorf("%w: %q", otameta.ErrUnknownKeyID, id)
	}
	return key, nil
}

// cfg signs or checks one published file, with the private key for signer on
// stdin.
func (k *testKeyring) cfg(mode, manifestPath, checksumsPath, signer string) *config {
	c := &config{
		mode:          mode,
		manifestPath:  manifestPath,
		checksumsPath: checksumsPath,
		publicKey:     k.lookup,
	}
	if signer != "" {
		c.signingKey = bytes.NewReader(k.pem[signer])
	}
	return c
}

// writeMetadata writes a minimal manifest stamped with keyID and a
// checksums.txt into a fresh directory, and returns their paths.
func writeMetadata(t *testing.T, keyID string) (manifestPath, checksumsPath string) {
	t.Helper()

	dir := t.TempDir()
	manifestPath = filepath.Join(dir, "manifest.yaml")
	checksumsPath = filepath.Join(dir, "checksums.txt")
	manifest := fmt.Sprintf("manifest_version: 1\ngeneration: 7\nkey_id: %s\n", keyID)
	require.NoError(t, os.WriteFile(manifestPath, []byte(manifest), 0o600))
	require.NoError(t, os.WriteFile(checksumsPath, []byte(strings.Repeat("0", 64)+"  a.tar.gz\n"), 0o600))
	return manifestPath, checksumsPath
}

func sigExists(t *testing.T, path string) bool {
	t.Helper()

	_, err := os.Stat(path + sigSuffix)
	if os.IsNotExist(err) {
		return false
	}
	require.NoError(t, err)
	return true
}

// The whole publish path for a manifest signed with the post-quantum key:
// the manifest is signed with k2, checksums.txt still with k1, and both
// verify the way devices check them.
func TestSign_ManifestWithMLDSAKey(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, checksumsPath := writeMetadata(t, "k2")

	keyID, err := run(k.cfg(modeSign, manifestPath, "", "k2"))
	require.NoError(t, err)
	assert.Equal(t, "k2", keyID)
	keyID, err = run(k.cfg(modeSign, "", checksumsPath, "k1"))
	require.NoError(t, err)
	assert.Equal(t, "k1", keyID)

	_, err = run(k.cfg(modeCheck, manifestPath, "", ""))
	require.NoError(t, err)
	_, err = run(k.cfg(modeCheck, "", checksumsPath, ""))
	require.NoError(t, err)

	data, err := os.ReadFile(manifestPath) //nolint:gosec // test temp dir
	require.NoError(t, err)
	sig, err := os.ReadFile(manifestPath + sigSuffix) //nolint:gosec // test temp dir
	require.NoError(t, err)
	assert.Len(t, sig, mldsa.MLDSA65SignatureSize)
	m, err := otameta.VerifyWith(data, sig, k.lookup)
	require.NoError(t, err)
	assert.Equal(t, "k2", m.KeyID)

	checksumsSig, err := os.ReadFile(checksumsPath + sigSuffix) //nolint:gosec // test temp dir
	require.NoError(t, err)
	assert.Len(t, checksumsSig, ed25519.SignatureSize)
}

func TestSign_ManifestWithEd25519Key(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, _ := writeMetadata(t, "k1")

	_, err := run(k.cfg(modeSign, manifestPath, "", "k1"))
	require.NoError(t, err)
	keyID, err := run(k.cfg(modeCheck, manifestPath, "", ""))
	require.NoError(t, err)
	assert.Equal(t, "k1", keyID)
}

// The switch run: the live manifest is still signed with k1 while the new one
// is signed with k2. Each is checked with the key it names.
func TestCheck_LiveManifestUsesItsOwnKey(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	liveManifest, _ := writeMetadata(t, "k1")
	newManifest, _ := writeMetadata(t, "k2")

	_, err := run(k.cfg(modeSign, liveManifest, "", "k1"))
	require.NoError(t, err)
	_, err = run(k.cfg(modeSign, newManifest, "", "k2"))
	require.NoError(t, err)

	keyID, err := run(k.cfg(modeCheck, liveManifest, "", ""))
	require.NoError(t, err)
	assert.Equal(t, "k1", keyID)
	keyID, err = run(k.cfg(modeCheck, newManifest, "", ""))
	require.NoError(t, err)
	assert.Equal(t, "k2", keyID)
}

func TestSign_RejectsKeyThatDoesNotMatch(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, checksumsPath := writeMetadata(t, "k2")

	_, err := run(k.cfg(modeSign, manifestPath, "", "k1"))
	require.ErrorIs(t, err, errSigningKey)
	assert.False(t, sigExists(t, manifestPath))

	// checksums.txt is only ever signed with k1.
	_, err = run(k.cfg(modeSign, "", checksumsPath, "k2"))
	require.ErrorIs(t, err, errSigningKey)
	assert.False(t, sigExists(t, checksumsPath))
}

func TestSign_RejectsUnknownManifestKey(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, _ := writeMetadata(t, "k99")

	_, err := run(k.cfg(modeSign, manifestPath, "", "k1"))
	require.ErrorIs(t, err, otameta.ErrUnknownKeyID)
	assert.False(t, sigExists(t, manifestPath))
}

func TestSign_RejectsMalformedKeyInput(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, _ := writeMetadata(t, "k1")

	pubDER, err := x509.MarshalPKIXPublicKey(k.public["k1"])
	require.NoError(t, err)

	cases := map[string][]byte{
		"empty":         nil,
		"not PEM":       []byte("hello"),
		"public key":    pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}),
		"trailing data": append(append([]byte{}, k.pem["k1"]...), k.pem["k2"]...),
		"bad DER":       pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte{1, 2, 3}}),
		"oversized":     bytes.Repeat([]byte("a"), maxSigningKeyBytes+1),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := k.cfg(modeSign, manifestPath, "", "")
			c.signingKey = bytes.NewReader(input)
			_, runErr := run(c)
			require.ErrorIs(t, runErr, errSigningKey)
		})
	}

	// No stdin at all.
	_, err = run(k.cfg(modeSign, manifestPath, "", ""))
	require.ErrorIs(t, err, errSigningKey)
	assert.False(t, sigExists(t, manifestPath))
}

// Errors end up in CI logs, so none may carry the key material.
func TestSign_ErrorsDoNotContainTheKey(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, _ := writeMetadata(t, "k2")

	_, err := run(k.cfg(modeSign, manifestPath, "", "k1"))
	require.Error(t, err)

	firstLine := strings.Split(string(k.pem["k1"]), "\n")[1]
	require.NotEmpty(t, firstLine)
	assert.NotContains(t, err.Error(), firstLine)
}

func TestCheck_RejectsTampering(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, checksumsPath := writeMetadata(t, "k2")
	_, err := run(k.cfg(modeSign, manifestPath, "", "k2"))
	require.NoError(t, err)
	_, err = run(k.cfg(modeSign, "", checksumsPath, "k1"))
	require.NoError(t, err)

	for _, path := range []string{manifestPath, checksumsPath} {
		data, readErr := os.ReadFile(path) //nolint:gosec // test temp dir
		require.NoError(t, readErr)
		require.NoError(t, os.WriteFile(path, append(data, '\n'), 0o600)) //nolint:gosec // test temp dir
	}

	_, err = run(k.cfg(modeCheck, manifestPath, "", ""))
	require.ErrorIs(t, err, otameta.ErrBadSignature)
	_, err = run(k.cfg(modeCheck, "", checksumsPath, ""))
	require.ErrorIs(t, err, otameta.ErrBadSignature)
}

func TestCheck_MissingSignature(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, _ := writeMetadata(t, "k1")

	_, err := run(k.cfg(modeCheck, manifestPath, "", ""))
	require.ErrorContains(t, err, "reading signature")
}

func TestRun_RequiresExactlyOneFile(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{modeSign, modeCheck} {
		for _, c := range []*config{
			{mode: mode},
			{mode: mode, manifestPath: "m", checksumsPath: "c"},
		} {
			_, err := run(c)
			require.ErrorIsf(t, err, errUsage, "mode %s", mode)
		}
	}

	_, err := run(&config{mode: "bogus", manifestPath: "m"})
	require.ErrorIs(t, err, errUsage)
}

// The real embedded keys: checksums.txt.sig is sized as an ed25519 signature
// before it exists, so the key it is signed with has to be one.
func TestChecksumsKey_IsEmbeddedEd25519(t *testing.T) {
	t.Parallel()

	key, err := otameta.PublicKey(checksumsKeyID)
	require.NoError(t, err)
	size, err := otameta.SignatureSize(key)
	require.NoError(t, err)
	assert.Equal(t, ed25519.SignatureSize, size)
}

func TestResolveTarget_RejectsBadManifests(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		return path
	}

	noKey := write("nokey.yaml", "manifest_version: 1\ngeneration: 7\n")
	_, err := run(k.cfg(modeCheck, noKey, "", ""))
	require.ErrorContains(t, err, "names no signing key")

	malformed := write("bad.yaml", "manifest_version: [\n")
	_, err = run(k.cfg(modeCheck, malformed, "", ""))
	require.ErrorContains(t, err, "parsing manifest")

	_, err = run(k.cfg(modeCheck, filepath.Join(dir, "missing.yaml"), "", ""))
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = run(k.cfg(modeCheck, "", filepath.Join(dir, "missing.txt"), ""))
	require.ErrorIs(t, err, os.ErrNotExist)

	huge := write("huge.txt", strings.Repeat("a", maxMetadataBytes+1))
	_, err = run(k.cfg(modeCheck, "", huge, ""))
	require.ErrorContains(t, err, "larger than")
}

func TestSign_RejectsUnsupportedKeyType(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, _ := writeMetadata(t, "k1")
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	c := k.cfg(modeSign, manifestPath, "", "")
	c.signingKey = bytes.NewReader(privatePEM(t, ecKey))
	_, err = run(c)
	require.ErrorIs(t, err, errSigningKey)
	require.ErrorContains(t, err, "unsupported key type")
	assert.False(t, sigExists(t, manifestPath))
}

// The command line the OTA action runs: exit codes, the key on stdin and what
// reaches the CI log.
func TestCLI_SignAndCheck(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, checksumsPath := writeMetadata(t, "k2")

	var stderr bytes.Buffer
	code := cli([]string{"--mode", "sign", "--manifest", manifestPath},
		bytes.NewReader(k.pem["k2"]), &stderr, k.lookup)
	require.Equal(t, 0, code, stderr.String())
	assert.Contains(t, stderr.String(), "signed "+manifestPath+" with key k2 and verified it")

	stderr.Reset()
	code = cli([]string{"--mode", "sign", "--checksums", checksumsPath},
		bytes.NewReader(k.pem["k1"]), &stderr, k.lookup)
	require.Equal(t, 0, code, stderr.String())

	stderr.Reset()
	code = cli([]string{"--mode", "check", "--manifest", manifestPath}, nil, &stderr, k.lookup)
	require.Equal(t, 0, code, stderr.String())
	assert.Contains(t, stderr.String(), "verified "+manifestPath+" with key k2")
}

func TestCLI_Failures(t *testing.T) {
	t.Parallel()

	k := newTestKeyring(t)
	manifestPath, _ := writeMetadata(t, "k2")

	usage := [][]string{
		{},
		{"--mode", "check"},
		{"--mode", "check", "--manifest", manifestPath, "extra"},
		{"--bogus"},
	}
	for _, args := range usage {
		var stderr bytes.Buffer
		assert.Equalf(t, 2, cli(args, nil, &stderr, k.lookup), "args %q", args)
		assert.Containsf(t, stderr.String(), "Usage", "args %q", args)
	}

	// A wrong key fails with exit 1 and the key stays out of the log.
	var stderr bytes.Buffer
	code := cli([]string{"--mode", "sign", "--manifest", manifestPath},
		bytes.NewReader(k.pem["k1"]), &stderr, k.lookup)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), errSigningKey.Error())
	assert.NotContains(t, stderr.String(), strings.Split(string(k.pem["k1"]), "\n")[1])
	assert.False(t, sigExists(t, manifestPath))
}

// The real embedded keys: a signature that is not from k1 fails the check
// rather than passing because a key was missing.
func TestCLI_CheckWithEmbeddedKeys(t *testing.T) {
	t.Parallel()

	_, checksumsPath := writeMetadata(t, "k1")
	require.NoError(t, os.WriteFile(checksumsPath+sigSuffix, make([]byte, ed25519.SignatureSize), 0o600))

	var stderr bytes.Buffer
	code := cli([]string{"--mode", "check", "--checksums", checksumsPath}, nil, &stderr, otameta.PublicKey)
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), otameta.ErrBadSignature.Error())
}
