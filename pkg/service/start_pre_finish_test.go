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
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/internal/crashdump"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/readers"
	testhelpers "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/helpers"
	testmocks "github.com/ZaparooProject/zaparoo-core/v2/pkg/testing/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// finishingPlatform is a platform whose StartPre leaves work for
// FinishStartPre.
type finishingPlatform struct {
	*testmocks.MockPlatform
	finish      func() error
	finishCalls atomic.Int32
}

func (p *finishingPlatform) FinishStartPre() error {
	p.finishCalls.Add(1)
	return p.finish()
}

func newFinishingPlatform(t *testing.T, root string, cfg *config.Instance) *finishingPlatform {
	t.Helper()
	mockPlatform := testmocks.NewMockPlatform()
	mockPlatform.On("ID").Return("mock-platform")
	mockPlatform.On("Settings").Return(platforms.Settings{
		ConfigDir: root,
		DataDir:   root,
		LogDir:    root,
		TempDir:   root,
	})
	mockPlatform.On("RootDirs", mock.AnythingOfType("*config.Instance")).Return([]string{root})
	mockPlatform.On("SupportedReaders", mock.AnythingOfType("*config.Instance")).Return([]readers.Reader{})
	mockPlatform.On("Launchers", mock.AnythingOfType("*config.Instance")).Return([]platforms.Launcher{})
	mockPlatform.On("ManagedByPackageManager").Return(false)
	mockPlatform.On("StartPre", cfg).Return(nil)
	mockPlatform.On("Stop").Return(nil).Maybe()
	return &finishingPlatform{MockPlatform: mockPlatform}
}

// The work StartPre leaves running overlaps opening the databases, and has to
// be finished before anything else can use the platform.
func TestStart_FinishesStartPreOnceTheDatabasesAreOpen(t *testing.T) {
	port := freePort(t)
	root := t.TempDir()
	cfg, err := testhelpers.NewTestConfigWithListenAndPort(nil, root, "127.0.0.1", port)
	require.NoError(t, err)
	cfg.SetUpdateCheck(false)

	pl := newFinishingPlatform(t, root, cfg)
	pl.finish = func() error {
		for _, name := range []string{config.UserDbFile, config.MediaDbFile} {
			if _, statErr := os.Stat(filepath.Join(root, name)); statErr != nil {
				return fmt.Errorf("finished before %s was open: %w", name, statErr)
			}
		}
		return nil
	}
	pl.On("StartPost",
		mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything,
	).Run(func(mock.Arguments) {
		assert.Equal(t, int32(1), pl.finishCalls.Load(), "StartPost runs after StartPre is finished")
	}).Return(nil).Maybe()

	t.Cleanup(crashdump.Stop)
	svcResult, startErr := Start(pl, cfg)
	require.NoError(t, startErr)
	require.NotNil(t, svcResult)
	t.Cleanup(func() { assert.NoError(t, svcResult.Stop()) })
	assert.Equal(t, int32(1), pl.finishCalls.Load())
}

// A failure in the finished half of StartPre ends startup as a StartPre
// failure does, and gives the port back.
func TestStart_FinishStartPreFailureEndsStartup(t *testing.T) {
	port := freePort(t)
	root := t.TempDir()
	cfg, err := testhelpers.NewTestConfigWithListenAndPort(nil, root, "127.0.0.1", port)
	require.NoError(t, err)
	cfg.SetUpdateCheck(false)

	pl := newFinishingPlatform(t, root, cfg)
	pl.finish = func() error { return errors.New("no uinput device") }

	t.Cleanup(crashdump.Stop)
	svcResult, startErr := Start(pl, cfg)
	require.Error(t, startErr)
	assert.Nil(t, svcResult)
	assert.Contains(t, startErr.Error(), "no uinput device")
	pl.AssertCalled(t, "Stop")

	listener, err := (&net.ListenConfig{}).Listen(
		context.Background(), "tcp", fmt.Sprintf("127.0.0.1:%d", port),
	)
	require.NoError(t, err, "exiting has to release the port for the next attempt")
	require.NoError(t, listener.Close())
}
