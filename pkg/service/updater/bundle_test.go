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
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testTeamID     = "ABCDE12345"
	testBundleID   = "org.zaparoo.core"
	testOtherTeam  = "ZYXWV98765"
	testBundleName = "Zaparoo Core.app"
)

func testIdentity() signingIdentity {
	return signingIdentity{TeamID: testTeamID, Identifier: testBundleID}
}

// fakeBundleChecker stands in for codesign. Identities are looked up by path,
// so a test can make the staged bundle report a different signer from the
// running one.
type fakeBundleChecker struct {
	verifyErr  error
	idErr      error
	identities map[string]signingIdentity
	fallback   signingIdentity
	verified   []string
	wanted     []signingIdentity
}

func (c *fakeBundleChecker) identity(_ context.Context, path string) (signingIdentity, error) {
	if c.idErr != nil {
		return signingIdentity{}, c.idErr
	}
	if id, ok := c.identities[path]; ok {
		return id, nil
	}
	return c.fallback, nil
}

func (c *fakeBundleChecker) verify(_ context.Context, path string, want signingIdentity) error {
	c.verified = append(c.verified, path)
	c.wanted = append(c.wanted, want)
	return c.verifyErr
}

func TestDetectAppBundle(t *testing.T) {
	t.Parallel()

	bundle := filepath.FromSlash("/Applications/Zaparoo Core.app")
	exe := filepath.Join(bundle, "Contents", "MacOS", "Zaparoo Core")

	got, err := detectAppBundle(exe)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, bundle, got.Path)
	assert.Equal(t, exe, got.Executable)
	assert.Equal(t, exe, bundleExecutableIn(got.Path))

	// A renamed bundle is still the same app.
	renamed := filepath.FromSlash("/Users/me/Apps/Zaparoo.app/Contents/MacOS/Zaparoo Core")
	got, err = detectAppBundle(renamed)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, filepath.FromSlash("/Users/me/Apps/Zaparoo.app"), got.Path)

	for _, raw := range []string{
		"/usr/local/bin/zaparoo",
		"/Users/me/zaparoo/Contents/MacOS/Zaparoo Core",
		"/Users/me/.app/Contents/MacOS/Zaparoo Core",
		"/Applications/Zaparoo Core.app/Contents/Resources/Zaparoo Core",
		"/Applications/Zaparoo Core.app/MacOS/Zaparoo Core",
		"zaparoo",
	} {
		notBundle, detectErr := detectAppBundle(filepath.FromSlash(raw))
		require.NoError(t, detectErr, raw)
		assert.Nil(t, notBundle, raw)
	}

	// Some other app's executable is not something this package can replace,
	// and treating it as a loose binary would break that app's signature.
	_, err = detectAppBundle(filepath.FromSlash("/Applications/Other.app/Contents/MacOS/zaparoo"))
	require.ErrorIs(t, err, ErrPlatformUnsupported)
}

func TestResolveUpdateTarget(t *testing.T) {
	t.Parallel()

	bundle := filepath.FromSlash("/Applications/Zaparoo Core.app")
	bundleExe := filepath.Join(bundle, "Contents", "MacOS", "Zaparoo Core")
	rawExe := filepath.FromSlash("/usr/local/bin/zaparoo")
	noLinks := func(p string) (string, error) { return p, nil }

	t.Run("raw mac binary keeps its own asset", func(t *testing.T) {
		t.Parallel()
		got, err := resolveUpdateTargetWith("darwin", "arm64", "mac", rawExe, noLinks)
		require.NoError(t, err)
		assert.Nil(t, got.bundle)
		assert.Equal(t, rawExe, got.path)
		assert.Equal(t, rawExe, got.executable)
		assert.Equal(t, "mac", got.assetPlatform)
		assert.Equal(t, "arm64", got.assetArch)
	})

	t.Run("bundle takes the universal app asset", func(t *testing.T) {
		t.Parallel()
		got, err := resolveUpdateTargetWith("darwin", "amd64", "mac", bundleExe, noLinks)
		require.NoError(t, err)
		require.NotNil(t, got.bundle)
		assert.Equal(t, bundle, got.path)
		assert.Equal(t, bundleExe, got.executable)
		assert.Equal(t, bundleAssetPlatform, got.assetPlatform)
		assert.Equal(t, bundleAssetArch, got.assetArch)
		assert.Equal(t, bundleExe, bundleExecutableOf(&got))
	})

	t.Run("symlink into a bundle resolves to the bundle", func(t *testing.T) {
		t.Parallel()
		links := func(p string) (string, error) {
			if p == rawExe {
				return bundleExe, nil
			}
			return p, nil
		}
		got, err := resolveUpdateTargetWith("darwin", "arm64", "mac", rawExe, links)
		require.NoError(t, err)
		require.NotNil(t, got.bundle)
		assert.Equal(t, bundle, got.path)
	})

	t.Run("unresolvable executable is an error", func(t *testing.T) {
		t.Parallel()
		broken := func(string) (string, error) { return "", errors.New("dangling") }
		_, err := resolveUpdateTargetWith("darwin", "arm64", "mac", rawExe, broken)
		require.Error(t, err)
	})

	t.Run("bundle shape means nothing off macOS", func(t *testing.T) {
		t.Parallel()
		got, err := resolveUpdateTargetWith("linux", "amd64", "linux", bundleExe, noLinks)
		require.NoError(t, err)
		assert.Nil(t, got.bundle)
		assert.Equal(t, "linux", got.assetPlatform)
		assert.Equal(t, "amd64", got.assetArch)
		assert.Empty(t, bundleExecutableOf(&got))
	})
}

