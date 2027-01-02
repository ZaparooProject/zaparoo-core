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

// Apiload drives Core's WebSocket API the way the media-browser clients do
// and reports each call's round trip. It measures a build deployed on a
// device; run it from another machine so its own work does not compete
// with Core for the device's CPU.
//
//	go run ./scripts/device-perf/apiload -url ws://10.0.0.107:7497/api/v0.1 -out mister-base.json
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

const allScenarios = "boot,browse,search,images,details,storm,stress"

type options struct {
	url       string
	key       string
	socket    string
	usedFile  string
	out       string
	scenarios string
	stress    string
	delivery  string
	timeout   time.Duration
	duration  time.Duration
	keyGap    time.Duration
	seed      uint64
	pickSeed  uint64
	systems   int
	rounds    int
	images    int
	imageSize int
	details   int
}

// Report is the JSON file written by -out.
type Report struct {
	Started   time.Time `json:"started"`
	URL       string    `json:"url"`
	Scenarios string    `json:"scenarios"`
	Version   string    `json:"version"`
	Results   []Summary `json:"results"`
	Seed      uint64    `json:"seed"`
	PickSeed  uint64    `json:"pickSeed"`
	WallMs    int64     `json:"wallMs"`
}

func main() {
	log.Logger = zerolog.New(zerolog.ConsoleWriter{Out: os.Stderr}).With().Timestamp().Logger()
	var o options
	flag.StringVar(&o.url, "url", "ws://127.0.0.1:7497/api/v0.1", "Core WebSocket API URL")
	flag.StringVar(&o.key, "key", "", "API key sent as a bearer token")
	flag.StringVar(&o.usedFile, "used-covers", "",
		"file of media IDs whose covers earlier runs fetched: skipped by the cold pass and added to after it")
	flag.StringVar(&o.socket, "unix", "", "connect through Core's Unix socket instead of TCP (needs -key)")
	flag.StringVar(&o.out, "out", "", "write the JSON report here")
	flag.StringVar(&o.scenarios, "scenarios", allScenarios,
		"comma-separated scenarios; writes and filtered-browse can be added, and toggle a favourite")
	flag.StringVar(&o.stress, "stress", "1,2,4,8", "client counts for the stress ramp")
	flag.StringVar(&o.delivery, "delivery", "", "media.image delivery: empty (inline) or localPath")
	flag.DurationVar(&o.timeout, "timeout", 35*time.Second, "per-call timeout, the frontend's")
	flag.DurationVar(&o.duration, "duration", 30*time.Second, "length of each stress and writes step")
	flag.DurationVar(&o.keyGap, "key-gap", 300*time.Millisecond, "time between keystrokes in search")
	flag.Uint64Var(&o.seed, "seed", 0, "random seed for queries; 0 picks one")
	flag.Uint64Var(&o.pickSeed, "pick-seed", 0, "random seed for the covers and items fetched; 0 picks one. "+
		"A cover once fetched is no longer cold, so give each run of an A/B its own")
	flag.IntVar(&o.systems, "systems", 4, "number of largest systems to browse")
	flag.IntVar(&o.rounds, "rounds", 5, "rounds of boot and storm")
	flag.IntVar(&o.images, "images", 120, "covers per image pass")
	flag.IntVar(&o.imageSize, "image-size", 128, "grid cover size")
	flag.IntVar(&o.details, "details", 40, "items walked with the detail pane open")
	compare := flag.String("compare", "", "print two reports side by side: base.json,head.json")
	flag.Parse()

	if *compare != "" {
		if err := compareReports(os.Stdout, *compare); err != nil {
			log.Fatal().Err(err).Msg("apiload compare")
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, &o)
	stop()
	if err != nil {
		log.Fatal().Err(err).Msg("apiload")
	}
}

func run(ctx context.Context, o *options) error {
	// Seeded generators so a run can be repeated; nothing here is secret.
	if o.seed == 0 {
		o.seed = rand.Uint64() //nolint:gosec // test data, not a secret
	}
	if o.pickSeed == 0 {
		o.pickSeed = rand.Uint64() //nolint:gosec // test data, not a secret
	}
	rec := newRecorder()
	e := &env{
		rng:      rand.New(rand.NewPCG(o.seed, o.seed)),         //nolint:gosec // test data
		pickRng:  rand.New(rand.NewPCG(o.pickSeed, o.pickSeed)), //nolint:gosec // test data
		rec:      rec,
		url:      o.url,
		key:      o.key,
		socket:   o.socket,
		delivery: o.delivery,
		timeout:  o.timeout,
	}
	used, err := readUsedCovers(o.usedFile)
	if err != nil {
		return err
	}
	e.usedCovers = used
	c, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer c.close()

	var version struct {
		Version string `json:"version"`
	}
	if _, err = c.call(ctx, "discover", "version", nil, &version); err != nil {
		return fmt.Errorf("version: %w", err)
	}
	log.Info().Str("version", version.Version).Uint64("seed", o.seed).Uint64("pickSeed", o.pickSeed).Msg("connected")
	if err = discover(ctx, c, e, o.systems, o.images*2); err != nil {
		return fmt.Errorf("discover: %w", err)
	}
	log.Info().Strs("systems", e.systems).Int("folders", len(e.folders)).Int("media", len(e.media)).
		Int("covers", len(e.covers)).Strs("queries", e.queries).Msg("discovered")

	started := time.Now()
	for name := range strings.SplitSeq(o.scenarios, ",") {
		if ctx.Err() != nil {
			break
		}
		name = strings.TrimSpace(name)
		log.Info().Str("scenario", name).Msg("running")
		if err = runScenario(ctx, c, e, o, name); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}

	if usedErr := appendUsedCovers(o.usedFile, e.fetchedCovers); usedErr != nil {
		return usedErr
	}
	sums := rec.summaries()
	writeTable(os.Stdout, sums)
	if o.out == "" {
		return nil
	}
	report := Report{
		Started: started, URL: o.url, Scenarios: o.scenarios, Version: version.Version,
		Results: sums, Seed: o.seed, PickSeed: o.pickSeed, WallMs: time.Since(started).Milliseconds(),
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	if err := os.WriteFile(o.out, data, 0o600); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

func runScenario(ctx context.Context, c *client, e *env, o *options, name string) error {
	switch name {
	case "boot":
		boot(ctx, c, o.rounds)
	case "browse":
		browse(ctx, c, e)
	case "search":
		search(ctx, c, e, o.keyGap)
	case "images":
		return images(ctx, c, e, o.images, o.imageSize)
	case "details":
		details(ctx, c, e, o.details)
	case "storm":
		storm(ctx, c, e, o.rounds)
	case "stress":
		for s := range strings.SplitSeq(o.stress, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(s))
			if err != nil || n < 1 {
				return fmt.Errorf("bad stress client count %q", s)
			}
			if err := stress(ctx, e, "stress", n, o.duration); err != nil {
				return err
			}
		}
	case "filtered-browse":
		return filteredBrowse(ctx, c, e)
	case "writes":
		return writes(ctx, c, e, o.duration)
	default:
		return errors.New("unknown scenario")
	}
	return nil
}

// readUsedCovers reads the media IDs, one per line, whose covers earlier runs
// fetched. A missing file is an empty list.
func readUsedCovers(path string) (map[int64]bool, error) {
	used := make(map[int64]bool)
	if path == "" {
		return used, nil
	}
	data, err := os.ReadFile(path) //nolint:gosec // a path the user named
	if errors.Is(err, os.ErrNotExist) {
		return used, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read used covers: %w", err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		id, err := strconv.ParseInt(line, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("read used covers: bad line %q", line)
		}
		used[id] = true
	}
	return used, nil
}

// appendUsedCovers adds the covers this run fetched to the used list.
func appendUsedCovers(path string, covers []mediaRef) error {
	if path == "" || len(covers) == 0 {
		return nil
	}
	var b strings.Builder
	for _, m := range covers {
		_, _ = fmt.Fprintf(&b, "%d\n", m.id)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // a path the user named
	if err != nil {
		return fmt.Errorf("record used covers: %w", err)
	}
	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		return fmt.Errorf("record used covers: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("record used covers: %w", err)
	}
	return nil
}
