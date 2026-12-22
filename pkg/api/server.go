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

package api

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/internal/apidiag"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/methods"
	apimiddleware "github.com/ZaparooProject/zaparoo-core/v2/pkg/api/middleware"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/permissions"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/assets"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/audio"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/bluetooth"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/hoststatus"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/syncutil"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/broker"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/discovery"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/kiosk"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/playtime"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/profiles"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/state"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/tokens"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/service/updater"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/zapscript"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/gorilla/websocket"
	"github.com/jonboulle/clockwork"
	"github.com/olahol/melody"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"golang.org/x/time/rate"
)

var allowedOrigins = []string{
	"capacitor://localhost", // iOS Capacitor v3+
	"ionic://localhost",     // iOS Capacitor v2
	"https://zaparoo.app",   // Hosted web app
	"https://localhost",     // Android
	"http://localhost",      // Fallback/development
}

const (
	websocketMaxMessageSize        = 4 * 1024 * 1024
	webSocketAuthenticationTimeout = 10 * time.Second
	maxLoggedRequestIDLen          = 128
)

var JSONRPCErrorParseError = models.ErrorObject{
	Code:    -32700,
	Message: "Parse error",
}

var JSONRPCErrorInvalidRequest = models.ErrorObject{
	Code:    -32600,
	Message: "Invalid Request",
}

var JSONRPCErrorMethodNotFound = models.ErrorObject{
	Code:    -32601,
	Message: "Method not found",
}

var JSONRPCErrorInvalidParams = models.ErrorObject{
	Code:    -32602,
	Message: "Invalid params",
}

var JSONRPCErrorInternalError = models.ErrorObject{
	Code:    -32603,
	Message: "Internal error",
}

var JSONRPCErrorServerBusy = models.ErrorObject{
	Code:    -32000,
	Message: "Server busy",
}

// Only pure disconnect failures are expected; joined storage or protocol errors
// must remain reportable even when another branch is a disconnected client.
func httpResponseWriteLogLevel(err error) zerolog.Level {
	if isHTTPClientDisconnect(err) {
		return zerolog.WarnLevel
	}
	return zerolog.ErrorLevel
}

func isHTTPClientDisconnect(err error) bool {
	if err == nil {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		children := joined.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !isHTTPClientDisconnect(child) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return isHTTPClientDisconnect(wrapped.Unwrap())
	}
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)
}

// JSONRPCErrorSessionClosed is the last thing Core sends on a Bluetooth
// session it is ending, in plaintext because the session's encryption can
// no longer be relied on. Data holds the reason. Not every Bluetooth stack
// lets Core drop the link itself, so this is how the client is told.
var JSONRPCErrorSessionClosed = models.ErrorObject{
	Code:    -32004,
	Message: "session closed",
}

// JSONRPCErrorPairingFailed is returned by the pre-auth pairing methods.
// Data holds the HTTP status the pairing endpoints would have used and its
// public message, so clients can share their handling.
var JSONRPCErrorPairingFailed = models.ErrorObject{
	Code:    -32005,
	Message: "pairing failed",
}

func newWebSocketSession() *melody.Melody {
	session := melody.New()
	session.Config.MaxMessageSize = websocketMaxMessageSize
	return session
}

func requestIDForLog(id models.RPCID) string {
	value := id.String()
	if len(value) <= maxLoggedRequestIDLen {
		return value
	}
	return value[:maxLoggedRequestIDLen-3] + "..."
}

// logSafeRequest logs a request but avoids logging sensitive or large content.
func logSafeRequest(req *models.RequestObject) {
	log.Debug().Str("method", req.Method).Str("requestId", requestIDForLog(req.ID)).Msg("received request")
}

// logSafeResponse logs a response but redacts large or binary fields. Any
// response shape that can carry base64-encoded media (image blobs, meta
// property data, screenshots, log dumps) MUST be matched explicitly here —
// the default case omits the result body entirely so a forgotten type
// cannot accidentally dump megabytes of base64 into the debug log.
func logSafeResponse(result any) {
	switch resp := result.(type) {
	case models.LogDownloadResponse:
		truncated := resp
		if len(truncated.Content) > 100 {
			truncated.Content = truncated.Content[:100] + "... [truncated " +
				strconv.Itoa(len(resp.Content)-100) + " more chars]"
		}
		log.Debug().Interface("result", truncated).Msg("sending response")
	case models.ScreenshotResponse:
		truncated := resp
		if len(truncated.Data) > 100 {
			truncated.Data = truncated.Data[:100] + "... [truncated " +
				strconv.Itoa(len(resp.Data)-100) + " more chars]"
		}
		log.Debug().Interface("result", truncated).Msg("sending response")
	case models.MediaImageResponse:
		log.Debug().
			Str("typeTag", resp.TypeTag).
			Str("contentType", resp.ContentType).
			Str("delivery", resp.Delivery).
			Int("data_len", len(resp.Data)).
			Msg("sending response")
	case models.MediaAssetResponse:
		log.Debug().
			Str("typeTag", resp.TypeTag).
			Str("contentType", resp.ContentType).
			Int64("offset", resp.Offset).
			Int64("length", resp.Length).
			Int64("size", resp.Size).
			Bool("complete", resp.Complete).
			Msg("sending response")
	case models.MediaMetaResponse:
		log.Debug().
			Str("system", resp.Media.Title.System.ID).
			Str("path", resp.Media.Path).
			Int("media_properties", len(resp.Media.Properties)).
			Int("title_properties", len(resp.Media.Title.Properties)).
			Msg("sending response")
	case models.MediaMetaBatchResponse:
		log.Debug().
			Int("items", len(resp.Items)).
			Msg("sending response: media.meta batch")
	default:
		log.Debug().Str("type", fmt.Sprintf("%T", result)).Msg("sending response")
	}
}

// RequestTracker is implemented by anything that wants to know when an API
// request starts and ends. The idle scheduler in pkg/service/idle satisfies
// it; tests can pass nil or a fake. Defined here (not in pkg/service/idle)
// so the api package doesn't need to import idle.
type RequestTracker interface {
	RequestStarted()
	RequestEnded()
}

type methodDefinition struct {
	handler       func(requests.RequestEnv) (any, error)
	legacyAllowed bool
}

type MethodMap struct {
	timeoutReporter func(apidiag.Report)
	sync.Map
}

// unauthenticatedBootstrapMethods lists JSON-RPC authentication bootstrap
// methods reachable before authentication on every platform. Transport-level
// network restrictions still apply.
//
//nolint:gochecknoglobals // immutable authentication bootstrap policy
var unauthenticatedBootstrapMethods = map[string]bool{
	models.MethodSettingsAuthClaim: true, models.MethodSettingsAuthStatus: true,
	models.MethodSettingsAuthLink: true, models.MethodSettingsAuthLinkStatus: true,
}

// legacyAllowedMethods freezes methods reachable by compatibility clients on
// approved appliance platforms. Missing and newly added methods fail closed.
//
//nolint:gochecknoglobals // immutable compatibility policy
var legacyAllowedMethods = map[string]bool{
	models.MethodLaunch: true, models.MethodRun: true, models.MethodStop: true,
	models.MethodConfirm: true, models.MethodUI: true, models.MethodUIRespond: true,
	models.MethodTokens: true, models.MethodHistory: true,
	models.MethodMedia: true, models.MethodMediaGenerate: true,
	models.MethodMediaGenerateCancel: true, models.MethodMediaGenerateResume: true,
	models.MethodMediaIndex: true, models.MethodMediaSearch: true, models.MethodMediaBrowse: true,
	models.MethodMediaBrowseIndex: true, models.MethodMediaTags: true,
	models.MethodMediaTagsUpdate: true, models.MethodMediaMetaUpdate: true,
	models.MethodMediaActive: true, models.MethodMediaActiveUpdate: true,
	models.MethodMediaCleanOrphans: true, models.MethodMediaHistory: true,
	models.MethodMediaHistoryLatest: true, models.MethodMediaHistoryTop: true,
	models.MethodMediaLookup: true, models.MethodMediaLookupCandidates: true,
	models.MethodMediaMeta: true, models.MethodMediaImage: true, models.MethodMediaAsset: true,
	models.MethodScrapers: true, models.MethodMediaScrape: true,
	models.MethodMediaScrapeStatus: true, models.MethodMediaScrapeCancel: true,
	models.MethodMediaScrapeResume: true, models.MethodMediaControl: true,
	models.MethodMediaTitleParse: true,
	models.MethodSettings:        true, models.MethodSettingsUpdate: true,
	models.MethodSettingsReload: true, models.MethodSettingsLogsDownload: true,
	models.MethodSettingsBackupStatus: true, models.MethodPlaytimeLimits: true,
	models.MethodPlaytimeLimitsUpdate: true, models.MethodPlaytime: true,
	models.MethodSystems: true, models.MethodLaunchers: true, models.MethodLaunchersRefresh: true,
	models.MethodMappings: true, models.MethodMappingsNew: true,
	models.MethodMappingsDelete: true, models.MethodMappingsUpdate: true,
	models.MethodMappingsReload: true,
	models.MethodReaders:        true, models.MethodReadersWrite: true,
	models.MethodReadersWriteCancel: true,
	models.MethodInputKeyboard:      true, models.MethodInputGamepad: true,
	models.MethodScreenshot: true, models.MethodVersion: true, models.MethodHealthCheck: true,
	models.MethodInbox: true, models.MethodInboxDelete: true, models.MethodInboxClear: true,
	models.MethodClientsCurrent: true,
	models.MethodProfiles:       true, models.MethodProfilesNew: true,
	models.MethodProfilesUpdate: true, models.MethodProfilesDelete: true,
	models.MethodProfilesActive: true, models.MethodProfilesSwitch: true,
	models.MethodProfilesVerify: true,
	models.MethodDecks:          true, models.MethodDecksGet: true, models.MethodDecksNew: true,
	models.MethodDecksUpdate: true, models.MethodDecksDelete: true, models.MethodDecksOpen: true,
	models.MethodDecksImage:        true,
	models.MethodSettingsAuthClaim: true, models.MethodSettingsAuthStatus: true,
	models.MethodSettingsAuthLink: true, models.MethodSettingsAuthLinkStatus: true,
}

// kioskAllowedMethods is everything a caller held to the kiosk role may
// call. It is default-deny: a method added to the API is refused on a locked
// device until it is listed here, and a test fails until it is listed here
// or in kioskDeniedMethods.
//
// What is in: reading state, browsing, starting and stopping media, moving
// between profiles, and the calls that open the lock. Launches made through
// these still answer to the content rule and the command bound.
//
//nolint:gochecknoglobals // immutable method policy
var kioskAllowedMethods = map[string]bool{
	models.MethodLaunch: true, models.MethodRun: true, models.MethodStop: true,
	models.MethodConfirm: true,
	models.MethodUI:      true, models.MethodUIRespond: true, models.MethodUIShown: true,
	models.MethodTokens: true, models.MethodHistory: true,
	models.MethodMedia: true, models.MethodScrapers: true,
	models.MethodMediaSearch: true, models.MethodMediaBrowse: true,
	models.MethodMediaBrowseIndex: true, models.MethodMediaTags: true,
	models.MethodMediaActive: true, models.MethodMediaActiveImage: true,
	models.MethodMediaHistory: true, models.MethodMediaHistoryLatest: true,
	models.MethodMediaHistoryTop: true, models.MethodMediaLookup: true,
	models.MethodMediaLookupCandidates: true, models.MethodMediaMeta: true,
	models.MethodMediaImage: true, models.MethodMediaAsset: true,
	models.MethodMediaScrapeStatus: true, models.MethodMediaControl: true,
	models.MethodMediaLevelsSubscribe: true,
	models.MethodMediaTitleParse:      true, models.MethodPlaylistsUpdate: true,
	models.MethodMediaVersions: true, models.MethodMediaSimilar: true,
	models.MethodMediaRecommended: true, models.MethodMediaArtworkRandom: true,
	models.MethodInbox: true, models.MethodSettingsBackupStatus: true,
	models.MethodDeviceEndpoints: true,
	models.MethodSettings:        true, models.MethodPlaytimeLimits: true,
	models.MethodPlaytime: true,
	models.MethodSystems:  true, models.MethodLaunchers: true,
	models.MethodReaders: true,
	models.MethodVersion: true, models.MethodHealthCheck: true,
	models.MethodClientsCurrent: true,
	models.MethodProfiles:       true, models.MethodProfilesActive: true,
	models.MethodProfilesSwitch: true,
	models.MethodDecks:          true, models.MethodDecksGet: true, models.MethodDecksOpen: true,
	models.MethodDecksImage:         true,
	models.MethodSettingsAuthStatus: true, models.MethodOnlineStatus: true,
	models.MethodUpdateStatus: true, models.MethodDeviceStatus: true,
	models.MethodKiosk: true, models.MethodKioskUnlock: true, models.MethodKioskLock: true,
}

func (m *MethodMap) Store(key, value any) {
	m.Map.Store(key, value)
}

func (m *MethodMap) Load(key any) (any, bool) {
	return m.Map.Load(key)
}

func (m *MethodMap) Range(f func(key, value any) bool) {
	m.Map.Range(f)
}

func isValidMethodName(name string) bool {
	for _, r := range name {
		if (r < 'a' || r > 'z') && r != '.' {
			return false
		}
	}
	return name != ""
}

func (m *MethodMap) AddMethod(
	name string,
	handler func(requests.RequestEnv) (any, error),
	legacyAccess ...bool,
) error {
	if name == "" {
		return errors.New("method name cannot be empty")
	} else if !isValidMethodName(name) {
		return fmt.Errorf("method name contains invalid characters: %s", name)
	} else if _, exists := m.GetMethod(name); exists {
		return fmt.Errorf("method already exists: %s", name)
	} else if len(legacyAccess) > 1 {
		return errors.New("method legacy access accepts at most one value")
	}
	legacyAllowed := len(legacyAccess) == 1 && legacyAccess[0]
	m.Store(strings.ToLower(name), methodDefinition{
		handler:       handler,
		legacyAllowed: legacyAllowed,
	})
	return nil
}

