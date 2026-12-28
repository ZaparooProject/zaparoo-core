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

package harness_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/fakes/fakeset"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/fakes/online"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/harness"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These run the whole path a restore takes with Library sync on: the real
// service, a restore through the API, the restart it asks for, and the first
// sync pass after it, against the fake account. The issue they cover showed
// only across that sequence: each step on its own behaved.

// restoreSyncWait covers a pass that found the media database busy: it
// steps aside and is asked again a minute later.
const restoreSyncWait = 150 * time.Second

type restoreSync struct {
	t   *testing.T
	in  *harness.Instance
	rom string
}

func newRestoreSync(t *testing.T) *restoreSync {
	t.Helper()
	in := harness.New(t, &harness.Options{Readers: []string{}, Fakes: []string{fakeset.Online}})
	rs := &restoreSync{t: t, in: in, rom: filepath.Join(in.Layout.ROMs, "nes", "Metroid (USA).nes")}
	require.NoError(t, os.MkdirAll(filepath.Dir(rs.rom), 0o750))
	require.NoError(t, os.WriteFile(rs.rom, nil, 0o600))
	ctx := context.Background()
	_, err := in.API.Index(ctx, nil)
	require.NoError(t, err)
	// A sync pass defers while the index is still being written.
	require.NoError(t, in.API.WaitIdle(ctx))
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		t.Logf("account rows: %+v", in.Fakes.Online.StateRows())
		t.Logf("requests: %+v", in.Fakes.Online.Requests())
	})

	// Link the way a client does: start the flow, approve it on the account.
	_, err = in.API.Call(ctx, models.MethodSettingsAuthLink, map[string]any{})
	require.NoError(t, err)
	_, err = in.Fakes.Online.ApproveLink("")
	require.NoError(t, err)
	rs.eventually("the device links", func() bool {
		var status models.AuthLinkStatusResponse
		callErr := in.API.CallInto(ctx, models.MethodSettingsAuthLinkStatus, nil, &status)
		return callErr == nil && status.Status == models.AuthLinkStatusApproved
	})
	// Linking withdraws Library sync consent, so it is given afterwards.
	rs.call("settings.update", map[string]any{"librarySyncEnabled": true})
	// Turning sync on uploads the inventory, which holds the media database
	// for a few seconds. A state pass that meets it steps aside, so the test
	// waits it out rather than racing it.
	rs.eventually("the inventory is committed", func() bool {
		for _, request := range in.Fakes.Online.Requests() {
			if request.Method == http.MethodPut && strings.HasPrefix(request.Path, "/v1/device/library/inventory/") {
				return true
			}
		}
		return false
	})
	return rs
}

func (rs *restoreSync) call(method string, params any) json.RawMessage {
	rs.t.Helper()
	result, err := rs.in.API.Call(context.Background(), method, params)
	require.NoError(rs.t, err, method)
	return result
}

func (rs *restoreSync) eventually(what string, condition func() bool) {
	rs.t.Helper()
	require.Eventually(rs.t, condition, restoreSyncWait, 50*time.Millisecond, what)
}

func (rs *restoreSync) tag(add, remove []string) {
	rs.t.Helper()
	params := map[string]any{"system": "NES", "path": rs.rom}
	if len(add) > 0 {
		params["add"] = add
	}
	if len(remove) > 0 {
		params["remove"] = remove
	}
	rs.call(models.MethodMediaTagsUpdate, params)
}

// accountRow is the account's row for the one game, or nil.
func (rs *restoreSync) accountRow() *online.StateRow {
	rows := rs.in.Fakes.Online.StateRows()
	for i := range rows {
		if rows[i].CoreSlug == "metroid" {
			return &rows[i]
		}
	}
	return nil
}

func (rs *restoreSync) waitAccount(what string, match func(*online.StateRow) bool) {
	rs.t.Helper()
	rs.eventually(what, func() bool {
		row := rs.accountRow()
		return row != nil && match(row)
	})
}

// localTags returns the user tags the device holds for the game.
func (rs *restoreSync) localTags() map[string]bool {
	rs.t.Helper()
	type tag struct {
		Tag  string `json:"tag"`
		Type string `json:"type"`
	}
	type result struct {
		Tags []tag `json:"tags"`
	}
	var resp struct {
		Results []result `json:"results"`
	}
	err := rs.in.API.CallInto(context.Background(), models.MethodMediaSearch,
		map[string]any{"query": "Metroid", "systems": []string{"NES"}}, &resp)
	require.NoError(rs.t, err)
	out := make(map[string]bool)
	for _, result := range resp.Results {
		for _, tag := range result.Tags {
			if tag.Type == "user" {
				out[tag.Tag] = true
			}
		}
	}
	return out
}

