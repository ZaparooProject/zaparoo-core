//go:build !linux

package tui

import (
	"fmt"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/i18n"
	"github.com/rivo/tview"
)

func tryRunApp(
	app *tview.Application,
	_ func() (*tview.Application, error),
) error {
	if err := app.Run(); err != nil {
		return fmt.Errorf("failed to run application: %w", err)
	}
	return nil
}

// ScreenGlyphs is nil, meaning unknown: only a Linux text console reports
// which characters its font can draw.
func ScreenGlyphs() i18n.CanDraw {
	return nil
}