func (m *MethodMap) getDefinition(name string) (methodDefinition, bool) {
	value, ok := m.Load(strings.ToLower(name))
	if !ok {
		return methodDefinition{}, false
	}
	definition, ok := value.(methodDefinition)
	if ok {
		return definition, true
	}
	// Direct Store is retained for focused tests and extension compatibility,
	// but fails closed for legacy authority.
	handler, ok := value.(func(requests.RequestEnv) (any, error))
	if !ok {
		return methodDefinition{}, false
	}
	return methodDefinition{handler: handler}, true
}

func (m *MethodMap) GetMethod(name string) (func(requests.RequestEnv) (any, error), bool) {
	definition, ok := m.getDefinition(name)
	return definition.handler, ok
}

func (m *MethodMap) ListMethods() []string {
	var ms []string
	m.Range(func(key, _ any) bool {
		ms = append(ms, key.(string))
		return true
	})
	return ms
}

func NewMethodMap() *MethodMap {
	var m MethodMap

	defaultMethods := map[string]func(requests.RequestEnv) (any, error){
		// run
		models.MethodLaunch:    methods.HandleRun, // DEPRECATED
		models.MethodRun:       methods.HandleRun,
		models.MethodStop:      methods.HandleStop,
		models.MethodConfirm:   methods.HandleConfirm,
		models.MethodUI:        methods.HandleUI,
		models.MethodUIRespond: methods.HandleUIRespond,
		models.MethodUIShown:   methods.HandleUIShown,
		// tokens
		models.MethodTokens:  methods.HandleTokens,
		models.MethodHistory: methods.HandleHistory,
		// media
		models.MethodMedia:                 methods.HandleMedia,
		models.MethodMediaGenerate:         methods.HandleGenerateMedia,
		models.MethodMediaGenerateCancel:   methods.HandleMediaGenerateCancel,
		models.MethodMediaGenerateResume:   methods.HandleMediaGenerateResume,
		models.MethodMediaIndex:            methods.HandleGenerateMedia,
		models.MethodMediaSearch:           methods.HandleMediaSearch,
		models.MethodMediaVersions:         methods.HandleMediaVersions,
		models.MethodMediaSimilar:          methods.HandleMediaSimilar,
		models.MethodMediaRecommended:      methods.HandleMediaRecommended,
		models.MethodMediaBrowse:           methods.HandleMediaBrowse,
		models.MethodMediaBrowseIndex:      methods.HandleMediaBrowseIndex,
		models.MethodMediaTags:             methods.HandleMediaTags,
		models.MethodMediaTagsUpdate:       methods.HandleMediaTagsUpdate,
		models.MethodMediaMetaUpdate:       methods.HandleMediaMetaUpdate,
		models.MethodMediaActive:           methods.HandleActiveMedia,
		models.MethodMediaActiveUpdate:     methods.HandleUpdateActiveMedia,
		models.MethodMediaCleanOrphans:     methods.HandleMediaCleanOrphans,
		models.MethodMediaHistory:          methods.HandleMediaHistory,
		models.MethodMediaHistoryLatest:    methods.HandleMediaHistoryLatest,
		models.MethodMediaHistoryTop:       methods.HandleMediaHistoryTop,
		models.MethodMediaLookup:           methods.HandleMediaLookup,
		models.MethodMediaLookupCandidates: methods.HandleMediaLookupCandidates,
		models.MethodMediaMeta:             methods.HandleMediaMeta,
		models.MethodMediaImage:            methods.HandleMediaImage,
		models.MethodMediaArtworkRandom:    methods.HandleMediaArtworkRandom,
		models.MethodMediaAsset:            methods.HandleMediaAsset,
		models.MethodUploadsBegin:          methods.HandleUploadsBegin,
		models.MethodUploadsChunk:          methods.HandleUploadsChunk,
		models.MethodUploadsStatus:         methods.HandleUploadsStatus,
		models.MethodUploadsFinish:         methods.HandleUploadsFinish,
		models.MethodUploadsCancel:         methods.HandleUploadsCancel,
		models.MethodFilesBrowse:           methods.HandleFilesBrowse,
		models.MethodFilesImage:            methods.HandleFilesImage,
		models.MethodScrapers:              methods.HandleScrapers,
		models.MethodMediaScrape:           methods.HandleMediaScrape,
		models.MethodMediaScrapeStatus:     methods.HandleMediaScrapeStatus,
		models.MethodMediaScrapeCancel:     methods.HandleMediaScrapeCancel,
		models.MethodMediaScrapeResume:     methods.HandleMediaScrapeResume,
		models.MethodMediaControl:          methods.HandleMediaControl,
		models.MethodMediaLevelsSubscribe:  methods.HandleMediaLevelsSubscribe,
		models.MethodMediaActiveImage:      methods.HandleMediaActiveImage,
		models.MethodPlaylistsUpdate:       methods.HandlePlaylistsUpdate,
		models.MethodMediaTitleParse:       methods.HandleMediaTitleParse,
		// settings
		models.MethodSettings:                    methods.HandleSettings,
		models.MethodSettingsUpdate:              methods.HandleSettingsUpdate,
		models.MethodSettingsZapScriptHold:       methods.HandleSettingsZapScriptHold,
		models.MethodSettingsReload:              methods.HandleSettingsReload,
		models.MethodSettingsLogsDownload:        methods.HandleLogsDownload,
		models.MethodSettingsBackup:              methods.HandleBackup,
		models.MethodSettingsBackupList:          methods.HandleBackupList,
		models.MethodSettingsBackupInspect:       methods.HandleBackupInspect,
		models.MethodSettingsBackupDelete:        methods.HandleBackupDelete,
		models.MethodSettingsBackupRestore:       methods.HandleBackupRestore,
		models.MethodSettingsBackupStatus:        methods.HandleBackupStatus,
		models.MethodSettingsBackupRemoteRun:     methods.HandleBackupRemoteRun,
		models.MethodSettingsBackupRemoteList:    methods.HandleBackupRemoteList,
		models.MethodSettingsBackupRemoteInspect: methods.HandleBackupRemoteInspect,
		models.MethodSettingsBackupRemoteRestore: methods.HandleBackupRemoteRestore,
		models.MethodPlaytimeLimits:              methods.HandlePlaytimeLimits,
		models.MethodPlaytimeLimitsUpdate:        methods.HandlePlaytimeLimitsUpdate,
		models.MethodPlaytime:                    methods.HandlePlaytime,
		models.MethodPlaytimeExtend:              methods.HandlePlaytimeExtend,
		models.MethodPlaytimeBankSet:             methods.HandlePlaytimeBankSet,
		// systems
		models.MethodSystems: methods.HandleSystems,
		// launchers
		models.MethodLaunchers:        methods.HandleLaunchers,
		models.MethodLaunchersRefresh: methods.HandleLaunchersRefresh,
		models.MethodLaunchersCustom:  methods.HandleLaunchersCustom,
		// mappings
		models.MethodMappings:       methods.HandleMappings,
		models.MethodMappingsNew:    methods.HandleAddMapping,
		models.MethodMappingsDelete: methods.HandleDeleteMapping,
		models.MethodMappingsUpdate: methods.HandleUpdateMapping,
		models.MethodMappingsReload: methods.HandleReloadMappings,
		// readers
		models.MethodReaders: func(env requests.RequestEnv) (any, error) {
			return methods.HandleReaders(env.Config, env.State, env.State.ListReaders())
		},
		models.MethodReadersWrite: func(env requests.RequestEnv) (any, error) {
			return methods.HandleReaderWrite(
				env.Params,
				env.State.ListReaders(),
				env.State.GetLastScanned(),
				func(t *tokens.Token) { methods.RecordWrittenToken(env.Config, env.State, t) },
				func(readerID string, active bool) { env.State.SetReaderWriteActive(active, readerID) },
			)
		},
		models.MethodReadersWriteCancel: func(env requests.RequestEnv) (any, error) {
			return methods.HandleReaderWriteCancel(
				env.Params,
				env.State.ListReaders(),
			)
		},
		models.MethodReadersDrivers: methods.HandleReadersDrivers,
		models.MethodReadersPorts:   methods.HandleReadersPorts,
		models.MethodTokensResolve:  methods.HandleTokensResolve,
		// input
		models.MethodInputKeyboard: methods.HandleInputKeyboard,
		models.MethodInputGamepad:  methods.HandleInputGamepad,
		// screenshot
		models.MethodScreenshot: methods.HandleScreenshot,
		// utils
		models.MethodVersion:     methods.HandleVersion,
		models.MethodHealthCheck: methods.HandleHealthCheck,
		// inbox
		models.MethodInbox:       methods.HandleInbox,
		models.MethodInboxDelete: methods.HandleInboxDelete,
		models.MethodInboxClear:  methods.HandleInboxClear,
		// clients (paired API clients)
		models.MethodClients:        methods.HandleClients,
		models.MethodClientsCurrent: methods.HandleClientsCurrent,
		models.MethodClientsDelete:  methods.HandleClientsDelete,

		models.MethodProfiles:              methods.HandleProfiles,
		models.MethodProfilesNew:           methods.HandleProfilesNew,
		models.MethodProfilesUpdate:        methods.HandleProfilesUpdate,
		models.MethodProfilesDelete:        methods.HandleProfilesDelete,
		models.MethodProfilesActive:        methods.HandleProfilesActive,
		models.MethodProfilesSwitch:        methods.HandleProfilesSwitch,
		models.MethodProfilesVerify:        methods.HandleProfilesVerify,
		models.MethodProfilesVerifyCancel:  methods.HandleProfilesVerifyCancel,
		models.MethodKiosk:                 methods.HandleKiosk,
		models.MethodKioskEnable:           methods.HandleKioskEnable,
		models.MethodKioskDisable:          methods.HandleKioskDisable,
		models.MethodKioskUnlock:           methods.HandleKioskUnlock,
		models.MethodKioskLock:             methods.HandleKioskLock,
		models.MethodKioskUpdate:           methods.HandleKioskUpdate,
		models.MethodKioskAllow:            methods.HandleKioskAllow,
		models.MethodProfilesContent:       methods.HandleProfilesContent,
		models.MethodProfilesContentUpdate: methods.HandleProfilesContentUpdate,
		// decks
		models.MethodDecks:       methods.HandleDecks,
		models.MethodDecksGet:    methods.HandleDecksGet,
		models.MethodDecksNew:    methods.HandleDecksNew,
		models.MethodDecksUpdate: methods.HandleDecksUpdate,
		models.MethodDecksDelete: methods.HandleDecksDelete,
		models.MethodDecksOpen:   methods.HandleDecksOpen,
		models.MethodDecksImage:  methods.HandleDecksImage,
		// auth
		models.MethodSettingsAuthClaim: func(env requests.RequestEnv) (any, error) {
			return methods.HandleSettingsAuthClaim(env, zapscript.FetchWellKnown)
		},
		models.MethodSettingsAuthStatus: methods.HandleSettingsAuthStatus,
		models.MethodSettingsAuthUnlink: methods.HandleSettingsAuthUnlink,
		models.MethodSettingsAuthLink: func(env requests.RequestEnv) (any, error) {
			return methods.HandleSettingsAuthLink(env, zapscript.FetchWellKnown)
		},
		models.MethodSettingsAuthLinkStatus: methods.HandleSettingsAuthLinkStatus,
		models.MethodSettingsAuthLinkCancel: methods.HandleSettingsAuthLinkCancel,
		models.MethodSettingsAuthLogin:      methods.HandleSettingsAuthLogin,
		models.MethodRemoteActivity:         methods.HandleRemoteActivity,
		models.MethodOnlineStatus:           methods.HandleOnlineStatus,
		// update
		models.MethodUpdateCheck: func(env requests.RequestEnv) (any, error) {
			return methods.HandleUpdateCheck(env, updater.Check)
		},
		models.MethodUpdateStatus: func(env requests.RequestEnv) (any, error) {
			return methods.HandleUpdateStatus(env, updater.Status)
		},
		models.MethodUpdateApply: func(env requests.RequestEnv) (any, error) {
			return methods.HandleUpdateApply(env, updater.Apply, env.State.RestartService)
		},
		// device
		models.MethodDeviceStatus:        methods.HandleDeviceStatus,
		models.MethodDevicePowerReboot:   methods.HandleDevicePower(hoststatus.PowerReboot),
		models.MethodDevicePowerShutdown: methods.HandleDevicePower(hoststatus.PowerShutdown),
		models.MethodDevicePowerSuspend:  methods.HandleDevicePower(hoststatus.PowerSuspend),

		models.MethodDeviceBluetoothDevices:   methods.HandleDeviceBluetoothDevices,
		models.MethodDeviceBluetoothScanStart: methods.HandleDeviceBluetoothScanStart,
		models.MethodDeviceBluetoothScanStop:  methods.HandleDeviceBluetoothScanStop,
		models.MethodDeviceBluetoothPair:      methods.HandleDeviceBluetoothPair,
		models.MethodDeviceBluetoothForget:    methods.HandleDeviceBluetoothForget,
	}

	for name, fn := range defaultMethods {
		err := m.AddMethod(name, fn, legacyAllowedMethods[name])
		if err != nil {
			log.Error().Err(err).Msgf("error adding default method: %s", name)
		}
	}

	return &m
}

// newIdleTrackMiddleware returns chi middleware that bumps tracker's
// in-flight counter for the duration of an HTTP request. Apply this to
// short-lived HTTP entry points (pairing, REST run) so background work
// scheduled via the idle scheduler waits for them to finish. NOT applied
// to long-lived connections (SSE) or WebSocket upgrades — SSE would pin
// the counter forever, and WS / POST /api track per-message inside their
// own handlers (handleWSMessage / handlePostRequest).
//
// A nil tracker yields a pass-through middleware so callers don't need to
// nil-check at every Use site.
func newIdleTrackMiddleware(tracker RequestTracker) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tracker != nil {
				tracker.RequestStarted()
				defer tracker.RequestEnded()
			}
			next.ServeHTTP(w, r)
		})
	}
}

// pairingRequired reports whether a remote client has to hold a pairing to
// be served. The encryption setting says so permanently; kiosk mode says so
// for as long as it is on, locked or temporarily unlocked, without touching
// the stored setting. A temporary unlock is for the person at the device,
// and must not also reopen it to the network.
func pairingRequired(cfg *config.Instance, st *state.State) bool {
	return cfg.EncryptionEnabled() || st.Kiosk().Active()
}

