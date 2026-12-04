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

package userdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

var ErrInvalidBackup = errors.New("user database backup is invalid")

const (
	backupDirName            = "backups"
	backupPrefix             = "backup-"
	backupExt                = ".db"
	autoBackupKeep           = 3
	databaseRenameAttempts   = 100
	databaseRenameRetryDelay = 50 * time.Millisecond
	// restoreRollbackSuffix names the copy of the live database kept while a
	// replacement is installed, so an interrupted restore can be undone.
	restoreRollbackSuffix = ".restore-rollback"
	// restoreStagePattern matches the temporary files a restore stages the
	// replacement into before installing it.
	restoreStagePattern = ".userdb-restore-*"
)

// backupKind is the suffix a backup filename carries, and the only record on
// disk of why it was taken. Retention reads it back rather than any metadata:
// pruneAutoBackups reclaims backupKindAuto and nothing else, so the other kinds
// survive until something deletes them deliberately.
type backupKind string

type restoreQuickCheck func(context.Context, afero.Fs, string) (bool, string, error)

const (
	backupKindAuto   backupKind = "auto"
	backupKindManual backupKind = "manual"
	// backupKindUpdate marks the snapshot taken before an update installs a new
	// binary. Rolling that update back needs a database the previous version can
	// still open, so retention must not reclaim it on a schedule; the updater
	// deletes it once the update is confirmed or rolled back.
	backupKindUpdate backupKind = "update"
)

func (db *UserDB) backupDir() string {
	return filepath.Join(filepath.Dir(db.GetDBPath()), backupDirName)
}

func backupName(kind backupKind, now time.Time) string {
	return fmt.Sprintf("%s%s-%09d-%s%s",
		backupPrefix,
		now.UTC().Format("20060102-150405"),
		now.UTC().Nanosecond(),
		kind,
		backupExt,
	)
}

// hasBackupKind reports whether name is a backup filename of a given kind. The
// suffix is built from the same constant backupName writes, so a new kind cannot
// be added without retention and reporting agreeing on what it looks like.
func hasBackupKind(name string, kind backupKind) bool {
	return strings.HasPrefix(name, backupPrefix) &&
		strings.HasSuffix(name, "-"+string(kind)+backupExt)
}

func isAutoBackupName(name string) bool {
	return hasBackupKind(name, backupKindAuto)
}

// IsUpdateSnapshotName reports whether name is an update snapshot. The updater
// needs this to reclaim snapshots whose update is long resolved, and it holds no
// database handle when it runs.
func IsUpdateSnapshotName(name string) bool {
	return hasBackupKind(name, backupKindUpdate)
}

// BackupsDir returns the directory backups live in for a data directory, so a
// caller with no open database can still find them.
func BackupsDir(dataDir string) string {
	return filepath.Join(dataDir, backupDirName)
}

func isBackupName(name string) bool {
	return strings.HasPrefix(name, backupPrefix) && strings.HasSuffix(name, backupExt)
}

func backupInfo(path string, quickCheck bool) (database.BackupInfo, error) {
	return backupInfoContext(context.Background(), path, quickCheck)
}

func backupInfoContext(ctx context.Context, path string, quickCheck bool) (database.BackupInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return database.BackupInfo{}, fmt.Errorf("failed to stat user database backup: %w", err)
	}
	result := database.BackupInfo{
		Name:      filepath.Base(path),
		Path:      path,
		CreatedAt: info.ModTime(),
		Size:      info.Size(),
		Manual:    hasBackupKind(filepath.Base(path), backupKindManual),
	}
	if quickCheck {
		valid, check, checkErr := quickCheckDBContext(ctx, path)
		// A caller that went away stopped the check; that says nothing about
		// the backup, and callers must see the cancellation to treat it as one.
		if checkErr != nil && ctx.Err() != nil {
			return database.BackupInfo{}, errors.Join(
				fmt.Errorf("checking user database backup: %w", ctx.Err()), checkErr,
			)
		}
		result.Valid = valid
		result.QuickCheck = check
		if checkErr != nil {
			result.QuickCheck = checkErr.Error()
		}
	} else {
		result.Valid = true
	}
	return result, nil
}

func quickCheckDBContext(parent context.Context, path string) (valid bool, result string, err error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()

	checkDB, err := sql.Open("sqlite3", path+"?mode=ro&_query_only=ON&_mmap_size=0")
	if err != nil {
		return false, "", fmt.Errorf("failed to open backup for quick_check: %w", err)
	}
	defer func() { _ = checkDB.Close() }()

	if err = checkDB.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return false, "", fmt.Errorf("backup quick_check failed: %w", err)
	}
	return result == "ok", result, nil
}

