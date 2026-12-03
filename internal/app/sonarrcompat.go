package app

import (
	"context"

	"github.com/crowquillx/kura/internal/monitor"
)

// SettingSonarrCompatMode is the mode of a monitor the Sonarr-compatible
// API creates (ADR 0027).
const SettingSonarrCompatMode = "sonarr_compat.mode"

func init() {
	SettingDefs = append(SettingDefs, SettingDef{Key: SettingSonarrCompatMode, Type: "enum", Default: monitor.ModeAll, Options: []string{monitor.ModeAll, monitor.ModeMissing},
		Description: "The mode of a monitor a request through the Sonarr-compatible API (/api/v3, used by Seerr) creates. all: every regular and special episode, with upgrades. missing: the regular episodes the library lacks, no upgrades."})
}

// SonarrCompatMode returns the sonarr_compat.mode setting.
func (a *App) SonarrCompatMode(ctx context.Context) string {
	if v, _ := a.settingValue(ctx, SettingSonarrCompatMode).(string); v == monitor.ModeMissing {
		return v
	}
	return monitor.ModeAll
}