// legacyAdmissionMiddleware rejects unauthenticated remote API transports on
// platforms without an explicit compatibility policy. It runs after API-key
// middleware so a valid key is recognized as admin authority.
func legacyAdmissionMiddleware(
	st *state.State,
	platformID string,
	rejections *remoteRejectionLog,
) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if apimiddleware.IsLocalRequest(r) || apimiddleware.APIKeyAuthenticated(r) ||
				(permissions.LegacyEnabled(platformID) && !st.Kiosk().Active()) {
				next.ServeHTTP(w, r)
				return
			}
			rejections.record(r, rejectReasonUnencrypted)
			http.Error(w, "authentication required", http.StatusUnauthorized)
		})
	}
}

// mountWebSocketRoutes registers the WebSocket upgrade routes on r behind
// rateLimit. The group carries no request timeout: the upgrade handler
// returns only when the connection closes, and chi's Timeout middleware
// writes a 504 header on return whenever its deadline has passed, which on
// a hijacked connection is discarded by net/http with a warning on stderr.
// Per-message deadlines are applied in handleWSMessage instead.
func mountWebSocketRoutes(
	r chi.Router,
	rateLimit func(http.Handler) http.Handler,
	handle func(w http.ResponseWriter, r *http.Request, version string),
) {
	r.Group(func(r chi.Router) {
		r.Use(rateLimit)
		r.Use(middleware.NoCache)

		r.Get("/api", func(w http.ResponseWriter, r *http.Request) {
			handle(w, r, "latest")
		})
		r.Get("/api/v0", func(w http.ResponseWriter, r *http.Request) {
			handle(w, r, "v0")
		})
		r.Get("/api/v0.1", func(w http.ResponseWriter, r *http.Request) {
			handle(w, r, "v0.1")
		})
	})
}

// apiMethodManagesRestoreAccess lists methods that coordinate with the
// backup-restore gate themselves instead of taking the shared read lock:
// the restore methods hold the write side, and media.active.update resolves
// its own access so an active game can cancel an in-flight restore.
func apiMethodManagesRestoreAccess(method string) bool {
	return method == models.MethodSettingsBackupRestore ||
		method == models.MethodSettingsBackupRemoteRestore ||
		method == models.MethodMediaActiveUpdate
}

// handleRequest validates a client request and forwards it to the
// appropriate method handler. Returns the method's result object.
//
//nolint:gocritic // single-use parameter in API handler
func handleRequest(
	methodMap *MethodMap,
	env requests.RequestEnv,
	req models.RequestObject,
) (any, *models.ErrorObject) {
	logSafeRequest(&req)

	definition, ok := methodMap.getDefinition(req.Method)
	if !ok {
		log.Warn().Str("method", req.Method).Msg("unknown method")
		return nil, &JSONRPCErrorMethodNotFound
	}
	if env.Kiosk == nil {
		env.Kiosk = env.State.Kiosk()
	}
	grant := methods.GrantForRequest(&env)
	if grant.Access() == permissions.AccessLegacy {
		bootstrapAllowed := unauthenticatedBootstrapMethods[strings.ToLower(req.Method)]
		// Kiosk mode withdraws the compatibility grant for as long as it is
		// on: a device somebody locked cannot also be open to whoever is on
		// the network.
		legacyAllowed := permissions.LegacyEnabled(env.PlatformID) && definition.legacyAllowed &&
			!env.Kiosk.Active()
		if !bootstrapAllowed && !legacyAllowed {
			return nil, categorizedErrorObject(methods.ErrForbidden.Error(),
				models.ErrorCategoryForbidden, models.ErrorReasonRole)
		}
	}
	if grant.Capped() && !kioskAllowedMethods[strings.ToLower(req.Method)] {
		return nil, categorizedErrorObject(methods.ErrKioskLocked.Error(),
			models.ErrorCategoryForbidden, models.ErrorReasonKioskLocked)
	}

	if env.State != nil && !apiMethodManagesRestoreAccess(req.Method) {
		release, accessErr := env.State.TryAcquireRestoreAccess()
		if accessErr != nil {
			log.Warn().Err(accessErr).Str("method", req.Method).Msg("API request rejected during backup restore")
			return nil, restoreAccessErrorObject(accessErr)
		}
		defer release()
	}

	env.Params = req.Params

	endHandler := apidiag.Begin(env.Context, apidiag.Handler)
	defer endHandler()
	resp, err := definition.handler(env)
	apidiag.RecordError(env.Context, err)
	endHandler()
	if err != nil {
		contextFailure := isAPIContextFailure(env.Context, err)
		var catErr *models.CategorizedError
		if errors.As(err, &catErr) {
			// The producer already logged the cause at the right level; the
			// wire only gets the safe message, the category and whatever
			// bounded detail that category documents.
			if contextFailure {
				logAPIContextFailure(env.Context, err, req.Method)
			} else {
				log.Warn().Err(catErr.Err).Str("method", req.Method).
					Str("category", catErr.Category).Msg("method reported failure")
			}
			return nil, &models.ErrorObject{
				Code:    1,
				Message: catErr.Message,
				Data: models.ErrorData{
					Category: catErr.Category,
					Reason:   catErr.Reason,
					Params:   catErr.Params,
				},
			}
		}
		var quietErr *models.QuietClientError
		var clientErr *models.ClientError
		if contextFailure {
			logAPIContextFailure(env.Context, err, req.Method)
		} else if errors.As(err, &quietErr) || isValidationClientError(err) {
			log.Debug().Err(err).Str("method", req.Method).Msg("client error")
		} else if errors.As(err, &clientErr) {
			log.Warn().Err(err).Str("method", req.Method).Msg("client error")
		} else {
			// A database that is failing or being rebuilt fails every read
			// until recovery finishes; that is reported once by the recovery.
			log.WithLevel(database.UnavailableLevel(err)).Err(err).Str("method", req.Method).
				Msg("error handling request")
		}
		return nil, &models.ErrorObject{
			Code:    1,
			Message: err.Error(),
			Data:    uncategorizedErrorData(err, contextFailure),
		}
	}
	return resp, nil
}

func categorizedErrorObject(message, category, reason string) *models.ErrorObject {
	return &models.ErrorObject{
		Code:    1,
		Message: message,
		Data:    models.ErrorData{Category: category, Reason: reason},
	}
}

func restoreAccessErrorObject(err error) *models.ErrorObject {
	if errors.Is(err, state.ErrRestoreRestartRequired) {
		return categorizedErrorObject(err.Error(), models.ErrorCategoryUnavailable,
			models.ErrorReasonRestartRequired)
	}
	return categorizedErrorObject(err.Error(), models.ErrorCategoryBusy,
		models.ErrorReasonRestoreInProgress)
}

// uncategorizedErrorData gives a method error that is not a CategorizedError
// its category. A ClientError carries its own; parameter failures add the
// failing validator rule and field; anything else is Core's own failure.
func uncategorizedErrorData(err error, contextFailure bool) models.ErrorData {
	var clientErr *models.ClientError
	if errors.As(err, &clientErr) && clientErr.Category != "" &&
		clientErr.Category != models.ErrorCategoryInvalidParams {
		return models.ErrorData{Category: clientErr.Category}
	}
	if data, ok := invalidParamsErrorData(err); ok {
		return data
	}
	if clientErr != nil && clientErr.Category != "" {
		return models.ErrorData{Category: clientErr.Category}
	}
	if contextFailure {
		if errors.Is(err, context.DeadlineExceeded) {
			return models.ErrorData{Category: models.ErrorCategoryTimeout}
		}
		return models.ErrorData{Category: models.ErrorCategoryCancelled}
	}
	return models.ErrorData{Category: models.ErrorCategoryInternal}
}

func invalidParamsErrorData(err error) (models.ErrorData, bool) {
	var validationErr *validation.Error
	if errors.As(err, &validationErr) && len(validationErr.Fields) > 0 {
		field := validationErr.Fields[0]
		params := map[string]string{"field": field.Field}
		if field.Param != "" {
			params["param"] = field.Param
		}
		return models.ErrorData{
			Category: models.ErrorCategoryInvalidParams,
			Reason:   field.Tag,
			Params:   params,
		}, true
	}
	if errors.Is(err, validation.ErrMissingParams) {
		return models.ErrorData{
			Category: models.ErrorCategoryInvalidParams,
			Reason:   models.ErrorReasonMissingParams,
		}, true
	}
	if errors.Is(err, validation.ErrInvalidParams) {
		return models.ErrorData{Category: models.ErrorCategoryInvalidParams}, true
	}
	return models.ErrorData{}, false
}

func isValidationClientError(err error) bool {
	if errors.Is(err, validation.ErrInvalidParams) || errors.Is(err, validation.ErrMissingParams) {
		return true
	}
	var validationErr *validation.Error
	return errors.As(err, &validationErr)
}

func logWebSocketTransportTiming(
	id models.RPCID,
	responseType string,
	encrypted bool,
	responseBytes int,
	marshalDuration time.Duration,
	writeDuration time.Duration,
	writeErr error,
) {
	event := log.Debug().
		Str("requestId", requestIDForLog(id)).
		Str("responseType", responseType).
		Bool("encrypted", encrypted).
		Int("responseBytes", responseBytes).
		Dur("marshalDuration", marshalDuration).
		Dur("writeDuration", writeDuration)
	if writeErr != nil {
		event = event.Err(writeErr)
	}
	event.Msg("websocket response transport timing")
}

// sendWSResponse marshals a method result and sends it to the client.
func sendWSResponse(ctx context.Context, session sessionWriter, id models.RPCID, result any) error {
	logSafeResponse(result)

	resp := models.ResponseObject{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}

	marshalStarted := time.Now()
	data, err := marshalDiagnosticResponse(ctx, resp)
	marshalDuration := time.Since(marshalStarted)
	if err != nil {
		return fmt.Errorf("error marshalling response: %w", err)
	}

	endWrite := apidiag.Begin(ctx, apidiag.ResponseWrite)
	defer endWrite()
	writeStarted := time.Now()
	writeErr := session.Write(data)
	apidiag.RecordError(ctx, writeErr)
	logWebSocketTransportTiming(
		id, "result", false, len(data), marshalDuration, time.Since(writeStarted), writeErr,
	)
	if writeErr != nil {
		return fmt.Errorf("failed to write websocket response: %w", writeErr)
	}
	return nil
}

// sendWSError sends a JSON-RPC error object response to the client.
func sendWSError(ctx context.Context, session sessionWriter, id models.RPCID, errObj models.ErrorObject) error {
	log.Debug().Int("code", errObj.Code).Str("message", errObj.Message).Msg("sending error")

	resp := models.ResponseErrorObject{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &errObj,
	}

	marshalStarted := time.Now()
	data, err := marshalDiagnosticResponse(ctx, resp)
	marshalDuration := time.Since(marshalStarted)
	if err != nil {
		return fmt.Errorf("error marshalling error response: %w", err)
	}

	endWrite := apidiag.Begin(ctx, apidiag.ResponseWrite)
	defer endWrite()
	writeStarted := time.Now()
	writeErr := session.Write(data)
	apidiag.RecordError(ctx, writeErr)
	logWebSocketTransportTiming(
		id, "error", false, len(data), marshalDuration, time.Since(writeStarted), writeErr,
	)
	if writeErr != nil {
		return fmt.Errorf("failed to write to session: %w", writeErr)
	}
	return nil
}

// logWSWriteError logs WebSocket write errors at the appropriate level.
// Session closed errors are expected (client disconnected) and logged as Warn.
func logWSWriteError(err error, msg string) {
	if errors.Is(err, melody.ErrSessionClosed) {
		log.Warn().Err(err).Msg(msg)
	} else {
		log.Error().Err(err).Msg(msg)
	}
}

func handleResponse(resp models.ResponseObject) error {
	// Avoid logging resp.Result — inbound responses can carry base64 media
	// blobs (e.g. media.image, media.meta property data) and dumping the
	// whole map would flood the debug log. Error messages cross the same
	// 4 MB WS boundary, so cap them too.
	const maxErrorMessageLen = 200
	ev := log.Debug().Str("requestId", requestIDForLog(resp.ID))
	if resp.Error != nil {
		ev = ev.Int("errorCode", resp.Error.Code)
		msg := resp.Error.Message
		if len(msg) > maxErrorMessageLen {
			ev = ev.Str("errorMessage", msg[:maxErrorMessageLen]).
				Bool("errorMessageTruncated", true).
				Int("errorMessageLen", len(msg))
		} else {
			ev = ev.Str("errorMessage", msg)
		}
	}
	ev.Msg("received response")
	return nil
}

// mimeFallbacks covers types not in Go's built-in mime package.
var mimeFallbacks = map[string]string{
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

// fsCustom404 creates a file server handler with SPA fallback support.
// Unknown paths fall back to index.html for client-side routing.
func fsCustom404(root http.FileSystem) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		upath := r.URL.Path
		assetPath := strings.TrimPrefix(upath, "/")
		if assetPath == "" {
			serveIndex(w, r, root)
			return
		}
		// Confine request-derived names before passing them to any filesystem.
		if !filepath.IsLocal(assetPath) {
			http.NotFound(w, r)
			return
		}

		f, err := root.Open(assetPath + ".gz")
		if err != nil {
			if os.IsNotExist(err) {
				serveIndex(w, r, root)
				return
			}
			log.Error().Err(err).Str("path", upath).Msg("error opening file")
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		defer func() { _ = f.Close() }()

		stat, err := f.Stat()
		if err != nil {
			log.Error().Err(err).Str("path", upath).Msg("error stating file")
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}

		if stat.IsDir() {
			serveIndex(w, r, root)
			return
		}

		ext := filepath.Ext(upath)
		if ct := mime.TypeByExtension(ext); ct != "" {
			w.Header().Set("Content-Type", ct)
		} else if ct, ok := mimeFallbacks[ext]; ok {
			w.Header().Set("Content-Type", ct)
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")

		if upath == "/index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		serveCompressedAppContent(w, r, upath, stat, f)
	})
}