const testCodesignDeveloperID = `Executable=/Applications/Zaparoo Core.app/Contents/MacOS/Zaparoo Core
Identifier=org.zaparoo.core
Format=app bundle with Mach-O universal (x86_64 arm64)
CodeDirectory v=20500 size=12345 flags=0x10000(runtime) hashes=375+7 location=embedded
Hash type=sha256 size=32
CandidateCDHash sha256=0123456789abcdef0123456789abcdef01234567
Signature size=9045
Authority=Developer ID Application: Example Pty Ltd (ABCDE12345)
Authority=Developer ID Certification Authority
Authority=Apple Root CA
Timestamp=1 Dec 2026 at 10:00:00 am
Info.plist entries=21
TeamIdentifier=ABCDE12345
Runtime Version=14.0.0
Sealed Resources version=2 rules=13 files=1
Internal requirements count=1 size=212
`

const testCodesignAdHoc = `Executable=/Applications/Zaparoo Core.app/Contents/MacOS/Zaparoo Core
Identifier=org.zaparoo.core
Format=app bundle with Mach-O universal (x86_64 arm64)
CodeDirectory v=20400 size=12345 flags=0x20002(adhoc,linker-signed) hashes=375+0 location=embedded
Signature=adhoc
Info.plist=not bound
TeamIdentifier=not set
Sealed Resources=none
Internal requirements=none
`

func TestParseCodesignIdentity(t *testing.T) {
	t.Parallel()

	id, err := parseCodesignIdentity(testCodesignDeveloperID)
	require.NoError(t, err)
	assert.Equal(t, signingIdentity{TeamID: testTeamID, Identifier: testBundleID}, id)
	require.NoError(t, id.trusted())

	id, err = parseCodesignIdentity(strings.ReplaceAll(testCodesignDeveloperID, "\n", "\r\n"))
	require.NoError(t, err)
	assert.Equal(t, testTeamID, id.TeamID)

	id, err = parseCodesignIdentity(testCodesignAdHoc)
	require.NoError(t, err)
	assert.True(t, id.AdHoc)
	assert.Empty(t, id.TeamID)
	require.Error(t, id.trusted())

	// Which of two team lines wins must never decide whose signature it is.
	_, err = parseCodesignIdentity(testCodesignDeveloperID + "TeamIdentifier=" + testOtherTeam + "\n")
	require.Error(t, err)
	_, err = parseCodesignIdentity(testCodesignDeveloperID + "Identifier=org.evil.app\n")
	require.Error(t, err)

	_, err = parseCodesignIdentity("TeamIdentifier=ABCDE12345\n")
	require.Error(t, err, "output with no identifier is not a signature report")
	_, err = parseCodesignIdentity("")
	require.Error(t, err)
}

func TestSigningIdentityTrusted(t *testing.T) {
	t.Parallel()

	require.NoError(t, testIdentity().trusted())
	for name, id := range map[string]signingIdentity{
		"ad-hoc":            {TeamID: testTeamID, Identifier: testBundleID, AdHoc: true},
		"no team":           {Identifier: testBundleID},
		"lowercase team":    {TeamID: "abcde12345", Identifier: testBundleID},
		"short team":        {TeamID: "ABCDE1234", Identifier: testBundleID},
		"team with a quote": {TeamID: `ABCDE1234"`, Identifier: testBundleID},
		"no identifier":     {TeamID: testTeamID},
		"quoted identifier": {TeamID: testTeamID, Identifier: `org.zaparoo.core" or anchor apple`},
		"spaced identifier": {TeamID: testTeamID, Identifier: "org zaparoo"},
	} {
		require.Error(t, id.trusted(), name)
	}
}

