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
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playlists"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/profiles"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/scantest"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/simfixtures"
	uievents "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/events"
	"github.com/jonboulle/clockwork"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/mock"
)

// misterBenchRoots are MiSTer's games folders in the order it searches them
// (pkg/platforms/mister/config), relative to the benchmark's root. On a
// typical MiSTer only the SD card's folders exist.
var misterBenchRoots = []string{
	"media/fat/_Homebrew",
	"media/usb0/games", "media/usb0",
	"media/usb1/games", "media/usb1",
	"media/usb2/games", "media/usb2",
	"media/usb3/games", "media/usb3",
	"media/usb4/games", "media/usb4",
	"media/usb5/games", "media/usb5",
	"media/network/games", "media/network",
	"media/fat/cifs/games", "media/fat/cifs",
	"media/fat/games", "media/fat",
}

// pipelinePlatform is a mock platform that answers the calls on the scan
// path directly, so the benchmark measures Core rather than testify.
type pipelinePlatform struct {
	*mocks.MockPlatform
	launched  chan string
	settings  platforms.Settings
	roots     []string
	launchers []platforms.Launcher
}

func (*pipelinePlatform) ID() string { return "bench-platform" }

func (p *pipelinePlatform) RootDirs(*config.Instance) []string { return p.roots }

func (p *pipelinePlatform) Settings() platforms.Settings { return p.settings }

func (p *pipelinePlatform) Launchers(*config.Instance) []platforms.Launcher { return p.launchers }

func (*pipelinePlatform) LookupMapping(*tokens.Token) (string, bool) { return "", false }

func (*pipelinePlatform) ScanHook(*tokens.Token) error { return nil }

func (p *pipelinePlatform) LaunchMedia(
	_ *config.Instance, path string, _ *platforms.Launcher, _ *database.Database, _ *platforms.LaunchOptions,
) error {
	p.launched <- path
	return nil
}

// quietPlayer and quietUserDB answer the calls every scan makes directly,
// so the benchmark does not time testify formatting a sound's bytes.
type quietPlayer struct{ *mocks.MockPlayer }

func (quietPlayer) PlayBytes([]byte) error { return nil }

func (quietPlayer) PlayFile(string) error { return nil }

type quietUserDB struct{ *testhelpers.MockUserDBI }

func (quietUserDB) GetEnabledMappings() ([]database.Mapping, error) { return nil, nil }

func (quietUserDB) AddHistory(*database.HistoryEntry) error { return nil }

// scanPipelineEnv runs the reader manager and token worker over a real
// MediaDB and a MiSTer-shaped games tree on disk.
type scanPipelineEnv struct {
	scanQueue chan readers.Scan
	launched  chan string
	gamesDir  string
	files     []string
}