// serveIndex serves the SPA index.html for client-side routing.
func serveIndex(w http.ResponseWriter, r *http.Request, root http.FileSystem) {
	index, err := root.Open("index.html.gz")
	if err != nil {
		log.Error().Err(err).Msg("error opening index.html")
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	defer func() { _ = index.Close() }()

	stat, err := index.Stat()
	if err != nil {
		log.Error().Err(err).Msg("error stating index.html")
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	serveCompressedAppContent(w, r, "index.html", stat, index)
}

const errMsgAppNotFound = "Zaparoo App files not found. " +
	"Copy the built zaparoo-app files to pkg/assets/_app/dist/ and run task app:compress before building."

// handleApp serves the embedded Zaparoo App web build to the client.
func handleApp(w http.ResponseWriter, r *http.Request) {
	appFs, err := fs.Sub(assets.App, "_app/packed/dist")
	if err != nil {
		log.Error().Err(err).Msg("error opening app dist")
		http.Error(w, errMsgAppNotFound, http.StatusInternalServerError)
		return
	}

	if _, err := fs.Stat(appFs, "index.html.gz"); err != nil {
		log.Error().Msg("zaparoo-app files not found in embedded filesystem")
		http.Error(w, errMsgAppNotFound, http.StatusInternalServerError)
		return
	}

	http.StripPrefix("/app", fsCustom404(http.FS(appFs))).ServeHTTP(w, r)
}

// isPrivateIP checks if an IP address is in private ranges
func isPrivateIP(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}

	// Check RFC1918 private ranges
	privateRanges := []string{
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"169.254.0.0/16", // Link-local
	}

	for _, cidr := range privateRanges {
		_, network, _ := net.ParseCIDR(cidr)
		if network != nil && network.Contains(ip) {
			return true
		}
	}

	return false
}

// isAllowedOrigin validates HTTP/WebSocket origins against the explicit allowlist.
func isAllowedOrigin(
	origin string,
	staticOrigins []string,
	localIPsProvider LocalIPsProvider,
	customOriginsProvider OriginsProvider,
	apiPort int,
	allowEmptyOrigin bool,
	logPrefix string,
) bool {
	if origin == "" {
		if allowEmptyOrigin {
			log.Debug().Msgf("%s origin: empty origin allowed (same-origin)", logPrefix)
			return true
		}
		log.Debug().Msgf("%s origin: empty origin rejected", logPrefix)
		return false
	}

	// Check static origins (case-insensitive)
	for _, allowed := range staticOrigins {
		if strings.EqualFold(origin, allowed) {
			log.Debug().Msgf("%s origin: %s allowed (static match)", logPrefix, origin)
			return true
		}
	}

	// Check current local IP origins dynamically. Network interfaces may not
	// have addresses when the API server starts, especially during first boot.
	localOrigins := expandLocalIPOrigins(localIPsProvider(), apiPort)
	for _, allowed := range localOrigins {
		if strings.EqualFold(origin, allowed) {
			log.Debug().Msgf("%s origin: %s allowed (current local IP match)", logPrefix, origin)
			return true
		}
	}

	// Check custom origins (fetched dynamically)
	customOrigins := expandCustomOrigins(customOriginsProvider(), apiPort)
	for _, allowed := range customOrigins {
		if strings.EqualFold(origin, allowed) {
			log.Debug().Msgf("%s origin: %s allowed (custom match)", logPrefix, origin)
			return true
		}
	}

	log.Debug().Msgf("%s origin: %s rejected (not allowed)", logPrefix, origin)
	return false
}

// expandCustomOrigins expands custom origin entries into full origin URLs.
// Custom origins can be:
// - Full URLs with port: http://example.com:7497 (used as-is)
// - Full URLs without port: http://example.com (adds version with API port too)
// - Other schemes: capacitor://localhost, ionic://localhost (used as-is)
// - Hostnames only: example.com (adds http/https with and without port)
func expandCustomOrigins(customOrigins []string, port int) []string {
	var result []string
	for _, origin := range customOrigins {
		origin = strings.TrimSpace(origin)
		origin = strings.TrimSuffix(origin, "/")

		if strings.Contains(origin, "://") {
			result = append(result, origin)

			if strings.HasPrefix(origin, "http://") || strings.HasPrefix(origin, "https://") {
				u, err := url.Parse(origin)
				if err == nil && u.Port() == "" {
					result = append(result, fmt.Sprintf("%s:%d", origin, port))
				}
			}
		} else {
			result = append(result,
				"http://"+origin,
				"https://"+origin,
				fmt.Sprintf("http://%s:%d", origin, port),
				fmt.Sprintf("https://%s:%d", origin, port),
			)
		}
	}
	return result
}

// localHostNames returns the names a browser on the LAN can reach this device
// by. That is the OS hostname plus the ".local" forms an mDNS responder
// publishes for it: responders derive the host record from the OS hostname, so
// a device called "mister" answers to "mister.local" regardless of what
// instance name Core advertises over DNS-SD. Hostnames that are already fully
// qualified contribute their short label too, because both avahi and the
// bundled responder publish the short name under ".local". Results are
// deduplicated case-insensitively.
func localHostNames(hostname string) []string {
	hostname = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(hostname), "."))
	if hostname == "" {
		return nil
	}

	candidates := []string{hostname}
	if !strings.HasSuffix(strings.ToLower(hostname), ".local") {
		candidates = append(candidates, hostname+".local")
	}
	if label, _, found := strings.Cut(hostname, "."); found && label != "" {
		candidates = append(candidates, label+".local")
	}

	seen := make(map[string]struct{}, len(candidates))
	result := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		key := strings.ToLower(candidate)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, candidate)
	}

	return result
}

// expandHostNameOrigins allows each host name over HTTP and HTTPS, with and
// without the API port. The port-less forms cover reverse proxies serving Core
// on a default port.
func expandHostNameOrigins(names []string, port int) []string {
	result := make([]string, 0, len(names)*4)
	for _, name := range names {
		result = append(result,
			"http://"+name,
			"https://"+name,
			fmt.Sprintf("http://%s:%d", name, port),
			fmt.Sprintf("https://%s:%d", name, port),
		)
	}
	return result
}

// expandLocalIPOrigins creates allowed origins for current local interface IPs.
func expandLocalIPOrigins(localIPs []string, port int) []string {
	result := make([]string, 0, len(localIPs)*2)

	for _, localIP := range localIPs {
		result = append(result,
			fmt.Sprintf("http://%s:%d", localIP, port),
			fmt.Sprintf("https://%s:%d", localIP, port),
		)
	}

	return result
}

// buildStaticAllowedOrigins creates the static part of allowed origins (base + local IPs).
func buildStaticAllowedOrigins(baseOrigins, localIPs []string, port int) []string {
	result := make([]string, 0, len(baseOrigins)+len(localIPs)*2)
	result = append(result, baseOrigins...)
	result = append(result, expandLocalIPOrigins(localIPs, port)...)

	return result
}

// buildDynamicAllowedOrigins creates the allowed origins list for CORS/WebSocket
func buildDynamicAllowedOrigins(baseOrigins, localIPs []string, port int, customOrigins []string) []string {
	result := buildStaticAllowedOrigins(baseOrigins, localIPs, port)
	result = append(result, expandCustomOrigins(customOrigins, port)...)
	return result
}

// OriginsProvider is a function that returns custom origins from config.
type OriginsProvider func() []string

// LocalIPsProvider is a function that returns current local interface IPs.
type LocalIPsProvider func() []string

// makeOriginValidator creates an origin validation function for CORS middleware.
// It checks against static origins and dynamically fetches custom origins on each request.
func makeOriginValidator(
	staticOrigins []string,
	localIPsProvider LocalIPsProvider,
	customOriginsProvider OriginsProvider,
	port int,
) func(*http.Request, string) bool {
	return func(_ *http.Request, origin string) bool {
		return isAllowedOrigin(origin, staticOrigins, localIPsProvider, customOriginsProvider, port, false, "cors")
	}
}

// privateNetworkAccessMiddleware adds the Access-Control-Allow-Private-Network
// header for preflight requests. This allows HTTPS websites (like zaparoo.app)
// to connect to Zaparoo Core running on local network IPs.
// See: https://wicg.github.io/private-network-access/
func privateNetworkAccessMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Check if this is a preflight request asking for private network access
		if r.Method == http.MethodOptions &&
			r.Header.Get("Access-Control-Request-Private-Network") == "true" {
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
		}
		next.ServeHTTP(w, r)
	})
}

// broadcastNotifications consumes and broadcasts all incoming API
// notifications to all connected clients.
//
// Iteration is synchronous to preserve strict notification ordering (e.g.
// media.started/stopped sequences): each session's encrypt + write completes
// before the next session is touched.
func broadcastNotifications(
	st *state.State,
	session *melody.Melody,
	platformID string,
	notifications <-chan models.Notification,
) {
	for {
		select {
		case <-st.GetContext().Done():
			log.Debug().Msg("closing HTTP server via context cancellation")
			return
		case notif := <-notifications:
			req := models.NotificationObject{
				JSONRPC: "2.0",
				Method:  notif.Method,
				Params:  notif.Params,
			}

			data, err := json.Marshal(req)
			if err != nil {
				log.Error().Err(err).Msg("marshalling notification request")
				continue
			}

			broadcastToSessions(session, data, notificationAudience(notif.Method, platformID))
		}
	}
}

// notificationCapabilities lists the notifications only some clients may
// receive. device.bluetooth.changed names and addresses every device in
// range, so it goes only to clients that may manage Bluetooth.
//
//nolint:gochecknoglobals // immutable lookup table
var notificationCapabilities = map[string]permissions.Capability{
	models.NotificationDeviceBluetooth: permissions.CapDeviceBluetooth,
}

// authenticatedNotifications lists the notifications that repeat what a method
// limited to authenticated clients returns, so they stay behind the same bar.
//
//nolint:gochecknoglobals // immutable lookup table
var authenticatedNotifications = map[string]bool{
	models.NotificationKioskLaunchRefused: true,
	models.NotificationDeviceChanged:      true,
}

// notificationGated reports whether only some clients may receive a
// notification.
func notificationGated(method string) bool {
	_, needsCapability := notificationCapabilities[method]
	return needsCapability || authenticatedNotifications[method]
}

// notificationAllowed reports whether a client with this grant may receive a
// notification.
func notificationAllowed(method string, grant permissions.Grant) bool {
	if authenticatedNotifications[method] && !grant.Authenticated() {
		return false
	}
	capability, needsCapability := notificationCapabilities[method]
	return !needsCapability || grant.Has(capability)
}

// notificationAudience returns which sessions may receive a notification, or
// nil when every session may.
func notificationAudience(method, platformID string) func(*melody.Session) bool {
	if !notificationGated(method) {
		return nil
	}
	return func(s *melody.Session) bool {
		return notificationAllowed(method, sessionGrant(s.Request, getClientSession(s), platformID))
	}
}

// closeUnpairedSessions drops every WebSocket session that holds no pairing,
// API key or local address. Kiosk mode stops admitting such clients; this
// is what stops the ones that were already connected when it was turned on.
// A paired client caught mid-handshake is dropped with them and reconnects.
func closeUnpairedSessions(session *melody.Melody, platformID string) {
	sessions, err := session.Sessions()
	if err != nil {
		logWSWriteError(err, "fetching sessions to close for kiosk mode")
		return
	}
	closed := 0
	for _, s := range sessions {
		if s == nil || s.IsClosed() {
			continue
		}
		if sessionGrant(s.Request, getClientSession(s), platformID).Access() != permissions.AccessLegacy {
			continue
		}
		closeSession(s)
		closed++
	}
	if closed > 0 {
		log.Info().Int("sessions", closed).Msg("kiosk: closed unpaired connections")
	}
}

// sessionGrant builds a WebSocket session's grant the way its requests are
// granted. A session that has not settled its transport yet has no paired
// role, so a remote client misses gated notifications until it does.
func sessionGrant(
	r *http.Request,
	cs *apimiddleware.ClientSession,
	platformID string,
) permissions.Grant {
	grant := permissions.Grant{}
	if r != nil {
		grant.IsLocal = apimiddleware.IsLocalRequest(r)
		grant.APIKeyAuthenticated = apimiddleware.APIKeyAuthenticated(r)
	}
	if !grant.IsLocal {
		grant.PlatformID = platformID
	}
	if cs != nil {
		grant.Role = permissions.Role(cs.ClientRole())
	}
	return grant
}

// broadcastToSessions sends a notification to every connected session that
// mayReceive admits (every one when it is nil), encrypting per-session for
// sessions that have established encryption. Errors on individual sessions
// are logged but do not stop the broadcast.
func broadcastToSessions(
	session *melody.Melody,
	plaintext []byte,
	mayReceive func(*melody.Session) bool,
) {
	sessions, err := session.Sessions()
	if err != nil {
		logWSWriteError(err, "fetching sessions for broadcast")
		return
	}
	for _, s := range sessions {
		if s == nil || s.IsClosed() {
			continue
		}
		if mayReceive != nil && !mayReceive(s) {
			continue
		}
		writeNotificationToSession(s, plaintext)
	}
}

// writeNotificationToSession writes a single notification to a single
// melody session, encrypting if the session has an established encryption
// session. For encrypted sessions the encrypt + enqueue happens under the
// per-session mutex via SendEncryptedFrame so concurrent writers cannot
// reorder counters on the wire.
//
// On any send-side encryption failure (counter exhaustion, AEAD setup
// error, write failure) the session is closed: a desynced session
// cannot recover and keeping it open hides the bug from the client.
//
// A session whose transport mode is not settled yet never reaches here: the
// caller queues for it instead, so the notification survives the wait.
func writeNotificationFrame(
	writeFn func([]byte) error,
	cs *apimiddleware.ClientSession,
	authState webSocketAuthState,
	plaintext []byte,
) error {
	if cs != nil {
		if err := cs.SendEncryptedFrame(plaintext, writeFn); err != nil {
			return fmt.Errorf("encrypt notification: %w", err)
		}
		return nil
	}
	if authState != webSocketAuthPlaintext {
		return nil
	}
	return writeFn(plaintext)
}

func writeNotificationToSession(s *melody.Session, plaintext []byte) {
	cs := getClientSession(s)
	if cs == nil && getWebSocketAuthState(s) == webSocketAuthUnsettled {
		// Transport mode still unknown: hold the notification rather than
		// guess. It is flushed or discarded once the client's first frame
		// arrives, or flushed when the settle grace expires.
		if queue := getNotificationQueue(s); queue != nil && queue.enqueue(plaintext) {
			return
		}
		// The queue refused it, so the session settled between the read above
		// and the enqueue. Re-read the encryption session or an upgrade that
		// landed in that window would be written with a stale nil and dropped.
		cs = getClientSession(s)
	}
	if err := writeNotificationFrame(frameWriter(s, cs), cs, getWebSocketAuthState(s), plaintext); err != nil {
		logWSWriteError(err, "broadcasting notification")
		closeSession(s)
	}
}