func (db *UserDB) pruneAutoBackups() error {
	backups, err := db.scanBackups(false)
	if err != nil {
		return err
	}
	autoBackups := make([]database.BackupInfo, 0, len(backups))
	for _, backup := range backups {
		if isAutoBackupName(backup.Name) {
			autoBackups = append(autoBackups, backup)
		}
	}
	if len(autoBackups) <= autoBackupKeep {
		return nil
	}
	sort.Slice(autoBackups, func(i, j int) bool {
		return autoBackups[i].CreatedAt.After(autoBackups[j].CreatedAt)
	})
	for _, backup := range autoBackups[autoBackupKeep:] {
		if err := os.Remove(backup.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("failed to prune old user database backup %s: %w", backup.Path, err)
		}
	}
	return nil
}

func (db *UserDB) Backup(reason string, manual bool) (database.BackupInfo, error) {
	kind := backupKindAuto
	if manual {
		kind = backupKindManual
	}
	return db.createBackup(db.ctx, reason, kind)
}

// BackupForUpdate drains and closes the live connection pool before taking the
// snapshot. The pool remains closed until the caller invokes resume after an
// aborted install; a successful install restarts the process instead. This
// closes the window where acknowledged outgoing-version writes could land after
// the rollback snapshot.
func (db *UserDB) BackupForUpdate(
	targetVersion string,
) (database.BackupInfo, func() error, error) {
	if db.sql.Load() == nil {
		return database.BackupInfo{}, nil, ErrNullSQL
	}
	if err := db.closeAndDrain(); err != nil {
		if openErr := db.Open(); openErr != nil {
			return database.BackupInfo{}, nil, errors.Join(err,
				fmt.Errorf("reopening user database after failed update drain: %w", openErr))
		}
		return database.BackupInfo{}, nil, err
	}

	resume := sync.OnceValue(func() error {
		if err := db.Open(); err != nil {
			return fmt.Errorf("reopening user database after aborted update: %w", err)
		}
		return nil
	})
	fail := func(cause error) (database.BackupInfo, func() error, error) {
		return database.BackupInfo{}, nil, errors.Join(cause, resume())
	}

	snapshotDB, err := db.openSQLConnection(db.GetDBPath())
	if err != nil {
		return fail(fmt.Errorf("opening drained user database for update snapshot: %w", err))
	}
	snapshot, backupErr := db.createBackupWithSQL(
		db.ctx, "update-"+targetVersion, backupKindUpdate, snapshotDB,
	)
	closeErr := snapshotDB.Close()
	if backupErr != nil {
		return fail(backupErr)
	}
	if closeErr != nil {
		return fail(fmt.Errorf("closing update snapshot connection: %w", closeErr))
	}
	return snapshot, resume, nil
}

func (db *UserDB) createBackup(
	ctx context.Context, reason string, kind backupKind,
) (database.BackupInfo, error) {
	sqlInstance := db.sql.Load()
	if sqlInstance == nil {
		return database.BackupInfo{}, ErrNullSQL
	}
	return db.createBackupWithSQL(ctx, reason, kind, sqlInstance)
}

func (db *UserDB) createBackupWithSQL(
	ctx context.Context, reason string, kind backupKind, sqlInstance *sql.DB,
) (database.BackupInfo, error) {
	if err := os.MkdirAll(db.backupDir(), 0o750); err != nil {
		return database.BackupInfo{}, fmt.Errorf("failed to create user database backup directory: %w", err)
	}

	backupPath := filepath.Join(db.backupDir(), backupName(kind, time.Now()))
	if _, err := sqlInstance.ExecContext(ctx, "VACUUM INTO ?", backupPath); err != nil {
		db.NoteCorruption(err)
		return database.BackupInfo{}, fmt.Errorf("failed to back up user database: %w", err)
	}

	info, err := backupInfoContext(ctx, backupPath, true)
	if err != nil {
		// The VACUUM INTO file exists but could not be inspected; don't leave it behind.
		_ = os.Remove(backupPath)
		return database.BackupInfo{}, err
	}
	info.Reason = reason
	if !info.Valid {
		// A backup that fails quick_check is useless; remove it rather than leaving an
		// invalid file to be re-checked on every ListBackups.
		_ = os.Remove(backupPath)
		return info, fmt.Errorf("user database backup failed validation: %s", info.QuickCheck)
	}
	if kind == backupKindAuto {
		if pruneErr := db.pruneAutoBackups(); pruneErr != nil {
			return info, pruneErr
		}
	}
	log.Info().
		Str("path", info.Path).
		Int64("size", info.Size).
		Str("kind", string(kind)).
		Str("reason", reason).
		Msg("created user database backup")
	return info, nil
}

// transferCopyTimeout bounds building and sanitizing a transfer copy.
const transferCopyTimeout = 30 * time.Second

