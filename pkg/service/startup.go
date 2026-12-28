/*
Zaparoo Core
Copyright (c) 2026 The Zaparoo Project Contributors.
SPDX-License-Identifier: GPL-3.0-or-later

This file is part of Zaparoo Core.

Zaparoo Core is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

Zaparoo Core is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.
*/

package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/mediadb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/userdb"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/userdb/boltmigration"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/memrelease"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/inbox"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playheartbeat"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

const zapLinkHostExpiration = 30 * 24 * time.Hour

// inboxMessageMaxAge is how long an inbox message is kept. Categorized
// messages refresh their creation time whenever they are raised again, so an
// ongoing condition outlives this.
const inboxMessageMaxAge = 90 * 24 * time.Hour

const userDBBackupMaxAge = 24 * time.Hour

// mediaDBSchemaReset reports that the media database was discarded, either
// because its schema was newer than this build supports or because the file was
// corrupt.
type mediaDBSchemaReset struct {
	// userDataLost is set when favorites or launcher overrides that existed only in
	// the discarded database could not be read out of it, or could not all be written
	// to the user database. No reindex can rebuild them and nothing else holds a copy,
	// so the user is told rather than left to notice on their own.
	userDataLost bool
	// corrupt distinguishes a malformed file from a downgrade. The rebuild is the
	// same; what the user is told is not, and "you went back a version" is actively
	// misleading when nobody changed versions.
	corrupt bool
}

func setupEnvironment(pl platforms.Platform) error {
	return setupEnvironmentFS(afero.NewOsFs(), pl)
}

