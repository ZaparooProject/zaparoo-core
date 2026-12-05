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

// sign-update-metadata signs and verifies the published update metadata. It
// is the only code that sees an update signing key, so it imports nothing
// beyond the standard library and the client's own otameta package: the
// private key never shares a process with the manifest generator's
// dependencies.
//
// A manifest is signed with the key its own key_id names. checksums.txt is
// always signed with k1, because only Core releases before v2.17.0 read it and
// they verify it against k1 regardless of the manifest.
package main

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/updater/otameta"
)

const (
	// modeSign signs the file with the PEM private key on stdin and writes the
	// detached signature beside it.
	modeSign = "sign"
	// modeCheck verifies the file against the detached signature beside it,
	// exactly as a device would.
	modeCheck = "check"

	// checksumsKeyID is the key checksums.txt is always signed with.
	checksumsKeyID = "k1"

	// maxSigningKeyBytes is far above any PEM key this tool accepts. It only
	// stops a wrong file on stdin from being read without bound.
	maxSigningKeyBytes = 64 << 10

	// maxMetadataBytes matches the client's manifest read limit.
	maxMetadataBytes = 4 << 20

	sigSuffix = ".sig"
)

var (
	errUsage      = errors.New("invalid arguments")
	errSigningKey = errors.New("invalid signing key")
)

type config struct {
	// signingKey is where sign mode reads the private key. It is stdin, never
	// a flag, so the key does not appear in the process list.
	signingKey io.Reader
	// publicKey resolves key ids. The command uses the keys embedded in the
	// client; tests substitute generated ones.
	publicKey     func(string) (crypto.PublicKey, error)
	mode          string
	manifestPath  string
	checksumsPath string
}

// target is the one file a run operates on and the key id its signature must
// come from.
type target struct {
	path     string
	keyID    string
	data     []byte
	manifest bool
}

func readFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // operator-supplied path in a CI tool
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, limit)
	}
	return data, nil
}

// resolveTarget reads the file and works out its key. A manifest is signed
// with the key its key_id names, which the generator stamped from its
// --key-id, so the two cannot disagree.
func resolveTarget(cfg *config) (*target, error) {
	if (cfg.manifestPath == "") == (cfg.checksumsPath == "") {
		return nil, fmt.Errorf("%w: exactly one of --manifest or --checksums is required", errUsage)
	}

	if cfg.checksumsPath != "" {
		data, err := readFile(cfg.checksumsPath, maxMetadataBytes)
		if err != nil {
			return nil, err
		}
		return &target{path: cfg.checksumsPath, keyID: checksumsKeyID, data: data}, nil
	}

	data, err := readFile(cfg.manifestPath, maxMetadataBytes)
	if err != nil {
		return nil, err
	}
	m, err := otameta.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("parsing manifest: %w", err)
	}
	if m.KeyID == "" {
		return nil, errors.New("manifest names no signing key")
	}
	return &target{path: cfg.manifestPath, keyID: m.KeyID, data: data, manifest: true}, nil
}

// verify checks a signature the way a device would: a manifest through
// otameta.VerifyWith, which takes the key from the manifest, and checksums.txt
// against k1.
func verify(cfg *config, t *target, sig []byte) error {
	lookup := cfg.publicKey
	if t.manifest {
		if _, err := otameta.VerifyWith(t.data, sig, lookup); err != nil {
			return fmt.Errorf("verifying %s: %w", t.path, err)
		}
		return nil
	}
	key, err := lookup(t.keyID)
	if err != nil {
		return err
	}
	if err := otameta.VerifySignature(key, t.data, sig); err != nil {
		return fmt.Errorf("verifying %s with key %q: %w", t.path, t.keyID, err)
	}
	return nil
}

func check(cfg *config) (string, error) {
	t, err := resolveTarget(cfg)
	if err != nil {
		return "", err
	}
	sig, err := readFile(t.path+sigSuffix, otameta.MaxSignatureSize)
	if err != nil {
		return "", fmt.Errorf("reading signature: %w", err)
	}
	if err := verify(cfg, t, sig); err != nil {
		return "", err
	}
	return t.keyID, nil
}