// BackupForTransfer creates a validated portable snapshot without paired-client
// credentials. Cleanup owns the private temporary directory and is safe to call
// more than once.
//
// The snapshot is a page-for-page copy of the live database with every byte
// that holds no live data zeroed, so a small change to the database changes
// only a few pages of the copy and the remote backup uploads only the parts
// around them, while no deleted row leaves the device. If the page copy cannot
// be built or scrubbed, the copy is rebuilt with VACUUM instead.
func (db *UserDB) BackupForTransfer(
	ctx context.Context, reason string,
) (database.BackupInfo, func() error, error) {
	full, err := db.createBackup(ctx, reason, backupKindAuto)
	if err != nil {
		return database.BackupInfo{}, nil, err
	}

	transferDir, err := os.MkdirTemp(db.backupDir(), ".transfer-*")
	if err != nil {
		return database.BackupInfo{}, nil, fmt.Errorf("failed to create transfer backup directory: %w", err)
	}
	cleanup := func() error {
		if removeErr := os.RemoveAll(transferDir); removeErr != nil {
			return fmt.Errorf("failed to remove transfer backup directory: %w", removeErr)
		}
		return nil
	}
	fail := func(cause error) (database.BackupInfo, func() error, error) {
		return database.BackupInfo{}, nil, errors.Join(cause, cleanup())
	}

	transferPath := filepath.Join(transferDir, "user.db")
	if err = db.buildPageCopy(ctx, transferPath); err != nil {
		if ctx.Err() != nil {
			return fail(err)
		}
		if errors.Is(err, errPageCopyMostlyFree) {
			log.Info().Err(err).Msg("rebuilding user database transfer copy to drop its free space")
		} else {
			log.Warn().Err(err).Msg("rebuilding user database transfer copy instead of copying its pages")
		}
		if err = removeTransferCopy(transferPath); err != nil {
			return fail(err)
		}
		if err = copyFileSyncContext(ctx, afero.NewOsFs(), full.Path, transferPath, 0o600); err != nil {
			return fail(fmt.Errorf("failed to copy transfer backup: %w", err))
		}
		if err = sanitizeTransferBackup(ctx, transferPath, true); err != nil {
			return fail(err)
		}
	}
	if err = os.Chmod(transferPath, 0o600); err != nil {
		return fail(fmt.Errorf("failed to secure transfer backup permissions: %w", err))
	}

	info, err := backupInfoContext(ctx, transferPath, true)
	if err != nil {
		return fail(err)
	}
	info.Reason = reason
	if !info.Valid {
		return fail(fmt.Errorf("transfer backup failed validation: %s", info.QuickCheck))
	}
	return info, cleanup, nil
}

// buildPageCopy writes a sanitized page-for-page copy of the live database to
// path and zeroes its free space. Any error means the copy must not be used.
func (db *UserDB) buildPageCopy(ctx context.Context, path string) error {
	if err := db.copyLiveDatabase(ctx, path); err != nil {
		return err
	}
	if err := sanitizeTransferBackup(ctx, path, false); err != nil {
		return err
	}
	if err := checkPageCopyFreeSpace(ctx, path); err != nil {
		return err
	}
	return scrubTransferCopy(ctx, path)
}

// A page copy keeps the live file's free pages, zeroed. When most of a large
// file is free, the compact rebuild is far smaller to store and upload, and a
// whole-file upload of the page copy could exceed the remote size limit.
const pageCopyMaxFreeBytes = 8 << 20

// errPageCopyMostlyFree means the page copy is mostly free space and the
// compact rebuild should be used instead.
var errPageCopyMostlyFree = errors.New("user database copy is mostly free space")

// checkPageCopyFreeSpace refuses a copy whose free pages are more than half of
// the file and more than pageCopyMaxFreeBytes.
func checkPageCopyFreeSpace(ctx context.Context, path string) error {
	_, err := withTransferDB(ctx, path, func(transferDB *sql.DB) ([]uint32, error) {
		var pageSize, pageCount, freeCount int64
		for pragma, dest := range map[string]*int64{
			"page_size": &pageSize, "page_count": &pageCount, "freelist_count": &freeCount,
		} {
			if err := transferDB.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(dest); err != nil {
				return nil, fmt.Errorf("failed to read transfer backup %s: %w", pragma, err)
			}
		}
		if free := freeCount * pageSize; free > pageCopyMaxFreeBytes && freeCount*2 > pageCount {
			return nil, fmt.Errorf("%w: %d of %d bytes", errPageCopyMostlyFree, free, pageCount*pageSize)
		}
		return nil, nil
	})
	return err
}

// scrubTransferCopy zeroes the free space of the closed copy at path and
// checks the whole file afterwards.
func scrubTransferCopy(parent context.Context, path string) error {
	ctx, cancel := context.WithTimeout(parent, transferCopyTimeout)
	defer cancel()

	roots, err := withTransferDB(ctx, path, func(transferDB *sql.DB) ([]uint32, error) {
		return schemaRoots(ctx, transferDB)
	})
	if err != nil {
		return err
	}
	if err = scrubFreeSpace(ctx, path, roots); err != nil {
		return fmt.Errorf("failed to scrub transfer backup: %w", err)
	}
	_, err = withTransferDB(ctx, path, func(transferDB *sql.DB) ([]uint32, error) {
		var result string
		if checkErr := transferDB.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); checkErr != nil {
			return nil, fmt.Errorf("failed to check scrubbed transfer backup: %w", checkErr)
		}
		if result != "ok" {
			return nil, fmt.Errorf("scrubbed transfer backup failed integrity_check: %s", result)
		}
		return nil, nil
	})
	return err
}

