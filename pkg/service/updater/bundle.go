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
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// bundleAssetPlatform and bundleAssetArch name the release asset that
	// carries the signed macOS app. It is universal, so one asset serves every
	// Mac, and it is a platform of its own so the raw CLI zips keep their names.
	bundleAssetPlatform = "macapp"
	bundleAssetArch     = "universal"

	// bundleDirName is the one top-level directory a bundle archive may hold.
	bundleDirName = "Zaparoo Core.app"

	// bundleExecutableName is the bundle's CFBundleExecutable. An install whose
	// executable has another name is not one this package knows how to replace.
	bundleExecutableName = "Zaparoo Core"

	// bundleIdentityTimeout bounds reading the running bundle's signature for
	// an eligibility answer, which is only advice.
	bundleIdentityTimeout = 30 * time.Second
)

// ErrBundleSignature means a staged app bundle failed code signature
// verification, or was signed by someone other than whoever signed the bundle
// that is running.
var ErrBundleSignature = errors.New("app bundle signature was rejected")

// The patterns are compiled on first use: the {0,254} repetition compiles to
// a large program, which cost every process about 15 ms of startup on a MiSTer
// although only a macOS bundle install reads them.
var (
	teamIDPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[A-Z0-9]{10}$`)
	})
	identifierPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,254}$`)
	})
)

// appBundle is a running macOS app bundle.
type appBundle struct {
	// Path is the bundle directory, the thing an update replaces.
	Path string
	// Executable is the binary inside it the process runs from. It keeps its
	// path across an update, so the restart that follows needs nothing new.
	Executable string
}

// updateTarget is what an install replaces and which release asset replaces it.
type updateTarget struct {
	bundle        *appBundle
	path          string
	executable    string
	assetPlatform string
	assetArch     string
}

// resolveUpdateTarget decides what an update replaces given the executable this
// process runs from. A Mac running from inside an app bundle replaces the whole
// bundle with the universal app asset; everything else replaces the one binary
// with the asset for its own platform and architecture.
func resolveUpdateTarget(goos, goarch, platformID, exe string) (updateTarget, error) {
	return resolveUpdateTargetWith(goos, goarch, platformID, exe, filepath.EvalSymlinks)
}

func resolveUpdateTargetWith(
	goos, goarch, platformID, exe string,
	evalSymlinks func(string) (string, error),
) (updateTarget, error) {
	target := updateTarget{
		path:          exe,
		executable:    exe,
		assetPlatform: platformID,
		assetArch:     goarch,
	}
	if goos != "darwin" || exe == "" {
		return target, nil
	}
	resolved, err := evalSymlinks(exe)
	if err != nil {
		return updateTarget{}, fmt.Errorf("resolving the running executable %q: %w", exe, err)
	}
	bundle, err := detectAppBundle(resolved)
	if err != nil {
		return updateTarget{}, err
	}
	if bundle == nil {
		return target, nil
	}
	return updateTarget{
		bundle:        bundle,
		path:          bundle.Path,
		executable:    bundle.Executable,
		assetPlatform: bundleAssetPlatform,
		assetArch:     bundleAssetArch,
	}, nil
}

// detectAppBundle reports the bundle an executable lives in, if it is the
// main executable of one: <X>.app/Contents/MacOS/<exe>. A bundle whose
// executable is not Zaparoo's is refused rather than treated as a loose
// binary, because replacing it with a raw CLI would break the bundle's
// signature.
func detectAppBundle(exe string) (*appBundle, error) {
	exe = filepath.Clean(exe)
	macOSDir := filepath.Dir(exe)
	contentsDir := filepath.Dir(macOSDir)
	bundleDir := filepath.Dir(contentsDir)
	if filepath.Base(macOSDir) != "MacOS" ||
		filepath.Base(contentsDir) != "Contents" ||
		!strings.HasSuffix(bundleDir, ".app") ||
		filepath.Base(bundleDir) == ".app" {
		return nil, nil //nolint:nilnil // not running from a bundle is the ordinary raw install case
	}
	if filepath.Base(exe) != bundleExecutableName {
		return nil, fmt.Errorf("%w: the app bundle at %s runs %q, not %q",
			ErrPlatformUnsupported, bundleDir, filepath.Base(exe), bundleExecutableName)
	}
	return &appBundle{Path: bundleDir, Executable: exe}, nil
}

