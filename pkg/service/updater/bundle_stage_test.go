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

package updater

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/updater/otameta"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testBundleArchiveName(version string) string {
	return otameta.ArchiveBaseName(bundleAssetPlatform, bundleAssetArch, version) + otameta.ArchiveExtZip
}

// bundleStageFixture stages a release the way Apply does from an installed
// bundle: the asset is macapp_universal, the probe runs the bundle executable,
// and the candidate is unpacked beside the installed bundle.
type bundleStageFixture struct {
	opts      *StageOptions
	checker   *fakeBundleChecker
	installed string
	candidate string
}

func newBundleStageFixture(t *testing.T, assets ...*otameta.Asset) *bundleStageFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the probe runs the bundle executable, which Windows only runs with an .exe name")
	}

	root := t.TempDir()
	installed := filepath.Join(root, "Applications", testBundleName)
	candidate := installSidecarPath(installed, installCandidateSuffix)
	require.NoError(t, os.MkdirAll(filepath.Dir(bundleExecutableIn(installed)), 0o750))
	require.NoError(t, os.WriteFile(bundleExecutableIn(installed), []byte("old app"), 0o600))
	checker := &fakeBundleChecker{fallback: testIdentity()}
	opts := &StageOptions{
		Release:        testRelease("v"+testStageVersion, assets...),
		PlatformID:     testStagePlatform,
		Arch:           testStageArch,
		OS:             "darwin",
		TargetPath:     bundleExecutableIn(installed),
		StagingRoot:    filepath.Join(root, "updater", stagingSubdir),
		CurrentVersion: testCurrentVersion,
		assetPlatform:  bundleAssetPlatform,
		assetArch:      bundleAssetArch,
		bundle: &bundleStageOptions{
			checker:       checker,
			candidatePath: candidate,
			running:       testIdentity(),
		},
	}
	return &bundleStageFixture{opts: opts, checker: checker, installed: installed, candidate: candidate}
}

func servedBundle(t *testing.T, entries []bundleEntry) *otameta.Asset {
	t.Helper()
	return servedAsset(t, testBundleArchiveName(testStageVersion), bundleZipBytes(t, entries))
}

func TestStageBundle_Success(t *testing.T) {
	t.Parallel()

	exe := string(fakeBinaryBytes(t))
	f := newBundleStageFixture(t, servedBundle(t, minimalBundle(exe)))

	staged, err := stageRelease(context.Background(), f.opts, testAssetFetcher(t))
	require.NoError(t, err)

	assert.Equal(t, f.candidate, staged.BundlePath)
	assert.Equal(t, bundleExecutableIn(f.candidate), staged.BinaryPath)
	assert.Equal(t, testStageVersion, staged.Version)
	assert.Equal(t, filepath.Join(staged.Dir, testBundleArchiveName(testStageVersion)), staged.ArchivePath)
	assert.Equal(t, exe, readFileString(t, staged.BinaryPath))

	assert.Equal(t, []string{f.candidate}, f.checker.verified, "the staged bundle was not verified")
	assert.Equal(t, []signingIdentity{testIdentity()}, f.checker.wanted)
	assert.Equal(t, "old app", readFileString(t, bundleExecutableIn(f.installed)),
		"staging touched the installed bundle")
	assert.NoDirExists(t, filepath.Join(staged.Dir, payloadSubdir), "a bundle stages nothing as payload")
}

func TestStageBundle_ReplacesAStaleCandidate(t *testing.T) {
	t.Parallel()

	f := newBundleStageFixture(t, servedBundle(t, minimalBundle(string(fakeBinaryBytes(t)))))
	require.NoError(t, os.MkdirAll(filepath.Join(f.candidate, "Contents", "Leftover"), 0o750))

	_, err := stageRelease(context.Background(), f.opts, testAssetFetcher(t))
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(f.candidate, "Contents", "Leftover"))
}

func TestStageBundle_SignatureFailuresRemoveTheCandidate(t *testing.T) {
	t.Parallel()

	tests := map[string]func(c *fakeBundleChecker){
		"verify fails": func(c *fakeBundleChecker) {
			c.verifyErr = errors.New("a sealed resource is missing or invalid")
		},
		"identity unreadable": func(c *fakeBundleChecker) {
			c.idErr = errors.New("codesign exited 1")
		},
		"other team": func(c *fakeBundleChecker) {
			c.fallback = signingIdentity{TeamID: testOtherTeam, Identifier: testBundleID}
		},
		"other bundle id": func(c *fakeBundleChecker) {
			c.fallback = signingIdentity{TeamID: testTeamID, Identifier: "org.example.other"}
		},
		"ad-hoc": func(c *fakeBundleChecker) {
			c.fallback = signingIdentity{Identifier: testBundleID, AdHoc: true}
		},
		"unsigned": func(c *fakeBundleChecker) {
			c.fallback = signingIdentity{}
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newBundleStageFixture(t, servedBundle(t, minimalBundle(string(fakeBinaryBytes(t)))))
			mutate(f.checker)

			staged, err := stageRelease(context.Background(), f.opts, testAssetFetcher(t))
			require.ErrorIs(t, err, ErrBundleSignature)
			assert.Nil(t, staged)
			assert.NoDirExists(t, f.candidate, "a rejected bundle was left beside the installed one")
			assert.NoDirExists(t, filepath.Join(f.opts.StagingRoot, testStageVersion))
		})
	}
}