// notificationClientConnected tells the device monitor that someone is now
// listening for notifications, which is what it runs for.
func notificationClientConnected(st *state.State) {
	if monitor := st.DeviceMonitor(); monitor != nil {
		monitor.ClientConnected()
	}
}

func notificationClientDisconnected(st *state.State) {
	if monitor := st.DeviceMonitor(); monitor != nil {
		monitor.ClientDisconnected()
	}
}

// handleSSE returns an HTTP handler that streams notifications as Server-Sent
// Events. Each connected client gets its own broker subscription which is
// cleaned up on disconnect.
func handleSSE(notifBroker *broker.Broker, st *state.State, platformID string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// SSE has no paired sessions, so the request alone decides the grant.
		grant := sessionGrant(r, nil, platformID)
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming not supported", http.StatusInternalServerError)
			return
		}

		notifs, subID := notifBroker.Subscribe(100)
		defer notifBroker.Unsubscribe(subID)

		notificationClientConnected(st)
		defer notificationClientDisconnected(st)

		w.Header().Set("Content-Type", "text/event-stream")
		flusher.Flush()

		log.Info().Int("subscriber_id", subID).Msg("SSE client connected")

		for {
			select {
			case <-r.Context().Done():
				log.Info().Int("subscriber_id", subID).Msg("SSE client disconnected")
				return
			case <-st.GetContext().Done():
				return
			case notif, ok := <-notifs:
				if !ok {
					return
				}
				// Kiosk mode stops admitting unpaired clients. Its own state
				// notification arrives here as it turns on, which ends a
				// stream that was opened before.
				if grant.Access() == permissions.AccessLegacy && st.Kiosk().Active() {
					log.Info().Int("subscriber_id", subID).Msg("kiosk: closing unpaired SSE client")
					return
				}
				if !notificationAllowed(notif.Method, grant) {
					continue
				}

				obj := models.NotificationObject{
					JSONRPC: "2.0",
					Method:  notif.Method,
					Params:  notif.Params,
				}

				data, err := json.Marshal(obj)
				if err != nil {
					log.Error().Err(err).Msg("marshalling SSE notification")
					continue
				}

				if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
					log.Debug().Err(err).Msg("SSE write failed, client likely disconnected")
					return
				}
				flusher.Flush()
			}
		}
	}
}

// requestResult holds the result of processing a JSON-RPC request.
type requestResult struct {
	Result      any
	Error       *models.ErrorObject
	AfterWrite  func() // called after the response has been written to the client
	ID          models.RPCID
	ShouldReply bool
}

// processRequestObject parses and handles incoming JSON-RPC messages.
// Per JSON-RPC 2.0 spec:
// - Notifications (missing ID): server MUST NOT reply
// - Incoming responses: server MUST NOT reply
// - Requests: server MUST reply
func processRequestObject(
	methodMap *MethodMap,
	env requests.RequestEnv, //nolint:gocritic // single-use parameter in API handler
	msg []byte,
) requestResult {
	if !json.Valid(msg) {
		log.Warn().Msg("request payload is not valid JSON")
		return requestResult{ID: models.NullRPCID, Error: &JSONRPCErrorParseError, ShouldReply: true}
	}

	// try parse a request first, which has a method field
	var req models.RequestObject
	err := json.Unmarshal(msg, &req)

	if err == nil && req.JSONRPC != "2.0" {
		log.Warn().Str("version", req.JSONRPC).Msg("unsupported JSON-RPC version")
		return requestResult{ID: req.ID, Error: &JSONRPCErrorInvalidRequest, ShouldReply: true}
	}

	if err == nil && req.Method != "" {
		if req.ID.IsAbsent() {
			// Missing ID = notification per JSON-RPC 2.0 spec
			// Server MUST NOT reply to notifications
			log.Info().Str("method", req.Method).Msg("received notification, ignoring")
			return requestResult{ShouldReply: false}
		}

		// ID is present (could be null or valid value) - this is a request that needs a response
		started := time.Now()
		resp, rpcError := handleRequest(methodMap, env, req)
		log.Debug().
			Str("method", req.Method).
			Str("requestId", requestIDForLog(req.ID)).
			Dur("duration", time.Since(started)).
			Bool("error", rpcError != nil).
			Msg("api request handled")
		if rpcError != nil {
			return requestResult{ID: req.ID, Error: rpcError, ShouldReply: true}
		}

		// Unwrap ResponseWithCallback to extract the AfterWrite hook
		var afterWrite func()
		if rwc, ok := resp.(models.ResponseWithCallback); ok {
			resp = rwc.Result
			afterWrite = rwc.AfterWrite
		}

		return requestResult{ID: req.ID, Result: resp, AfterWrite: afterWrite, ShouldReply: true}
	}

	// otherwise try parse a response, which has an id field
	var resp models.ResponseObject
	err = json.Unmarshal(msg, &resp)
	if err == nil && !resp.ID.IsAbsent() {
		// This is an incoming response - handle it but don't reply
		err := handleResponse(resp)
		if err != nil {
			log.Error().Err(err).Msg("error handling response")
		}
		return requestResult{ShouldReply: false}
	}

	// can't identify the message
	return requestResult{ID: models.NullRPCID, Error: &JSONRPCErrorInvalidRequest, ShouldReply: true}
}

// handleWSMessage parses all incoming WS requests, identifies what type of
// JSON-RPC object they may be and forwards them to the appropriate function
// to handle that type of message.
//
// When encryption is enabled the handler also performs transparent
// decryption of encrypted frames and encryption of responses. The first
// frame on a new connection determines whether the session is encrypted
// (has v + e + t + s) or plaintext.
func handleWSMessage(
	methodMap *MethodMap,
	platform platforms.Platform,
	cfg *config.Instance,
	st *state.State,
	inTokenQueue chan<- *tokens.Token,
	confirmQueue chan<- chan error,
	db *database.Database,
	limitsManager *playtime.LimitsManager,
	profilesSvc *profiles.Service,
	player audio.Player,
	playbackManager audio.PlaybackManager,
	indexPauser *syncutil.Pauser,
	scrapePauser *syncutil.Pauser,
	backupPauser *syncutil.Pauser,
	encGateway *apimiddleware.EncryptionGateway,
	lastSeenTracker *apimiddleware.LastSeenTracker,
	tracker RequestTracker,
	binary bool,
) func(session *melody.Session, msg []byte) {
	deps := newRequestDeps(
		platform, cfg, st, inTokenQueue, confirmQueue, db, limitsManager, profilesSvc,
		player, playbackManager, indexPauser, scrapePauser, backupPauser,
	)
	return func(session *melody.Session, msg []byte) {
		trackerActive := false
		defer func() {
			if r := recover(); r != nil {
				if trackerActive && tracker != nil {
					tracker.RequestEnded()
				}
				log.Error().Interface("panic", r).Msg("panic in websocket handler")
				err := sendWSError(context.Background(), session, models.NullRPCID, JSONRPCErrorInternalError)
				if err != nil {
					logWSWriteError(err, "error sending panic error response")
				}
			}
		}()

		// Bracket the entire per-message lifecycle (decrypt → queue → dispatch →
		// marshal → write → AfterWrite) so the idle scheduler doesn't see
		// inFlight == 0 while queued or serialized work is still active.
		// Once a request is queued, the dispatcher ends the tracker after the
		// response write (or no-reply completion).
		if tracker != nil {
			tracker.RequestStarted()
			trackerActive = true
		}
		endTrackedRequest := func() {
			if trackerActive && tracker != nil {
				tracker.RequestEnded()
			}
			trackerActive = false
		}
		handoffTrackedRequest := func() {
			trackerActive = false
		}

		clientIP := apimiddleware.ParseRemoteIP(session.Request.RemoteAddr)
		isLocal := apimiddleware.IsLocalRequest(session.Request)
		platformID := ""
		if !isLocal {
			platformID = platform.ID()
		}
		var sourceIP string
		if clientIP != nil {
			sourceIP = clientIP.String()
		}
		encryptionEnabled := pairingRequired(cfg, st)

		// An unparseable RemoteAddr would collapse all such clients onto a
		// shared empty-string rate-limit bucket — a false positive could
		// then block every other unparseable client for the same auth
		// token. In practice net/http always populates RemoteAddr from the
		// underlying TCP conn, so this only fires if a future reverse-proxy
		// header parser writes a malformed value. Reject the connection
		// rather than risk a degenerate limiter state. Plaintext local
		// connections do not need a sourceIP and are not rate-limited per
		// (token, IP), so they are exempt.
		if sourceIP == "" && encryptionEnabled && !isLocal {
			log.Warn().
				Str("remote_addr", session.Request.RemoteAddr).
				Msg("ws: rejecting encrypted connection from unparseable remote addr")
			closeSession(session)
			endTrackedRequest()
			return
		}

		// Decrypt the incoming frame if needed and update the per-session
		// encryption state. Returns the plaintext to dispatch and the
		// resolved client session (or nil for plaintext sessions).
		plaintext, cs, ok := decryptIncomingFrame(
			session, msg, encGateway, encryptionEnabled, isLocal, sourceIP, binary)
		if !ok {
			endTrackedRequest()
			return
		}

		// Mark the paired client as recently seen. The tracker batches
		// these in memory and the flush goroutine persists them on a
		// 30-second cadence (and once more on graceful shutdown).
		// Plaintext sessions have no associated paired client, so cs is
		// nil and Touch is skipped.
		if cs != nil && lastSeenTracker != nil {
			lastSeenTracker.Touch(cs.AuthToken(), time.Now().Unix())
		}

		// Heartbeat ping/pong runs on the decrypted plaintext so encrypted
		// sessions get an encrypted pong, and remote plaintext probes are
		// rejected by decryptIncomingFrame before reaching this point.
		dispatcher := getOrCreateWSDispatcher(st.GetContext(), session, platform)

		if bytes.Equal(plaintext, []byte("ping")) {
			if err := dispatcher.enqueuePong(cs, tracker); err != nil {
				logWSWriteError(err, "queueing pong")
				endTrackedRequest()
				closeSession(session)
				return
			}
			handoffTrackedRequest()
			return
		}

		env := deps.newRequestEnv(
			st.GetContext(), dispatcher.inputSession, session.Request.RemoteAddr, platformID, isLocal,
		)
		env.ZapScriptHold = func() bool {
			return dispatcher.holdZapScript(st.AcquireZapScriptHold)
		}
		if levels := getLevelsHub(session); levels != nil {
			env.LevelsSubscribe = func(enabled bool) { levels.subscribe(session, enabled) }
		}
		if cs != nil {
			env.ClientRole = cs.ClientRole()
			env.PairedClientID = cs.PairedClientID()
		}
		env.APIKeyAuthenticated = apimiddleware.APIKeyAuthenticated(session.Request)

		if err := enqueueWSRequest(dispatcher, methodMap, &env, plaintext, cs, tracker); err != nil {
			var queueFullErr *wsRequestQueueFullError
			if errors.As(err, &queueFullErr) {
				log.Warn().
					Str("method", queueFullErr.method).
					Str("requestId", requestIDForLog(queueFullErr.requestID)).
					Str("priority", queueFullErr.priority.String()).
					Int("queueDepth", queueFullErr.depth).
					Int("queueCapacity", queueFullErr.capacity).
					Msg("websocket request rejected because queue is full")
				if queueFullErr.requestID.IsAbsent() {
					endTrackedRequest()
					return
				}
				dispatcher.enqueueResponse(&wsResponseJob{
					result: requestResult{
						ID:          queueFullErr.requestID,
						Error:       &JSONRPCErrorServerBusy,
						ShouldReply: true,
					},
					cs:      cs,
					tracker: tracker,
					method:  queueFullErr.method,
				})
				handoffTrackedRequest()
				return
			}

			log.Warn().Err(err).Msg("failed to queue websocket request")
			endTrackedRequest()
			if sendErr := sendWSEncryptedError(
				env.Context, session, cs, models.NullRPCID, JSONRPCErrorInternalError,
			); sendErr != nil {
				logWSWriteError(sendErr, "error sending queue failure response")
				closeSession(session)
			}
			return
		}
		handoffTrackedRequest()
	}
}

// frameOutcome classifies what decryptFrame found on the wire.
type frameOutcome uint8

const (
	// frameDecrypted is a subsequent frame on an established session.
	frameDecrypted frameOutcome = iota + 1
	// frameEstablished is an encrypted first frame; on success a new session
	// was created.
	frameEstablished
	// frameUnsupportedVersion is an encrypted first frame with a protocol
	// version this server does not speak.
	frameUnsupportedVersion
	// framePlaintext is a frame that is not encrypted at all.
	framePlaintext
)

// decryptedFrame is what decryptFrame found on the wire. session is set only
// when an encrypted first frame established a new session.
type decryptedFrame struct {
	session   *apimiddleware.ClientSession
	plaintext []byte
	outcome   frameOutcome
}