// bundleExecutableOf is the executable an install records for a bundle
// target, or empty for a raw binary.
func bundleExecutableOf(target *updateTarget) string {
	if target == nil || target.bundle == nil {
		return ""
	}
	return target.bundle.Executable
}

// bundleExecutableIn returns where a bundle directory keeps its executable.
func bundleExecutableIn(bundlePath string) string {
	return filepath.Join(bundlePath, "Contents", "MacOS", bundleExecutableName)
}

// signingIdentity is who signed a bundle, as codesign reports it.
type signingIdentity struct {
	TeamID     string
	Identifier string
	AdHoc      bool
}

// trusted reports whether the identity names a real Developer ID signer. An
// ad-hoc signature proves nothing about who built the code, and an empty team
// cannot be compared with anything.
func (id signingIdentity) trusted() error {
	switch {
	case id.AdHoc:
		return errors.New("it is ad-hoc signed")
	case id.TeamID == "":
		return errors.New("it has no signing team")
	case !teamIDPattern().MatchString(id.TeamID):
		return fmt.Errorf("its signing team %q is not a team identifier", id.TeamID)
	case !identifierPattern().MatchString(id.Identifier):
		return fmt.Errorf("its signing identifier %q is not a bundle identifier", id.Identifier)
	default:
		return nil
	}
}

// bundleSignatureChecker is what staging needs from codesign. Production runs
// the system tool on macOS; tests stand in for it everywhere.
type bundleSignatureChecker interface {
	// identity reads who signed the bundle at path.
	identity(ctx context.Context, path string) (signingIdentity, error)
	// verify checks the bundle's signature, every nested signature, and that it
	// satisfies a Developer ID requirement for want's team and identifier.
	verify(ctx context.Context, path string, want signingIdentity) error
}

// parseCodesignIdentity reads `codesign -dv --verbose=4` output. A key that
// appears twice is refused rather than resolved, because which line wins would
// otherwise decide whose signature this is.
func parseCodesignIdentity(out string) (signingIdentity, error) {
	var id signingIdentity
	seen := make(map[string]bool, 3)
	for line := range strings.SplitSeq(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "=")
		if !ok {
			continue
		}
		switch key {
		case "Identifier", "TeamIdentifier", "Signature":
		default:
			continue
		}
		if seen[key] {
			return signingIdentity{}, fmt.Errorf("codesign reported %s more than once", key)
		}
		seen[key] = true
		switch key {
		case "Identifier":
			id.Identifier = value
		case "TeamIdentifier":
			if value != "not set" {
				id.TeamID = value
			}
		case "Signature":
			id.AdHoc = value == "adhoc"
		}
	}
	if !seen["Identifier"] {
		return signingIdentity{}, errors.New("codesign reported no identifier")
	}
	return id, nil
}

// designatedRequirement is the code requirement a staged bundle has to
// satisfy: signed through Apple's Developer ID chain, by the given team, as the
// given bundle. Both strings are checked against narrow patterns first, so
// neither can change the requirement's meaning.
func designatedRequirement(want signingIdentity) (string, error) {
	if err := want.trusted(); err != nil {
		return "", err
	}
	return fmt.Sprintf(`anchor apple generic and identifier "%s" `+
		`and certificate 1[field.1.2.840.113635.100.6.2.6] `+
		`and certificate leaf[field.1.2.840.113635.100.6.1.13] `+
		`and certificate leaf[subject.OU] = "%s"`,
		want.Identifier, want.TeamID), nil
}

