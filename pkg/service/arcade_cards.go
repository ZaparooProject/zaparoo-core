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

package service

import (
	"context"
	"errors"
	"fmt"

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/notifications"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/arcadecard"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/arcadecards"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/cardmemory"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

// arcadeCardStore keeps the device copies of arcade cards in UserDB.
type arcadeCardStore struct {
	db database.UserDBI
}

func (s arcadeCardStore) GetArcadeCard(key string) (arcadecards.Record, bool, error) {
	c, ok, err := s.db.GetArcadeCard(key)
	if err != nil || !ok {
		return arcadecards.Record{}, ok, err //nolint:wrapcheck // passed through as is
	}
	return arcadecards.Record{
		UpdatedAt: c.UpdatedAt, Key: c.Key, Family: c.Family,
		Hash: c.Hash, Size: c.Size, Revision: c.Revision,
	}, true, nil
}

func (s arcadeCardStore) SetArcadeCard(rec *arcadecards.Record) error {
	//nolint:wrapcheck // passed through as is
	return s.db.SetArcadeCard(&database.ArcadeCard{
		UpdatedAt: rec.UpdatedAt, Key: rec.Key, Family: rec.Family,
		Hash: rec.Hash, Size: rec.Size, Revision: rec.Revision,
	})
}

func (s arcadeCardStore) ArcadeCardHashInUse(hash string) (bool, error) {
	return s.db.ArcadeCardHashInUse(hash) //nolint:wrapcheck // passed through as is
}

// arcadeCardFetcher fetches a device copy another device backed up.
type arcadeCardFetcher interface {
	FetchRemoteObject(ctx context.Context, hash string, size int64, destination string) error
}

// newArcadeCards returns the arcade card manager of svc. fetch is nil when
// the device has no Online backup to fetch other devices' copies from.
func newArcadeCards(
	svc *ServiceContext,
	fs afero.Fs,
	clock clockwork.Clock,
	fetch arcadeCardFetcher,
	player audio.Player,
) *arcadecards.Manager {
	d := &arcadecards.Deps{
		Fs:      fs,
		Clock:   clock,
		Store:   arcadeCardStore{db: svc.DB.UserDB},
		Config:  svc.Config,
		DataDir: helpers.DataDir(svc.Platform),
		Locate: func(cfg *config.Instance, launcher *platforms.Launcher, path string) (
			platforms.ArcadeCardTarget, bool, error,
		) {
			return platforms.LocateArcadeCard(svc.Platform, cfg, launcher, path)
		},
		Write: func(ctx context.Context, readerID, uid, text string) (string, error) {
			written, err := writeCardText(ctx, svc, readerID, uid, text)
			if errors.Is(err, cardmemory.ErrTooLarge) {
				return "", fmt.Errorf("%w: %w", arcadecards.ErrTooLarge, err)
			}
			if err != nil {
				return "", err
			}
			if written != nil && written.Text != "" {
				text = written.Text
			}
			updateHoldOwnerText(svc, readerID, uid, text)
			return text, nil
		},
		Present: func(readerID, uid string) bool {
			if uid == "" {
				return false
			}
			present := svc.State.ReaderTokens()
			for i := range present {
				if present[i].ReaderID == readerID && present[i].UID == uid {
					return true
				}
			}
			return false
		},
		Notify: func(p *models.ArcadeCardParams) {
			notifications.ArcadeCard(svc.State.Notifications, p)
		},
		Saved: func() {
			path, enabled := svc.Config.SuccessSoundPath(helpers.DataDir(svc.Platform))
			helpers.PlayConfiguredSound(player, path, enabled, assets.SuccessSound, "success")
		},
		Supersede: svc.cards.supersede,
	}
	if fetch != nil {
		d.Fetch = fetch.FetchRemoteObject
	}
	return arcadecards.New(d)
}

// prepareArcadeCard returns the launch hook that places the arcade card a
// run's card holds, or nil when it holds none.
func prepareArcadeCard(
	runCtx context.Context,
	svc *ServiceContext,
	token *tokens.Token,
	mem *cardmemory.Memory,
	locked error,
) func(launcher *platforms.Launcher, path string) (func(), error) {
	if svc.ArcadeCards == nil || mem == nil || !arcadecard.HasCards(mem.Values()) {
		return nil
	}
	return func(launcher *platforms.Launcher, path string) (func(), error) {
		text := token.Text
		if t, err := mem.Text(); err == nil {
			text = t
		}
		undo, err := svc.ArcadeCards.Prepare(runCtx, &arcadecards.Launch{
			Launcher: launcher,
			Path:     path,
			Memory:   mem.Values(),
			Writable: locked == nil,
			Owner:    arcadecards.Owner{UID: token.UID, ReaderID: token.ReaderID, Text: text},
		})
		if errors.Is(err, arcadecards.ErrUnsupported) {
			log.Debug().Err(err).Msg("launch has no arcade card support, starting without one")
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("arcade card: %w", err)
		}
		return undo, nil
	}
}

// handleArcadeCardScan writes saves waiting for a scanned card and inserts
// player cards into the running game. It reports true when the scan is done
// and must not run.
func handleArcadeCardScan(svc *ServiceContext, scan *tokens.Token, player audio.Player) bool {
	if svc.ArcadeCards == nil || scan.Source != tokens.SourceReader || scan.UID == "" {
		return false
	}
	if zapscript.ValidateScriptLength(scan.Text) != nil {
		return false
	}
	script, err := gozapscript.NewParser(scan.Text).ParseScript()
	if err != nil || !arcadecard.HasCards(script.Memory) {
		return false
	}
	if _, hasMapping := getMapping(svc.Config, svc.DB, svc.Platform, *scan); hasMapping {
		return false
	}
	writable := cardMemoryLock(svc, scan, false, false) == nil
	res, err := svc.ArcadeCards.HandleScan(svc.State.GetContext(), &arcadecards.Scan{
		Owner:       arcadecards.Owner{UID: scan.UID, ReaderID: scan.ReaderID, Text: scan.Text},
		Text:        scan.Text,
		Writable:    writable,
		MediaActive: svc.State.ActiveMedia() != nil,
	})
	if err != nil {
		log.Warn().Err(err).Msg("arcade card scan failed")
		playPendingWriteFailSound(svc, player)
		return true
	}
	if res.Text != scan.Text {
		scan.Text = res.Text
	}
	if res.Consumed {
		playPendingWriteSuccessSound(svc, player)
	}
	return res.Consumed
}

// updateHoldOwnerText keeps the hold owner the card a save was written to,
// so lifting it still stops its game. The update goes through the reader
// loop's queue without waiting, since a tap's save runs on that loop.
func updateHoldOwnerText(svc *ServiceContext, readerID, uid, text string) {
	owner := svc.State.GetSoftwareToken()
	if owner == nil || owner.UID != uid || owner.ReaderID != readerID || owner.Text == text {
		return
	}
	previous := *owner
	updated := *owner
	updated.Text = text
	ctx := svc.State.GetContext()
	go func() {
		select {
		case svc.LaunchSoftwareQueue <- softwareTokenUpdate{token: &updated, replaces: &previous}:
		case <-ctx.Done():
		}
	}()
}
