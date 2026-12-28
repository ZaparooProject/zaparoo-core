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
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// buildWorkflow is the subset of .github/workflows/build.yml needed to recover
// the release build matrix.
type buildWorkflow struct {
	Jobs buildJobs `yaml:"jobs"`
}

type buildJobs struct {
	Build buildJob `yaml:"build"`
}

type buildJob struct {
	Strategy buildStrategy `yaml:"strategy"`
}

type buildStrategy struct {
	Matrix buildMatrix `yaml:"matrix"`
}

type buildMatrix struct {
	Platform []string           `yaml:"platform"`
	Arch     []string           `yaml:"arch"`
	Include  []buildMatrixEntry `yaml:"include"`
}

type buildMatrixEntry struct {
	Platform string `yaml:"platform"`
	Arch     string `yaml:"arch"`
}

// TestExpectedTargets_MatchesBuildWorkflow keeps the checked-in target list
// honest. If a platform is added to the build matrix without being added here,
// promotion would silently accept a release missing that platform's archive.
func TestExpectedTargets_MatchesBuildWorkflow(t *testing.T) {
	t.Parallel()

	path := filepath.Join("..", "..", ".github", "workflows", "build.yml")
	data, err := os.ReadFile(path) //nolint:gosec // fixed path to a repository file
	require.NoError(t, err)

	var wf buildWorkflow
	require.NoError(t, yaml.Unmarshal(data, &wf))

	matrix := wf.Jobs.Build.Strategy.Matrix
	require.NotEmpty(t, matrix.Platform, "could not read the build matrix from build.yml")

	fromWorkflow := make(map[string]bool)
	for _, platform := range matrix.Platform {
		for _, arch := range matrix.Arch {
			fromWorkflow[platform+"_"+arch] = true
		}
	}
	for _, inc := range matrix.Include {
		fromWorkflow[inc.Platform+"_"+inc.Arch] = true
	}
	// The universal app bundle is assembled from the two mac binaries by the
	// macOS signing job, not built by the matrix.
	fromWorkflow["macapp_universal"] = true

	fromCode := make(map[string]bool)
	for _, target := range expectedTargets() {
		fromCode[target.Platform+"_"+target.Arch] = true
	}

	assert.Equal(t, keysOf(fromWorkflow), keysOf(fromCode),
		"expectedTargets() is out of step with the build matrix in build.yml")

	// The extension is half of the archive name validateAssetMatrix expects, so
	// it has to track build.yml's case statement too, not just the pair list.
	zipFromWorkflow := zipPlatformsFromWorkflow(t, string(data))
	for _, target := range expectedTargets() {
		wantExt := "tar.gz"
		if zipFromWorkflow[target.Platform] {
			wantExt = "zip"
		}
		assert.Equal(t, wantExt, target.Ext,
			"%s_%s archive extension is out of step with build.yml", target.Platform, target.Arch)
	}
}

// zipPlatformsFromWorkflow recovers the set of platforms build.yml archives as
// zip from the case statement that picks the extension. Windows and the macOS
// app bundle are packaged by separate jobs that name their own zips, so they
// are added here rather than parsed.
func zipPlatformsFromWorkflow(t *testing.T, workflow string) map[string]bool {
	t.Helper()

	match := regexp.MustCompile(`(?m)^\s+([a-z|]+)\)\s*\n\s+EXT="zip"`).FindStringSubmatch(workflow)
	require.NotNil(t, match, "could not find the zip extension case in build.yml")

	zip := map[string]bool{"windows": true, "macapp": true}
	for _, platform := range strings.Split(match[1], "|") {
		zip[platform] = true
	}
	return zip
}

func keysOf(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestArchiveName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		target target
		want   string
	}{
		{target: target{Platform: "linux", Arch: "amd64", Ext: "tar.gz"}, want: "zaparoo-linux_amd64-2.16.1.tar.gz"},
		{target: target{Platform: "mister", Arch: "arm", Ext: "zip"}, want: "zaparoo-mister_arm-2.16.1.zip"},
		{target: target{Platform: "windows", Arch: "386", Ext: "zip"}, want: "zaparoo-windows_386-2.16.1.zip"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, archiveName(tt.target, versionFromTag("v2.16.1")))
		})
	}
}

func TestVersionFromTag(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "2.16.1", versionFromTag("v2.16.1"))
	assert.Equal(t, "2.17.0-beta.1", versionFromTag("v2.17.0-beta.1"))
	assert.Equal(t, "2.16.1", versionFromTag("2.16.1"))
}

func TestValidateAssetMatrix_Complete(t *testing.T) {
	t.Parallel()

	m := newTestManifest(t, []string{"v2.16.1"}, []string{channelStable})
	require.NoError(t, validateAssetMatrix(m.Releases[0], "v2.16.1"))
}