func TestStageBundle_UntrustedRunningBundleIsRefused(t *testing.T) {
	t.Parallel()

	f := newBundleStageFixture(t, servedBundle(t, minimalBundle(string(fakeBinaryBytes(t)))))
	f.opts.bundle.running = signingIdentity{Identifier: testBundleID, AdHoc: true}

	_, err := stageRelease(context.Background(), f.opts, testAssetFetcher(t))
	require.ErrorIs(t, err, ErrBundleSignature)
	assert.Empty(t, f.checker.verified, "an ad-hoc running bundle has nothing to compare against")
	assert.NoDirExists(t, f.candidate)
}

func TestStageBundle_MaliciousArchiveNeverReachesTheChecker(t *testing.T) {
	t.Parallel()

	exe := string(fakeBinaryBytes(t))
	for name, entries := range map[string][]bundleEntry{
		"parent path":         append(minimalBundle(exe), fileEntry("../evil", "x", 0o644)),
		"extra top-level dir": append(minimalBundle(exe), fileEntry("Other.app/x", "x", 0o644)),
		"escaping symlink":    append(minimalBundle(exe), linkEntry(bundleDirName+"/Contents/evil", "../../..")),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newBundleStageFixture(t, servedBundle(t, entries))
			_, err := stageRelease(context.Background(), f.opts, testAssetFetcher(t))
			require.ErrorIs(t, err, ErrArchiveRejected)
			assert.Empty(t, f.checker.verified)
			assert.NoDirExists(t, f.candidate)
			assert.NoFileExists(t, filepath.Join(filepath.Dir(f.installed), "..", "evil"))
		})
	}
}

func TestStageBundle_ProbeFailureRemovesTheCandidate(t *testing.T) {
	t.Parallel()

	// A signed bundle whose executable cannot report the release's version.
	f := newBundleStageFixture(t, servedBundle(t, minimalBundle("#!/bin/sh\nexit 3\n")))

	_, err := stageRelease(context.Background(), f.opts, testAssetFetcher(t))
	require.ErrorIs(t, err, ErrProbeFailed)
	assert.Equal(t, []string{f.candidate}, f.checker.verified, "the signature is checked before anything runs")
	assert.NoDirExists(t, f.candidate)
}

func TestStageBundle_OnlyTheBundleAssetIsAccepted(t *testing.T) {
	t.Parallel()

	// A bundle install must never fall back to the raw CLI binary: it is signed
	// too, but swapping it in would leave the bundle's seal broken.
	cli := servedAsset(t, otameta.ArchiveBaseName("mac", "arm64", testStageVersion)+otameta.ArchiveExtZip,
		releaseArchive(t, otameta.ArchiveExtZip, bundleExecutableName, fakeBinaryBytes(t)))
	f := newBundleStageFixture(t, cli)

	_, err := stageRelease(context.Background(), f.opts, testAssetFetcher(t))
	require.ErrorIs(t, err, otameta.ErrNoAsset)
	assert.NoDirExists(t, f.candidate)
}

func TestStageBundle_RejectsATarball(t *testing.T) {
	t.Parallel()

	name := otameta.ArchiveBaseName(bundleAssetPlatform, bundleAssetArch, testStageVersion) + otameta.ArchiveExtTarGz
	asset := servedAsset(t, name, releaseArchive(t, otameta.ArchiveExtTarGz, bundleExecutableName, fakeBinaryBytes(t)))
	f := newBundleStageFixture(t, asset)

	_, err := stageRelease(context.Background(), f.opts, testAssetFetcher(t))
	require.ErrorIs(t, err, ErrArchiveRejected)
	assert.Empty(t, f.checker.verified)
	assert.NoDirExists(t, f.candidate)
}

func TestNewStager_BundleNeedsItsInputs(t *testing.T) {
	t.Parallel()

	base := func() *StageOptions {
		return &StageOptions{
			Release:        testRelease("v" + testStageVersion),
			PlatformID:     testStagePlatform,
			CurrentVersion: testCurrentVersion,
			StagingRoot:    t.TempDir(),
			TargetPath:     filepath.Join(t.TempDir(), testBundleName, "Contents", "MacOS", bundleExecutableName),
		}
	}

	opts := base()
	opts.bundle = &bundleStageOptions{checker: &fakeBundleChecker{}}
	_, err := newStager(opts, unusedFetcher)
	require.Error(t, err, "a bundle without a candidate path")

	opts = base()
	opts.bundle = &bundleStageOptions{candidatePath: filepath.Join(t.TempDir(), "x.app")}
	_, err = newStager(opts, unusedFetcher)
	require.Error(t, err, "a bundle without a checker")
}