// decryptFrame is the transport-agnostic half of the encryption decision:
// decrypt on an established session, establish a session from an encrypted
// first frame, or report plaintext. Whether plaintext is acceptable and what
// to do with the connection on failure are the caller's decisions.
//
// binary says the message arrived as binary data rather than text. A first
// frame that arrives that way is a binary first frame, and the session it
// establishes speaks binary from then on; a session cannot change format
// partway through.
//
// The outcome is always set, even on error, so the caller can tell a frame
// that failed to decrypt from one that failed to establish a session.
func decryptFrame(
	cs *apimiddleware.ClientSession,
	msg []byte,
	encGateway *apimiddleware.EncryptionGateway,
	sourceIP string,
	transport string,
	binary bool,
) (decryptedFrame, error) {
	if cs != nil {
		if (cs.Format() == apimiddleware.FrameBinary) != binary {
			return decryptedFrame{outcome: frameDecrypted},
				fmt.Errorf("%w: frame format changed mid-session", apimiddleware.ErrInvalidFrame)
		}
		pt, decryptErr := cs.DecryptFrame(msg)
		if decryptErr != nil {
			return decryptedFrame{outcome: frameDecrypted}, fmt.Errorf("decrypt frame: %w", decryptErr)
		}
		return decryptedFrame{plaintext: pt, outcome: frameDecrypted}, nil
	}

	if binary {
		frame, parseErr := apimiddleware.ParseBinaryFirstFrame(msg)
		if parseErr != nil {
			return decryptedFrame{outcome: frameEstablished}, fmt.Errorf("parse first frame: %w", parseErr)
		}
		if frame.Version != apimiddleware.EncryptionProtoVersion {
			return decryptedFrame{outcome: frameUnsupportedVersion}, apimiddleware.ErrUnsupportedVersion
		}
		newCS, pt, establishErr := encGateway.EstablishBinarySession(frame, sourceIP, transport)
		if establishErr != nil {
			return decryptedFrame{outcome: frameEstablished}, fmt.Errorf("establish session: %w", establishErr)
		}
		return decryptedFrame{plaintext: pt, session: newCS, outcome: frameEstablished}, nil
	}

	if !apimiddleware.IsEncryptedFirstFrame(msg) {
		return decryptedFrame{plaintext: msg, outcome: framePlaintext}, nil
	}

	var frame apimiddleware.EncryptedFirstFrame
	if unmarshalErr := json.Unmarshal(msg, &frame); unmarshalErr != nil {
		return decryptedFrame{outcome: frameEstablished},
			fmt.Errorf("%w: malformed encrypted first frame", apimiddleware.ErrInvalidFrame)
	}
	if frame.Version != apimiddleware.EncryptionProtoVersion {
		return decryptedFrame{outcome: frameUnsupportedVersion}, apimiddleware.ErrUnsupportedVersion
	}
	newCS, pt, establishErr := encGateway.EstablishSessionForTransport(frame, sourceIP, transport)
	if establishErr != nil {
		return decryptedFrame{outcome: frameEstablished}, fmt.Errorf("establish session: %w", establishErr)
	}
	return decryptedFrame{plaintext: pt, session: newCS, outcome: frameEstablished}, nil
}

// binaryWriter is a connection that distinguishes binary messages from text,
// as a WebSocket does.
type binaryWriter interface {
	WriteBinary([]byte) error
}

// frameWriter is how this session's encrypted frames reach the wire: as
// binary messages when the session speaks binary and the connection tells
// the two apart, as plain writes otherwise.
func frameWriter(session sessionWriter, cs *apimiddleware.ClientSession) func([]byte) error {
	if cs != nil && cs.Format() == apimiddleware.FrameBinary {
		if bw, ok := session.(binaryWriter); ok {
			return bw.WriteBinary
		}
	}
	return session.Write
}

// decryptIncomingFrame is the encryption decision point for WebSocket frames.
// It handles three cases:
//
//   - The session already has an encryption state attached → decrypt with it.
//   - The session has no state and the frame looks like an encrypted first
//     frame → establish a new session.
//   - The frame is plaintext → allowed only when encryption is disabled or
//     the connection is loopback.
//
// Returns (plaintext bytes to dispatch, the active client session if any, ok).
// On policy rejection or decryption failure, the WebSocket is closed and the
// caller should return immediately.
func decryptIncomingFrame(
	session *melody.Session,
	msg []byte,
	encGateway *apimiddleware.EncryptionGateway,
	encryptionEnabled bool,
	isLocal bool,
	sourceIP string,
	binary bool,
) (plaintext []byte, cs *apimiddleware.ClientSession, ok bool) {
	cs = getClientSession(session)
	frame, err := decryptFrame(cs, msg, encGateway, sourceIP, apimiddleware.TransportWebSocket, binary)
	switch frame.outcome {
	case frameDecrypted:
		if err != nil {
			log.Warn().Err(err).Msg("ws: decryption failed on established session")
			closeSession(session)
			return nil, nil, false
		}
		return frame.plaintext, cs, true

	case frameEstablished:
		if err != nil {
			log.Warn().Err(err).Msg("ws: failed to establish encrypted session")
			closeSession(session)
			return nil, nil, false
		}
		setClientSession(session, frame.session)
		settleWebSocketTransport(session, webSocketAuthEncrypted, false)
		return frame.plaintext, frame.session, true

	case frameUnsupportedVersion:
		data, marshalErr := unsupportedEncryptionVersionResponse()
		if marshalErr == nil {
			sendWSPlaintext(session, data)
		}
		closeSession(session)
		return nil, nil, false

	case framePlaintext:
		// Plaintext frame: only allowed when encryption is disabled, or from
		// loopback (localhost is always exempt so the TUI / local clients keep
		// working without pairing).
		if encryptionEnabled && !isLocal {
			data, marshalErr := encryptionRequiredErrorResponse()
			if marshalErr == nil {
				sendWSPlaintext(session, data)
			}
			closeSession(session)
			return nil, nil, false
		}
		// The client spoke plaintext, so the transport mode is now settled and
		// anything queued while it was unknown can be released in the clear.
		settleWebSocketTransport(session, webSocketAuthPlaintext, false)
		return msg, nil, true

	default:
		log.Error().Uint8("outcome", uint8(frame.outcome)).Msg("ws: unhandled frame outcome")
		closeSession(session)
		return nil, nil, false
	}
}

// writePong sends a "pong" heartbeat reply to the client. Plaintext
// sessions get the raw "pong" bytes; encrypted sessions go through
// SendEncryptedFrame so the encrypt + enqueue happens under the
// per-session mutex (preventing wire reorder against concurrent
// broadcasts).
//
// writeFn receives the bytes to emit on the wire. Production callers pass
// session.Write from a melody session; tests pass a capturing function to
// inspect the wire shape without mocking melody.
func writePong(writeFn func([]byte) error, cs *apimiddleware.ClientSession) error {
	if cs == nil {
		if err := writeFn([]byte("pong")); err != nil {
			return fmt.Errorf("write plaintext pong: %w", err)
		}
		return nil
	}
	if err := cs.SendEncryptedFrame([]byte("pong"), writeFn); err != nil {
		return fmt.Errorf("send encrypted pong: %w", err)
	}
	return nil
}