func TestValidateAssetMatrix_MissingArchive(t *testing.T) {
	t.Parallel()

	m := newTestManifest(t, []string{"v2.16.1"}, []string{channelStable})
	rel := m.Releases[0]

	kept := make([]*asset, 0, len(rel.Assets))
	for _, a := range rel.Assets {
		if a.Name != "zaparoo-mister_arm-2.16.1.zip" {
			kept = append(kept, a)
		}
	}
	rel.Assets = kept

	err := validateAssetMatrix(rel, "v2.16.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing archives: zaparoo-mister_arm-2.16.1.zip")
}

func TestValidateAssetMatrix_UnexpectedArchive(t *testing.T) {
	t.Parallel()

	m := newTestManifest(t, []string{"v2.16.1"}, []string{channelStable})
	rel := m.Releases[0]
	rel.Assets = append(rel.Assets, &asset{Name: "zaparoo-vita_arm-2.16.1.tar.gz", SHA256: "deadbeef"})

	err := validateAssetMatrix(rel, "v2.16.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected archives: zaparoo-vita_arm-2.16.1.tar.gz")
}

// TestValidateAssetMatrix_WrongVersionInName catches an archive built from the
// wrong tag being uploaded to a release.
func TestValidateAssetMatrix_WrongVersionInName(t *testing.T) {
	t.Parallel()

	m := newTestManifest(t, []string{"v2.16.1"}, []string{channelStable})
	err := validateAssetMatrix(m.Releases[0], "v2.16.2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing archives")
	assert.Contains(t, err.Error(), "unexpected archives")
}

// withoutNewTargets drops the archives of targets added in newTargetsSince,
// as a release built before them carries.
func withoutNewTargets(t *testing.T, rel *release, version string) {
	t.Helper()
	newNames := make(map[string]bool)
	for _, target := range expectedTargets() {
		if target.Since != "" {
			newNames[archiveName(target, version)] = true
		}
	}
	require.NotEmpty(t, newNames)
	kept := make([]*asset, 0, len(rel.Assets))
	for _, a := range rel.Assets {
		if !newNames[a.Name] {
			kept = append(kept, a)
		}
	}
	require.Less(t, len(kept), len(rel.Assets))
	rel.Assets = kept
}

// TestValidateAssetMatrix_MacAppGate checks the app bundle asset is only
// required from the release that first ships it.
func TestValidateAssetMatrix_MacAppGate(t *testing.T) {
	t.Parallel()

	dropMacApp := func(rel *release, version string) {
		name := archiveName(target{Platform: "macapp", Arch: "universal", Ext: "zip"}, version)
		kept := make([]*asset, 0, len(rel.Assets))
		for _, a := range rel.Assets {
			if a.Name != name {
				kept = append(kept, a)
			}
		}
		require.Len(t, kept, len(rel.Assets)-1, "the test manifest should carry %s", name)
		rel.Assets = kept
	}

	m := newTestManifest(t, []string{"v2.24.0"}, []string{channelStable})
	rel := m.Releases[0]
	dropMacApp(rel, "2.24.0")
	require.NoError(t, validateAssetMatrix(rel, "v2.24.0"))

	m = newTestManifest(t, []string{"v2.25.0-beta.1"}, []string{channelBeta})
	rel = m.Releases[0]
	dropMacApp(rel, "2.25.0-beta.1")
	err := validateAssetMatrix(rel, "v2.25.0-beta.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "zaparoo-macapp_universal-2.25.0-beta.1.zip")
}

func TestMacAppTargetsSince(t *testing.T) {
	t.Parallel()

	gate := target{Since: macAppTargetsSince}
	for version, want := range map[string]bool{
		"2.24.0":        false,
		"2.24.9":        false,
		"2.25.0-0":      true,
		"2.25.0-beta.1": true,
		"2.25.0":        true,
	} {
		assert.Equal(t, want, gate.requiredAt(version), version)
	}
	assert.Equal(t, "zaparoo-macapp_universal-2.25.0.zip",
		archiveName(target{Platform: "macapp", Arch: "universal", Ext: "zip"}, "2.25.0"))
}

func TestTargetRequiredAt(t *testing.T) {
	t.Parallel()

	assert.True(t, target{}.requiredAt("2.0.0"), "targets without Since are always required")
	newTarget := target{Since: newTargetsSince}
	for version, want := range map[string]bool{
		"2.22.1":        false,
		"2.22.2":        false,
		"2.23.0-0":      true,
		"2.23.0-beta.1": true,
		"2.23.0":        true,
		"3.0.0":         true,
		"not-a-version": true,
	} {
		assert.Equal(t, want, newTarget.requiredAt(version), version)
	}
}

func TestValidateAssetMatrix_ReleaseBeforeNewTargets(t *testing.T) {
	t.Parallel()

	m := newTestManifest(t, []string{"v2.22.2"}, []string{channelStable})
	rel := m.Releases[0]
	withoutNewTargets(t, rel, "2.22.2")
	require.NoError(t, validateAssetMatrix(rel, "v2.22.2"))

	m = newTestManifest(t, []string{"v2.23.0"}, []string{channelStable})
	rel = m.Releases[0]
	withoutNewTargets(t, rel, "2.23.0")
	err := validateAssetMatrix(rel, "v2.23.0")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "zaparoo-lakka_arm64-2.23.0.tar.gz")
}
