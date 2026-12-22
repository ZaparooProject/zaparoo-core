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

package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/fakes/online"
	"github.com/rogpeppe/go-internal/testscript"
)

// SyncWaitTimeout bounds a wait for Library sync to carry something between
// the device and the fake account. A pass that finds the media database busy
// steps aside and is asked again a minute later, so this is longer than that.
var SyncWaitTimeout = 150 * time.Second

func onlineFake(ts *testscript.TestScript, st *scriptState) *online.Server {
	if st.in.Fakes == nil || st.in.Fakes.Online == nil {
		ts.Fatalf("online: start the instance with sim-start -fakes online")
	}
	return st.in.Fakes.Online
}

// cmdSimRestart starts the service again on the same root, readers and
// fakes. With -wait it first waits for the service to stop on its own asking
// for a restart, as it does once a restore has been applied.
func cmdSimRestart(ts *testscript.TestScript, neg bool, args []string) {
	noNeg(ts, neg, "sim-restart")
	st := running(ts)
	fs := scriptFlags(ts, "sim-restart")
	wait := fs.Bool("wait", false, "wait for the service to ask for the restart first")
	parse(ts, fs, args)
	ctx, cancel := ctxFor(StartTimeout)
	defer cancel()
	if *wait {
		asked, err := st.in.WaitRestartRequested(ctx)
		ts.Check(err)
		if !asked {
			ts.Fatalf("sim-restart -wait: the service stopped without asking for a restart")
		}
	}
	ts.Check(st.in.Restart(ctx))
	st.closeWSClients()
	st.notifications = 0
	st.journal = 0
}

// cmdOnline drives the fake account from a script.
func cmdOnline(ts *testscript.TestScript, neg bool, args []string) {
	noNeg(ts, neg, "online")
	st := running(ts)
	fake := onlineFake(ts, st)
	if len(args) == 0 {
		ts.Fatalf("usage: online link | state | state-put JSON | decks | deck-put JSON | " +
			"wait-state [-timeout D] SLUG KEY=VALUE... | wait-deck [-timeout D] ID KEY=VALUE...")
	}
	rest := args[1:]
	switch args[0] {
	case "link":
		onlineLink(ts, st, fake)
	case "state":
		printJSON(ts, fake.StateRows())
	case "state-put":
		var row online.StateRow
		ts.Check(json.Unmarshal([]byte(strings.Join(rest, " ")), &row))
		printJSON(ts, fake.PutStateRow(&row))
	case "decks":
		printJSON(ts, fake.Decks())
	case "deck-put":
		var deck online.Deck
		ts.Check(json.Unmarshal([]byte(strings.Join(rest, " ")), &deck))
		printJSON(ts, fake.PutDeck(&deck))
	case "wait-state":
		onlineWait(ts, "wait-state", rest, func(slug string) any {
			rows := fake.StateRows()
			for i := range rows {
				if rows[i].CoreSlug == slug {
					return rows[i]
				}
			}
			return nil
		})
	case "wait-deck":
		onlineWait(ts, "wait-deck", rest, func(deckID string) any {
			decks := fake.Decks()
			for i := range decks {
				if strings.EqualFold(decks[i].DeckID, deckID) {
					return decks[i]
				}
			}
			return nil
		})
	default:
		ts.Fatalf("online: unknown command %q", args[0])
	}
}

func printJSON(ts *testscript.TestScript, value any) {
	data, err := json.MarshalIndent(value, "", "  ")
	ts.Check(err)
	_, _ = fmt.Fprintf(ts.Stdout(), "%s\n", data)
}