func TestDesignatedRequirement(t *testing.T) {
	t.Parallel()

	req, err := designatedRequirement(testIdentity())
	require.NoError(t, err)
	assert.Contains(t, req, "anchor apple generic")
	assert.Contains(t, req, `identifier "org.zaparoo.core"`)
	assert.Contains(t, req, `certificate leaf[subject.OU] = "ABCDE12345"`)
	// Developer ID Application leaf and Developer ID intermediate markers.
	assert.Contains(t, req, "certificate leaf[field.1.2.840.113635.100.6.1.13]")
	assert.Contains(t, req, "certificate 1[field.1.2.840.113635.100.6.2.6]")

	_, err = designatedRequirement(signingIdentity{
		TeamID: testTeamID, Identifier: `org.zaparoo.core" or anchor apple`,
	})
	require.Error(t, err, "an identifier that could rewrite the requirement is refused")
	_, err = designatedRequirement(signingIdentity{TeamID: testTeamID, Identifier: testBundleID, AdHoc: true})
	require.Error(t, err)
}

func TestRunningBundleIdentity(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	id, err := runningBundleIdentity(ctx, &fakeBundleChecker{fallback: testIdentity()}, "/A.app")
	require.NoError(t, err)
	assert.Equal(t, testIdentity(), id)

	// A development build is ad-hoc signed. It must refuse to update itself
	// rather than skip the check.
	_, err = runningBundleIdentity(ctx, &fakeBundleChecker{
		fallback: signingIdentity{Identifier: testBundleID, AdHoc: true},
	}, "/A.app")
	require.ErrorIs(t, err, ErrPlatformUnsupported)
	assert.Contains(t, err.Error(), "cannot update itself")
	assert.Contains(t, err.Error(), "ad-hoc")

	_, err = runningBundleIdentity(ctx, &fakeBundleChecker{
		idErr: errors.New("code object is not signed at all"),
	}, "/A.app")
	require.ErrorIs(t, err, ErrPlatformUnsupported)

	_, err = runningBundleIdentity(ctx, nil, "/A.app")
	require.ErrorIs(t, err, ErrPlatformUnsupported)
}

func TestVerifyStagedBundle(t *testing.T) {
	t.Parallel()

	const staged = "/Applications/Zaparoo Core.zaparoo-update-new.app"
	ctx := context.Background()

	t.Run("matching signer passes", func(t *testing.T) {
		t.Parallel()
		checker := &fakeBundleChecker{fallback: testIdentity()}
		require.NoError(t, verifyStagedBundle(ctx, checker, staged, testIdentity()))
		assert.Equal(t, []string{staged}, checker.verified)
		assert.Equal(t, []signingIdentity{testIdentity()}, checker.wanted,
			"the requirement is built from the running bundle's signer")
	})

	tests := map[string]struct {
		checker *fakeBundleChecker
		running signingIdentity
		noCall  bool
	}{
		"codesign rejects the bundle": {
			checker: &fakeBundleChecker{
				verifyErr: errors.New("a sealed resource is missing or invalid"),
				fallback:  testIdentity(),
			},
			running: testIdentity(),
		},
		"different team": {
			checker: &fakeBundleChecker{fallback: signingIdentity{TeamID: testOtherTeam, Identifier: testBundleID}},
			running: testIdentity(),
		},
		"different bundle": {
			checker: &fakeBundleChecker{fallback: signingIdentity{TeamID: testTeamID, Identifier: "org.zaparoo.other"}},
			running: testIdentity(),
		},
		"staged bundle is ad-hoc": {
			checker: &fakeBundleChecker{fallback: signingIdentity{Identifier: testBundleID, AdHoc: true}},
			running: testIdentity(),
		},
		"staged signature unreadable": {
			checker: &fakeBundleChecker{idErr: errors.New("boom")},
			running: testIdentity(),
		},
		"running bundle is ad-hoc": {
			checker: &fakeBundleChecker{fallback: signingIdentity{Identifier: testBundleID, AdHoc: true}},
			running: signingIdentity{Identifier: testBundleID, AdHoc: true},
			noCall:  true,
		},
		"running bundle has no team": {
			checker: &fakeBundleChecker{fallback: signingIdentity{Identifier: testBundleID}},
			running: signingIdentity{Identifier: testBundleID},
			noCall:  true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := verifyStagedBundle(ctx, tt.checker, staged, tt.running)
			require.ErrorIs(t, err, ErrBundleSignature)
			if tt.noCall {
				assert.Empty(t, tt.checker.verified, "nothing to verify against, so codesign is not asked")
			}
		})
	}

	require.ErrorIs(t, verifyStagedBundle(ctx, nil, staged, testIdentity()), ErrBundleSignature)
}