func (rs *restoreSync) waitLocal(what string, match func(tags map[string]bool) bool) {
	rs.t.Helper()
	rs.eventually(what, func() bool { return match(rs.localTags()) })
}

// stateAThenB leaves the account at favorite+play-later with a backup that
// holds favorite+liked, and returns the backup's name.
func (rs *restoreSync) stateAThenB() string {
	rs.t.Helper()
	rs.tag([]string{"user:favorite", "user:liked"}, nil)
	rs.waitAccount("state A reaches the account", func(row *online.StateRow) bool {
		return row.Favorite && row.Reaction == "liked"
	})
	var backup struct {
		Name string `json:"name"`
	}
	require.NoError(rs.t, json.Unmarshal(rs.call(models.MethodSettingsBackup, nil), &backup))
	rs.tag([]string{"user:playlater"}, []string{"user:liked"})
	rs.waitAccount("state B reaches the account", func(row *online.StateRow) bool {
		return row.Intent == "play_later" && row.Reaction == "none"
	})
	return backup.Name
}

// restore restores a backup and brings the service back up as a platform's
// launcher does once Core asks to be restarted.
func (rs *restoreSync) restore(name, librarySync string) {
	rs.t.Helper()
	params := map[string]any{"name": name}
	if librarySync != "" {
		params["librarySync"] = librarySync
	}
	var result struct {
		LibrarySync string `json:"librarySync"`
	}
	require.NoError(rs.t, json.Unmarshal(rs.call(models.MethodSettingsBackupRestore, params), &result))
	want := librarySync
	if want == "" {
		want = "account"
	}
	assert.Equal(rs.t, want, result.LibrarySync)

	ctx, cancel := context.WithTimeout(context.Background(), restoreSyncWait)
	defer cancel()
	asked, err := rs.in.WaitRestartRequested(ctx)
	require.NoError(rs.t, err)
	require.True(rs.t, asked, "a restore ends by asking for a restart")
	require.NoError(rs.t, rs.in.Restart(ctx))
}

func TestRestoreWithLibrarySync_AccountKeepsItsCopy(t *testing.T) {
	rs := newRestoreSync(t)
	backup := rs.stateAThenB()

	rs.restore(backup, "")

	assert.True(t, rs.in.Config.LibrarySyncEnabled(), "the restore keeps this device's Library sync setting")
	rs.waitLocal("the account's copy replaces the restored one", func(tags map[string]bool) bool {
		return tags["favorite"] && tags["playlater"] && !tags["liked"]
	})
	row := rs.accountRow()
	require.NotNil(t, row)
	assert.Equal(t, "play_later", row.Intent, "the account is untouched")
	assert.Equal(t, "none", row.Reaction)
}

func TestRestoreWithLibrarySync_BackupReplacesTheAccount(t *testing.T) {
	rs := newRestoreSync(t)
	backup := rs.stateAThenB()

	rs.restore(backup, "backup")

	rs.waitAccount("the backup's copy reaches the account", func(row *online.StateRow) bool {
		return row.Favorite && row.Reaction == "liked" && row.Intent == "none"
	})
	// The index's copy of the flags is rebuilt from the restored user data
	// in the background after the restart.
	rs.waitLocal("the device keeps what the backup held", func(tags map[string]bool) bool {
		return tags["favorite"] && tags["liked"] && !tags["playlater"]
	})
}

func TestRestart_KeepsTheRootAndServesTheAPIAgain(t *testing.T) {
	in := harness.New(t, &harness.Options{Readers: []string{}, Fakes: []string{fakeset.Online}})
	ctx := context.Background()
	_, err := in.API.Call(ctx, "settings.update", map[string]any{"readersScanMode": "hold"})
	require.NoError(t, err)
	before := in.Events

	require.NoError(t, in.Restart(ctx))

	var settings struct {
		ReadersScanMode string `json:"readersScanMode"`
	}
	require.NoError(t, in.API.CallInto(ctx, "settings", nil, &settings))
	assert.Equal(t, "hold", settings.ReadersScanMode, "a restart reads config.toml as it was left")
	assert.Equal(t, in.Fakes.URLs[fakeset.Online], in.Config.OnlineBaseURL(), "and still points at the fakes")
	assert.NotSame(t, before, in.Events)
}