// setupScanPipelineBench lays out a MiSTer-like tree of games folders under a
// temporary directory, with n NES files indexed in a real MediaDB, and starts
// the reader manager and the token worker. The tree is on the real
// filesystem, so the lookups a launch makes cost what they cost on disk; run
// it with TMPDIR on a small directory (such as /var/tmp) so listing the
// temporary directory's parents does not swamp the result.
func setupScanPipelineBench(b *testing.B, n int) *scanPipelineEnv {
	b.Helper()
	// Core logs at info unless debug logging is on.
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	b.Cleanup(func() { zerolog.SetGlobalLevel(level) })

	base := b.TempDir()
	fat := filepath.Join(base, "media", "fat")
	gamesDir := filepath.Join(fat, "games", "NES")
	if err := os.MkdirAll(gamesDir, 0o750); err != nil {
		b.Fatal(err)
	}
	// The SD card holds other systems' folders and MiSTer's own, so its
	// listings are not trivially short.
	for i := range 60 {
		if err := os.MkdirAll(filepath.Join(fat, "games", fmt.Sprintf("System%02d", i)), 0o750); err != nil {
			b.Fatal(err)
		}
	}
	for _, dir := range []string{
		"_Arcade", "_Computer", "_Console", "_Other", "_Utility", "config", "linux",
		"saves", "savestates", "screenshots", "Scripts", "zaparoo",
	} {
		if err := os.MkdirAll(filepath.Join(fat, dir), 0o750); err != nil {
			b.Fatal(err)
		}
	}

	names := simfixtures.BenchFilenames(n)
	files := make([]string, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		file := filepath.Join(gamesDir, filepath.Base(name))
		if _, dup := seen[file]; dup {
			continue
		}
		seen[file] = struct{}{}
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			b.Fatal(err)
		}
		files = append(files, file)
	}

	mediaDB, mediaCleanup := testhelpers.NewInMemoryMediaDB(b)
	b.Cleanup(mediaCleanup)
	scantest.IndexMediaPaths(b, mediaDB, "NES", files...)
	if err := mediaDB.RebuildSlugSearchCache(); err != nil {
		b.Fatal(err)
	}

	userDB := testhelpers.NewMockUserDBI()
	userDB.On("GetEnabledMappings").Return([]database.Mapping{}, nil).Maybe()
	userDB.On("GetZapLinkHost", mock.Anything).Return(false, false, nil).Maybe()
	userDB.On("GetSupportedZapLinkHosts").Return([]string{}, nil).Maybe()
	userDB.On("AddHistory", mock.Anything).Return(nil).Maybe()
	db := &database.Database{UserDB: quietUserDB{MockUserDBI: userDB}, MediaDB: mediaDB}

	cfg, err := testhelpers.NewTestConfig(nil, b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	cfg.SetScanMode(config.ScanModeTap)
	cfg.SetAudioFeedback(true)

	roots := make([]string, 0, len(misterBenchRoots))
	for _, root := range misterBenchRoots {
		roots = append(roots, filepath.Join(base, filepath.FromSlash(root)))
	}
	// A launcher per system, as MiSTer has, so choosing one for a path
	// costs what it does there.
	launchers := []platforms.Launcher{{
		ID:         "NES",
		SystemID:   "NES",
		Folders:    []string{"NES"},
		Extensions: []string{".nes"},
	}}
	for i, system := range systemdefs.AllSystems() {
		if system.ID == "NES" {
			continue
		}
		launchers = append(launchers, platforms.Launcher{
			ID:         system.ID,
			SystemID:   system.ID,
			Folders:    []string{system.ID},
			Extensions: []string{fmt.Sprintf(".x%03d", i)},
		})
	}
	helpers.GlobalLauncherCache.InitializeFromSlice(launchers)

	mockPlatform := mocks.NewMockPlatform()
	settings := platforms.Settings{
		DataDir: b.TempDir(), ConfigDir: b.TempDir(), TempDir: b.TempDir(), LogDir: b.TempDir(),
	}
	mockPlatform.On("Settings").Return(settings).Maybe()
	mockPlatform.On("ConsoleManager").Return(platforms.NoOpConsoleManager{}).Maybe()
	mockPlatform.SetupBasicMock()
	pl := &pipelinePlatform{
		MockPlatform: mockPlatform,
		settings:     settings,
		roots:        roots,
		launchers:    launchers,
		launched:     make(chan string, 1),
	}

	mockPlayer := mocks.NewMockPlayer()
	mockPlayer.SetupNoOpMock()
	player := quietPlayer{MockPlayer: mockPlayer}

	st, notifCh := state.NewState(pl, "bench-boot-uuid")
	st.SetRunZapScript(true)
	ui := uievents.New(clockwork.NewRealClock(), nil, func(models.UIStateResponse) {})

	scanQueue := make(chan readers.Scan)
	itq := make(chan *tokens.Token)
	lsq := make(chan softwareTokenUpdate, 16)
	svc := &ServiceContext{
		Platform:            pl,
		Config:              cfg,
		State:               st,
		DB:                  db,
		Profiles:            profiles.NewService(db, st),
		LimitsManager:       playtime.NewLimitsManager(db, pl, cfg, nil, player),
		LaunchSoftwareQueue: lsq,
		PlaylistQueue:       make(chan *playlists.Playlist, 16),
		ResolvedLaunchGuard: make(chan *resolvedLaunchConfirmation),
		ConfirmQueue:        make(chan chan error),
		UI:                  ui,
		BackgroundWG:        &sync.WaitGroup{},
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		readerManager(svc, itq, scanQueue, player, nil)
	}()
	go func() {
		defer wg.Done()
		processTokenQueue(svc, itq, player)
	}()
	done := make(chan struct{})
	go func() {
		// Nothing reads notifications or hold-owner updates in a benchmark.
		defer wg.Done()
		for {
			select {
			case <-notifCh:
			case <-lsq:
			case <-done:
				return
			}
		}
	}()
	b.Cleanup(func() {
		st.StopService()
		close(done)
		wg.Wait()
		svc.BackgroundWG.Wait()
	})

	return &scanPipelineEnv{
		scanQueue: scanQueue,
		launched:  pl.launched,
		gamesDir:  gamesDir,
		files:     files,
	}
}

// tap sends text as a scan from one reader and waits for the launch, then
// for the run to finish so the next tap does not find this launch still in
// progress. Each tap is a different card, so none is dropped as a repeat of
// the last.
func (env *scanPipelineEnv) tap(b *testing.B, i int, text string) {
	b.Helper()
	done := tokens.NewCompletion()
	env.scanQueue <- readers.Scan{
		Source:   tokens.SourceReader,
		ReaderID: "bench-reader",
		Token: &tokens.Token{
			UID:        fmt.Sprintf("04%012x", i),
			Text:       text,
			Source:     tokens.SourceReader,
			ReaderID:   "bench-reader",
			ScanTime:   time.Now(),
			Completion: done,
		},
	}
	select {
	case <-env.launched:
	case <-time.After(30 * time.Second):
		b.Fatalf("no launch for %q", text)
	}
	select {
	case err := <-done.Done():
		if err != nil {
			b.Fatalf("run for %q failed: %v", text, err)
		}
	case <-time.After(30 * time.Second):
		b.Fatalf("run for %q never finished", text)
	}
}

// titleOf is the title a bench file is indexed under.
func titleOf(file string) string {
	return strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
}

// A card written as <system>/<title>, the way the App writes a game: the
// launch looks for it as a file under every games folder first.
func BenchmarkScanPipeline_SystemTitle(b *testing.B) {
	env := setupScanPipelineBench(b, 5_000)
	text := "NES/" + titleOf(env.files[0])
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		env.tap(b, i, text)
		i++
	}
}

// A card naming its title with the @ prefix goes straight to title
// resolution.
func BenchmarkScanPipeline_AtTitle(b *testing.B) {
	env := setupScanPipelineBench(b, 5_000)
	text := "@NES/" + titleOf(env.files[0])
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		env.tap(b, i, text)
		i++
	}
}

// A card holding a path relative to the games folders.
func BenchmarkScanPipeline_RelativePath(b *testing.B) {
	env := setupScanPipelineBench(b, 5_000)
	text := "NES/" + filepath.Base(env.files[0])
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		env.tap(b, i, text)
		i++
	}
}

// A card holding an absolute path.
func BenchmarkScanPipeline_AbsolutePath(b *testing.B) {
	env := setupScanPipelineBench(b, 5_000)
	text := env.files[0]
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		env.tap(b, i, text)
		i++
	}
}
