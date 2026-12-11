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

package groovyproxy

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/rs/zerolog/log"
	"golang.org/x/text/unicode/norm"
)

func Start(
	cfg *config.Instance,
	st *state.State,
	itq chan<- *tokens.Token,
) {
	// Get from server later
	ctx := st.GetContext()

	coreGMCHost := "127.0.0.1"
	coreGMCPort := 32105
	proxyGMCPort := cfg.GmcProxyPort()
	beaconInterval := cfg.GmcProxyBeaconInterval()

	// Setup socket core->beacon send and GMC receipt
	lc := &net.ListenConfig{}
	coreConn, err := lc.ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		log.Error().Err(err).Msg("error creating GMC Groovy Core listener socket, aborting GMC Proxy")
		return
	}
	var proxyConn net.PacketConn
	var readerWG sync.WaitGroup
	var beaconTicker *time.Ticker
	defer func() {
		if beaconTicker != nil {
			beaconTicker.Stop()
		}
		if closeErr := coreConn.Close(); closeErr != nil {
			log.Error().Err(closeErr).Msg("error closing core connection")
		}
		if proxyConn != nil {
			if closeErr := proxyConn.Close(); closeErr != nil {
				log.Error().Err(closeErr).Msg("error closing proxy connection")
			}
		}
		readerWG.Wait()
	}()

	// Allow external GMC command runners to beacon to this proxy for forwarding
	proxyConn, err = lc.ListenPacket(ctx, "udp4", fmt.Sprintf(":%v", proxyGMCPort))
	if err != nil {
		log.Error().Err(err).Msg("error creating GMC Proxy listener socket, aborting GMC Proxy")
		return
	}

	// This address is used to send beacons to the Groovy Core
	coreAddr, err := net.ResolveUDPAddr("udp4", fmt.Sprintf("%v:%v", coreGMCHost, coreGMCPort))
	if err != nil {
		log.Error().Err(err).Msg("error resolving Groovy Core GMC network address, aborting GMC Proxy")
		return
	}

	// This address is replaced on the fly as messages are received for forwarding
	var proxyAddr *net.Addr
	proxyAddrChan := make(chan net.Addr)
	// Listen for Proxy Server Beacons to get proxyAddr for forwarding
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		defer close(proxyAddrChan)
		for {
			select {
			case <-ctx.Done():
				return
			default:
				buf := make([]byte, 1024)
				_, addr, readErr := proxyConn.ReadFrom(buf)
				if errors.Is(readErr, net.ErrClosed) {
					return
				}
				if readErr != nil {
					log.Warn().Err(readErr).Msg("error reading GMC proxy beacon")
					continue
				}
				if addr == nil {
					log.Warn().Msg("GMC proxy beacon missing source address")
					continue
				}
				select {
				case proxyAddrChan <- addr:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	// Listen for Core GMC commands
	gmcChan := make(chan []byte)
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		defer close(gmcChan)
		for {
			select {
			case <-ctx.Done():
				return
			default:
				buf := make([]byte, 1024)
				rlen, _, readErr := coreConn.ReadFrom(buf)
				if errors.Is(readErr, net.ErrClosed) {
					return
				}
				if readErr != nil {
					log.Warn().Err(readErr).Msg("error reading GMC command packet from Groovy core")
					continue
				}
				if rlen == 0 {
					continue
				}
				select {
				case gmcChan <- buf[:rlen]:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	freq, parseErr := time.ParseDuration(beaconInterval)
	if parseErr != nil || freq <= 0 {
		log.Warn().
			Err(parseErr).
			Str("interval", beaconInterval).
			Msg("invalid GMC proxy beacon interval, using default")
		freq, parseErr = time.ParseDuration(config.DefaultGmcProxyBeaconInterval)
		if parseErr != nil || freq <= 0 {
			log.Error().
				Err(parseErr).
				Str("interval", config.DefaultGmcProxyBeaconInterval).
				Msg("invalid default GMC proxy beacon interval, aborting GMC Proxy")
			return
		}
	}
	beaconTicker = time.NewTicker(freq)
	for {
		select {
		case <-beaconTicker.C:
			_, writeErr := coreConn.WriteTo([]byte{0}, coreAddr)
			if writeErr != nil {
				log.Warn().Err(writeErr).Msg("error sending GMC beacon to Groovy core")
			}
		case addr, ok := <-proxyAddrChan:
			if !ok {
				return
			}
			proxyAddr = &addr
		case gmcBytes, ok := <-gmcChan:
			if !ok {
				return
			}
			log.Debug().Msg("Receieved GMC Load Event")
			// **local: can prefix any valid Zapscript to run locally without proxy
			switch {
			case bytes.HasPrefix(gmcBytes, []byte("zapscript:")):
				log.Debug().Msg("GMC Execute is Zapscript Format, running as Token")
				text := string(gmcBytes[10:])
				t := tokens.Token{
					Text:     norm.NFC.String(text),
					ScanTime: time.Now(),
					Source:   tokens.SourceGMC,
				}
				st.SetActiveCard(t)
				select {
				case itq <- &t:
				case <-ctx.Done():
					return
				}
			case proxyAddr != nil:
				_, writeErr := proxyConn.WriteTo(gmcBytes, *proxyAddr)
				if writeErr != nil {
					log.Warn().Err(writeErr).Msg("error forwarding GMC from Groovy core to proxy")
				}
			default:
				log.Warn().Int("packet_length", len(gmcBytes)).Msg("no GMC proxy address available, skipping forward")
			}
		case <-ctx.Done():
			log.Debug().Msg("Closing GMC Proxy via context cancellation")
			return
		}
	}
}
