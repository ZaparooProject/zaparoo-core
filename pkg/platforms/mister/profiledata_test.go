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

package mister

import (
	"encoding/binary"
	"errors"
	"fmt"
	iofs "io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type rejectedProfileNameFS struct{ afero.Fs }

func (rejectedProfileNameFS) Rename(string, string) error { return iofs.ErrPermission }

func TestProfileNameAtomicReplacement(t *testing.T) {
	t.Parallel()
	fs := afero.NewMemMapFs()
	dir := "profile"
	require.NoError(t, fs.MkdirAll(dir, 0o750))
	d := profileDataManager{fs: fs}
	d.writeNameFile(dir, platforms.ProfileRef{Name: "Original"})
	path := filepath.Join(dir, profileNameFile)
	original, err := afero.ReadFile(fs, path)
	require.NoError(t, err)
	assert.Equal(t, "Original\n", string(original))
	d.fs = rejectedProfileNameFS{fs}
	d.writeNameFile(dir, platforms.ProfileRef{Name: "Replacement"})
	got, err := afero.ReadFile(fs, path)
	require.NoError(t, err)
	assert.Equal(t, original, got)
	files, err := afero.ReadDir(fs, dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	d.fs = fs
	d.writeNameFile(dir, platforms.ProfileRef{Name: "Replacement"})
	got, err = afero.ReadFile(fs, path)
	require.NoError(t, err)
	assert.Equal(t, "Replacement\n", string(got))
}

type countingRenameFS struct {
	afero.Fs
	renames *int
}

func (c countingRenameFS) Rename(oldname, newname string) error {
	*c.renames++
	return c.Fs.Rename(oldname, newname) //nolint:wrapcheck // test passthrough
}

// Reconcile runs on every mount table change, so an unchanged label must not
// be rewritten each time.
func TestProfileNameSkipsUnchangedLabel(t *testing.T) {
	t.Parallel()
	renames := 0
	fs := countingRenameFS{Fs: afero.NewMemMapFs(), renames: &renames}
	dir := "profile"
	require.NoError(t, fs.MkdirAll(dir, 0o750))
	d := profileDataManager{fs: fs}

	d.writeNameFile(dir, platforms.ProfileRef{Name: "Player"})
	require.Equal(t, 1, renames)
	d.writeNameFile(dir, platforms.ProfileRef{Name: "Player"})
	assert.Equal(t, 1, renames, "an unchanged label must not be rewritten")
	d.writeNameFile(dir, platforms.ProfileRef{Name: "Renamed"})
	assert.Equal(t, 2, renames)
	got, err := afero.ReadFile(fs, filepath.Join(dir, profileNameFile))
	require.NoError(t, err)
	assert.Equal(t, "Renamed\n", string(got))
	d.writeNameFile(dir, platforms.ProfileRef{Name: "Renamer"})
	assert.Equal(t, 3, renames, "a same-length label with different text is rewritten")
}

// fakeMounter simulates the kernel mount table: binds resolve their source
// through the current table (so a bind of a path inside a cifs mount
// carries the cifs identity, exactly like the kernel), and unmount removes
// the topmost entry at a target.
type fakeMounter struct {
	bindErr       error
	unmountErr    error
	mountsErr     error
	mounts        []mountEntry
	binds         int
	bindAttempts  int
	failBindAtTry int
}

type failMkdirFS struct {
	afero.Fs
	path string
}

func (f failMkdirFS) MkdirAll(path string, perm iofs.FileMode) error {
	if strings.Contains(path, f.path) {
		return errors.New("injected mkdir failure")
	}
	if err := f.Fs.MkdirAll(path, perm); err != nil {
		return fmt.Errorf("failed to create test directory: %w", err)
	}
	return nil
}

func (f *fakeMounter) Mounts() ([]mountEntry, error) {
	if f.mountsErr != nil {
		return nil, f.mountsErr
	}
	out := make([]mountEntry, len(f.mounts))
	copy(out, f.mounts)
	return out, nil
}

func (f *fakeMounter) BindMount(source, target string) (mountEntry, error) {
	f.bindAttempts++
	if f.bindErr != nil && (f.failBindAtTry == 0 || f.bindAttempts == f.failBindAtTry) {
		return mountEntry{}, f.bindErr
	}
	f.binds++

	// Resolve source through the deepest, most recent mount covering it.
	entry := mountEntry{
		Root: source, Mountpoint: target, FSType: "exfat", Source: "/dev/mmcblk0p1",
	}
	bestLen := -1
	for _, m := range f.mounts {
		if source == m.Mountpoint || strings.HasPrefix(source, m.Mountpoint+"/") {
			if len(m.Mountpoint) >= bestLen {
				bestLen = len(m.Mountpoint)
				rel := strings.TrimPrefix(source, m.Mountpoint)
				entry.Root = strings.TrimSuffix(m.Root, "/") + rel
				entry.FSType = m.FSType
				entry.Source = m.Source
			}
		}
	}
	f.mounts = append(f.mounts, entry)
	return entry, nil
}

func (f *fakeMounter) Unmount(target string) error {
	if f.unmountErr != nil {
		return f.unmountErr
	}
	for i := len(f.mounts) - 1; i >= 0; i-- {
		if f.mounts[i].Mountpoint == target {
			f.mounts = append(f.mounts[:i], f.mounts[i+1:]...)
			return nil
		}
	}
	return errors.New("not mounted")
}

func newTestManager(m *fakeMounter) (*profileDataManager, afero.Fs) {
	fs := afero.NewMemMapFs()
	return &profileDataManager{
		fs:     fs,
		m:      m,
		ledger: loadMountLedger(fs, mountLedgerPath),
	}, fs
}

func writeDeviceBin(t *testing.T, fs afero.Fs, dev uint32) {
	t.Helper()
	data := make([]byte, 4)
	binary.LittleEndian.PutUint32(data, dev)
	require.NoError(t, afero.WriteFile(fs, deviceBinPath, data, 0o644))
}

func kidA() platforms.ProfileRef {
	return platforms.ProfileRef{ID: "11111111-aaaa-bbbb-cccc-000000000001", Name: "Kid A"}
}

func kidB() platforms.ProfileRef {
	return platforms.ProfileRef{ID: "22222222-aaaa-bbbb-cccc-000000000002", Name: "Kid B"}
}

func allItems() []string {
	return []string{profileDataItemSaves, profileDataItemSavestates}
}

func allProfileItems() []string {
	return append(allItems(), profileDataItemRetroAchievements)
}

func writeRetroAchievementsConfig(t *testing.T, fs afero.Fs, path, content string) {
	t.Helper()
	require.NoError(t, fs.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, afero.WriteFile(fs, path, []byte(content), 0o644))
}

func TestProfileItemsIncludesRetroAchievements(t *testing.T) {
	t.Parallel()
	p := &Platform{}
	assert.Contains(t, p.ProfileItems(), platforms.ProfileItem{
		ID: profileDataItemRetroAchievements, Label: "RetroAchievements account",
		Owner: platforms.ProfileItemOwnerProfile,
	})
}

func TestApply_RetroAchievementsMissingIsNoOp(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, fs := newTestManager(m)

	require.NoError(t, d.apply(kidA(), []string{profileDataItemRetroAchievements}))
	assert.Empty(t, m.mounts)
	assert.Empty(t, d.ledger.entries)

	profileConfig := filepath.Join(
		misterconfig.SDRootDir, "zaparoo", "profiles", kidA().ID, retroAchievementsConfigFile,
	)
	exists, err := afero.Exists(fs, profileConfig)
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestApply_RetroAchievementsCopiesAndMountsConfig(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, fs := newTestManager(m)
	liveConfig := filepath.Join(misterconfig.SDRootDir, retroAchievementsConfigFile)
	writeRetroAchievementsConfig(t, fs, liveConfig, "username=shared\npassword=secret\n")

	require.NoError(t, d.apply(kidA(), []string{profileDataItemRetroAchievements}))

	profileConfig := filepath.Join(
		misterconfig.SDRootDir, "zaparoo", "profiles", kidA().ID, retroAchievementsConfigFile,
	)
	copied, err := afero.ReadFile(fs, profileConfig)
	require.NoError(t, err)
	assert.Equal(t, "username=shared\npassword=secret\n", string(copied))

	stack := mountsAt(m.mounts, liveConfig)
	require.Len(t, stack, 1)
	assert.Equal(t, profileConfig, stack[0].Root)
	require.Len(t, d.ledger.entries, 1)
	assert.Equal(t, profileDataItemRetroAchievements, d.ledger.entries[0].Item)

	binds := m.binds
	require.NoError(t, d.apply(kidA(), []string{profileDataItemRetroAchievements}))
	assert.Equal(t, binds, m.binds, "same profile must not churn config mount")

	require.NoError(t, d.apply(platforms.ProfileRef{}, []string{profileDataItemRetroAchievements}))
	assert.Empty(t, mountsAt(m.mounts, liveConfig))
	assert.Empty(t, d.ledger.entries)
}

func TestApply_RetroAchievementsSwitchesExistingProfileConfigs(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, fs := newTestManager(m)
	liveConfig := filepath.Join(misterconfig.SDRootDir, retroAchievementsConfigFile)
	writeRetroAchievementsConfig(t, fs, liveConfig, "username=shared\n")
	profileBConfig := filepath.Join(
		misterconfig.SDRootDir, "zaparoo", "profiles", kidB().ID, retroAchievementsConfigFile,
	)
	writeRetroAchievementsConfig(t, fs, profileBConfig, "username=kid-b\n")

	require.NoError(t, d.apply(kidA(), []string{profileDataItemRetroAchievements}))
	require.NoError(t, d.apply(kidB(), []string{profileDataItemRetroAchievements}))

	stack := mountsAt(m.mounts, liveConfig)
	require.Len(t, stack, 1)
	assert.Equal(t, profileBConfig, stack[0].Root)
	entry := d.ledger.find(&stack[0])
	require.NotNil(t, entry)
	assert.Equal(t, kidB().ID, entry.ProfileID)
}

func TestApply_RejectsUnknownItem(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, _ := newTestManager(m)

	err := d.apply(kidA(), []string{"../../outside"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown profile data item")
	assert.Empty(t, m.mounts)
	assert.Empty(t, d.ledger.entries)
}

// TestToMountEntries pins the projection from the shared helpers parser onto
// the local mountEntry type. The mountinfo format itself is covered in
// pkg/helpers; what matters here is that the four fields mount ownership
// decisions depend on survive the conversion intact.
func TestToMountEntries(t *testing.T) {
	t.Parallel()
	data := `21 26 179:1 / /media/fat rw,noatime - exfat /dev/mmcblk0p1 rw,iocharset=utf8
36 21 0:41 /saves /media/fat/saves rw,relatime shared:1 - cifs //10.0.0.3/MiSTer rw,username=x
40 21 179:1 /System\040Volume\040Information /media/fat/svi rw - exfat /dev/mmcblk0p1 rw
`
	entries := toMountEntries(helpers.ParseMountInfo(data))
	require.Len(t, entries, 3)
	assert.Equal(t, mountEntry{
		Root: "/", Mountpoint: "/media/fat", FSType: "exfat", Source: "/dev/mmcblk0p1",
	}, entries[0])
	assert.Equal(t, mountEntry{
		Root: "/saves", Mountpoint: "/media/fat/saves", FSType: "cifs", Source: "//10.0.0.3/MiSTer",
	}, entries[1])
	assert.Equal(t, "/System Volume Information", entries[2].Root, "octal escapes decoded")
}

func TestResolveStorageRoot(t *testing.T) {
	t.Parallel()

	t.Run("no device.bin means SD", func(t *testing.T) {
		t.Parallel()
		d, _ := newTestManager(&fakeMounter{})
		root, err := d.resolveStorageRoot(nil)
		require.NoError(t, err)
		assert.Equal(t, "/media/fat", root)
	})

	t.Run("device.bin zero means SD", func(t *testing.T) {
		t.Parallel()
		d, fs := newTestManager(&fakeMounter{})
		writeDeviceBin(t, fs, 0)
		root, err := d.resolveStorageRoot(nil)
		require.NoError(t, err)
		assert.Equal(t, "/media/fat", root)
	})

	t.Run("USB root picks first mounted non-ext drive", func(t *testing.T) {
		t.Parallel()
		d, fs := newTestManager(&fakeMounter{})
		writeDeviceBin(t, fs, 1)
		mounts := []mountEntry{
			{Root: "/", Mountpoint: "/media/usb0", FSType: "ext4", Source: "/dev/sda1"},
			{Root: "/", Mountpoint: "/media/usb1", FSType: "vfat", Source: "/dev/sdb1"},
		}
		root, err := d.resolveStorageRoot(mounts)
		require.NoError(t, err)
		// usb0 is skipped: main's isPathMounted treats ext-formatted drives
		// as not-a-storage-root.
		assert.Equal(t, "/media/usb1", root)
	})

	t.Run("USB root with no drive is unavailable", func(t *testing.T) {
		t.Parallel()
		d, fs := newTestManager(&fakeMounter{})
		writeDeviceBin(t, fs, 1)
		_, err := d.resolveStorageRoot(nil)
		require.ErrorIs(t, err, platforms.ErrProfileDataUnavailable)
	})
}

func TestApply_SDPlainDir(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, fs := newTestManager(m)

	require.NoError(t, d.apply(kidA(), allItems()))

	// Both items bind their pool dirs over the live dirs.
	mediaRoot := filepath.Join(string(filepath.Separator), "media", "fat")
	liveSaves := filepath.Join(mediaRoot, "saves")
	liveStates := filepath.Join(mediaRoot, "savestates")
	poolDir := filepath.Join(mediaRoot, "zaparoo", "profiles", kidA().ID)
	saves := mountsAt(m.mounts, liveSaves)
	require.Len(t, saves, 1)
	assert.Equal(t, filepath.Join(poolDir, "saves"), saves[0].Root)
	states := mountsAt(m.mounts, liveStates)
	require.Len(t, states, 1)

	// Pool dirs and the human-readable label exist.
	name, err := afero.ReadFile(fs, filepath.Join(poolDir, "name.txt"))
	require.NoError(t, err)
	assert.Equal(t, "Kid A\n", string(name))
	exists, err := afero.DirExists(fs, filepath.Join(poolDir, "saves"))
	require.NoError(t, err)
	assert.True(t, exists)

	// Idempotent: reapplying the same profile does not churn mounts.
	binds := m.binds
	require.NoError(t, d.apply(kidA(), allItems()))
	assert.Equal(t, binds, m.binds)
	assert.Len(t, mountsAt(m.mounts, liveSaves), 1)

	// Deactivating removes our binds and only ours.
	require.NoError(t, d.apply(platforms.ProfileRef{}, allItems()))
	assert.Empty(t, mountsAt(m.mounts, liveSaves))
	assert.Empty(t, mountsAt(m.mounts, liveStates))
	assert.Empty(t, d.ledger.entries)
}

func TestApply_SwitchBetweenProfiles(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, _ := newTestManager(m)

	require.NoError(t, d.apply(kidA(), allItems()))
	require.NoError(t, d.apply(kidB(), allItems()))

	saves := mountsAt(m.mounts, "/media/fat/saves")
	require.Len(t, saves, 1, "old profile's bind is removed, not stacked under")
	assert.Contains(t, saves[0].Root, kidB().ID)
}

func TestApply_PreparationFailureLeavesPreviousProfileUntouched(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, _ := newTestManager(m)

	require.NoError(t, d.apply(kidA(), allItems()))
	bindsBefore := m.binds
	d.fs = failMkdirFS{Fs: d.fs, path: filepath.Join(kidB().ID, profileDataItemSavestates)}

	err := d.apply(kidB(), allItems())
	require.Error(t, err)
	assert.Equal(t, bindsBefore, m.binds, "preparation failure must not change mounts")
	for _, item := range allItems() {
		stack := mountsAt(m.mounts, filepath.Join(misterconfig.SDRootDir, item))
		require.Len(t, stack, 1)
		assert.Contains(t, stack[0].Root, kidA().ID)
	}
}

func TestApply_SecondItemFailureRestoresPreviousProfile(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, _ := newTestManager(m)

	require.NoError(t, d.apply(kidA(), allItems()))
	// Kid B's saves bind succeeds, then its savestates bind fails. Both
	// items must return to Kid A before ApplyProfile reports the failure.
	m.bindErr = errors.New("mount: I/O error")
	m.failBindAtTry = m.bindAttempts + 2

	err := d.apply(kidB(), allItems())
	require.Error(t, err)

	for _, item := range allItems() {
		stack := mountsAt(m.mounts, filepath.Join(misterconfig.SDRootDir, item))
		require.Len(t, stack, 1)
		assert.Contains(t, stack[0].Root, kidA().ID, "%s should be restored to Kid A", item)
	}
	require.Len(t, d.ledger.entries, 2)
	for _, entry := range d.ledger.entries {
		assert.Equal(t, kidA().ID, entry.ProfileID)
	}
}

func TestApply_RetroAchievementsBindFailureRestoresPreviousProfile(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, fs := newTestManager(m)
	liveConfig := filepath.Join(misterconfig.SDRootDir, retroAchievementsConfigFile)
	writeRetroAchievementsConfig(t, fs, liveConfig, "username=shared\n")

	require.NoError(t, d.apply(kidA(), allProfileItems()))
	m.bindErr = errors.New("mount: I/O error")
	m.failBindAtTry = m.bindAttempts + 3

	err := d.apply(kidB(), allProfileItems())
	require.Error(t, err)

	for _, item := range []string{profileDataItemSaves, profileDataItemSavestates} {
		stack := mountsAt(m.mounts, filepath.Join(misterconfig.SDRootDir, item))
		require.Len(t, stack, 1)
		assert.Contains(t, stack[0].Root, kidA().ID)
	}
	configStack := mountsAt(m.mounts, liveConfig)
	require.Len(t, configStack, 1)
	assert.Contains(t, configStack[0].Root, kidA().ID)
	require.Len(t, d.ledger.entries, 3)
	for _, entry := range d.ledger.entries {
		assert.Equal(t, kidA().ID, entry.ProfileID)
	}
}

func TestApply_LedgerFailureRollsBackNewBind(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, fs := newTestManager(m)
	// Pool creation remains writable, but durable ownership recording does
	// not. Apply must remove the already-created bind before returning.
	d.ledger.fs = afero.NewReadOnlyFs(fs)

	err := d.apply(kidA(), []string{profileDataItemSaves})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to record profile bind")
	assert.Empty(t, mountsAt(m.mounts, "/media/fat/saves"))
	assert.Empty(t, d.ledger.entries)
}

func TestApply_LedgerAndUnmountFailureDropsOwnership(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{unmountErr: errors.New("injected unmount failure")}
	d, fs := newTestManager(m)
	d.ledger.fs = afero.NewReadOnlyFs(fs)

	err := d.apply(kidA(), []string{profileDataItemSaves})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to record profile bind")
	assert.Contains(t, err.Error(), "injected unmount failure")
	assert.Empty(t, d.ledger.entries, "failed bind must not remain owned in memory")
}

func TestApply_USBRoot(t *testing.T) {
	t.Parallel()
	root := string(filepath.Separator)
	usbRoot := filepath.Join(mediaRootPath, "usb0")
	deviceSource := filepath.Join(root, "dev", "sda1")
	m := &fakeMounter{mounts: []mountEntry{
		{Root: root, Mountpoint: usbRoot, FSType: "vfat", Source: deviceSource},
	}}
	d, fs := newTestManager(m)
	writeDeviceBin(t, fs, 1)
	liveConfig := filepath.Join(misterconfig.SDRootDir, retroAchievementsConfigFile)
	writeRetroAchievementsConfig(t, fs, liveConfig, "username=shared\n")

	require.NoError(t, d.apply(kidA(), allProfileItems()))

	// Save targets and pools follow the USB storage root.
	saves := mountsAt(m.mounts, filepath.Join(usbRoot, profileDataItemSaves))
	require.Len(t, saves, 1)
	assert.Equal(t, filepath.Join(
		root, "zaparoo", "profiles", kidA().ID, profileDataItemSaves,
	), saves[0].Root)
	assert.Equal(t, deviceSource, saves[0].Source)
	assert.Empty(t, mountsAt(m.mounts, filepath.Join(misterconfig.SDRootDir, profileDataItemSaves)))

	// odelot's Main hardcodes its config on the SD root, independent of
	// main's selected save storage root.
	configMounts := mountsAt(m.mounts, liveConfig)
	require.Len(t, configMounts, 1)
	assert.Equal(t, filepath.Join(
		misterconfig.SDRootDir, "zaparoo", "profiles", kidA().ID, retroAchievementsConfigFile,
	), configMounts[0].Root)
	assert.Empty(t, mountsAt(m.mounts, filepath.Join(usbRoot, retroAchievementsConfigFile)))
}

func TestApply_NASSavesStackOnForeignMount(t *testing.T) {
	t.Parallel()
	// A cifs saves mount (RetroNAS-style) already owns the target.
	nas := mountEntry{
		Root: "/saves", Mountpoint: "/media/fat/saves",
		FSType: "cifs", Source: "//10.0.0.3/MiSTer",
	}
	m := &fakeMounter{mounts: []mountEntry{nas}}
	d, fs := newTestManager(m)

	require.NoError(t, d.apply(kidA(), []string{profileDataItemSaves}))

	stack := mountsAt(m.mounts, "/media/fat/saves")
	require.Len(t, stack, 2, "our bind stacks on top; the NAS mount is untouched")
	assert.Equal(t, nas, stack[0])
	// The pool lives inside the share, so saves stay on the NAS.
	assert.Equal(t, "cifs", stack[1].FSType)
	assert.Equal(t, "//10.0.0.3/MiSTer", stack[1].Source)
	assert.Equal(t, "/saves/"+nasPoolDirName+"/"+kidA().ID+"/saves", stack[1].Root)

	// The pool directory was created through the (still-mounted) share.
	exists, err := afero.DirExists(fs,
		"/media/fat/saves/"+nasPoolDirName+"/"+kidA().ID+"/saves")
	require.NoError(t, err)
	assert.True(t, exists)

	// Deactivating removes only our layer; the NAS mount remains.
	require.NoError(t, d.apply(platforms.ProfileRef{}, []string{profileDataItemSaves}))
	stack = mountsAt(m.mounts, "/media/fat/saves")
	require.Len(t, stack, 1)
	assert.Equal(t, nas, stack[0])
}

func TestApply_ForeignMountLandsOnTopOfOurs(t *testing.T) {
	t.Parallel()
	// Our bind is active, then a late cifs boot script mounts the NAS
	// share on top of it (mount order decides visibility).
	m := &fakeMounter{}
	d, _ := newTestManager(m)
	require.NoError(t, d.apply(kidA(), []string{profileDataItemSaves}))

	nas := mountEntry{
		Root: "/saves", Mountpoint: "/media/fat/saves",
		FSType: "cifs", Source: "//10.0.0.3/MiSTer",
	}
	m.mounts = append(m.mounts, nas)

	// Reconcile re-stacks a fresh bind sourced inside the NAS mount; the
	// buried old bind and the NAS mount are both left alone.
	require.NoError(t, d.apply(kidA(), []string{profileDataItemSaves}))
	stack := mountsAt(m.mounts, "/media/fat/saves")
	require.Len(t, stack, 3)
	assert.Equal(t, "cifs", stack[2].FSType)
	assert.Equal(t, "/saves/"+nasPoolDirName+"/"+kidA().ID+"/saves", stack[2].Root)
}

func TestApply_SharedNeverTouchesForeignMounts(t *testing.T) {
	t.Parallel()
	nas := mountEntry{
		Root: "/saves", Mountpoint: "/media/fat/saves",
		FSType: "cifs", Source: "//10.0.0.3/MiSTer",
	}
	m := &fakeMounter{mounts: []mountEntry{nas}}
	d, _ := newTestManager(m)

	require.NoError(t, d.apply(platforms.ProfileRef{}, []string{profileDataItemSaves}))
	stack := mountsAt(m.mounts, "/media/fat/saves")
	require.Len(t, stack, 1, "shared profile leaves the user's NAS mount in place")
	assert.Equal(t, nas, stack[0])
}

func TestApply_BindFailureReportsError(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{bindErr: errors.New("mount: permission denied")}
	d, _ := newTestManager(m)

	err := d.apply(kidA(), []string{profileDataItemSaves})
	require.Error(t, err)
	assert.NotErrorIs(t, err, platforms.ErrProfileDataUnavailable)
}

func TestApply_ReadOnlyShareIsUnavailable(t *testing.T) {
	t.Parallel()
	nas := mountEntry{
		Root: "/saves", Mountpoint: "/media/fat/saves",
		FSType: "cifs", Source: "//10.0.0.3/MiSTer",
	}
	m := &fakeMounter{mounts: []mountEntry{nas}}
	fs := afero.NewMemMapFs()
	d := &profileDataManager{
		fs:     afero.NewReadOnlyFs(fs),
		m:      m,
		ledger: &mountLedger{fs: fs, path: mountLedgerPath},
	}

	err := d.apply(kidA(), []string{profileDataItemSaves})
	require.ErrorIs(t, err, platforms.ErrProfileDataUnavailable,
		"a share we cannot write to makes the swap unavailable, not broken")
	assert.Len(t, mountsAt(m.mounts, "/media/fat/saves"), 1, "no bind was attempted")
}

func TestLedger_PersistsAcrossReload(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, fs := newTestManager(m)
	require.NoError(t, d.apply(kidA(), []string{profileDataItemSaves}))

	// A restarted service (fresh manager, same tmpfs) still owns its bind
	// and can cleanly deactivate it.
	d2 := &profileDataManager{fs: fs, m: m, ledger: loadMountLedger(fs, mountLedgerPath)}
	require.Len(t, d2.ledger.entries, 1)
	require.NoError(t, d2.apply(platforms.ProfileRef{}, []string{profileDataItemSaves}))
	assert.Empty(t, mountsAt(m.mounts, "/media/fat/saves"))
}

func TestLedger_PrunesVanishedMounts(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, _ := newTestManager(m)
	require.NoError(t, d.apply(kidA(), []string{profileDataItemSaves}))

	// Someone manually unmounted our bind behind our back.
	require.NoError(t, m.Unmount("/media/fat/saves"))
	require.NoError(t, d.apply(kidA(), []string{profileDataItemSaves}))

	require.Len(t, d.ledger.entries, 1, "stale entry pruned, fresh bind recorded")
	assert.Len(t, mountsAt(m.mounts, "/media/fat/saves"), 1)
}

// exfatCaseMounter reports mount points the way mountinfo does on exFAT: with
// the casing of the directory, not the casing the caller mounted on.
type exfatCaseMounter struct {
	*fakeMounter
}

func (m exfatCaseMounter) BindMount(source, target string) (mountEntry, error) {
	entry, err := m.fakeMounter.BindMount(source, target)
	if err != nil {
		return mountEntry{}, err
	}
	entry.Mountpoint = filepath.ToSlash(filepath.Join(filepath.Dir(target), "Saves"))
	m.mounts[len(m.mounts)-1] = entry
	return entry, nil
}

func (m exfatCaseMounter) Unmount(target string) error {
	for i := len(m.mounts) - 1; i >= 0; i-- {
		if sameMountPath(m.mounts[i].Mountpoint, target) {
			return m.fakeMounter.Unmount(m.mounts[i].Mountpoint)
		}
	}
	return m.fakeMounter.Unmount(target)
}

func TestApply_DirectoryCasingDiffersFromTarget(t *testing.T) {
	t.Parallel()
	m := &fakeMounter{}
	d, _ := newTestManager(m)
	d.m = exfatCaseMounter{fakeMounter: m}

	require.NoError(t, d.apply(kidA(), []string{profileDataItemSaves}))
	require.NoError(t, d.apply(kidA(), []string{profileDataItemSaves}))
	assert.Equal(t, 1, m.binds, "the existing bind must be recognized as ours")

	require.NoError(t, d.apply(kidB(), []string{profileDataItemSaves}))
	require.Len(t, m.mounts, 1, "the previous profile's bind must be replaced, not stacked")
	assert.Contains(t, m.mounts[0].Root, kidB().ID)

	require.NoError(t, d.apply(platforms.ProfileRef{}, []string{profileDataItemSaves}))
	assert.Empty(t, m.mounts)
	assert.Empty(t, d.ledger.entries)
}
