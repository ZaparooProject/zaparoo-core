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

package tui

import (
	"net/url"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/rivo/tview"
	"github.com/rs/zerolog/log"
)

// mediaServer is one server Core can link to and index.
type mediaServer struct {
	message  func(serverURL string, link *models.AuthLinkStatusResponse) string
	urlHelp  func() string
	provider string
	name     string
	// launcher is the [[launchers.default]] entry linking saves the
	// server address to.
	launcher  string
	urlNeeded bool
}

var mediaServers = []mediaServer{
	{
		provider: models.AuthLinkProviderPlex,
		name:     "Plex",
		launcher: "Plex",
		urlHelp: func() string {
			return i18n.T("Leave blank to use the only server on your Plex account.")
		},
	},
	{
		provider: models.AuthLinkProviderJellyfin,
		name:     "Jellyfin",
		launcher: "Jellyfin",
		urlHelp: func() string {
			return i18n.T("The Jellyfin server address, like http://192.168.1.10:8096, without /web")
		},
		urlNeeded: true,
		message:   jellyfinLinkMessage,
	},
	{
		provider: models.AuthLinkProviderRomM,
		name:     "RomM",
		launcher: "RomM",
		urlHelp: func() string {
			return i18n.T("The address you open RomM at, like http://192.168.1.10:8080")
		},
		urlNeeded: true,
		message:   rommLinkMessage,
	},
}

// buildMediaServersMenu lists the media servers Core can link to. Each takes
// a server address and a link action that runs the server's own sign-in.
func buildMediaServersMenu(svc SettingsService, pages *tview.Pages, app *tview.Application, goBack func()) {
	frame := NewPageFrame(app).SetTitle(i18n.T("Settings"), i18n.T("Media servers"))
	frame.SetOnEscape(goBack)
	buttonBar := NewButtonBar(app).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	menu := NewSettingsList(pages, PageSettingsMain)
	menu.SetDynamicHelpMode(true).
		SetHelpCallback(func(desc string) {
			frame.SetHelpText(desc)
		})
	rebuild := func() {
		pages.SwitchToPage(PageSettingsMediaServers)
		app.SetFocus(menu.List)
	}

	saved := savedServerURLs(svc)
	for i := range mediaServers {
		server := &mediaServers[i]
		serverURL := saved[strings.ToLower(server.launcher)]
		urlHelp := server.urlHelp()
		menu.AddHeader(server.name).
			AddTextEdit(i18n.T("Server address"), urlHelp, &serverURL, &SettingsTextEditOptions{
				App:          app,
				Title:        i18n.Tf("%s server address", server.name),
				HelpText:     urlHelp,
				Placeholder:  "http://",
				EmptyDisplay: emptyServerDisplay(server),
				FieldWidth:   48,
				Validate:     validateServerURL,
			}, nil).
			AddAction(i18n.Tf("Link %s", server.name),
				i18n.Tf("Sign in to %s and let Core use its library", server.name), func() {
					address, err := normalizeServerURL(serverURL)
					if err != nil {
						ShowErrorModal(pages, app, err.Error(), rebuild)
						return
					}
					if server.urlNeeded && address == "" {
						ShowErrorModal(pages, app, i18n.Tf("Enter the %s server address first.", server.name), rebuild)
						return
					}
					runAuthLinkFlow(svc, pages, app, mediaServerLinkRequest(server, address), rebuild)
				})
	}

	frame.SetContent(menu.List)
	menu.TriggerInitialHelp()
	frame.SetupContentToButtonNavigation()
	pages.AddAndSwitchToPage(PageSettingsMediaServers, frame, true)
}

