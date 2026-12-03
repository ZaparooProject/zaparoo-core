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
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rs/zerolog/log"
)

const mediaSearchPrefetchThreshold = 10

// writeTagForMedia is a helper for writing media search results to tags.
func writeTagForMedia(
	pages *tview.Pages,
	app *tview.Application,
	svc SettingsService,
	writeValue string,
	mediaList *tview.List,
) {
	WriteTagWithModal(pages, app, svc, writeValue, func(_ bool) {
		app.SetFocus(mediaList)
	})
}

// formatDisambiguatingTags renders pre-sorted disambiguating tags as a
// comma-separated "type:value" list, e.g. "region:eu, region:us". Returns ""
// when there are no tags.
func formatDisambiguatingTags(tags []database.TagInfo) string {
	if len(tags) == 0 {
		return ""
	}
	parts := make([]string, len(tags))
	for i := range tags {
		parts[i] = tags[i].Type + ":" + tags[i].Tag
	}
	return strings.Join(parts, ", ")
}

// truncateSystemName truncates a system name to fit in the left column.
func truncateSystemName(name string) string {
	const maxLen = 18
	return truncateToWidth(name, maxLen)
}

// searchSystemLabel is the system filter's button label. The session keeps
// "All" as the name when no system is chosen; it is shown translated.
func searchSystemLabel(session *Session) string {
	if session.GetSearchMediaSystem() == "" {
		return truncateSystemName(i18n.T("All"))
	}
	return truncateSystemName(session.GetSearchMediaSystemName())
}