// runningBundleIdentity reads who signed the running bundle and refuses one
// that cannot vouch for an update. A development build is ad-hoc signed or not
// signed at all, and there is no signer to require of the replacement.
func runningBundleIdentity(
	ctx context.Context, checker bundleSignatureChecker, bundlePath string,
) (signingIdentity, error) {
	if checker == nil {
		return signingIdentity{}, fmt.Errorf("%w: no way to check app bundle signatures", ErrPlatformUnsupported)
	}
	id, err := checker.identity(ctx, bundlePath)
	if err != nil {
		return signingIdentity{}, fmt.Errorf(
			"%w: reading the signature of %s: %w; download the new release instead",
			ErrPlatformUnsupported, bundlePath, err)
	}
	if err := id.trusted(); err != nil {
		return signingIdentity{}, fmt.Errorf(
			"%w: this copy of Zaparoo Core cannot update itself because %w; download the new release instead",
			ErrPlatformUnsupported, err)
	}
	return id, nil
}

// verifyStagedBundle is the gate between an extracted bundle and the swap. The
// bundle has to pass a deep, strict signature check against a Developer ID
// requirement for the running bundle's team and identifier, and then report
// that same team and identifier itself. Any doubt refuses it.
func verifyStagedBundle(
	ctx context.Context, checker bundleSignatureChecker, stagedPath string, running signingIdentity,
) error {
	if checker == nil {
		return fmt.Errorf("%w: no way to check app bundle signatures", ErrBundleSignature)
	}
	if err := running.trusted(); err != nil {
		return fmt.Errorf("%w: the running bundle cannot vouch for an update: %w", ErrBundleSignature, err)
	}
	if err := checker.verify(ctx, stagedPath, running); err != nil {
		return fmt.Errorf("%w: %w", ErrBundleSignature, err)
	}
	got, err := checker.identity(ctx, stagedPath)
	if err != nil {
		return fmt.Errorf("%w: reading the staged signature: %w", ErrBundleSignature, err)
	}
	if err := got.trusted(); err != nil {
		return fmt.Errorf("%w: the staged bundle is not trusted: %w", ErrBundleSignature, err)
	}
	if got.TeamID != running.TeamID {
		return fmt.Errorf("%w: the staged bundle is signed by team %s, the running one by %s",
			ErrBundleSignature, got.TeamID, running.TeamID)
	}
	if got.Identifier != running.Identifier {
		return fmt.Errorf("%w: the staged bundle is %s, the running one is %s",
			ErrBundleSignature, got.Identifier, running.Identifier)
	}
	return nil
}

// replaceBundleDir puts the bundle at source in target's place. A directory
// cannot be renamed over a populated one, so whatever holds target is moved to
// a superseded name first, exactly as Windows does for a running binary.
func replaceBundleDir(source, target string) error {
	return replaceRunningBinaryWith(source, target, bundleSwapOps())
}

// sweepSupersededBundles removes bundles previous swaps moved aside.
func sweepSupersededBundles(targetPath string) {
	sweepSupersededBinaryWith(targetPath, bundleSwapOps())
}

func bundleSwapOps() swapOps {
	return swapOps{
		replace:   renamePath,
		remove:    removeTree,
		exists:    fileExists,
		transient: func(error) bool { return false },
		sleep:     time.Sleep,
		vacate:    true,
	}
}

// renamePath moves a directory. replaceFile is for files: on Windows it asks
// for an overwrite, which MoveFileEx refuses for directories.
func renamePath(source, target string) error {
	if err := os.Rename(source, target); err != nil {
		return fmt.Errorf("moving %q to %q: %w", source, target, err)
	}
	return nil
}

// removeTree is os.RemoveAll with the not-exist convention os.Remove callers
// expect. RemoveAll already treats a missing path as success.
func removeTree(path string) error {
	//nolint:gosec // callers pass bundle and staging paths this package derives from the install path
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("removing %q: %w", path, err)
	}
	return nil
}
