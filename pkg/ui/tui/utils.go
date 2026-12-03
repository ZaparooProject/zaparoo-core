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
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/client"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rs/zerolog/log"
)

// TUIRequestTimeout is the timeout for API requests from the TUI.
// This is shorter than the default API timeout since TUI calls are to localhost.
const TUIRequestTimeout = 5 * time.Second

// TagReadTimeout is the timeout for tag read operations.
// This is longer than TUIRequestTimeout to give users time to physically tap a tag.
const TagReadTimeout = 30 * time.Second

var disableZapScript = client.DisableZapScript

// tuiContext creates a context with the TUI request timeout.
// Use this for API calls from the TUI to avoid long hangs.
func tuiContext() (context.Context, context.CancelFunc) {
	//nolint:gosec // G118: caller is responsible for cancel
	return context.WithTimeout(context.Background(), TUIRequestTimeout)
}

// tagReadContext creates a context with the tag read timeout.
// Use this for operations where the user needs to physically interact with a tag.
func tagReadContext() (context.Context, context.CancelFunc) {
	//nolint:gosec // G118: caller is responsible for cancel
	return context.WithTimeout(context.Background(), TagReadTimeout)
}

// backupContext creates a cancellable context without imposing a whole-operation deadline.
func backupContext() (context.Context, context.CancelFunc) {
	//nolint:gosec // G118: caller is responsible for cancel
	return context.WithCancel(context.Background())
}

// DefaultMaxWidth is the default maximum width for the TUI in non-CRT mode.
const DefaultMaxWidth = 100

// DefaultMaxHeight is the default maximum height for the TUI in non-CRT mode.
const DefaultMaxHeight = 30

// CenterWidget creates a fixed-size centered layout for CRT displays.
func CenterWidget(width, height int, p tview.Primitive) tview.Primitive {
	return tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().
			SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(p, height, 1, true).
			AddItem(nil, 0, 1, false), width, 1, true).
		AddItem(nil, 0, 1, false)
}

// responsiveWrapper wraps a primitive with max width/height constraints.
type responsiveWrapper struct {
	*tview.Box
	child     tview.Primitive
	maxWidth  int
	maxHeight int
}

// ResponsiveMaxWidget creates a centered layout that respects max width/height
// but clamps to terminal size when smaller. This prevents clipping on small terminals.
func ResponsiveMaxWidget(maxWidth, maxHeight int, p tview.Primitive) tview.Primitive {
	return &responsiveWrapper{
		Box:       tview.NewBox(),
		child:     p,
		maxWidth:  maxWidth,
		maxHeight: maxHeight,
	}
}

// Draw implements tview.Primitive.
func (r *responsiveWrapper) Draw(screen tcell.Screen) {
	// The wrapper only positions its child. Drawing its Box would fill the
	// entire terminal with the theme background outside the centered dialog.
	x, y, width, height := r.GetInnerRect()

	actualWidth := r.maxWidth
	if width < r.maxWidth {
		actualWidth = width
	}
	actualHeight := r.maxHeight
	if height < r.maxHeight {
		actualHeight = height
	}

	offsetX := (width - actualWidth) / 2
	offsetY := (height - actualHeight) / 2

	r.child.SetRect(x+offsetX, y+offsetY, actualWidth, actualHeight)
	r.child.Draw(screen)
}

// Focus implements tview.Primitive.
func (r *responsiveWrapper) Focus(delegate func(p tview.Primitive)) {
	delegate(r.child)
}

// HasFocus implements tview.Primitive.
func (r *responsiveWrapper) HasFocus() bool {
	return r.child.HasFocus()
}

// MouseHandler implements tview.Primitive.
func (r *responsiveWrapper) MouseHandler() func(
	action tview.MouseAction, event *tcell.EventMouse, setFocus func(p tview.Primitive),
) (consumed bool, capture tview.Primitive) {
	return r.child.MouseHandler()
}

// InputHandler implements tview.Primitive.
func (r *responsiveWrapper) InputHandler() func(event *tcell.EventKey, setFocus func(p tview.Primitive)) {
	return r.child.InputHandler()
}