// BuildSearchMedia creates the search media page.
// If session is nil, the default session is used.
func BuildSearchMedia(svc SettingsService, pages *tview.Pages, app *tview.Application, session *Session) {
	if session == nil {
		session = defaultSession
	}
	frame := NewPageFrame(app).
		SetTitle(i18n.T("Search Media")).
		SetHelpText(i18n.T("Type query in Name and press Search"))

	goBack := func() {
		pages.SwitchToPage(PageMain)
	}
	frame.SetOnEscape(goBack)

	searching := false
	var resultPaths []string
	var nextCursor *string
	var activeSearchName, activeSearchSystem string
	var loadNextPage func()

	scrollList := NewScrollIndicatorList()
	mediaList := scrollList.GetList()
	mediaList.SetMainTextColor(CurrentTheme().PrimaryTextColor)
	mediaList.SetChangedFunc(func(index int, _, _ string, _ rune) {
		if index >= 0 && index < len(resultPaths) {
			frame.SetInfoText(fmt.Sprintf("[%s]%s[-]", CurrentTheme().SecondaryColor, resultPaths[index]))
		} else {
			frame.SetInfoText("")
		}
		if nextCursor != nil && loadNextPage != nil && index >= len(resultPaths)-mediaSearchPrefetchThreshold {
			loadNextPage()
		}
	})

	nameLabel := NewLabel(i18n.T("Name"))

	searchInput := tview.NewInputField()
	searchInput.SetText(session.GetSearchMediaName())
	searchInput.SetChangedFunc(func(value string) {
		session.SetSearchMediaName(value)
	})
	setupInputFieldFocus(searchInput)

	systemLabel := NewLabel(i18n.T("System"))

	systemButton := tview.NewButton(searchSystemLabel(session))

	var systemItems []SystemItem
	ctx, cancel := tuiContext()
	systems, err := svc.GetSystems(ctx)
	cancel()
	if err != nil {
		log.Warn().Err(err).Msg("error getting system list")
	} else {
		sort.Slice(systems, func(i, j int) bool {
			return systems[i].Name < systems[j].Name
		})
		systemItems = make([]SystemItem, len(systems))
		for i := range systems {
			systemItems[i] = SystemItem{ID: systems[i].ID, Name: systems[i].Name}
		}
	}

	openSystemSelector := func() {
		selectorPage := "search_system_selector"

		layout := tview.NewFlex().SetDirection(tview.FlexRow)
		layout.SetBorder(true)
		SetBoxTitle(layout, i18n.T("Select System"))

		selector := NewSystemSelector(&SystemSelectorConfig{
			Mode:        SystemSelectorSingle,
			IncludeAll:  true,
			AutoConfirm: true,
			Systems:     systemItems,
			Selected:    []string{session.GetSearchMediaSystem()},
			OnSingle: func(systemID string) {
				session.SetSearchMediaSystem(systemID)
				if systemID == "" {
					session.SetSearchMediaSystemName("All")
				} else {
					for _, item := range systemItems {
						if item.ID == systemID {
							session.SetSearchMediaSystemName(item.Name)
							break
						}
					}
				}
				systemButton.SetLabel(searchSystemLabel(session))
				pages.RemovePage(selectorPage)
				app.SetFocus(systemButton)
			},
		})

		selector.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
			if event.Key() == tcell.KeyEscape {
				pages.RemovePage(selectorPage)
				app.SetFocus(systemButton)
				return nil
			}
			return event
		})

		layout.AddItem(selector, 0, 1, true)
		pages.AddPage(selectorPage, CenterWidget(35, 10, layout), true, true)
		app.SetFocus(selector)
	}

	var executeSearch func(cursor *string, appendPage bool)

	appendResults := func(results []models.SearchResultMedia) {
		tuiCfg := config.GetTUIConfig()
		for i := range results {
			result := &results[i]
			resultPaths = append(resultPaths, result.Path)
			var displayName, writeValue string
			if tuiCfg.WriteFormat == "path" {
				// Check if path is a virtual path (contains ://)
				// Virtual paths like "steam://123/Name" don't work with filepath.Base
				if strings.Contains(result.Path, "://") {
					displayName = result.Name
				} else {
					base := filepath.Base(result.Path)
					ext := filepath.Ext(base)
					displayName = strings.TrimSuffix(base, ext)
				}
				writeValue = result.Path
			} else {
				displayName = result.Name
				writeValue = result.ZapScript
			}
			displayText := displayName
			if tuiCfg.WriteFormat != "path" {
				if tagStr := formatDisambiguatingTags(result.DisambiguatingTags); tagStr != "" {
					displayText += " (" + tagStr + ")"
				}
			}
			displayText += fmt.Sprintf(" [%s](%s)[-]", CurrentTheme().SecondaryColor, result.System.Name)
			value := writeValue // capture for closure
			mediaList.AddItem(displayText, "", 0, func() {
				writeTagForMedia(pages, app, svc, value, mediaList)
			})
		}
	}

	executeSearch = func(cursor *string, appendPage bool) {
		if searching {
			return
		}

		searchName := session.GetSearchMediaName()
		searchSystem := session.GetSearchMediaSystem()
		if appendPage {
			searchName = activeSearchName
			searchSystem = activeSearchSystem
		}
		params := models.SearchParams{
			Query:  &searchName,
			Cursor: cursor,
		}

		if searchSystem != "" {
			systemsFilter := []string{searchSystem}
			params.Systems = &systemsFilter
		}

		if appendPage {
			frame.SetHelpText(i18n.T("Loading more results..."))
		} else {
			frame.SetHelpText(i18n.T("Searching..."))
		}
		// Search state and widgets stay confined to the tview event loop. The
		// worker only performs the blocking request and queues its result here.
		searching = true
		app.ForceDraw()

		go func() {
			searchCtx, searchCancel := context.WithTimeout(context.Background(), config.APIRequestTimeout)
			results, err := svc.SearchMedia(searchCtx, params)
			searchCancel()
			if err != nil {
				log.Warn().Err(err).Msg("error executing search query")
			}

			app.QueueUpdateDraw(func() {
				if err != nil {
					searching = false
					if appendPage {
						frame.SetHelpText(i18n.T("Error loading more results"))
					} else {
						nextCursor = nil
						activeSearchName = ""
						activeSearchSystem = ""
						frame.SetHelpText(i18n.T("An error occurred during search"))
					}
					return
				}

				selectedIndex := mediaList.GetCurrentItem()
				if !appendPage {
					activeSearchName = searchName
					activeSearchSystem = searchSystem
					mediaList.Clear()
					resultPaths = nil
					selectedIndex = 0
				}
				appendResults(results.Results)

				nextCursor = nil
				if results.Pagination != nil &&
					results.Pagination.HasNextPage && results.Pagination.NextCursor != nil {
					nextCursor = results.Pagination.NextCursor
				}

				if len(resultPaths) > 0 {
					if selectedIndex >= len(resultPaths) {
						selectedIndex = len(resultPaths) - 1
					}
					mediaList.SetCurrentItem(selectedIndex)
					frame.SetInfoText(fmt.Sprintf(
						"[%s]%s[-]", CurrentTheme().SecondaryColor, resultPaths[selectedIndex]))
					app.SetFocus(mediaList)
				} else {
					frame.SetInfoText("")
				}

				frame.SetHelpText(i18n.Tn(
					"Loaded %d result. Select to write token", "Loaded %d results. Select to write token",
					len(resultPaths), len(resultPaths)))
				searching = false
			})
		}()
	}

	loadNextPage = func() {
		if nextCursor == nil {
			return
		}
		cursor := *nextCursor
		executeSearch(&cursor, true)
	}

	search := func() {
		executeSearch(nil, false)
	}

	var lastLeftFocus tview.Primitive = searchInput

	focusResults := func() {
		if mediaList.GetItemCount() > 0 {
			app.SetFocus(mediaList)
		} else {
			frame.FocusButtonBar()
		}
	}

	focusLeftColumn := func() {
		app.SetFocus(lastLeftFocus)
	}

	searchInput.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyEnter:
			if config.GetTUIConfig().OnScreenKeyboard {
				ShowOSKModal(
					pages,
					app,
					searchInput.GetText(),
					func(text string) {
						searchInput.SetText(text)
						session.SetSearchMediaName(text)
						app.SetFocus(searchInput)
					},
					func() {
						app.SetFocus(searchInput)
					},
				)
			} else {
				search()
			}
			return nil
		case tcell.KeyDown:
			app.SetFocus(systemButton)
			return nil
		case tcell.KeyUp, tcell.KeyBacktab:
			frame.FocusButtonBar()
			return nil
		case tcell.KeyTab:
			focusResults()
			return nil
		case tcell.KeyEscape:
			goBack()
			return nil
		default:
			return event
		}
	})

	systemButton.SetSelectedFunc(openSystemSelector)
	systemButton.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		lastLeftFocus = systemButton
		switch event.Key() {
		case tcell.KeyDown:
			frame.FocusButtonBar()
			return nil
		case tcell.KeyUp:
			app.SetFocus(searchInput)
			return nil
		case tcell.KeyRight, tcell.KeyTab:
			focusResults()
			return nil
		case tcell.KeyLeft, tcell.KeyBacktab:
			frame.FocusButtonBar()
			return nil
		case tcell.KeyEscape:
			goBack()
			return nil
		default:
			return event
		}
	})

	mediaList.SetWrapAround(true)
	mediaList.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyLeft, tcell.KeyBacktab:
			focusLeftColumn()
			return nil
		case tcell.KeyRight, tcell.KeyTab:
			frame.FocusButtonBar()
			return nil
		case tcell.KeyEscape:
			goBack()
			return nil
		default:
			return event
		}
	})

	clearSearch := func() {
		session.ClearSearchMedia()
		searchInput.SetText("")
		systemButton.SetLabel(truncateSystemName(i18n.T("All")))
		mediaList.Clear()
		resultPaths = nil
		nextCursor = nil
		activeSearchName = ""
		activeSearchSystem = ""
		frame.SetInfoText("")
		frame.SetHelpText(i18n.T("Type query in Name and press Search"))
		app.SetFocus(searchInput)
	}

	buttonBar := NewButtonBar(app)
	buttonBar.AddButton(i18n.T("Search"), search).
		AddButton(i18n.T("Clear"), clearSearch).
		AddButton(i18n.T("Back"), goBack).
		SetupNavigation(goBack)
	frame.SetButtonBar(buttonBar)

	buttonBar.SetOnUp(func() {
		if mediaList.GetItemCount() > 0 {
			mediaList.SetCurrentItem(mediaList.GetItemCount() - 1)
			app.SetFocus(mediaList)
		} else {
			app.SetFocus(systemButton)
		}
	})
	buttonBar.SetOnDown(func() {
		app.SetFocus(searchInput)
	})
	buttonBar.SetOnWrap(func() {
		app.SetFocus(searchInput)
	})
	buttonBar.SetOnLeft(func() {
		if mediaList.GetItemCount() > 0 {
			app.SetFocus(mediaList)
		} else {
			app.SetFocus(systemButton)
		}
	})

	// Build 2-column layout: left (inputs) | divider | right (results)
	leftColumn := tview.NewFlex().SetDirection(tview.FlexRow)
	leftColumn.AddItem(nameLabel, 1, 0, false)
	leftColumn.AddItem(searchInput, 1, 0, true)
	leftColumn.AddItem(systemLabel, 1, 0, false)
	leftColumn.AddItem(systemButton, 1, 0, false)
	leftColumn.AddItem(tview.NewBox(), 0, 1, false) // spacer

	// Vertical divider between columns
	divider := NewVerticalDivider()

	rightColumn := tview.NewFlex().SetDirection(tview.FlexRow)
	rightColumn.AddItem(scrollList, 0, 1, true)

	// Main content: 1/3 left, divider, 2/3 right
	contentFlex := tview.NewFlex().SetDirection(tview.FlexColumn)
	contentFlex.AddItem(leftColumn, 0, 1, true)   // 1/3 width
	contentFlex.AddItem(divider, 1, 0, false)     // 1 char divider
	contentFlex.AddItem(rightColumn, 0, 2, false) // 2/3 width

	frame.SetContent(contentFlex)
	pages.AddAndSwitchToPage(PageSearchMedia, frame, true)
}