// sendWSEncryptedResponse marshals a JSON-RPC response and sends it over the
// WebSocket, encrypting it if the session has an established encryption
// session, otherwise sending it as plaintext. For encrypted sessions the
// encrypt + enqueue happens under the per-session mutex via
// SendEncryptedFrame so concurrent writers cannot reorder counters on the
// wire.
func sendWSEncryptedResponse(
	ctx context.Context,
	session sessionWriter,
	cs *apimiddleware.ClientSession,
	id models.RPCID,
	result any,
) error {
	if cs == nil {
		return sendWSResponse(ctx, session, id, result)
	}
	resp := models.ResponseObject{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
	marshalStarted := time.Now()
	data, err := marshalDiagnosticResponse(ctx, resp)
	marshalDuration := time.Since(marshalStarted)
	if err != nil {
		return fmt.Errorf("marshal response: %w", err)
	}
	endWrite := apidiag.Begin(ctx, apidiag.ResponseWrite)
	defer endWrite()
	writeStarted := time.Now()
	writeErr := cs.SendEncryptedFrame(data, frameWriter(session, cs))
	apidiag.RecordError(ctx, writeErr)
	logWebSocketTransportTiming(
		id, "result", true, len(data), marshalDuration, time.Since(writeStarted), writeErr,
	)
	if writeErr != nil {
		return fmt.Errorf("send encrypted response: %w", writeErr)
	}
	return nil
}

// sendWSEncryptedError sends a JSON-RPC error, encrypted if the session is
// encrypted. For encrypted sessions the encrypt + enqueue happens under
// the per-session mutex via SendEncryptedFrame so concurrent writers
// cannot reorder counters on the wire.
func sendWSEncryptedError(
	ctx context.Context,
	session sessionWriter,
	cs *apimiddleware.ClientSession,
	id models.RPCID,
	rpcErr models.ErrorObject,
) error {
	if cs == nil {
		return sendWSError(ctx, session, id, rpcErr)
	}
	resp := models.ResponseErrorObject{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcErr,
	}
	marshalStarted := time.Now()
	data, err := marshalDiagnosticResponse(ctx, resp)
	marshalDuration := time.Since(marshalStarted)
	if err != nil {
		return fmt.Errorf("marshal error response: %w", err)
	}
	endWrite := apidiag.Begin(ctx, apidiag.ResponseWrite)
	defer endWrite()
	writeStarted := time.Now()
	writeErr := cs.SendEncryptedFrame(data, frameWriter(session, cs))
	apidiag.RecordError(ctx, writeErr)
	logWebSocketTransportTiming(
		id, "error", true, len(data), marshalDuration, time.Since(writeStarted), writeErr,
	)
	if writeErr != nil {
		return fmt.Errorf("send encrypted error: %w", writeErr)
	}
	return nil
}

func handlePostRequest(
	methodMap *MethodMap,
	platform platforms.Platform,
	cfg *config.Instance,
	st *state.State,
	inTokenQueue chan<- *tokens.Token,
	confirmQueue chan<- chan error,
	db *database.Database,
	limitsManager *playtime.LimitsManager,
	profilesSvc *profiles.Service,
	player audio.Player,
	playbackManager audio.PlaybackManager,
	indexPauser *syncutil.Pauser,
	scrapePauser *syncutil.Pauser,
	backupPauser *syncutil.Pauser,
	tracker RequestTracker,
) func(w http.ResponseWriter, r *http.Request) {
	deps := newRequestDeps(
		platform, cfg, st, inTokenQueue, confirmQueue, db, limitsManager, profilesSvc,
		player, playbackManager, indexPauser, scrapePauser, backupPauser,
	)
	return func(w http.ResponseWriter, r *http.Request) {
		// Bracket the entire request lifecycle (read body → dispatch →
		// marshal → Write → Flush → AfterWrite) so the idle scheduler
		// doesn't see inFlight == 0 while a response is still being
		// serialized.
		if tracker != nil {
			tracker.RequestStarted()
			defer tracker.RequestEnded()
		}

		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType != "application/json" {
			http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
			return
		}

		const maxPostBodySize = 1 << 20 // 1MB
		r.Body = http.MaxBytesReader(w, r.Body, maxPostBodySize)

		body, err := io.ReadAll(r.Body)
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			switch {
			case errors.As(err, &maxBytesErr):
				log.Warn().Err(err).Msg("request body too large")
				http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			case errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF):
				log.Warn().Err(err).Msg("client disconnected during request body read")
				http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			default:
				log.Error().Err(err).Msg("failed to read request body")
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			}
			return
		}

		// Apply a method-specific deadline while preserving client-disconnect
		// cancellation from the HTTP request and app-shutdown cancellation.
		method := methodFromAPIRequestPayload(body)
		reqCtx, reqCancel := requestContextForAPIMethod(r.Context(), method)
		stopAppCancel := context.AfterFunc(st.GetContext(), reqCancel)
		defer func() {
			stopAppCancel()
			reqCancel()
		}()
		diagnosticEnv := requests.RequestEnv{Database: db, State: st}
		reqCtx, diagnostics := beginAPIDiagnostics(reqCtx, methodMap, &diagnosticEnv, method, apidiag.HTTP, 0)
		defer diagnostics.Finish()

		isLocal := apimiddleware.IsLocalRequest(r)
		platformID := ""
		if !isLocal {
			platformID = platform.ID()
		}
		env := deps.newRequestEnv(reqCtx, nil, r.RemoteAddr, platformID, isLocal)
		env.APIKeyAuthenticated = apimiddleware.APIKeyAuthenticated(r)

		result := processRequestObject(methodMap, env, body)
		if !result.ShouldReply {
			// Notifications and incoming responses don't get replies
			w.WriteHeader(http.StatusNoContent)
			return
		}

		var respBody []byte
		responseType := "result"
		endBuild := apidiag.Begin(env.Context, apidiag.ResponseBuild)
		defer endBuild()
		marshalStarted := time.Now()
		if result.Error != nil {
			responseType = "error"
			errorResp := models.ResponseErrorObject{
				JSONRPC: "2.0",
				ID:      result.ID,
				Error:   result.Error,
			}
			respBody, err = json.Marshal(errorResp)
			if err != nil {
				apidiag.RecordError(env.Context, err)
				if !isAPIContextFailure(env.Context, err) {
					log.Error().Err(err).Msg("error marshalling error response")
				}
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
		} else {
			resp := models.ResponseObject{
				JSONRPC: "2.0",
				ID:      result.ID,
				Result:  result.Result,
			}
			respBody, err = json.Marshal(resp)
			if err != nil {
				apidiag.RecordError(env.Context, err)
				if !isAPIContextFailure(env.Context, err) {
					log.Error().Err(err).Msg("error marshalling response")
				}
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
		}
		marshalDuration := time.Since(marshalStarted)
		endBuild()

		endWrite := apidiag.Begin(env.Context, apidiag.ResponseWrite)
		defer endWrite()
		writeStarted := time.Now()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		writtenBytes, writeErr := w.Write(respBody)
		if writeErr != nil {
			apidiag.RecordError(env.Context, writeErr)
			if !isAPIContextFailure(env.Context, writeErr) {
				log.WithLevel(httpResponseWriteLogLevel(writeErr)).Err(writeErr).Msg("failed to write response")
			}
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		log.Debug().
			Str("method", method).
			Str("requestId", requestIDForLog(result.ID)).
			Str("responseType", responseType).
			Int("responseBytes", len(respBody)).
			Int("writtenBytes", writtenBytes).
			Dur("marshalDuration", marshalDuration).
			Dur("writeDuration", time.Since(writeStarted)).
			Bool("writeError", writeErr != nil).
			Msg("http response transport timing")
		endWrite()
		if result.AfterWrite != nil {
			endAfterWrite := apidiag.Begin(env.Context, apidiag.AfterWrite)
			defer endAfterWrite()
			result.AfterWrite()
		}
	}
}

// Start starts the API web server and blocks until it shuts down.
func Start(
	platform platforms.Platform,
	cfg *config.Instance,
	st *state.State,
	inTokenQueue chan<- *tokens.Token,
	confirmQueue chan<- chan error,
	db *database.Database,
	limitsManager *playtime.LimitsManager,
	profilesSvc *profiles.Service,
	notifBroker *broker.Broker,
	player audio.Player,
	playbackManager audio.PlaybackManager,
	indexPauser *syncutil.Pauser,
	scrapePauser *syncutil.Pauser,
	backupPauser *syncutil.Pauser,
	tracker RequestTracker,
) error {
	return StartWithReady(
		platform, cfg, st, inTokenQueue, confirmQueue, db, limitsManager, profilesSvc,
		notifBroker, player, playbackManager, indexPauser, scrapePauser, backupPauser, tracker, nil, nil,
	)
}

// StartWithReady starts the API web server and reports bind success or failure
// before blocking for shutdown. This lets service startup fail synchronously
// when the configured API port is unavailable.
//
// When startup is non-nil the listener is already bound and serving the
// startup page, so this reuses it and swaps the full router in rather than
// binding a second time.
func StartWithReady(
	platform platforms.Platform,
	cfg *config.Instance,
	st *state.State,
	inTokenQueue chan<- *tokens.Token,
	confirmQueue chan<- chan error,
	db *database.Database,
	limitsManager *playtime.LimitsManager,
	profilesSvc *profiles.Service,
	notifBroker *broker.Broker,
	player audio.Player,
	playbackManager audio.PlaybackManager,
	indexPauser *syncutil.Pauser,
	scrapePauser *syncutil.Pauser,
	backupPauser *syncutil.Pauser,
	tracker RequestTracker,
	ready chan<- error,
	startup *StartupServer,
) error {
	return StartWithListener(
		ListenerOptions{}, platform, cfg, st, inTokenQueue, confirmQueue, db, limitsManager, profilesSvc,
		notifBroker, player, playbackManager, indexPauser, scrapePauser, backupPauser, tracker, ready, startup,
	)
}

type servingListener struct {
	net.Listener
	accepting func()
}

func (l *servingListener) Accept() (net.Conn, error) {
	l.accepting()
	return l.Listener.Accept() //nolint:wrapcheck // Preserve net.Error behavior for http.Server.
}

// BluetoothHost is what the API needs from the Bluetooth manager: a
// peripheral to serve on whenever an adapter is ready, and whether it is
// serving now.
type BluetoothHost interface {
	OnPeripheral(fn bluetooth.PeripheralFunc) (unregister func())
	Serving() bool
}

// ListenerOptions supplies transport resources and an optional per-listener key provider.
// APIKeys must be safe for concurrent calls. Nil preserves standalone configuration.
//
// Network additionally binds the configured TCP address and serves the same API
// on it, exactly as a standalone server would: clients of that listener are
// checked against the configured keys, pairing, encryption, IP filter, rate
// limits and origins, and APIKeys authenticates nobody there. It is only valid
// with a supplied Listener, because a standalone server already binds TCP. A
// failed bind is logged and the supplied listener is served alone.
//
// One rule differs from standalone: no TCP client is local, loopback included.
// An embedding app shares loopback with every other app on the device, so such
// clients authenticate, pair and are filtered and rate limited like LAN clients.
// Only Unix peers of the supplied listener are local.
//
// OnNetwork is called at most once, from the server goroutine, with the TCP port
// actually bound. It is not called when Network is false or the bind failed, and
// it must return promptly.
type ListenerOptions struct {
	Listener net.Listener
	APIKeys  apimiddleware.APIKeyProvider
	// Bluetooth, when set, also serves the API over Bluetooth Low Energy
	// whenever it has an adapter ready.
	Bluetooth BluetoothHost
	// ClientEvents, when set, hears when an API client session starts and
	// ends, for the client hooks.
	ClientEvents ClientEvents
	OnNetwork    func(port int)
	Network      bool
}

// StartWithListener serves the existing API on a host-supplied listener. Ownership
// transfers to this call; cancellation and server exit close it. A nil listener
// retains standalone TCP behavior. Unix clients require keys even when standalone
// key configuration is empty; TCP authentication and pairing behavior are unchanged.
// A supplied listener and a startup server are mutually exclusive: the startup
// server already owns the listener it bound.
func StartWithListener(
	opts ListenerOptions,
	platform platforms.Platform,
	cfg *config.Instance,
	st *state.State,
	inTokenQueue chan<- *tokens.Token,
	confirmQueue chan<- chan error,
	db *database.Database,
	limitsManager *playtime.LimitsManager,
	profilesSvc *profiles.Service,
	notifBroker *broker.Broker,
	player audio.Player,
	playbackManager audio.PlaybackManager,
	indexPauser *syncutil.Pauser,
	scrapePauser *syncutil.Pauser,
	backupPauser *syncutil.Pauser,
	tracker RequestTracker,
	ready chan<- error,
	startup *StartupServer,
) error {
	listener := opts.Listener
	var readyOnce sync.Once
	notifyReady := func(err error) {
		readyOnce.Do(func() {
			if ready != nil {
				ready <- err
			}
		})
	}
	if startup != nil && listener != nil {
		_ = listener.Close()
		err := errors.New("a supplied listener cannot be combined with a startup server")
		notifyReady(err)
		st.StopService()
		return err
	}
	if opts.Network && listener == nil {
		err := errors.New("the network listener option requires a supplied listener")
		notifyReady(err)
		st.StopService()
		return err
	}

	waitThumbReap := methods.InitMediaThumbCache(platform, cfg)
	defer waitThumbReap()

	// Extract port from listen address or use default
	port := cfg.APIPort()
	listenAddr := cfg.APIListen()
	if _, portStr, err := net.SplitHostPort(listenAddr); err == nil && portStr != "" {
		if p, err := strconv.Atoi(portStr); err == nil {
			port = p
		}
	}

	switch {
	case startup != nil:
		// The listener was bound before the databases opened so startup had
		// somewhere to report. Reuse it; binding again would fail.
		listener = startup.Listener()
		port = startup.Port()
		log.Debug().Int("port", port).Msg("reusing startup listener for API server")
	case listener != nil:
		log.Info().Stringer("listen", listener.Addr()).Msg("starting HTTP server on supplied listener")
	default:
		log.Info().Str("listen", listenAddr).Msg("starting HTTP server")
		log.Debug().Msg("HTTP server attempting to bind")

		// Bind before reporting startup success so callers can fail fast when
		// the configured API port is already in use, and before the origin
		// lists are built so a port-zero bind resolves to the port they
		// advertise.
		lc := &net.ListenConfig{}
		bound, err := lc.Listen(st.GetContext(), "tcp", listenAddr)
		if err != nil {
			bindErr := fmt.Errorf("failed to bind API listener: %w", err)
			LogBindFailure(bindErr)
			notifyReady(bindErr)
			st.StopService()
			return bindErr
		}
		listener = bound
	}

	// The network listener is an addition to a working private listener, so a
	// port that cannot be bound costs remote access and nothing else.
	var networkListener net.Listener
	if opts.Network {
		lc := &net.ListenConfig{}
		bound, err := lc.Listen(st.GetContext(), "tcp", listenAddr)
		if err != nil {
			log.Warn().Err(err).Str("listen", listenAddr).
				Msg("failed to bind network API listener, serving the supplied listener only")
		} else {
			networkListener = bound
			defer func() { _ = networkListener.Close() }()
			log.Info().Stringer("listen", bound.Addr()).Msg("starting HTTP server on network listener")
		}
	}

	if startup == nil {
		defer func() { _ = listener.Close() }()

		// If port 0 was requested, adopt the port actually bound so callers
		// can discover it and every allowed origin carries the real port.
		portListener := listener
		if networkListener != nil {
			portListener = networkListener
		}
		if port == 0 {
			if addr, ok := portListener.Addr().(*net.TCPAddr); ok {
				port = addr.Port
				_ = cfg.SetAPIPort(port)
			}
		}
	}

	baseOrigins := make([]string, 0, len(allowedOrigins)+4)
	baseOrigins = append(baseOrigins, allowedOrigins...)
	baseOrigins = append(baseOrigins,
		fmt.Sprintf("http://localhost:%d", port),
		fmt.Sprintf("https://localhost:%d", port),
		fmt.Sprintf("http://127.0.0.1:%d", port),
		fmt.Sprintf("https://127.0.0.1:%d", port),
	)

	localIPsProvider := LocalIPsProvider(helpers.GetAllLocalIPs)
	localIPs := localIPsProvider()
	for _, localIP := range localIPs {
		log.Debug().Msgf("adding local IP to allowed origins: %s", localIP)
	}

	// Build static origins (base + host names). Local IP origins are
	// checked dynamically because network interfaces may appear after startup.
	staticOrigins := buildStaticAllowedOrigins(baseOrigins, nil, port)

	hostname, hostErr := os.Hostname()
	if hostErr != nil {
		log.Warn().Err(hostErr).Msg("could not read OS hostname for allowed origins")
	}
	hostNames := localHostNames(hostname)
	if len(hostNames) > 0 {
		staticOrigins = append(staticOrigins, expandHostNameOrigins(hostNames, port)...)
		log.Debug().Strs("hostnames", hostNames).Msg("added host names to allowed origins")
	}

	log.Debug().Msgf("staticOrigins: %v", staticOrigins)
	log.Info().Bool("encryption", cfg.EncryptionEnabled()).Msg("API remote connection encryption")

	// Create origin validator that checks static origins + dynamic local IP/custom origins.
	originValidator := makeOriginValidator(staticOrigins, localIPsProvider, cfg.AllowedOrigins, port)

	r := chi.NewRouter()

	remoteRejections := newRemoteRejectionLog(clockwork.NewRealClock())

	rateLimiter := apimiddleware.NewIPRateLimiter()
	rateLimiter.StartCleanup(st.GetContext())

	// Pairing endpoints have a much more aggressive rate limit (1 req/sec
	// per IP) to throttle online PIN guessing attacks. The PAKE protocol
	// itself prevents offline attacks, but rate limiting is defense in
	// depth against the only feasible online attack: trying many PINs.
	pairingRateLimiter := apimiddleware.NewIPRateLimiterWithLimits(rate.Limit(1), 1)
	pairingRateLimiter.StartCleanup(st.GetContext())

	keyProvider := opts.APIKeys
	if keyProvider == nil {
		keyProvider = config.GetAPIKeys
	}
	authConfig := apimiddleware.NewAuthConfig(keyProvider)
	if opts.Network && opts.APIKeys != nil {
		// Two listeners, two sets of credentials: the supplied provider is
		// confined to the supplied listener, and network clients get the
		// configured keys as they would from a standalone server.
		authConfig = apimiddleware.NewListenerAuthConfig(config.GetAPIKeys, opts.APIKeys)
	}

	// Global middleware applied to all routes. IP filtering is applied
	// per-group: non-WS transports use NonWSIPFilterMiddleware
	// (deny-by-default for remote), while pairing, app, health, and
	// WebSocket routes remain remote-accessible.
	r.Use(middleware.Recoverer)
	r.Use(apimiddleware.UnixAuthMiddleware(authConfig))
	r.Use(cors.Handler(cors.Options{
		AllowOriginFunc: originValidator,
		AllowedMethods:  []string{"GET", "POST", "OPTIONS"},
		AllowedHeaders:  []string{"Accept", "Content-Type", "Authorization"},
		ExposedHeaders:  []string{},
	}))
	r.Use(privateNetworkAccessMiddleware)

	// Rate limiting only for API routes, not static assets
	apiRateLimitMiddleware := apimiddleware.HTTPRateLimitMiddleware(rateLimiter)
	nonWSIPFilter := apimiddleware.NonWSIPFilterMiddleware(cfg.AllowedIPs)

	if config.IsDevelopmentVersion() {
		r.Mount("/debug", middleware.Profiler())
		log.Info().Msg("pprof endpoints enabled at /debug/pprof/")
	}

	methodMap := NewMethodMap()

	// Construct the pairing manager and the encryption session manager.
	// Both have background cleanup goroutines tied to the service context.
	pairingMgr := NewPairingManager(db.UserDB, st.Notifications)
	pairingMgr.StartCleanup(st.GetContext())

	// Register pairing RPC methods. These close over the pairingMgr so
	// they must be added after it is created, not in NewMethodMap().
	if err := methodMap.AddMethod(models.MethodClientsPairStart,
		methods.HandleClientsPairStart(pairingMgr), false); err != nil {
		log.Error().Err(err).Msg("error adding clients.pair.start method")
	}
	if err := methodMap.AddMethod(models.MethodClientsPairCancel,
		methods.HandleClientsPairCancel(pairingMgr), false); err != nil {
		log.Error().Err(err).Msg("error adding clients.pair.cancel method")
	}

	// The address remote clients reach the API at is the one actually bound,
	// which a listener the host supplied for itself is not.
	var networkAddr net.Addr
	switch {
	case networkListener != nil:
		networkAddr = networkListener.Addr()
	case opts.Listener == nil:
		networkAddr = listener.Addr()
	}
	// The Bluetooth transport is built further down, once everything it
	// shares with the other transports exists, and before anything can
	// call the method.
	var bleServing func() bool
	endpoints := methods.DeviceEndpoints{
		Port:      port,
		Name:      func() string { return discovery.ResolveInstanceName(cfg) },
		Addresses: networkAddresses(networkAddr, localIPsProvider),
	}
	if opts.Bluetooth != nil {
		endpoints.BLE = func() bool { return bleServing != nil && bleServing() }
	}
	if err := methodMap.AddMethod(models.MethodDeviceEndpoints,
		methods.HandleDeviceEndpoints(endpoints), false); err != nil {
		log.Error().Err(err).Msg("error adding device.endpoints method")
	}

	encGateway := apimiddleware.NewEncryptionGateway(db.UserDB)
	encGateway.StartCleanup(st.GetContext())

	// LastSeen tracker batches paired-client activity in memory and
	// flushes to Clients.LastSeenAt every few minutes. A final flush runs
	// on graceful shutdown via StartFlushLoop's ctx.Done() branch.
	lastSeenTracker := apimiddleware.NewLastSeenTracker(db.UserDB)
	lastSeenDone := lastSeenTracker.StartFlushLoop(st.GetContext(), apimiddleware.DefaultLastSeenFlushInterval)
	defer func() {
		<-lastSeenDone
	}()

	if opts.Bluetooth != nil {
		bt := newBLETransport(&bleTransportDeps{
			core: newRequestDeps(
				platform, cfg, st, inTokenQueue, confirmQueue, db, limitsManager, profilesSvc,
				player, playbackManager, indexPauser, scrapePauser, backupPauser,
			),
			methodMap:    methodMap,
			encGateway:   encGateway,
			lastSeen:     lastSeenTracker,
			tracker:      tracker,
			pairing:      pairingMgr,
			notifBroker:  notifBroker,
			clientEvents: opts.ClientEvents,
		})
		bleServing = bt.isServing
		bt.unregister = opts.Bluetooth.OnPeripheral(bt.serve)
		defer bt.stop()
	}

	session := newWebSocketSession()
	defer func() {
		if err := session.Close(); err != nil {
			log.Error().Err(err).Msg("WebSocket session close error")
		}
	}()
	session.Upgrader.CheckOrigin = func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		log.Debug().Msgf("websocket origin: %s", origin)
		return isAllowedOrigin(origin, staticOrigins, localIPsProvider, cfg.AllowedOrigins, port, true, "websocket")
	}
	// melody's Session.Write is a non-blocking enqueue onto a per-session
	// output channel (default size 256). When that channel fills, the
	// frame is silently dropped and Write still returns nil — for
	// encrypted sessions this would silently desync the send counter
	// against the wire and the client's next decrypt would fail GCM auth.
	// Force-close the underlying TCP connection so the session is torn
	// down promptly and the client reconnects cleanly instead of seeing
	// unexplained decryption errors.
	//
	// We bypass session.Close() here because it would enqueue a
	// CloseMessage envelope onto the same full output channel and re-enter
	// this errorHandler in an infinite recursion. Closing the underlying
	// conn directly causes writePump to fail on its next write, exit, and
	// run the normal session close path.
	levels := newLevelsHub(playbackManager)
	session.HandleConnect(func(s *melody.Session) {
		levels.attach(s)
		attachClientPresence(s, opts.ClientEvents)
		startWebSocketAuthDeadline(s, webSocketAuthenticationTimeout)
		startWebSocketSettleGrace(s, webSocketSettleGrace)
		notificationClientConnected(st)
	})
	session.HandleDisconnect(func(s *melody.Session) {
		stopWebSocketAuthDeadline(s)
		stopWebSocketSettleGrace(s)
		closeWSDispatcher(s)
		levels.remove(s)
		getClientPresence(s).disconnect()
		notificationClientDisconnected(st)
	})
	session.HandleError(func(s *melody.Session, herr error) {
		if errors.Is(herr, melody.ErrMessageBufferFull) {
			cs := getClientSession(s)
			if cs != nil {
				tok := cs.AuthToken()
				if len(tok) > 8 {
					tok = tok[:8] + "..."
				}
				log.Warn().
					Str("auth_token", tok).
					Msg("ws: encrypted session output buffer full, force-closing to avoid counter desync")
			} else {
				log.Warn().Msg("ws: plaintext session output buffer full, force-closing")
			}
			if conn := s.WebsocketConnection(); conn != nil {
				if cerr := conn.Close(); cerr != nil {
					log.Debug().Err(cerr).Msg("ws: error force-closing overflowed session")
				}
			}
		}
	})
	if lock := st.Kiosk(); lock != nil {
		lock.OnChange(func(status kiosk.Status) {
			if status.Active() {
				closeUnpairedSessions(session, platform.ID())
			}
		})
	}
	wsNotifications, wsSubID := notifBroker.Subscribe(100)
	go func() {
		broadcastNotifications(st, session, platform.ID(), wsNotifications)
		notifBroker.Unsubscribe(wsSubID)
	}()

	// Pairing endpoints — accessible to remote clients (rate-limited only).
	// Unencrypted by design: PAKE establishes the shared key without ever
	// transmitting it.
	//
	// Both limiters are stacked: the general apiRateLimitMiddleware runs
	// first (cheap check, shared budget) and the stricter pairingRateMiddleware
	// (1 req/sec per IP) runs second. Stacking prevents a client from
	// pairing while simultaneously scraping other endpoints from the same
	// IP, and provides defense in depth if pairingRateLimiter is ever
	// misconfigured.
	pairingRateMiddleware := apimiddleware.HTTPRateLimitMiddleware(pairingRateLimiter)
	idleMiddleware := newIdleTrackMiddleware(tracker)
	r.Group(func(r chi.Router) {
		r.Use(apiRateLimitMiddleware)
		r.Use(pairingRateMiddleware)
		r.Use(middleware.NoCache)
		r.Use(middleware.Timeout(config.APIRequestTimeout))
		r.Use(idleMiddleware)
		r.Post("/api/pair/start", pairingMgr.HandlePairStart())
		r.Post("/api/pair/finish", pairingMgr.HandlePairFinish())
	})

	// WebSocket handler. When encryption is disabled, API key auth is
	// enforced at upgrade time. When encryption is enabled, auth is
	// deferred to the first encrypted frame — successful first-frame
	// decryption proves the client holds a valid pairing key. Localhost is
	// always exempt.
	wsHandler := func(w http.ResponseWriter, r *http.Request, version string) {
		if !pairingRequired(cfg, st) {
			if !apimiddleware.WebSocketAuthHandler(authConfig, r) {
				if !apimiddleware.IsLocalRequest(r) {
					remoteRejections.record(r, rejectReasonAPIKey)
				}
				http.Error(w, "Unauthorized: API key required", http.StatusUnauthorized)
				return
			}
			if !apimiddleware.IsLocalRequest(r) &&
				!apimiddleware.APIKeyAuthenticated(r) && !permissions.LegacyEnabled(platform.ID()) {
				remoteRejections.record(r, rejectReasonUnencrypted)
				http.Error(w, "authentication required", http.StatusUnauthorized)
				return
			}
		}
		if !websocket.IsWebSocketUpgrade(r) {
			log.Debug().Str("version", version).Msg("non-websocket request rejected on websocket endpoint")
			http.Error(w, "websocket upgrade required", http.StatusBadRequest)
			return
		}
		// The transport mode is not known until the client's first frame: an
		// encryption setting of false means encryption is optional, not absent,
		// so a paired client can still negotiate an encrypted session. Starting
		// as plaintext would let notifications broadcast in that window go out
		// in the clear to a client that has already switched to encrypted, so
		// they are queued instead until the first frame settles the mode or
		// the settle grace runs out.
		authState := webSocketAuthUnsettled
		if pairingRequired(cfg, st) && !apimiddleware.IsLocalRequest(r) {
			authState = webSocketAuthPending
		}
		err := session.HandleRequestWithKeys(w, r, map[string]any{
			melodySessionAuthStateKey:  authState,
			melodySessionNotifQueueKey: &wsNotificationQueue{},
		})
		if err != nil {
			log.Warn().Err(err).Str("version", version).Msg("websocket upgrade failed")
		}
	}

	// WebSocket routes — open to remote clients regardless of AllowedIPs.
	// Encryption (when enabled) or API key auth (when disabled) is the
	// security mechanism here.
	mountWebSocketRoutes(r, apiRateLimitMiddleware, wsHandler)

	// Non-WebSocket API routes (HTTP POST + REST GET) — restricted to
	// localhost by default; remote access requires explicit AllowedIPs.
	// These transports do not support encryption; the IP allowlist plus
	// API key auth are the security boundary.
	//
	// idleMiddleware is intentionally absent here: handlePostRequest calls
	// tracker.RequestStarted / RequestEnded itself at the closure entry so
	// the bracket covers the full lifecycle (body read → dispatch → write →
	// AfterWrite). Adding the chi-layer middleware would double-count.
	r.Group(func(r chi.Router) {
		r.Use(nonWSIPFilter)
		r.Use(apimiddleware.HTTPAuthMiddleware(authConfig))
		// JSON-RPC method policy is the authority boundary here. Keeping POST
		// dispatch reachable preserves explicitly open authentication bootstrap
		// methods; all missing or newly registered methods still fail closed in
		// handleRequest.
		r.Use(apiRateLimitMiddleware)
		r.Use(middleware.NoCache)
		// Method handlers apply their own deadline after parsing JSON-RPC.
		// Server ReadTimeout bounds body reads without limiting backup work.

		postHandler := handlePostRequest(
			methodMap, platform, cfg, st,
			inTokenQueue, confirmQueue,
			db, limitsManager, profilesSvc, player, playbackManager,
			indexPauser, scrapePauser, backupPauser, tracker,
		)
		r.Post("/api", postHandler)
		r.Post("/api/v0", postHandler)
		r.Post("/api/v0.1", postHandler)
	})

	// REST run endpoints — allow_run bypasses IP filter when configured,
	// since the handler validates content against the allow_run patterns.
	runIPFilter := apimiddleware.RunIPFilterMiddleware(cfg.AllowedIPs, cfg.HasAllowRun)
	r.Group(func(r chi.Router) {
		r.Use(runIPFilter)
		r.Use(apimiddleware.HTTPAuthMiddleware(authConfig))
		r.Use(apiRateLimitMiddleware)
		r.Use(middleware.NoCache)
		r.Use(middleware.Timeout(config.APIRequestTimeout))
		r.Use(idleMiddleware)

		runHandler := methods.HandleRunRest(cfg, st, inTokenQueue)
		r.Get("/l/*", runHandler) // DEPRECATED
		r.Get("/r/*", runHandler)
		r.Get("/run/*", runHandler)
	})

	// SSE routes (long-lived connections, no request timeout). Same
	// localhost-by-default policy as the non-WS API routes.
	r.Group(func(r chi.Router) {
		r.Use(nonWSIPFilter)
		r.Use(apimiddleware.HTTPAuthMiddleware(authConfig))
		r.Use(legacyAdmissionMiddleware(st, platform.ID(), remoteRejections))
		r.Use(apiRateLimitMiddleware)
		r.Use(middleware.NoCache)

		sseHandler := handleSSE(notifBroker, st, platform.ID())
		r.Get("/api/events", sseHandler)
		r.Get("/api/v0/events", sseHandler)
		r.Get("/api/v0.1/events", sseHandler)
	})

	// A client chooses its frame format by how it sends its first frame:
	// text for the JSON envelope, binary for the binary one.
	for _, binary := range []bool{false, true} {
		handler := handleWSMessage(
			methodMap, platform, cfg, st, inTokenQueue, confirmQueue,
			db, limitsManager, profilesSvc, player, playbackManager, indexPauser, scrapePauser, backupPauser,
			encGateway, lastSeenTracker, tracker, binary,
		)
		if binary {
			session.HandleMessageBinary(handler)
		} else {
			session.HandleMessage(handler)
		}
	}

	// Static app assets
	r.Get("/app/*", handleApp)
	r.Get("/app", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/app/", http.StatusFound)
	})

	// /health is intentionally remote-accessible with no IP filter, no
	// API key auth, and no rate limiting (only the global Recoverer/CORS
	// middleware applies) so load balancers, uptime checks, and the
	// app's discovery flow can reach it without credentials. The body
	// carries only the coarse service state, never anything more.
	r.Get("/health", func(w http.ResponseWriter, req *http.Request) {
		startup.WriteHealth(w, req)
	})

	// Redirect root to app for users who forget /app/
	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/app/", http.StatusFound)
	})

	var (
		server     *http.Server
		serverDone <-chan error
	)

	if startup != nil {
		// The startup server is already serving this listener. Swapping the
		// handler hands every subsequent request to the full router and marks
		// the service ready in one step.
		startup.SwapHandler(r)
		serverDone = startup.Done()
		log.Debug().Msg("HTTP server bound to port, ready to accept connections")
		notifyReady(nil)
	} else {
		server = &http.Server{
			Addr:              cfg.APIListen(),
			Handler:           r,
			ReadHeaderTimeout: 10 * time.Second,
			ConnContext:       apimiddleware.PeerContext,
			ReadTimeout:       config.APIRequestTimeout,
		}
		serving := &servingListener{Listener: listener, accepting: func() { notifyReady(nil) }}
		if opts.Listener != nil {
			// BaseContext runs once per Serve call with the listener being
			// served, so the supplied key provider follows the listener that
			// accepted a connection and cannot reach the network listener.
			//
			// An embedding host shares loopback with every other app on the
			// device, so no TCP peer of this server is local: only Unix peers
			// of the supplied listener are. The mark covers every listener so
			// that locality never depends on telling them apart, and it is set
			// for any supplied listener, not just when a network listener joins
			// it: a host that supplies a loopback TCP listener instead of a
			// socket gets the same rule rather than standalone's.
			server.BaseContext = func(accepting net.Listener) context.Context {
				ctx := apimiddleware.UntrustedLoopback(context.Background())
				if accepting == net.Listener(serving) {
					return apimiddleware.ListenerKeyScope(ctx)
				}
				return ctx
			}
		}
		// Registered before the deferred Close so it runs after it: Close is what
		// makes the network Serve call return.
		networkDone := make(chan struct{})
		defer func() { <-networkDone }()
		defer func() { _ = server.Close() }()
		done := make(chan error, 1)
		serverDone = done

		if networkListener == nil {
			close(networkDone)
		} else {
			go func() {
				defer close(networkDone)
				// Losing the network listener later is handled like failing to
				// bind it: the supplied listener keeps serving its host.
				if err := server.Serve(networkListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
					log.Error().Err(err).Msg("network API listener stopped serving")
				}
			}()
			if addr, ok := networkListener.Addr().(*net.TCPAddr); ok && opts.OnNetwork != nil {
				opts.OnNetwork(addr.Port)
			}
		}

		go func() {
			if err := server.Serve(serving); err != nil && !errors.Is(err, http.ErrServerClosed) {
				notifyReady(err)
				log.Error().Err(err).Msg("HTTP server error")
				done <- err
			} else {
				// Shutdown can win before Serve reaches Accept; never strand a startup waiter.
				notifyReady(context.Canceled)
				log.Debug().Msg("HTTP server stopped normally")
				done <- nil
			}
		}()

		log.Debug().Msg("HTTP server goroutine launched")
	}

	select {
	case <-st.GetContext().Done():
		log.Info().Msg("initiating HTTP server graceful shutdown")
	case err := <-serverDone:
		if err != nil {
			log.Error().Err(err).Msg("API server failed during operation, stopping service")
			st.StopService()
			return err
		}
		return nil
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	shutdownErr := func() error {
		if startup != nil {
			return startup.Shutdown(shutdownCtx)
		}
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("HTTP server shutdown error: %w", err)
		}
		return nil
	}()
	if shutdownErr != nil {
		log.Error().Err(shutdownErr).Msg("HTTP server shutdown error")
		return shutdownErr
	}

	log.Info().Msg("HTTP server shutdown complete")
	return nil
}