// withTransferDB runs fn on its own connection to the copy at path and closes
// it before returning.
func withTransferDB(
	ctx context.Context, path string, fn func(*sql.DB) ([]uint32, error),
) (roots []uint32, err error) {
	transferDB, err := sql.Open("sqlite3", path+"?_busy_timeout=5000&_mmap_size=0&_journal_mode=DELETE")
	if err != nil {
		return nil, fmt.Errorf("failed to open transfer backup: %w", err)
	}
	transferDB.SetMaxOpenConns(1)
	defer func() {
		if closeErr := transferDB.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("failed to close transfer backup: %w", closeErr))
		}
	}()
	if err = transferDB.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("failed to open transfer backup: %w", err)
	}
	return fn(transferDB)
}

// removeTransferCopy deletes a failed copy and any journal beside it.
func removeTransferCopy(path string) error {
	for _, name := range []string{path, path + "-journal", path + "-wal", path + "-shm"} {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("failed to remove transfer copy: %w", err)
		}
	}
	return nil
}

// copyLiveDatabase writes a page-for-page copy of the live database to path
// with the SQLite online backup API. The copy is one consistent snapshot;
// writers on other connections carry on while it is taken.
func (db *UserDB) copyLiveDatabase(parent context.Context, path string) (err error) {
	sqlInstance := db.sql.Load()
	if sqlInstance == nil {
		return ErrNullSQL
	}
	ctx, cancel := context.WithTimeout(parent, transferCopyTimeout)
	defer cancel()

	srcConn, err := sqlInstance.Conn(ctx)
	if err != nil {
		return fmt.Errorf("failed to open user database for transfer copy: %w", err)
	}
	defer func() {
		if closeErr := srcConn.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("failed to release user database connection: %w", closeErr))
		}
	}()
	destDB, err := sql.Open("sqlite3", path+"?_busy_timeout=5000&_mmap_size=0")
	if err != nil {
		return fmt.Errorf("failed to create transfer backup: %w", err)
	}
	destDB.SetMaxOpenConns(1)
	defer func() {
		if closeErr := destDB.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("failed to close transfer backup: %w", closeErr))
		}
	}()
	destConn, err := destDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("failed to open transfer backup: %w", err)
	}
	defer func() {
		if closeErr := destConn.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("failed to release transfer backup connection: %w", closeErr))
		}
	}()

	err = destConn.Raw(func(destDriver any) error {
		dest, ok := destDriver.(*sqlite3.SQLiteConn)
		if !ok {
			return fmt.Errorf("transfer backup connection is %T, not SQLite", destDriver)
		}
		return srcConn.Raw(func(srcDriver any) error {
			src, ok := srcDriver.(*sqlite3.SQLiteConn)
			if !ok {
				return fmt.Errorf("user database connection is %T, not SQLite", srcDriver)
			}
			return runOnlineBackup(ctx, dest, src)
		})
	})
	if err != nil {
		db.NoteCorruption(err)
		return fmt.Errorf("failed to copy user database for transfer: %w", err)
	}
	return nil
}

