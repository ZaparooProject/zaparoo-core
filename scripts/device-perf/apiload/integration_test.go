//go:build linux && !android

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
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/harness"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/simfixtures"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every scenario runs against a real Core with an indexed library that has
// cover art, and records its steps without a failed call.
func TestRunAllScenariosAgainstSim(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a sim Core")
	}
	in := harness.New(t, &harness.Options{
		Fixtures: &simfixtures.Options{
			Systems: []string{"snes", "nes"}, PerSystem: 40, Seed: 5,
			Realistic: true, MediaImages: true, Subfolders: true,
		},
		Index:   true,
		Readers: []string{},
	})

	// The fixture's art reaches Core through the media folder scraper.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	scrapeMediaFolders(ctx, t, in)

	out := filepath.Join(t.TempDir(), "report.json")
	o := &options{
		url:       "ws://core.invalid/api/v0.1",
		socket:    filepath.Join(in.Layout.Temp, "api.sock"),
		key:       in.API.Key,
		out:       out,
		scenarios: allScenarios + ",writes",
		stress:    "1,2",
		timeout:   20 * time.Second,
		duration:  300 * time.Millisecond,
		keyGap:    time.Millisecond,
		seed:      1,
		pickSeed:  2,
		systems:   2,
		rounds:    1,
		images:    6,
		imageSize: 128,
		details:   4,
	}
	require.NoError(t, run(ctx, o))

	data, err := os.ReadFile(out) //nolint:gosec // the test's own temp file
	require.NoError(t, err)
	var report Report
	require.NoError(t, json.Unmarshal(data, &report))
	assert.Equal(t, uint64(1), report.Seed)
	assert.Equal(t, uint64(2), report.PickSeed)

	labels := map[string]bool{}
	for _, s := range report.Results {
		labels[s.Label] = true
		assert.Zero(t, s.ErrCount, "%s %s: %v", s.Label, s.Method, s.Errors)
	}
	for _, want := range []string{
		"boot", "browse/folder-open", "browse/folder-index", "search/keystroke", "search/final",
		"images/cold-128", "images/warm-32", "details/meta", "storm", "stress-1", "stress-2",
		"writes", "writes/readers-2",
	} {
		assert.True(t, labels[want], "no %s step in the report", want)
	}
}

func scrapeMediaFolders(ctx context.Context, t *testing.T, in *harness.Instance) {
	t.Helper()
	var status struct {
		ScraperID string `json:"scraperId"`
		State     string `json:"state"`
		Scraping  bool   `json:"scraping"`
	}
	read := func() bool { return in.API.CallInto(ctx, "media.scrape.status", nil, &status) == nil }
	// Indexing may have queued scrapes of its own, and one at a time runs.
	// Between one queued job finishing and the next starting the status shows
	// no scrape while media.scrape still refuses, so a refusal is retried.
	var err error
	require.Eventually(t, func() bool {
		if !read() || status.Scraping {
			return false
		}
		_, err = in.API.Call(ctx, "media.scrape", map[string]any{"scraperId": "media-folder", "force": true})
		return err == nil || !scrapeRefusedAsBusy(err)
	}, time.Minute, 20*time.Millisecond)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return read() && !status.Scraping && status.ScraperID == "media-folder" && status.State == "completed"
	}, time.Minute, 20*time.Millisecond)
}

// scrapeRefusedAsBusy reports media.scrape refusing because earlier scrape
// work is still running or queued.
func scrapeRefusedAsBusy(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "scraping already in progress") ||
		strings.Contains(msg, "scraping jobs are pending")
}

func TestRunRejectsUnknownScenario(t *testing.T) {
	t.Parallel()
	err := runScenario(context.Background(), nil, &env{}, &options{}, "nope")
	require.Error(t, err)
	err = runScenario(context.Background(), nil, &env{}, &options{stress: "x"}, "stress")
	require.Error(t, err)
}