// onlineLink links the device to the fake account the way a client does, then
// leaves Library sync as the link flow leaves it: off, until a script turns
// it on.
func onlineLink(ts *testscript.TestScript, st *scriptState, fake *online.Server) {
	ctx, cancel := ctxFor(ScriptWaitTimeout)
	defer cancel()
	if _, err := st.in.API.Call(ctx, models.MethodSettingsAuthLink, map[string]any{}); err != nil {
		ts.Fatalf("online link: %v", err)
	}
	if _, err := fake.ApproveLink(""); err != nil {
		ts.Fatalf("online link: approve: %v", err)
	}
	for {
		var status models.AuthLinkStatusResponse
		err := st.in.API.CallInto(ctx, models.MethodSettingsAuthLinkStatus, nil, &status)
		if err == nil && status.Status == models.AuthLinkStatusApproved {
			return
		}
		select {
		case <-ctx.Done():
			ts.Fatalf("online link: not linked: status %q, %v", status.Status, err)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// onlineWait waits until the account holds something under a name whose
// top-level JSON fields match every KEY=VALUE.
func onlineWait(ts *testscript.TestScript, name string, args []string, find func(string) any) {
	fs := scriptFlags(ts, "online "+name)
	timeout := fs.Duration("timeout", SyncWaitTimeout, "how long to wait")
	parse(ts, fs, args)
	if fs.NArg() < 2 {
		ts.Fatalf("usage: online %s [-timeout D] NAME KEY=VALUE...", name)
	}
	ctx, cancel := ctxFor(*timeout)
	defer cancel()
	var last any
	for {
		last = find(fs.Arg(0))
		if last != nil && fieldsMatch(last, fs.Args()[1:]) {
			return
		}
		select {
		case <-ctx.Done():
			data, _ := json.Marshal(last)
			ts.Fatalf("online %s %s: no match for %v; the account holds %s",
				name, fs.Arg(0), fs.Args()[1:], data)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// fieldsMatch reports whether value's top-level JSON fields equal every
// KEY=VALUE, comparing each field as it prints.
func fieldsMatch(value any, matches []string) bool {
	data, err := json.Marshal(value)
	if err != nil {
		return false
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		return false
	}
	for _, match := range matches {
		key, want, ok := strings.Cut(match, "=")
		if !ok {
			return false
		}
		got, present := fields[key]
		if !present {
			got = ""
		}
		if fmt.Sprint(got) != want {
			return false
		}
	}
	return true
}

// cmdAPIUntil repeats an API call until its result matches a pattern, for
// state that settles after a background pass rather than with the request.
func cmdAPIUntil(ts *testscript.TestScript, neg bool, args []string) {
	noNeg(ts, neg, "api-until")
	st := running(ts)
	fs := scriptFlags(ts, "api-until")
	timeout := fs.Duration("timeout", SyncWaitTimeout, "how long to wait")
	parse(ts, fs, args)
	if fs.NArg() < 2 {
		ts.Fatalf("usage: api-until [-timeout D] PATTERN METHOD [JSON...]")
	}
	pattern, err := regexp.Compile(fs.Arg(0))
	ts.Check(err)
	var params any
	if fs.NArg() > 2 {
		params = json.RawMessage(strings.Join(fs.Args()[2:], " "))
	}
	ctx, cancel := ctxFor(*timeout)
	defer cancel()
	var result json.RawMessage
	var callErr error
	for {
		// The API client is replaced by a restart, so it is read each time.
		result, callErr = st.in.API.Call(ctx, fs.Arg(1), params)
		// Matched as api prints it, so one pattern serves both commands.
		var shown bytes.Buffer
		if callErr == nil && json.Indent(&shown, result, "", "  ") != nil {
			shown.Reset()
			shown.Write(result)
		}
		if callErr == nil && pattern.Match(shown.Bytes()) {
			reportAPI(ts, false, apiResult{method: fs.Arg(1), result: result})
			return
		}
		select {
		case <-ctx.Done():
			ts.Fatalf("api-until %s: no match for %s; last result %s, error %v",
				fs.Arg(1), fs.Arg(0), result, callErr)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// cmdBackup creates a local backup and sets $BACKUP to its name, so a later
// settings.backup.restore can name it.
func cmdBackup(ts *testscript.TestScript, neg bool, _ []string) {
	noNeg(ts, neg, "backup")
	st := running(ts)
	ctx, cancel := ctxFor(ScriptWaitTimeout)
	defer cancel()
	var info struct {
		Name string `json:"name"`
	}
	ts.Check(st.in.API.CallInto(ctx, models.MethodSettingsBackup, nil, &info))
	if info.Name == "" {
		ts.Fatalf("backup: the backup has no name")
	}
	ts.Setenv("BACKUP", info.Name)
	_, _ = fmt.Fprintf(ts.Stdout(), "%s\n", info.Name)
}
