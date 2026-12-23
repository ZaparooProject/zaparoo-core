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

	gozapscript "github.com/ZaparooProject/go-zapscript"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/rs/zerolog/log"
)

const (
	hookOnClientConnect    = "on_client_connect"
	hookOnClientDisconnect = "on_client_disconnect"
)

// clientHookQueueSize bounds the client hook runs waiting behind a slow one.
const clientHookQueueSize = 64

type clientHookRun struct {
	name   string
	script string
	client gozapscript.ExprEnvClient
}

// clientHooks runs on_client_connect and on_client_disconnect. The API reports
// sessions from its own goroutines and must not wait on a script, so runs
// queue to one worker, which also keeps a client's connect ahead of its
// disconnect.
type clientHooks struct {
	svc  *ServiceContext
	runs chan clientHookRun
}

var _ api.ClientEvents = (*clientHooks)(nil)

func newClientHooks(svc *ServiceContext) *clientHooks {
	return &clientHooks{svc: svc, runs: make(chan clientHookRun, clientHookQueueSize)}
}

func (h *clientHooks) ClientConnected(info api.ClientInfo) {
	h.enqueue(hookOnClientConnect, h.svc.Config.ServiceOnClientConnect(), info)
}

func (h *clientHooks) ClientDisconnected(info api.ClientInfo) {
	h.enqueue(hookOnClientDisconnect, h.svc.Config.ServiceOnClientDisconnect(), info)
}

// enqueue queues a run of the configured hook. Once Core is stopping it
// queues nothing: every session closes then, and none of those disconnects
// means a client went away.
func (h *clientHooks) enqueue(name, script string, info api.ClientInfo) {
	if script == "" || h.svc.State.GetContext().Err() != nil {
		return
	}
	run := clientHookRun{
		name:   name,
		script: script,
		client: gozapscript.ExprEnvClient{Name: info.Name, Version: info.Version, Local: info.Local},
	}
	select {
	case h.runs <- run:
	default:
		log.Warn().Str("hook", name).Str("client", info.Name).Msg("client hook queue full, skipping run")
	}
}

// run works the queue until ctx ends.
func (h *clientHooks) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case run := <-h.runs:
			if ctx.Err() != nil {
				return
			}
			h.runOne(run)
		}
	}
}

func (h *clientHooks) runOne(run clientHookRun) {
	log.Debug().Str("hook", run.name).Str("client", run.client.Name).
		Str("version", run.client.Version).Bool("local", run.client.Local).Msg("client hook")
	env := zapscript.GetExprEnv(h.svc.Platform, h.svc.Config, h.svc.State, nil, nil)
	env.Hook = gozapscript.ExprEnvHook{Name: run.name}
	env.Client = run.client
	if err := runStandaloneHook(h.svc, run.name, run.script, &env); err != nil {
		logHookError(err, run.name)
	}
}