// runOnlineBackup copies every page of src into dest in one step, retrying
// while the source is locked.
func runOnlineBackup(ctx context.Context, dest, src *sqlite3.SQLiteConn) (err error) {
	backup, err := dest.Backup("main", src, "main")
	if err != nil {
		return fmt.Errorf("starting online backup: %w", err)
	}
	defer func() {
		if finishErr := backup.Finish(); finishErr != nil {
			err = errors.Join(err, fmt.Errorf("finishing online backup: %w", finishErr))
		}
	}()
	for {
		done, stepErr := backup.Step(-1)
		if stepErr != nil {
			return fmt.Errorf("copying pages: %w", stepErr)
		}
		if done {
			return nil
		}
		// The source was busy or locked; nothing was copied, so try again.
		select {
		case <-ctx.Done():
			return fmt.Errorf("copying pages: %w", ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// sanitizeTransferBackup removes paired clients and the remote command
// ledger from the copy at path, with secure_delete on so their bytes are
// zeroed rather than left in free space. It switches the copy to the DELETE
// journal so no -wal file sits beside it. vacuum rebuilds the copy as well;
// without it the caller must scrub the copy's free space, which can still
// hold rows deleted before the copy was taken.
func sanitizeTransferBackup(parent context.Context, path string, vacuum bool) (err error) {
	ctx, cancel := context.WithTimeout(parent, transferCopyTimeout)
	defer cancel()

	transferDB, err := sql.Open("sqlite3", path+"?_busy_timeout=5000&_mmap_size=0")
	if err != nil {
		return fmt.Errorf("failed to open transfer backup: %w", err)
	}
	transferDB.SetMaxOpenConns(1)
	defer func() {
		if closeErr := transferDB.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("failed to close transfer backup: %w", closeErr))
		}
	}()

	var mode string
	if err = transferDB.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
		return fmt.Errorf("failed to set transfer backup journal mode: %w", err)
	}
	if !strings.EqualFold(mode, "delete") {
		return fmt.Errorf("transfer backup journal mode is %s, not delete", mode)
	}
	if _, err = transferDB.ExecContext(ctx, "PRAGMA secure_delete=ON"); err != nil {
		return fmt.Errorf("failed to enable secure deletion in transfer backup: %w", err)
	}
	if _, err = transferDB.ExecContext(ctx, "DELETE FROM Clients"); err != nil {
		return fmt.Errorf("failed to remove clients from transfer backup: %w", err)
	}
	if _, err = transferDB.ExecContext(ctx, "DELETE FROM RemoteCommands"); err != nil {
		return fmt.Errorf("failed to remove remote command ledger from transfer backup: %w", err)
	}
	if !vacuum {
		return nil
	}
	if _, err = transferDB.ExecContext(ctx, "VACUUM"); err != nil {
		return fmt.Errorf("failed to compact transfer backup: %w", err)
	}
	return nil
}

// EnsureRecentBackup runs at every start, so it verifies only the backups
// young enough to count instead of reading every stored backup in full.
func (db *UserDB) EnsureRecentBackup(maxAge time.Duration) (database.BackupInfo, bool, error) {
	backups, err := db.scanBackups(false)
	if err != nil {
		return database.BackupInfo{}, false, err
	}
	for i := range backups {
		if time.Since(backups[i].CreatedAt) > maxAge {
			break
		}
		checked, checkErr := backupInfo(backups[i].Path, true)
		if checkErr != nil {
			log.Warn().Err(checkErr).Str("name", backups[i].Name).Msg("failed to inspect user database backup")
			continue
		}
		if checked.Valid {
			return checked, false, nil
		}
	}
	backup, err := db.Backup("scheduled", false)
	return backup, err == nil, err
}

// ListBackups returns every stored backup, newest first, each verified with
// a quick_check.
func (db *UserDB) ListBackups() ([]database.BackupInfo, error) {
	return db.scanBackups(true)
}

// scanBackups returns every stored backup, newest first. Without quickCheck
// the files are only stat'ed and Valid is not meaningful.
func (db *UserDB) scanBackups(quickCheck bool) ([]database.BackupInfo, error) {
	entries, err := os.ReadDir(db.backupDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list user database backups: %w", err)
	}
	backups := make([]database.BackupInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !isBackupName(entry.Name()) {
			continue
		}
		info, infoErr := backupInfo(filepath.Join(db.backupDir(), entry.Name()), quickCheck)
		if infoErr != nil {
			log.Warn().Err(infoErr).Str("name", entry.Name()).Msg("failed to inspect user database backup")
			continue
		}
		backups = append(backups, info)
	}
	sort.Slice(backups, func(i, j int) bool {
		return backups[i].CreatedAt.After(backups[j].CreatedAt)
	})
	return backups, nil
}

func (db *UserDB) resolveBackupPath(name string) (string, error) {
	base := filepath.Base(name)
	if base != name || !isBackupName(base) {
		return "", fmt.Errorf("invalid user database backup name: %s", name)
	}
	path := filepath.Join(db.backupDir(), base)
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("failed to find user database backup: %w", err)
	}
	return path, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, fmt.Errorf("copy canceled: %w", err)
	}
	n, err := r.reader.Read(p)
	if errors.Is(err, io.EOF) {
		return n, io.EOF
	}
	if err != nil {
		return n, fmt.Errorf("reading backup copy source: %w", err)
	}
	return n, nil
}

func copyFileSync(fs afero.Fs, src, dst string, mode os.FileMode) error {
	return copyFileSyncContext(context.Background(), fs, src, dst, mode)
}

func copyFileSyncContext(ctx context.Context, fs afero.Fs, src, dst string, mode os.FileMode) error {
	in, err := fs.Open(src)
	if err != nil {
		return fmt.Errorf("failed to open source file: %w", err)
	}
	defer func() { _ = in.Close() }()

	out, err := fs.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("failed to open destination file: %w", err)
	}
	_, copyErr := io.Copy(out, &contextReader{ctx: ctx, reader: in})
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("failed to copy file: %w", copyErr)
	}
	if syncErr != nil {
		return fmt.Errorf("failed to sync copied file: %w", syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("failed to close copied file: %w", closeErr)
	}
	return nil
}

func renameDatabaseFile(fs afero.Fs, oldPath, newPath string) error {
	return renameDatabaseFileWithRetry(
		fs,
		oldPath,
		newPath,
		isRetryableDatabaseRenameError,
		func() { time.Sleep(databaseRenameRetryDelay) },
	)
}

