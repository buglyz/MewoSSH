// Package mcp exposes the profile's approved SSH sessions over local stdio.
package mcp

import (
	"context"

	"mewossh/internal/storage"
)

const settingsKey = "mcp_settings"

type Settings struct {
	Enabled               bool `json:"enabled"`
	AllowSavedCredentials bool `json:"allow_saved_credentials"`
	AllowExec             bool `json:"allow_exec"`
	AllowFileTransfer     bool `json:"allow_file_transfer"`
	AllowSudo             bool `json:"allow_sudo"`
}

func DefaultSettings() Settings {
	return Settings{AllowSavedCredentials: true}
}

func LoadSettings(ctx context.Context, store *storage.Store) (Settings, error) {
	settings := DefaultSettings()
	if _, err := store.GetPreference(ctx, settingsKey, &settings); err != nil {
		return Settings{}, err
	}
	return settings, nil
}

func SaveSettings(ctx context.Context, store *storage.Store, settings Settings) error {
	return store.SetPreference(ctx, settingsKey, settings)
}

func (settings Settings) toolPermissionError(permission string) string {
	if !settings.Enabled {
		return "MCP 已关闭，请在 GUI 设置中开启"
	}
	switch permission {
	case permissionExec, permissionSudo:
		if !settings.AllowExec {
			return "MCP 未开启命令执行"
		}
	case permissionFiles:
		if !settings.AllowFileTransfer {
			return "MCP 未开启文件传输"
		}
	}
	return ""
}