// sign signs one file. The private key must be the private half of the
// embedded public key the file will be verified with, so CI cannot publish
// metadata no device trusts, and the signature goes through the client's own
// verification before it is written.
func sign(cfg *config) (string, error) {
	t, err := resolveTarget(cfg)
	if err != nil {
		return "", err
	}

	signer, err := readSigningKey(cfg.signingKey)
	if err != nil {
		return "", err
	}

	want, err := cfg.publicKey(t.keyID)
	if err != nil {
		return "", err
	}
	pub, ok := signer.Public().(interface{ Equal(x crypto.PublicKey) bool })
	if !ok || !pub.Equal(want) {
		return "", fmt.Errorf("%w: it does not match embedded key %q", errSigningKey, t.keyID)
	}

	// A zero hash signs the message directly: pure ed25519, and ML-DSA with
	// an empty context, which is what otameta verifies against.
	sig, err := signer.Sign(rand.Reader, t.data, crypto.Hash(0))
	if err != nil {
		return "", fmt.Errorf("signing %s: %w", t.path, err)
	}
	if err := verify(cfg, t, sig); err != nil {
		return "", err
	}
	if err := os.WriteFile(t.path+sigSuffix, sig, 0o600); err != nil {
		return "", fmt.Errorf("writing signature: %w", err)
	}
	return t.keyID, nil
}

// readSigningKey parses an unencrypted PKCS #8 PEM private key. ML-DSA keys
// must be in the seed-only form; the error x509 returns for the expanded form
// names the openssl command that converts it. No error here includes key bytes.
func readSigningKey(r io.Reader) (crypto.Signer, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: no signing key provided on stdin", errSigningKey)
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxSigningKeyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: reading: %w", errSigningKey, err)
	}
	if len(raw) > maxSigningKeyBytes {
		return nil, fmt.Errorf("%w: larger than %d bytes", errSigningKey, maxSigningKeyBytes)
	}

	block, rest := pem.Decode(bytes.TrimSpace(raw))
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("%w: not a PEM PRIVATE KEY block", errSigningKey)
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("%w: unexpected data after the PEM block", errSigningKey)
	}

	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSigningKey, err)
	}
	switch k := key.(type) {
	case ed25519.PrivateKey:
		return k, nil
	case *mldsa.PrivateKey:
		return k, nil
	default:
		return nil, fmt.Errorf("%w: unsupported key type %T", errSigningKey, key)
	}
}

func run(cfg *config) (string, error) {
	switch cfg.mode {
	case modeSign:
		return sign(cfg)
	case modeCheck:
		return check(cfg)
	default:
		return "", fmt.Errorf("%w: unknown mode %q", errUsage, cfg.mode)
	}
}

// cli parses args, runs one sign or check and reports to stderr. It returns
// the process exit code.
func cli(args []string, stdin io.Reader, stderr io.Writer, publicKey func(string) (crypto.PublicKey, error)) int {
	cfg := &config{publicKey: publicKey}
	flags := flag.NewFlagSet("sign-update-metadata", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&cfg.mode, "mode", "", "sign or check")
	flags.StringVar(&cfg.manifestPath, "manifest", "", "manifest.yaml to sign or check")
	flags.StringVar(&cfg.checksumsPath, "checksums", "", "checksums.txt to sign or check")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintf(stderr, "sign-update-metadata: unexpected arguments: %v\n", flags.Args())
		flags.Usage()
		return 2
	}
	if cfg.mode == modeSign {
		cfg.signingKey = stdin
	}

	keyID, err := run(cfg)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "sign-update-metadata: %v\n", err)
		if errors.Is(err, errUsage) {
			flags.Usage()
			return 2
		}
		return 1
	}

	path := cfg.manifestPath + cfg.checksumsPath
	if cfg.mode == modeSign {
		_, _ = fmt.Fprintf(stderr, "signed %s with key %s and verified it\n", path, keyID)
		return 0
	}
	_, _ = fmt.Fprintf(stderr, "verified %s with key %s\n", path, keyID)
	return 0
}

func main() {
	os.Exit(cli(os.Args[1:], os.Stdin, os.Stderr, otameta.PublicKey))
}