// savedServerURLs are the server addresses in [[launchers.default]], by
// lowercase launcher ID. A failed read leaves every address blank to type in.
func savedServerURLs(svc SettingsService) map[string]string {
	ctx, cancel := tuiContext()
	defer cancel()
	settings, err := svc.GetSettings(ctx)
	if err != nil || settings == nil || settings.AdminSettings == nil {
		if err != nil {
			log.Warn().Err(err).Msg("error loading media server addresses")
		}
		return nil
	}
	urls := make(map[string]string)
	for i := range settings.LauncherDefaults {
		if entry := &settings.LauncherDefaults[i]; entry.ServerURL != "" {
			urls[strings.ToLower(entry.Launcher)] = entry.ServerURL
		}
	}
	return urls
}

func emptyServerDisplay(server *mediaServer) string {
	if server.urlNeeded {
		return i18n.T("Not set")
	}
	return i18n.T("Automatic")
}

func mediaServerLinkRequest(server *mediaServer, serverURL string) *authLinkRequest {
	req := &authLinkRequest{
		provider:  server.provider,
		serverURL: serverURL,
		title:     i18n.Tf("Link %s", server.name),
		onApproved: func(_ SettingsService, pages *tview.Pages, app *tview.Application, onDone func()) {
			ShowInfoModal(pages, app, i18n.Tf("%s linked", server.name),
				i18n.Tf("%s is linked. Update the media index from\nManage media to add its library.", server.name),
				onDone)
		},
	}
	if server.message != nil {
		req.message = func(link *models.AuthLinkStatusResponse) string {
			return server.message(serverURL, link)
		}
	}
	return req
}

// jellyfinLinkMessage explains Quick Connect, which is entered from a
// signed-in Jellyfin app rather than a web page of its own.
func jellyfinLinkMessage(serverURL string, link *models.AuthLinkStatusResponse) string {
	t := CurrentTheme()
	accent := colorToHex(t.LabelColor)
	dim := colorToHex(t.SecondaryTextColor)
	return i18n.Tf(
		"Sign in to Jellyfin at [%s::b]%s[-::-], open\n  [%s::b]Settings > Quick Connect[-::-]\n\nand enter this code:\n  [%s::b]%s[-::-]\n\n[%s]Waiting for approval...[-::-]", //nolint:revive // a msgid must be a single literal
		accent, serverURL, accent, accent, link.UserCode, dim,
	)
}

// rommLinkMessage gives RomM's pairing page with the code already in it:
// opened without one, the page has nowhere to enter it.
func rommLinkMessage(_ string, link *models.AuthLinkStatusResponse) string {
	if link.VerificationURLComplete == "" {
		return authLinkMessage(link.VerificationURL, link.UserCode)
	}
	t := CurrentTheme()
	accent := colorToHex(t.LabelColor)
	dim := colorToHex(t.SecondaryTextColor)
	return i18n.Tf(
		"On your phone or computer, open:\n  [%s::b]%s[-::-]\n\nand approve the request showing this code:\n  [%s::b]%s[-::-]\n\n[%s]Waiting for approval...[-::-]", //nolint:revive // a msgid must be a single literal
		accent, link.VerificationURLComplete, accent, link.UserCode, dim,
	)
}

// serverURLError is a server address the link flows cannot use. Its text is
// translated when it is shown, not when the error is declared.
type serverURLError int

const (
	errServerURL serverURLError = iota
	errServerURLParts
)

func (e serverURLError) Error() string {
	if e == errServerURLParts {
		return i18n.T("enter the server address only, without a login, ? or #")
	}
	return i18n.T("enter an http:// or https:// address, like http://192.168.1.10:8096")
}

func validateServerURL(text string) error {
	_, err := normalizeServerURL(text)
	return err
}

// normalizeServerURL reads a server address the way the link flows do: one
// without a scheme is http. A base path is kept; a login, query or fragment
// is not part of a server address.
func normalizeServerURL(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", nil
	}
	if !strings.Contains(text, "://") {
		text = "http://" + text
	}
	parsed, err := url.Parse(text)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", errServerURL
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", errServerURLParts
	}
	return text, nil
}