func renameDatabaseFileWithRetry(
	fs afero.Fs,
	oldPath string,
	newPath string,
	retryable func(error) bool,
	wait func(),
) error {
	for attempt := range databaseRenameAttempts {
		err := fs.Rename(oldPath, newPath)
		if err == nil {
			return nil
		}
		if !retryable(err) || attempt == databaseRenameAttempts-1 {
			return fmt.Errorf("rename database file: %w", err)
		}
		wait()
	}
	return errors.New("database rename attempts exhausted")
}

func replaceDatabaseFromBackup(fs afero.Fs, backupPath, dbPath string) (err error) {
	dbDir := filepath.Dir(dbPath)
	tmp, err := afero.TempFile(fs, dbDir, restoreStagePattern)
	if err != nil {
		return fmt.Errorf("failed to create staged restore file: %w", err)
	}
	tmpPath := tmp.Name()
	if closeErr := tmp.Close(); closeErr != nil {
		_ = fs.Remove(tmpPath)
		return fmt.Errorf("failed to close staged restore file: %w", closeErr)
	}
	defer func() { _ = fs.Remove(tmpPath) }()

	if err = copyFileSync(fs, backupPath, tmpPath, 0o600); err != nil {
		return fmt.Errorf("failed to stage user database backup: %w", err)
	}

	rollbackPath := dbPath + restoreRollbackSuffix
	_ = fs.Remove(rollbackPath)
	if err = renameDatabaseFile(fs, dbPath, rollbackPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to preserve user database before restore: %w", err)
	}
	originalPreserved := err == nil
	if originalPreserved {
		if syncErr := syncAferoDirectory(fs, dbDir); syncErr != nil {
			rollbackErr := restoreDatabaseRollback(fs, rollbackPath, dbPath)
			return errors.Join(
				fmt.Errorf("failed to sync preserved user database: %w", syncErr),
				rollbackErr,
			)
		}
	}

	_ = database.RemoveSidecarsFS(fs, dbPath)
	if err = renameDatabaseFile(fs, tmpPath, dbPath); err != nil {
		if originalPreserved {
			rollbackErr := restoreDatabaseRollback(fs, rollbackPath, dbPath)
			return errors.Join(
				fmt.Errorf("failed to install staged user database backup: %w", err),
				rollbackErr,
			)
		}
		return fmt.Errorf("failed to install staged user database backup: %w", err)
	}
	if syncErr := syncAferoDirectory(fs, dbDir); syncErr != nil {
		if originalPreserved {
			rollbackErr := restoreDatabaseRollback(fs, rollbackPath, dbPath)
			return errors.Join(
				fmt.Errorf("failed to sync installed user database: %w", syncErr),
				rollbackErr,
			)
		}
		return fmt.Errorf("failed to sync installed user database: %w", syncErr)
	}
	if originalPreserved {
		if removeErr := fs.Remove(rollbackPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return fmt.Errorf("failed to remove user database rollback: %w", removeErr)
		}
		if syncErr := syncAferoDirectory(fs, dbDir); syncErr != nil {
			return fmt.Errorf("failed to sync user database rollback removal: %w", syncErr)
		}
	}
	return nil
}

// recoverInterruptedRestore repairs the on-disk state left behind when the
// process dies partway through replaceDatabaseFromBackup. That function renames
// the live database aside before installing the replacement, and its error paths
// are the only thing that ever puts it back — a crash in between leaves no
// database at all, with the real data sitting under a name nothing else looks
// for. Run this before opening, or a fresh empty database gets allocated over
// the top and the user's mappings and history look lost.
//
// A rollback file alongside a database means the replacement was installed and
// the rollback simply outlived its purpose; the pre-restore backup covers that
// data, so it is dropped. A rollback file with no database means the restore
// never completed, so the original goes back.
//
// An error is returned only when that last case fails, because the rollback is
// then the sole copy of the data and the caller must not carry on as if the
// database were merely absent. Cleanup failures are logged instead: they cost
// disk space, not data.
func recoverInterruptedRestore(fs afero.Fs, dbPath string) error {
	dbDir := filepath.Dir(dbPath)
	defer removeStagedRestoreFiles(fs, dbDir)

	rollbackPath := dbPath + restoreRollbackSuffix
	if _, err := fs.Stat(rollbackPath); err != nil {
		return nil
	}
	if _, err := fs.Stat(dbPath); err == nil {
		if removeErr := fs.Remove(rollbackPath); removeErr != nil {
			log.Warn().Err(removeErr).Str("path", rollbackPath).
				Msg("failed to remove stale user database rollback")
		}
		return nil
	}

	// The rollback still holds the live database from before the restore, and
	// its sidecars were removed with it checkpointed, so it stands alone.
	if err := renameDatabaseFile(fs, rollbackPath, dbPath); err != nil {
		return fmt.Errorf("failed to recover user database from interrupted restore: %w", err)
	}
	if err := syncAferoDirectory(fs, dbDir); err != nil {
		log.Warn().Err(err).Msg("failed to sync recovered user database")
	}
	log.Warn().Str("path", dbPath).Msg("recovered user database from interrupted restore")
	return nil
}