func pageDefaults[S PrimitiveWithSetBorder](name string, pages *tview.Pages, widget S) tview.Primitive {
	widget.SetBorder(true)
	pages.AddAndSwitchToPage(name, widget, true)
	return widget
}

// Modal page name constants for consistent overlay management.
const (
	infoModalPage            = "info_modal"
	errorModalPage           = "error_modal"
	confirmModalPage         = "confirm_modal"
	waitingModalPage         = "waiting_modal"
	oskModalPage             = "osk_modal"
	errorReportingPromptPage = "error_reporting_prompt"
	encryptionPromptPage     = "encryption_prompt"
)

// ShowInfoModal displays an informational modal with a title and OK button.
// onDismiss is called when the modal is closed and should restore focus. The
// returned dialog supports callers that need to update displayed information.
func ShowInfoModal(
	pages *tview.Pages, app *tview.Application, title, message string, onDismiss func(),
) *Dialog {
	dialog := NewDialog().
		SetText(message).
		SetTitle(title).
		AddButtons([]string{i18n.T("OK")}).
		SetDoneFunc(func(_ int) {
			pages.HidePage(infoModalPage)
			pages.RemovePage(infoModalPage)
			if onDismiss != nil {
				onDismiss()
			}
		})
	pages.AddPage(infoModalPage, dialog, true, true)
	app.SetFocus(dialog)
	return dialog
}

// ShowErrorModal displays an error message modal to the user.
// onDismiss is called when the modal is closed and should restore focus.
func ShowErrorModal(pages *tview.Pages, app *tview.Application, message string, onDismiss func()) {
	dialog := NewDialog().
		SetText(message).
		AddButtons([]string{i18n.T("OK")}).
		SetDoneFunc(func(_ int) {
			pages.HidePage(errorModalPage)
			pages.RemovePage(errorModalPage)
			if onDismiss != nil {
				onDismiss()
			}
		})
	pages.AddPage(errorModalPage, dialog, true, true)
	app.SetFocus(dialog)
}

// ShowConfirmModal displays a confirmation dialog with Yes/No buttons.
// onYes is called when the user clicks "Yes", onNo is called for "No" or Escape.
func ShowConfirmModal(pages *tview.Pages, app *tview.Application, message string, onYes, onNo func()) {
	dialog := NewDialog().
		SetText(message).
		AddButtons([]string{i18n.T("Yes"), i18n.T("No")}).
		SetDoneFunc(func(buttonIndex int) {
			pages.HidePage(confirmModalPage)
			pages.RemovePage(confirmModalPage)
			if buttonIndex == 0 {
				if onYes != nil {
					onYes()
				}
			} else {
				if onNo != nil {
					onNo()
				}
			}
		})
	pages.AddPage(confirmModalPage, dialog, true, true)
	app.SetFocus(dialog)
}

// ShowErrorReportingPrompt displays the first-run error reporting opt-in modal.
// onEnable is called when the user clicks "Enable".
// onNotNow is called when the user clicks "Not Now" or presses Escape.
// onDontAsk is called when the user clicks "Don't Ask Again".
func ShowErrorReportingPrompt(
	pages *tview.Pages,
	app *tview.Application,
	onEnable, onNotNow, onDontAsk func(),
) {
	dialog := NewDialog().
		SetText(
			i18n.T("Help improve Zaparoo?\n\nAnonymous error reports help fix bugs faster.\nOnly sent when errors occur. No personal data collected.\nYou can change this in Settings at any time."), //nolint:revive // a msgid must be a single literal
		).
		SetTitle(i18n.T("Error Reporting")).
		AddButtons([]string{i18n.T("Enable"), i18n.T("Not Now"), i18n.T("Don't Ask Again")}).
		SetDoneFunc(func(buttonIndex int) {
			pages.HidePage(errorReportingPromptPage)
			pages.RemovePage(errorReportingPromptPage)
			switch buttonIndex {
			case 0:
				if onEnable != nil {
					onEnable()
				}
			case 2:
				if onDontAsk != nil {
					onDontAsk()
				}
			default:
				if onNotNow != nil {
					onNotNow()
				}
			}
		})
	pages.AddPage(errorReportingPromptPage, dialog, true, true)
	app.SetFocus(dialog)
}

