//go:build linux && !android

package mister

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers"
	misterconfig "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/mister/config"
	widgetmodels "github.com/ZaparooProject/zaparoo-core/v2/pkg/ui/widgets/models"
	"github.com/rs/zerolog/log"
	"github.com/spf13/afero"
)

func preNoticeTime() time.Duration {
	// Account for time needed to open the script console.
	return 5 * time.Second
}

func showNotice(
	pl *Platform,
	args *widgetmodels.NoticeArgs,
	loader bool,
) (string, error) {
	log.Info().Msgf("showing notice: %s", args.Text)
	argsID, err := helpers.RandSeq(10)
	if err != nil {
		return "", fmt.Errorf("failed to generate random sequence: %w", err)
	}
	argsName := "notice-" + argsID + ".json"
	if loader {
		argsName = "loader-" + argsID + ".json"
	}
	argsPath := filepath.Join(pl.Settings().TempDir, argsName)
	args.Complete = argsPath + ".complete"
	if loader {
		args.Progress = noticeProgressPath(argsPath)
	}

	log.Debug().Msg("launching script notice")
	if writeErr := writeNoticeArgs(pl.filesystem(), argsPath, args); writeErr != nil {
		return "", writeErr
	}

	scriptPath := filepath.Join(misterconfig.ScriptsDir, "zaparoo.sh")
	scriptArg := "'-show-notice' '" + argsPath + "'"
	if loader {
		scriptArg = "'-show-loader' '" + argsPath + "'"
	}
	log.Debug().Msgf("running script notice: %s %s", scriptPath, scriptArg)
	if err = runScript(pl, scriptPath, scriptArg, false); err != nil {
		return "", fmt.Errorf("error running notice script: %w", err)
	}

	return argsPath, nil
}

func writeNoticeArgs(fs afero.Fs, argsPath string, args *widgetmodels.NoticeArgs) error {
	argsJSON, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("error marshalling notice args: %w", err)
	}
	if err = afero.WriteFile(fs, argsPath, argsJSON, 0o600); err != nil {
		return fmt.Errorf("error writing notice args: %w", err)
	}
	return nil
}

// noticeProgressPath is the file a loader's progress text is written to.
func noticeProgressPath(argsPath string) string {
	return argsPath + ".progress"
}

// writeNoticeProgress replaces a loader's progress text. It is written
// beside the file and renamed over it, so the widget never reads half.
func writeNoticeProgress(fs afero.Fs, argsPath, text string) error {
	data, err := json.Marshal(widgetmodels.NoticeProgress{Text: text})
	if err != nil {
		return fmt.Errorf("error marshalling notice progress: %w", err)
	}
	path := noticeProgressPath(argsPath)
	tmp := path + ".tmp"
	if err := afero.WriteFile(fs, tmp, data, 0o600); err != nil {
		return fmt.Errorf("error writing notice progress: %w", err)
	}
	if err := fs.Rename(tmp, path); err != nil {
		return fmt.Errorf("error replacing notice progress: %w", err)
	}
	return nil
}

func hideNotice(fs afero.Fs, argsPath string) error {
	if err := fs.Remove(noticeProgressPath(argsPath)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Debug().Err(err).Msg("error removing notice progress")
	}
	if err := fs.Remove(argsPath); err != nil {
		return fmt.Errorf("error removing notice args: %w", err)
	}
	if err := afero.WriteFile(fs, argsPath+".complete", []byte{}, 0o600); err != nil {
		return fmt.Errorf("error writing notice complete: %w", err)
	}
	return nil
}

func showPicker(
	pl *Platform,
	args *widgetmodels.PickerArgs,
) (string, error) {
	argsID, err := helpers.RandSeq(10)
	if err != nil {
		return "", fmt.Errorf("failed to generate random sequence: %w", err)
	}
	argsPath := filepath.Join(pl.Settings().TempDir, "picker-"+argsID+".json")
	args.Complete = argsPath + ".complete"
	argsJSON, err := json.Marshal(args)
	if err != nil {
		return "", fmt.Errorf("failed to marshal picker args: %w", err)
	}
	if err = afero.WriteFile(pl.filesystem(), argsPath, argsJSON, 0o600); err != nil {
		return "", fmt.Errorf("failed to write picker args file: %w", err)
	}

	scriptPath := filepath.Join(misterconfig.ScriptsDir, "zaparoo.sh")
	if runErr := runScript(pl, scriptPath, "'-show-picker' '"+argsPath+"'", false); runErr != nil {
		return "", runErr
	}
	return argsPath, nil
}