// removeStagedRestoreFiles clears staging files an interrupted restore left
// behind. They are complete copies of a backup, so they waste as much space as
// the database itself until something removes them.
func removeStagedRestoreFiles(fs afero.Fs, dbDir string) {
	staged, err := afero.Glob(fs, filepath.Join(dbDir, restoreStagePattern))
	if err != nil {
		log.Warn().Err(err).Str("dir", dbDir).Msg("failed to list staged user database restores")
		return
	}
	for _, path := range staged {
		if removeErr := fs.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			log.Warn().Err(removeErr).Str("path", path).
				Msg("failed to remove staged user database restore")
		}
	}
}

func restoreDatabaseRollback(fs afero.Fs, rollbackPath, dbPath string) error {
	_ = fs.Remove(dbPath)
	if err := renameDatabaseFile(fs, rollbackPath, dbPath); err != nil {
		return fmt.Errorf("failed to restore original user database: %w", err)
	}
	if err := syncAferoDirectory(fs, filepath.Dir(dbPath)); err != nil {
		return fmt.Errorf("failed to sync restored original user database: %w", err)
	}
	return nil
}

func syncAferoDirectory(fs afero.Fs, path string) error {
	dir, err := fs.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open directory for sync: %w", err)
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	// Windows does not support flushing directory handles through os.File.Sync.
	if syncErr != nil && (runtime.GOOS != "windows" || !errors.Is(syncErr, os.ErrPermission)) {
		return fmt.Errorf("failed to sync directory: %w", syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("failed to close synced directory: %w", closeErr)
	}
	return nil
}

// RestoreFileTo installs a backup over a user database that nothing has open.
//
// RestoreBackup is the normal path and cannot be used here: it needs a live
// *UserDB, and the only way to get one is OpenUserDB, which creates a fresh
// empty schema when the file is missing. The update watchdog runs before any
// database is opened — that is what lets it decide without consulting a schema
// version — so it needs the swap on its own.
//
// The backup is quick_checked first, because installing a corrupt file over a
// working database turns a recoverable situation into an unrecoverable one. A
// crash partway through is repaired by recoverInterruptedRestore, which Open
// already runs before anything else touches the file.
func RestoreFileTo(ctx context.Context, fs afero.Fs, backupPath, dbPath string) error {
	return restoreFileToWithCheck(ctx, fs, backupPath, dbPath, quickCheckRestoreDBContext)
}

func quickCheckRestoreDBContext(
	ctx context.Context, fs afero.Fs, path string,
) (valid bool, result string, err error) {
	if _, ok := fs.(*afero.OsFs); !ok {
		return false, "", errors.New("user database quick_check requires an OS filesystem")
	}
	return quickCheckDBContext(ctx, path)
}

func restoreFileToWithCheck(
	ctx context.Context,
	fs afero.Fs,
	backupPath, dbPath string,
	quickCheck restoreQuickCheck,
) error {
	valid, check, err := quickCheck(ctx, fs, backupPath)
	if err != nil {
		if database.IsCorruptionError(err) {
			return fmt.Errorf("%w: quick_check: %w", ErrInvalidBackup, err)
		}
		return fmt.Errorf("failed to check user database backup: %w", err)
	}
	if !valid {
		return fmt.Errorf("%w: quick_check: %s", ErrInvalidBackup, check)
	}
	if err = replaceDatabaseFromBackup(fs, backupPath, dbPath); err != nil {
		return fmt.Errorf("failed to restore user database backup: %w", err)
	}
	if err = database.ClearCorruptMarkerFS(fs, dbPath); err != nil {
		return fmt.Errorf("failed to clear user database corrupt marker after restore: %w", err)
	}
	return nil
}

func (db *UserDB) RestoreBackup(name string) (database.RestoreInfo, error) {
	backupPath, err := db.resolveBackupPath(name)
	if err != nil {
		return database.RestoreInfo{}, err
	}
	backup, err := backupInfo(backupPath, true)
	if err != nil {
		return database.RestoreInfo{}, err
	}
	if !backup.Valid {
		return database.RestoreInfo{}, fmt.Errorf("refusing to restore invalid backup: %s", backup.QuickCheck)
	}

	var preRestore *database.BackupInfo
	if db.sql.Load() != nil {
		// Created as an auto backup so the standard retention policy prunes it;
		// otherwise every restore would leave a permanent backup behind. It is the
		// newest backup when written, so a failed restore still recovers from it.
		pre, backupErr := db.Backup("pre-restore", false)
		if backupErr != nil {
			log.Warn().Err(backupErr).Msg("failed to create pre-restore user database backup")
		} else {
			preRestore = &pre
		}
	}

	if closeErr := db.closeAndDrain(); closeErr != nil {
		// Nothing on disk has been touched yet, so the restore can be refused
		// outright. Put the connection back so the caller keeps a usable
		// database rather than losing it to a restore that never started.
		if openErr := db.Open(); openErr != nil {
			log.Error().Err(openErr).Msg("failed to reopen user database after abandoned restore")
			// Joined rather than dropped: a refused restore leaves the database
			// working, but one that also failed to reopen does not, and the
			// caller has to be able to tell those apart.
			return database.RestoreInfo{}, errors.Join(
				closeErr,
				fmt.Errorf("failed to reopen user database after abandoned restore: %w", openErr),
			)
		}
		return database.RestoreInfo{}, closeErr
	}
	if err = replaceDatabaseFromBackup(afero.NewOsFs(), backupPath, db.GetDBPath()); err != nil {
		return db.restoreFailed(fmt.Errorf("failed to restore user database backup: %w", err))
	}
	// Keep the replacement private until migrations finish. Publishing the
	// handle earlier lets concurrent API work lock the database between Open
	// and MigrateUp, causing an otherwise valid live restore to fail.
	if err = db.openMigratedDatabase(); err != nil {
		return db.restoreFailed(fmt.Errorf("failed to open restored user database: %w", err))
	}
	result := database.RestoreInfo{RestoredFrom: backup, PreRestoreBackup: preRestore}
	if err = db.ClearCorruptMarker(); err != nil {
		return result, fmt.Errorf("failed to clear user database corrupt marker after restore: %w", err)
	}

	return result, nil
}

// restoreFailed leaves the user database connection usable after a restore step
// fails once the live connection has already been closed. It runs the
// corruption-recovery flow, which preserves the bad file and reopens from a valid
// backup — including the pre-restore backup taken at the start of RestoreBackup —
// so subsequent UserDB operations don't all fail with ErrNullSQL. The original
// restore error is returned regardless of recovery's outcome.
func (db *UserDB) restoreFailed(cause error) (database.RestoreInfo, error) {
	if _, recoverErr := db.RecoverFromCorruption(); recoverErr != nil {
		log.Error().Err(recoverErr).Msg("failed to recover user database after restore failure")
	}
	return database.RestoreInfo{}, cause
}

func (db *UserDB) RecoverFromCorruption() (database.RestoreInfo, error) {
	// Recovery renames the database and its sidecars aside, so in-flight
	// queries have to finish first. A drain failure is only logged: the
	// database is already known bad and leaving it in place helps no one.
	if err := db.closeAndDrain(); err != nil {
		log.Warn().Err(err).Msg("error closing corrupt user database before recovery")
	}
	for _, path := range []string{db.GetDBPath(), db.GetDBPath() + "-wal", db.GetDBPath() + "-shm"} {
		database.PreserveCorruptFile(path, "user")
	}

	backups, err := db.ListBackups()
	if err != nil {
		return database.RestoreInfo{}, err
	}
	for _, backup := range backups {
		if !backup.Valid {
			continue
		}
		if err = copyFileSync(afero.NewOsFs(), backup.Path, db.GetDBPath(), 0o600); err != nil {
			log.Warn().Err(err).Str("path", backup.Path).Msg("failed to restore user database backup")
			continue
		}
		if err = db.openMigratedDatabase(); err != nil {
			return database.RestoreInfo{}, fmt.Errorf("failed to open restored user database: %w", err)
		}
		if err = db.ClearCorruptMarker(); err != nil {
			return database.RestoreInfo{}, fmt.Errorf(
				"failed to clear user database corrupt marker after recovery: %w", err,
			)
		}
		log.Warn().Str("backup", backup.Path).Msg("restored user database from backup after corruption")
		return database.RestoreInfo{RestoredFrom: backup}, nil
	}

	_ = database.RemoveSidecars(db.GetDBPath())
	if err = db.Open(); err != nil {
		return database.RestoreInfo{}, fmt.Errorf(
			"failed to create fresh user database after corruption: %w", err,
		)
	}
	if err = db.ClearCorruptMarker(); err != nil {
		return database.RestoreInfo{}, fmt.Errorf(
			"failed to clear user database corrupt marker after fresh recovery: %w", err,
		)
	}
	log.Warn().Msg("created fresh user database after corruption; no valid backup was available")
	return database.RestoreInfo{}, nil
}

func (db *UserDB) MarkCorrupt(reason string) {
	database.MarkCorrupt(db.GetDBPath(), reason, time.Now())
}

func (db *UserDB) IsMarkedCorrupt() bool {
	return database.IsMarkedCorrupt(db.GetDBPath())
}

func (db *UserDB) ClearCorruptMarker() error {
	if err := database.ClearCorruptMarker(db.GetDBPath()); err != nil {
		return fmt.Errorf("user database: %w", err)
	}
	return nil
}

func (db *UserDB) NoteCorruption(err error) bool {
	return database.NoteCorruption(db.GetDBPath(), err, time.Now())
}

func (db *UserDB) IntegrityReport() []string {
	if db.sql.Load() == nil {
		return []string{"integrity check unavailable: user database not connected"}
	}
	return database.IntegrityReport(db.ctx, db.sql.Load(), database.DefaultIntegrityReportRows)
}