// ShowEncryptionPrompt displays the first-run secure-device opt-in modal.
// onSecure is called when the user clicks "Secure Now".
// onNotNow is called when the user clicks "Not Now" or presses Escape.
// onDontAsk is called when the user clicks "Don't Ask Again".
func ShowEncryptionPrompt(
	pages *tview.Pages,
	app *tview.Application,
	onSecure, onNotNow, onDontAsk func(),
) {
	dialog := NewDialog().
		SetText(
			i18n.T("Right now, anyone on your network can send\nZaparoo commands to this device. Securing it\nmeans only phones and apps you approve can\nconnect to Zaparoo, each with its own level\nof access.\n\nYou can change this in Settings at any time."), //nolint:revive // a msgid must be a single literal
		).
		SetTitle(i18n.T("Secure Zaparoo?")).
		AddButtons([]string{i18n.T("Secure Now"), i18n.T("Not Now"), i18n.T("Don't Ask Again")}).
		SetDoneFunc(func(buttonIndex int) {
			pages.HidePage(encryptionPromptPage)
			pages.RemovePage(encryptionPromptPage)
			switch buttonIndex {
			case 0:
				if onSecure != nil {
					onSecure()
				}
			case 2:
				if onDontAsk != nil {
					onDontAsk()
				}
			default:
				if onNotNow != nil {
					onNotNow()
				}
			}
		})
	pages.AddPage(encryptionPromptPage, dialog, true, true)
	app.SetFocus(dialog)
}

// ShowWaitingModal displays a modal while waiting for user action (like placing a tag).
// Returns a cleanup function that removes the modal.
func ShowWaitingModal(pages *tview.Pages, app *tview.Application, message string, onCancel func()) func() {
	dialog := NewDialog().
		SetText(message).
		AddButtons([]string{i18n.T("Cancel")}).
		SetDoneFunc(func(_ int) {
			pages.HidePage(waitingModalPage)
			pages.RemovePage(waitingModalPage)
			if onCancel != nil {
				onCancel()
			}
		})
	pages.AddPage(waitingModalPage, dialog, true, true)
	app.SetFocus(dialog)

	return func() {
		pages.HidePage(waitingModalPage)
		pages.RemovePage(waitingModalPage)
	}
}

// ShowOSKModal displays an on-screen keyboard modal for text input.
// The keyboard is sized to fit within CRT mode constraints (75x15).
// onSubmit is called with the final text when the user confirms.
// onCancel is called when the user cancels (Escape or Cancel button).
func ShowOSKModal(
	pages *tview.Pages,
	app *tview.Application,
	initialValue string,
	onSubmit func(string),
	onCancel func(),
) {
	var osk *OnScreenKeyboard

	cleanup := func() {
		pages.HidePage(oskModalPage)
		pages.RemovePage(oskModalPage)
	}

	osk = NewOnScreenKeyboard(
		initialValue,
		func(text string) {
			cleanup()
			if onSubmit != nil {
				onSubmit(text)
			}
		},
		func() {
			cleanup()
			if onCancel != nil {
				onCancel()
			}
		},
	)

	// Size keyboard to fit content: 41x8 (39 char grid + 2 border)
	centered := CenterWidget(41, 8, osk)
	pages.AddPage(oskModalPage, centered, true, true)
	app.SetFocus(osk)
}

// SetBoxTitle sets a box title with consistent padding.
func SetBoxTitle(box interface{ SetTitle(string) *tview.Box }, title string) {
	box.SetTitle(" " + title + " ")
}

// NewLabel creates a consistently styled label TextView.
// Labels use LabelColor, are bold, and have a colon suffix.
func NewLabel(text string) *tview.TextView {
	t := CurrentTheme()
	return tview.NewTextView().
		SetText(i18n.Tf("%s:", text)).
		SetTextColor(t.LabelColor).
		SetTextStyle(tcell.StyleDefault.Bold(true))
}

// SetInputLabel configures an InputField's label with consistent styling.
// Labels use LabelColor, are bold, and have a colon suffix with trailing space.
func SetInputLabel(input *tview.InputField, text string) *tview.InputField {
	t := CurrentTheme()
	return input.
		SetLabel(i18n.Tf("%s:", text) + " ").
		SetLabelColor(t.LabelColor).
		SetLabelStyle(tcell.StyleDefault.Bold(true))
}