func setupEnvironmentFS(fs afero.Fs, pl platforms.Platform) error {
	if !pl.Settings().HostManagedPaths {
		if _, ok := helpers.HasUserDir(); ok {
			log.Info().Msg("using 'user' directory for storage")
		}
	}

	log.Info().Msg("creating platform directories")
	dirs := []string{
		helpers.ConfigDir(pl),
		pl.Settings().TempDir,
		helpers.DataDir(pl),
		filepath.Join(helpers.DataDir(pl), config.MappingsDir),
		filepath.Join(helpers.DataDir(pl), config.AssetsDir),
		filepath.Join(helpers.DataDir(pl), config.LaunchersDir),
		filepath.Join(helpers.DataDir(pl), config.MediaDir),
		filepath.Join(helpers.DataDir(pl), config.ScriptsDir),
	}
	for _, dir := range dirs {
		err := fs.MkdirAll(dir, 0o750)
		if err != nil {
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
	}

	return nil
}

// makeDatabase opens both databases. A non-nil reset reports that the media database
// was discarded because its schema was newer than this build supports, so the caller
// can tell the user why a full reindex is starting.
func makeDatabase(
	ctx context.Context, pl platforms.Platform,
) (*database.Database, *mediaDBSchemaReset, error) {
	db := &database.Database{
		MediaDB: nil,
		UserDB:  nil,
	}
	success := false
	defer func() {
		if !success {
			closeDatabase(db)
		}
	}()

	// The user database goes first because it is the one that can end startup: if
	// its schema is newer than this build understands there is nothing to be done
	// about it, and the media database must not have been thrown away by then.
	log.Debug().Msg("opening user database")
	userDB, userRecovery, err := openAndRecoverUserDB(ctx, pl)
	// Assign before the error check: openAndRecoverUserDB can return a non-nil
	// handle alongside an error, and the deferred closeDatabase only closes what
	// is stored on db. Assigning here ensures that handle is not leaked.
	db.UserDB = userDB
	db.UserDBRecovery = userRecovery
	if err != nil {
		return db, nil, err
	}

	log.Debug().Msg("opening media database")
	mediaDB, err := mediadb.OpenMediaDB(ctx, pl)
	if err != nil {
		return db, nil, fmt.Errorf("failed to open media database: %w", err)
	}
	db.MediaDB = mediaDB

	log.Debug().Msg("running media database migrations")
	var reset *mediaDBSchemaReset
	err = mediaDB.MigrateUp()
	// Asked once, before the switch: NoteCorruption writes the marker as a side
	// effect, so it must not be re-evaluated per branch.
	mediaCorrupt := err != nil && (mediaDB.NoteCorruption(err) || mediaDB.IsMarkedCorrupt())
	switch {
	case errors.Is(err, database.ErrSchemaAhead):
		// A newer build migrated this file and the device has since gone back to
		// an older one. Everything in the media database can be rebuilt by a
		// reindex, so discarding it is better than refusing to start: a device
		// that will not boot is a far worse outcome than a rebuild. The user
		// database holds data nothing can reconstruct, so it stays fatal.
		//
		// No recovery gate is taken around the rebuild: nothing else has a handle
		// on this database yet, so there is no background work to lock out.
		log.Warn().Err(err).Msg("media database schema is newer than this build supports, rebuilding it")
		reset = &mediaDBSchemaReset{userDataLost: false}
		// Favorites and launcher overrides written before UserDB became their
		// home exist only in this file. Import them now rather than carrying them
		// to the backfill below: once the file is gone the rescue is the only copy
		// there is, and anything that ends startup in between would take it.
		rescued, rescueErr := rescueMediaUserData(ctx, mediaDB)
		switch {
		case rescueErr != nil:
			// Nothing later can say what was in there, so assume the worst.
			log.Error().Err(rescueErr).
				Msg("could not read media user data out of the newer media database")
			reset.userDataLost = true
		case len(rescued) > 0:
			if importErr := backfillMediaUserData(ctx, db, rescued); importErr != nil {
				log.Error().Err(importErr).
					Msg("could not import media user data rescued from the newer media database")
				reset.userDataLost = true
			}
		}
		if resetErr := resetMediaDBForNewerSchema(mediaDB); resetErr != nil {
			return db, nil, fmt.Errorf("rebuilding media database with a newer schema: %w", resetErr)
		}
	case mediaCorrupt:
		// The file is malformed. There is a recovery path for corruption found
		// once the database is open (index_resume.go), but corruption bad enough
		// to fail the migration check never reaches it: startup returns here, and
		// the next boot fails in exactly the same place. That leaves a device that
		// cannot start Core at all over a file a reindex reproduces from the
		// filesystem, which is the outcome the schema-ahead branch above exists to
		// avoid. Rebuild for the same reason.
		//
		// Only genuine SQLite corruption takes this branch. NoteCorruption is what
		// decides that, so a transient open failure still ends startup rather than
		// discarding a database that was fine.
		log.Warn().Err(err).Msg("media database is corrupt, rebuilding it")
		reset = &mediaDBSchemaReset{corrupt: true}
		// Best-effort: the rescue reads from the corrupt file, so it may well fail.
		// A partial read is still worth having, and failure is reported rather than
		// assumed harmless.
		rescued, rescueErr := rescueMediaUserData(ctx, mediaDB)
		switch {
		case rescueErr != nil:
			log.WithLevel(database.StorageFailureLevel(rescueErr)).Err(rescueErr).
				Msg("could not read media user data out of the corrupt media database")
			reset.userDataLost = true
		case len(rescued) > 0:
			if importErr := backfillMediaUserData(ctx, db, rescued); importErr != nil {
				log.Error().Err(importErr).
					Msg("could not import media user data rescued from the corrupt media database")
				reset.userDataLost = true
			}
		}
		if resetErr := resetMediaDBForCorruption(mediaDB); resetErr != nil {
			return db, nil, fmt.Errorf("rebuilding corrupt media database: %w", resetErr)
		}
	case err != nil:
		return db, nil, fmt.Errorf("error migrating mediadb: %w", err)
	}

	// migrate old boltdb mappings if required
	log.Debug().Msg("checking for boltdb migration")
	stepStarted := time.Now()
	err = boltmigration.MaybeMigrate(pl, userDB)
	if err != nil {
		log.Error().Err(err).Msg("error migrating old boltdb mappings")
	}
	log.Debug().Dur("duration", time.Since(stepStarted)).Msg("boltdb migration checked")

	// One-time import of favorites/launcher overrides that older versions wrote
	// only to media.db, so they live in UserDB (the source of truth) and survive a
	// future media.db rebuild. media.db is still there to retry from next boot, so a
	// failure here is only logged.
	stepStarted = time.Now()
	if err := backfillMediaUserData(ctx, db, nil); err != nil {
		log.Warn().Err(err).Msg("failed to backfill media user data into the user database")
	}
	log.Debug().Dur("duration", time.Since(stepStarted)).Msg("media user data backfill checked")
	// Either database may have been replaced since they last agreed on which
	// folders are hidden. UserDB holds the truth, so a failure only leaves the
	// projection stale until the next sync.
	stepStarted = time.Now()
	if err := database.SyncHiddenDirectories(ctx, db.UserDB, db.MediaDB); err != nil {
		log.Warn().Err(err).Msg("failed to project hidden directories into the media database")
	}
	log.Debug().Dur("duration", time.Since(stepStarted)).Msg("hidden directories synced")

	repairBrowseSortIndex(mediaDB)

	success = true
	return db, reset, nil
}

// repairBrowseSortIndex rebuilds the browse sort index off the startup path if
// it predates the title collation.
//
// It is a database this build can read and query correctly, so there is nothing
// to keep the user waiting for; what it cannot do is serve a browse ORDER BY
// from that index, which makes every page of a large folder read and sort the
// whole folder. Rebuilding takes minutes on a large library on SD, so it runs in
// the background and reports itself in the log rather than delaying startup.
//
// An interrupted index is left alone. It resumes shortly after this point, and a
// full run drops the secondary indexes to keep bulk inserts fast and recreates
// them at the end — including this one, correctly. Rebuilding here would race
// that drop and slow the run down for no gain.
func repairBrowseSortIndex(mediaDB *mediadb.MediaDB) {
	if activeMediaWriteOperation(mediaDB) != database.MediaWriteOperationNone {
		return
	}
	status, err := mediaDB.GetIndexingStatus()
	if err != nil {
		// The persisted status is the only thing that knows about an index
		// interrupted in a previous run; HasBackgroundOperations does not see
		// it until GenerateMediaDB registers its goroutine. Not knowing means
		// not rebuilding, or this races the secondary-index drop of a resuming
		// full run.
		log.Warn().Err(err).Msg("skipping browse sort index check: indexing status unavailable")
		return
	}
	if status == mediadb.IndexingStatusRunning || status == mediadb.IndexingStatusPending {
		return
	}
	// Register before dispatch so shutdown also waits for a worker that has not
	// started inspecting the indexes yet.
	mediaDB.TrackBackgroundOperation()
	go func() {
		defer mediaDB.BackgroundOperationDone()
		if err := mediaDB.EnsureBrowseSortIndex(); err != nil {
			log.Warn().Err(err).Msg("failed to rebuild the browse sort index; browsing large folders stays slow")
		}
	}()
}

// rescueMediaUserData reads the favorites and launcher overrides out of a media
// database that is about to be discarded, for the caller to hand straight to the
// backfill. The file was written by a newer build, so these queries may not fit its
// schema at all; an error means the caller is about to delete rows it could not read
// and cannot say what they were, which is worth telling the user about.
func rescueMediaUserData(ctx context.Context, mediaDB *mediadb.MediaDB) ([]database.MediaUserData, error) {
	rows, err := mediaDB.GetExistingMediaUserData(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading media user data from the newer media database: %w", err)
	}
	if len(rows) > 0 {
		log.Info().Int("found", len(rows)).
			Msg("preserving media user data from the discarded media database")
	}
	return rows, nil
}

// resetMediaDBForNewerSchema replaces a media database this build cannot read
// with an empty one at this build's schema, left marked pending so the startup
// resume check reindexes it. No forensic copy is kept: the cause is known, the
// contents are reproducible, and the platforms most likely to hit this are the
// ones with the least free space.
func resetMediaDBForNewerSchema(mediaDB *mediadb.MediaDB) error {
	if err := mediaDB.Recreate(false); err != nil {
		return fmt.Errorf("recreating media database: %w", err)
	}
	// Recreate's reopen allocates the schema, but the extra work MigrateUp does
	// on top of that — seeding planner statistics so the reindex about to start
	// has sane query plans — only happens on this path.
	if err := mediaDB.MigrateUp(); err != nil {
		return fmt.Errorf("migrating recreated media database: %w", err)
	}
	return nil
}

// resetMediaDBForCorruption replaces a malformed media database with an empty
// one at this build's schema, left marked pending so the startup resume check
// reindexes it. Recreate clears the corrupt marker as part of the handoff, so
// the next boot does not treat the fresh file as the corrupt one.
//
// A forensic copy is kept where the build allows it: unlike a downgrade, the
// cause here is not known, and the file is the only evidence of what went wrong.
func resetMediaDBForCorruption(mediaDB *mediadb.MediaDB) error {
	log.Warn().Strs("integrity", mediaDB.IntegrityReport()).
		Msg("media database integrity report before rebuild")
	if err := mediaDB.Recreate(config.IsDevelopmentVersion()); err != nil {
		return fmt.Errorf("recreating corrupt media database: %w", err)
	}
	// As in resetMediaDBForNewerSchema: Recreate's reopen allocates the schema,
	// but seeding planner statistics for the reindex about to start only happens
	// through MigrateUp.
	if err := mediaDB.MigrateUp(); err != nil {
		return fmt.Errorf("migrating rebuilt media database: %w", err)
	}
	return nil
}

// notifyMediaDBSchemaReset tells the user why their media is being indexed
// again. makeDatabase discards the database before the inbox service exists, so
// the message is posted from Start once it does.
func notifyMediaDBSchemaReset(st *state.State, userDataLost, corrupt bool) {
	if st == nil {
		return
	}
	inboxSvc := st.Inbox()
	if inboxSvc == nil {
		log.Warn().Msg("inbox unavailable, cannot report media database rebuild")
		return
	}
	title := "Media database was rebuilt after a version change"
	body := "This version of Zaparoo is older than the one that last ran and could not read " +
		"the media database it left behind. The database has been rebuilt and your media is being " +
		"indexed again. Re-scrape your library to restore box art and metadata."
	if corrupt {
		// Nobody changed versions here, so the downgrade wording would send the
		// user looking for a cause that does not exist. Corruption is a storage
		// fault, and the SD card is the thing worth their attention.
		title = "Media database was rebuilt after damage was found"
		body = "Zaparoo found damage in its media database and could not read it. The database " +
			"has been rebuilt and your media is being indexed again. Re-scrape your library to " +
			"restore box art and metadata. If this keeps happening, check the device's storage."
	}
	if userDataLost {
		// The rescue is the only thing that could have saved these, and it did not.
		// A reindex will not bring them back, so say so plainly.
		// A failed read cannot tell an empty database from one full of favorites, so
		// this hedges rather than telling someone who had none that they lost some.
		// "before this device last updated" is only true of a downgrade; on the
		// corruption path nothing updated, so say when they were set instead.
		when := "before this device last updated"
		if corrupt {
			when = "before the database was rebuilt"
		}
		body += " Favorites and launcher overrides set " + when + " may " +
			"not have been carried across, and may need to be set again."
	}
	if err := inboxSvc.Add(title,
		inbox.WithBody(body),
		inbox.WithSeverity(inbox.SeverityWarning),
		inbox.WithCategory(inbox.CategoryMediaDBSchemaReset),
	); err != nil {
		log.Warn().Err(err).Msg("failed to add inbox message about media database rebuild")
	}
}

// backfillMediaHistoryUUIDs assigns stable IDs to history written by older
// versions. Idempotent; the caller retries on error (the backfill watcher
// re-attempts on every sweep trigger until one clean success).
func backfillMediaHistoryUUIDs(userDB database.UserDBI) (int64, error) {
	if userDB == nil {
		return 0, nil
	}

	startedAt := time.Now()
	backfilled, err := userDB.BackfillMediaHistoryUUIDs()
	duration := time.Since(startedAt)
	if err != nil {
		// Warn, not Error: the backfill watcher retries until a clean pass.
		log.Warn().Err(err).Dur("duration", duration).Msg("failed to backfill media history UUIDs")
		return 0, fmt.Errorf("backfill media history UUIDs: %w", err)
	}
	if backfilled > 0 {
		log.Info().Int64("backfilled", backfilled).Dur("duration", duration).
			Msg("backfilled media history UUIDs")
		return backfilled, nil
	}
	log.Debug().Dur("duration", duration).Msg("media history UUID backfill completed")
	return 0, nil
}

// backfillMediaUserData seeds UserDB from favorites/launcher overrides that older
// versions stored only in media.db. It runs only while UserDB has no media user
// data yet: once any row exists, UserDB is authoritative and media.db's copy is
// never re-read (re-reading could resurrect a favorite the user removed if a prior
// projection write had failed). It also stands down while a restore's reconcile
// is pending.
//
// rescued carries rows read out of a media database that has since been discarded
// for having a newer schema; when it is set, it stands in for the read that can no
// longer happen. The same UserDB-is-authoritative guard applies to it.
//
// Never fatal — startup carries on either way. An error means at least one row did
// not make it, which matters for rescued rows because nothing else holds them.
// Having nothing to do is not an error.
func backfillMediaUserData(ctx context.Context, db *database.Database, rescued []database.MediaUserData) error {
	if db == nil || db.UserDB == nil {
		if len(rescued) > 0 {
			return errors.New("no user database to import media user data into")
		}
		return nil
	}

	// Only whether a row exists matters here, and reading them all took about
	// 0.6 s at startup on a MiSTer with 2,000 of them.
	existing, err := db.UserDB.HasMediaUserData()
	if err != nil {
		return fmt.Errorf("reading media user data from user database: %w", err)
	}
	if existing {
		return nil
	}
	// A restored user database with no media user data is the user's data, not
	// an old version's gap. Until the reconcile it queued has run, media.db
	// still holds the replaced database's favorites and overrides, and
	// importing them would undo the restore.
	_, reconcilePending, err := db.UserDB.GetDeviceState(database.DeviceStateKeyMediaUserDataReconcile)
	if err != nil {
		return fmt.Errorf("reading media user data reconcile marker: %w", err)
	}
	if reconcilePending {
		return nil
	}

	rows := rescued
	if len(rows) == 0 {
		if db.MediaDB == nil {
			return nil
		}
		rows, err = db.MediaDB.GetExistingMediaUserData(ctx)
		if err != nil {
			return fmt.Errorf("reading media user data from media database: %w", err)
		}
	}
	if len(rows) == 0 {
		return nil
	}

	migrated := 0
	var firstErr error
	for i := range rows {
		row := rows[i]
		if upErr := db.UserDB.UpsertMediaUserData(&row); upErr != nil {
			log.Warn().Err(upErr).
				Str("system", row.SystemID).Str("path", row.Path).
				Msg("failed to backfill media user data row")
			if firstErr == nil {
				firstErr = upErr
			}
			continue
		}
		migrated++
	}
	log.Info().Int("migrated", migrated).Int("found", len(rows)).
		Msg("backfilled media user data into user database")
	if firstErr != nil {
		return fmt.Errorf("imported %d of %d media user data rows: %w", migrated, len(rows), firstErr)
	}
	return nil
}

func openAndRecoverUserDB(
	ctx context.Context, pl platforms.Platform,
) (*userdb.UserDB, *database.UserDBRecovery, error) {
	userDB, err := userdb.OpenUserDB(ctx, pl)
	if err != nil {
		if userDB != nil && userDB.NoteCorruption(err) {
			recovery, recoverErr := recoverUserDB(userDB, "after open error")
			return userDB, recovery, recoverErr
		}
		return userDB, nil, fmt.Errorf("failed to open user database: %w", err)
	}
	if userDB.IsMarkedCorrupt() {
		recovery, recoverErr := recoverUserDB(userDB, "marked corrupt")
		return userDB, recovery, recoverErr
	}

	log.Debug().Msg("running user database migrations")
	if err = userDB.MigrateUp(); err != nil {
		if userDB.NoteCorruption(err) {
			recovery, recoverErr := recoverUserDB(userDB, "after migration error")
			return userDB, recovery, recoverErr
		}
		return userDB, nil, fmt.Errorf("error migrating userdb: %w", err)
	}
	return userDB, nil, nil
}

// ensureUserDBBackup keeps a user database backup no older than
// userDBBackupMaxAge. It runs in the first idle window rather than while the
// databases are opened: checking the newest backup, or writing a new one, took
// about 6 s of MiSTer startup on its SD card. A database that was just
// recovered is not backed up, as before.
func ensureUserDBBackup(db *database.Database) {
	if db == nil || db.UserDB == nil || db.UserDBRecovery != nil {
		return
	}
	start := time.Now()
	backup, created, err := db.UserDB.EnsureRecentBackup(userDBBackupMaxAge)
	if err != nil {
		log.Warn().Err(err).Msg("failed to ensure recent user database backup")
		return
	}
	if created {
		log.Info().Str("path", backup.Path).Msg("created scheduled user database backup")
	}
	log.Debug().Bool("created", created).Dur("duration", time.Since(start)).
		Msg("checked user database backup")
}

// userDBRecoverer is the part of the user database that replaces a damaged one.
type userDBRecoverer interface {
	IntegrityReport() []string
	RecoverFromCorruption() (database.RestoreInfo, error)
}

// recoverUserDB replaces a damaged user database from its newest valid backup,
// or with an empty one, and describes what was done. found says how the damage
// came to light, for the error when recovery itself fails.
func recoverUserDB(userDB userDBRecoverer, found string) (*database.UserDBRecovery, error) {
	for _, line := range userDB.IntegrityReport() {
		log.Warn().Str("report", line).Msg("user database integrity report")
	}
	info, err := userDB.RecoverFromCorruption()
	if err != nil {
		return nil, fmt.Errorf("failed to recover corrupt user database (%s): %w", found, err)
	}
	return newUserDBRecovery(&info), nil
}

// newUserDBRecovery turns the result of a recovery into what the user is told.
// A recovery that restored no backup left a fresh database, which the empty
// RestoredFrom path marks.
func newUserDBRecovery(info *database.RestoreInfo) *database.UserDBRecovery {
	if info.RestoredFrom.Path == "" {
		return &database.UserDBRecovery{}
	}
	restoredFrom := info.RestoredFrom
	return &database.UserDBRecovery{RestoredFrom: &restoredFrom}
}

// notifyUserDBRecovery tells the user their saved data was replaced after
// damage. The user database is the only copy of play history, mappings and
// profiles, so a silent restore would leave them to find the gap on their own.
// It runs once the inbox service exists: the message is written to the
// recovered database.
func notifyUserDBRecovery(st *state.State, recovery *database.UserDBRecovery) {
	if st == nil || recovery == nil {
		return
	}
	inboxSvc := st.Inbox()
	if inboxSvc == nil {
		log.Warn().Msg("inbox unavailable, cannot report user database recovery")
		return
	}
	title := "Saved data was reset after damage was found"
	body := "Zaparoo found damage in its saved data (play history, mappings and profiles) and could " +
		"not read it. No valid backup was available, so it started again with empty saved data."
	if recovery.RestoredFrom != nil {
		title = "Saved data was restored from a backup after damage was found"
		madeAt := recovery.RestoredFrom.CreatedAt.UTC().Format("2 Jan 2006 15:04 UTC")
		body = "Zaparoo found damage in its saved data (play history, mappings and profiles) and " +
			"restored it from the backup " + recovery.RestoredFrom.Name + ", made on " + madeAt +
			". Anything saved after that, such as recent play history, may be missing."
	}
	body += " If this keeps happening, check the device's storage."
	if err := inboxSvc.Add(title,
		inbox.WithBody(body),
		inbox.WithSeverity(inbox.SeverityWarning),
		inbox.WithCategory(inbox.CategoryUserDBCorruptionRecovery),
	); err != nil {
		log.Warn().Err(err).Msg("failed to add inbox message about user database recovery")
	}
}

func closeDatabase(db *database.Database) {
	if db == nil {
		return
	}
	if db.UserDB != nil {
		if err := db.UserDB.Close(); err != nil {
			log.Warn().Err(err).Msg("error closing user database")
		}
	}
	if db.MediaDB != nil {
		if err := db.MediaDB.Close(); err != nil {
			log.Warn().Err(err).Msg("error closing media database")
		}
	}
}

func startupMaintenanceCancelled(ctx context.Context, message string) bool {
	if err := ctx.Err(); err != nil {
		log.Debug().Err(err).Msg(message)
		return true
	}
	return false
}

func cleanupHistoryRetention(
	ctx context.Context, cfg *config.Instance, db *database.Database, protectUnsyncedPlayHistory bool,
) {
	if startupMaintenanceCancelled(ctx, "skipping history retention cleanup: startup maintenance cancelled") {
		return
	}
	if db == nil {
		log.Warn().Msg("skipping history retention cleanup: database is nil")
		return
	}
	if db.UserDB == nil {
		log.Warn().Msg("skipping history retention cleanup: user database is nil")
		return
	}

	scanHistoryDays := cfg.ScanHistory()
	if scanHistoryDays > 0 {
		log.Info().Msgf("cleaning up scan history older than %d days", scanHistoryDays)
		rowsDeleted, cleanupErr := db.UserDB.CleanupHistory(scanHistoryDays)
		switch {
		case cleanupErr != nil:
			log.Error().Err(cleanupErr).Msg("error cleaning up scan history")
		case rowsDeleted > 0:
			log.Info().Msgf("deleted %d old scan history entries", rowsDeleted)
		default:
			log.Debug().Msg("no old scan history entries to clean up")
		}
	} else {
		log.Debug().Msg("scan history cleanup disabled (retention set to 0)")
	}

	if startupMaintenanceCancelled(ctx, "skipping media history retention cleanup: startup maintenance cancelled") {
		return
	}

	// Cleanup old media history entries if retention is configured
	playtimeRetention := cfg.PlaytimeRetention()
	if playtimeRetention > 0 {
		log.Info().Msgf("cleaning up media history older than %d days", playtimeRetention)
		rowsDeleted, cleanupErr := db.UserDB.CleanupMediaHistory(playtimeRetention, protectUnsyncedPlayHistory)
		switch {
		case cleanupErr != nil:
			log.WithLevel(database.StorageFailureLevel(cleanupErr)).Err(cleanupErr).
				Msg("error cleaning up media history")
		case rowsDeleted > 0:
			log.Info().Msgf("deleted %d old media history entries", rowsDeleted)
		default:
			log.Debug().Msg("no old media history entries to clean up")
		}
	} else {
		log.Debug().Msg("media history cleanup disabled (retention set to 0)")
	}
}

// closeHangingMediaHistoryOnStartup closes sessions an unclean shutdown left
// open. The play heartbeat is applied first, so a session cut off by a power
// loss closes with the play time it had reached rather than the time last
// committed to its row.
func closeHangingMediaHistoryOnStartup(db *database.Database, fs afero.Fs, heartbeatPath string) {
	log.Info().Msg("closing hanging media history entries")
	record, ok, hbErr := playheartbeat.Read(fs, heartbeatPath)
	if hbErr != nil {
		log.Warn().Err(hbErr).Msg("could not read play heartbeat")
	}
	if !ok {
		if hangingErr := db.UserDB.CloseHangingMediaHistory(); hangingErr != nil {
			log.Error().Err(hangingErr).Msg("error closing hanging media history entries")
		}
		return
	}
	// One transaction: if it fails, the session stays open with the
	// heartbeat still unapplied rather than closing short.
	applied, err := db.UserDB.CloseHangingMediaHistoryWithHeartbeat(database.MediaHistoryHeartbeat{
		SessionID: record.SessionID,
		DBID:      record.DBID,
		PlayTime:  record.PlayTime,
	})
	switch {
	case err != nil:
		log.Error().Err(err).Msg("error closing hanging media history entries")
	case applied:
		log.Info().Int64("dbid", record.DBID).Int("playTime", record.PlayTime).
			Msg("recovered play time for an interrupted session")
	}
}

// pruneExpiredZapLinkHosts removes non-supporting zaplink hosts older than 30 days.
// This allows hosts that may have added zaplink support to be re-checked.
func pruneExpiredZapLinkHosts(db *database.Database) {
	log.Info().Msg("pruning expired non-supporting zaplink hosts")
	rowsDeleted, err := db.UserDB.PruneExpiredZapLinkHosts(zapLinkHostExpiration)
	switch {
	case err != nil:
		log.Error().Err(err).Msg("error pruning expired zaplink hosts")
	case rowsDeleted > 0:
		log.Info().Msgf("pruned %d expired non-supporting zaplink hosts", rowsDeleted)
	default:
		log.Debug().Msg("no expired zaplink hosts to prune")
	}
}

// pruneInboxMessages removes inbox messages past inboxMessageMaxAge and any
// beyond the number the inbox can list.
func pruneInboxMessages(db *database.Database) {
	rowsDeleted, err := db.UserDB.PruneInboxMessages(inboxMessageMaxAge, database.InboxMessageLimit)
	switch {
	case err != nil:
		log.Error().Err(err).Msg("error pruning inbox messages")
	case rowsDeleted > 0:
		log.Info().Msgf("pruned %d old inbox messages", rowsDeleted)
	default:
		log.Debug().Msg("no old inbox messages to prune")
	}
}

// runInSequence runs each step in order, each starting only once the one
// before it has returned, and stops early when ctx is cancelled.
func runInSequence(ctx context.Context, steps ...func(context.Context)) {
	for _, step := range steps {
		if ctx.Err() != nil {
			return
		}
		step(ctx)
	}
}

func runMediaDBStartupMaintenance(
	ctx context.Context, db database.MediaDBI, pauser *syncutil.Pauser, tagCacheLoaded bool,
) {
	if db == nil {
		log.Warn().Msg("skipping media database startup maintenance: media database is nil")
		return
	}

	db.TrackBackgroundOperation()
	defer db.BackgroundOperationDone()
	runMediaDBStartupMaintenanceWork(ctx, db, pauser, tagCacheLoaded)
}

func runMediaDBStartupMaintenanceWork(
	ctx context.Context, db database.MediaDBI, pauser *syncutil.Pauser, tagCacheLoaded bool,
) {
	// Boot here intentionally does NOT issue PRAGMA optimize or
	// wal_checkpoint(TRUNCATE). SQLite's auto-checkpoint runs PASSIVE
	// inline with COMMITs and keeps the WAL bounded without blocking
	// readers; TRUNCATE takes the EXCLUSIVE writer lock and contends with
	// the launcher's first query. Optimize is documented as run-on-close
	// or "every few hours" and is similarly expensive on cold boot. WAL
	// mode auto-recovers on next open after a hard power-off, so neither
	// is needed for correctness.

	if startupMaintenanceCancelled(ctx, "skipping tag cache warmup: startup maintenance cancelled") {
		return
	}

	indexingStatus, indexingStatusErr := db.GetIndexingStatus()
	if indexingStatusErr != nil {
		log.Warn().Err(indexingStatusErr).Msg("failed to check indexing status before tag cache warmup")
	}
	interruptedIndexing := indexingStatusErr == nil &&
		(indexingStatus == mediadb.IndexingStatusRunning || indexingStatus == mediadb.IndexingStatusPending)

	// Only rebuild the tag cache if LoadCachedTagCache didn't populate it
	// from disk. Skipping the rebuild on a warm boot is the whole point of
	// persisting the cache. Also skip when an interrupted index is waiting to
	// resume; routine cache work must not delay visible media-update progress.
	if interruptedIndexing {
		log.Debug().Str("status", indexingStatus).Msg("skipping startup media maintenance before index resume")
		return
	} else if !tagCacheLoaded {
		if err := db.RebuildTagCache(); err != nil {
			log.Warn().Err(err).Msg("failed to warm tag cache on startup")
		} else if persistErr := db.PersistTagCache(); persistErr != nil {
			// Best-effort: the rebuild succeeded so the running process is
			// fine, but skipping persistence means the next cold boot will
			// pay the rebuild cost again.
			log.Warn().Err(persistErr).Msg("failed to persist tag cache after startup rebuild")
		}
	}

	if startupMaintenanceCancelled(ctx, "skipping temporary media repair jobs: startup maintenance cancelled") {
		return
	}

	pending, err := db.TemporaryRepairJobsPending(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("failed to check temporary media repair jobs")
		return
	}
	if !pending {
		return
	}

	indexingStatus, err = db.GetIndexingStatus()
	if err != nil {
		log.Warn().Err(err).Msg("failed to check indexing status before temporary media repair jobs")
		return
	}
	if indexingStatus == mediadb.IndexingStatusRunning || indexingStatus == mediadb.IndexingStatusPending {
		log.Info().Str("indexingStatus", indexingStatus).
			Msg("temporary media repair jobs pending; deferring until indexing completes")
		return
	}

	optimizationStatus, err := db.GetOptimizationStatus()
	if err != nil {
		log.Warn().Err(err).Msg("failed to check optimization status before temporary media repair jobs")
		return
	}
	if optimizationStatus == mediadb.IndexingStatusRunning {
		log.Info().Msg("temporary media repair jobs pending; optimization already running")
		return
	}

	coordinator, coordinatorErr := database.GetMediaDBWriteCoordinator(db)
	if coordinatorErr != nil {
		log.Error().Err(coordinatorErr).Msg("temporary media repair cannot get write coordinator")
		return
	}
	lease, acquireErr := coordinator.AcquireMediaWrite(database.MediaWriteOperationOptimization)
	if acquireErr != nil {
		if errors.Is(acquireErr, database.ErrMediaWriteConflict) {
			deferMediaWriteRetry(mediaWriteRetryMaintenance)
			log.Info().Err(acquireErr).Msg("temporary media repair deferred; media database write active")
			return
		}
		log.Error().Err(acquireErr).Msg("failed to acquire temporary media repair lease")
		return
	}

	log.Info().Msg("temporary media repair jobs pending; starting background optimization")
	if runErr := coordinator.RunBackgroundOptimizationWithLease(nil, pauser, lease); runErr != nil {
		log.WithLevel(optimizationFailureLevel(runErr)).Err(runErr).Msg("temporary media repair optimization failed")
	}
	memrelease.Release("temporary media repair")
}

// optimizationFailureLevel is the level to log a failed background
// optimization at. Cancellation at shutdown leaves the checkpoint for the next
// start, and a storage failure is the device's, so only other failures are
// errors.
func optimizationFailureLevel(err error) zerolog.Level {
	if database.IsOptimizationCanceled(err) {
		return zerolog.DebugLevel
	}
	return database.StorageFailureLevel(err)
}

// migrationStartupReporter is what the startup page shows while a database is
// actually being upgraded. It is named rather than inline so the sentence a
// user reads, and the fact that it reaches the page at all, can be tested
// without racing a migration that finishes in milliseconds.
// backgroundThrottled reports whether index and scrape work should run with
// the background throttle baseline.
func backgroundThrottled(settings platforms.Settings) bool { //nolint:gocritic // settings snapshot
	return settings.ResourceConstrained || settings.ThrottleBackground
}

// migrationStartupReporter reports pending migrations on the startup server.
// onFirst runs once, before the first report, so an embedding host hears that
// a migration is running only when one actually is.
func migrationStartupReporter(startupServer *api.StartupServer, onFirst func()) database.MigrationReporter {
	var once sync.Once
	return func(dbLabel string, pending int) {
		if onFirst != nil {
			once.Do(onFirst)
		}
		startupServer.SetStartingDetail(fmt.Sprintf(
			"Upgrading %s (%d to apply). This can take several minutes on a large library.",
			dbLabel, pending,
		))
	}
}