// FormatLabel returns a tview color markup string for a label.
// Use this for inline labels in dynamic text (e.g., status displays).
func FormatLabel(text string) string {
	t := CurrentTheme()
	return "[" + colorToHex(t.LabelColor) + "::b]" + i18n.Tf("%s:", text) + "[-::-]"
}

// colorToHex converts a tcell.Color to a hex string for tview markup.
func colorToHex(c tcell.Color) string {
	r, g, b := c.RGB()
	return "#" + rgbToHex(r) + rgbToHex(g) + rgbToHex(b)
}

func rgbToHex(v int32) string {
	const hexChars = "0123456789abcdef"
	return string(hexChars[(v>>4)&0xf]) + string(hexChars[v&0xf])
}

// WriteTagWithModal displays a waiting modal while writing to a tag.
// It handles the full flow: show waiting modal -> call API -> show result.
// onComplete is called after the operation completes (success or failure) with the focus target.
func WriteTagWithModal(
	pages *tview.Pages,
	app *tview.Application,
	svc SettingsService,
	text string,
	onComplete func(success bool),
) {
	writeModalPage := "write_modal"
	successModalPage := "write_success_modal"

	ctx, ctxCancel := tagReadContext()

	dialog := NewDialog().
		SetText(i18n.T("Place token on reader...")).
		AddButtons([]string{i18n.T("Cancel")}).
		SetDoneFunc(func(_ int) {
			ctxCancel()
			// Cancel the write operation on the server (fire and forget)
			go func() {
				cancelCtx, cancel := tuiContext()
				defer cancel()
				_ = svc.CancelWriteTag(cancelCtx)
			}()
			pages.RemovePage(writeModalPage)
			if onComplete != nil {
				onComplete(false)
			}
		})

	pages.AddPage(writeModalPage, dialog, true, true)
	app.SetFocus(dialog)

	go func() {
		err := svc.WriteTag(ctx, text)
		if err != nil {
			if ctx.Err() == context.Canceled {
				return
			}
			log.Warn().Err(err).Msg("error writing tag")
			app.QueueUpdateDraw(func() {
				pages.RemovePage(writeModalPage)
				ShowErrorModal(pages, app, i18n.Tf("Write failed: %s", err.Error()), func() {
					if onComplete != nil {
						onComplete(false)
					}
				})
			})
			return
		}

		app.QueueUpdateDraw(func() {
			pages.RemovePage(writeModalPage)
			successDialog := NewDialog().
				SetText(i18n.T("Token written successfully!")).
				AddButtons([]string{i18n.T("OK")}).
				SetDoneFunc(func(_ int) {
					pages.RemovePage(successModalPage)
					if onComplete != nil {
						onComplete(true)
					}
				})
			pages.AddPage(successModalPage, successDialog, true, true)
			app.SetFocus(successDialog)
		})
	}()
}

type PrimitiveWithSetBorder interface {
	tview.Primitive
	SetBorder(arg bool) *tview.Box
}

func shouldDisableZapScriptInMainTUI(cfg *config.Instance, pl platforms.Platform) bool {
	return cfg != nil && pl != nil && pl.Settings().DisableZapScriptInTUI
}

// BuildAndRetry attempts to build and display the main TUI, retrying with
// alternate settings on error. ZapScript is disabled only on platforms whose
// main TUI occupies the primary display and cannot run alongside launched media.
func BuildAndRetry(
	cfg *config.Instance,
	pl platforms.Platform,
	builder func() (*tview.Application, error),
) error {
	if shouldDisableZapScriptInMainTUI(cfg, pl) {
		enableZapScript := disableZapScript(cfg)
		defer enableZapScript()
	}

	return buildAndRunWithRetry(builder)
}

// BuildWidgetAndRetry displays a utility TUI widget without disabling
// ZapScript, allowing widget controls to trigger their intended actions.
func BuildWidgetAndRetry(builder func() (*tview.Application, error)) error {
	return buildAndRunWithRetry(builder)
}

func buildAndRunWithRetry(builder func() (*tview.Application, error)) error {
	app, err := builder()
	if err != nil {
		return err
	}
	return tryRunApp(app, builder)
}
