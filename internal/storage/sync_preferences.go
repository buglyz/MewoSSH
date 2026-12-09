package storage

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
)

const SyncUIPreferenceKey = "ui_prefs"

// Sync terminal appearance settings only. The same local row can contain
// device paths, custom fonts, privacy settings and other machine-local values.
var portableUIPreferenceFields = []string{
	"term_font_size", "term_min_contrast", "term_cursor_style", "term_cursor_blink",
}

var portableUIPreferenceSQL = "key='" + SyncUIPreferenceKey + "' AND (" +
	strings.Join(portableUIExpressions(func(path string) string {
		return "json_extract(value_json," + path + ") IS NOT NULL"
	}), " OR ") + ")"

func portableUIExpressions(fn func(path string) string) []string {
	out := make([]string, 0, len(portableUIPreferenceFields))
	for _, f := range portableUIPreferenceFields {
		out = append(out, fn("'$."+f+"'"))
	}
	return out
}

func portableUIPreferenceJSON(column string) string {
	out := make([]string, 0, len(portableUIPreferenceFields))
	for _, f := range portableUIPreferenceFields {
		out = append(out, "'"+f+"',"+column+" -> '$."+f+"'")
	}
	return "json_object(" + strings.Join(out, ",") + ")"
}

func syncWriteUIPreference(t syncTable, e SyncEntity, at int64) (sqlite.Statement, error) {
	if e.EntityID != SyncUIPreferenceKey {
		return sqlite.Statement{}, errors.New("storage: 同步偏好设置标识无效")
	}
	if e.Deleted {
		paths := strings.Join(portableUIExpressions(func(path string) string { return path }), ",")
		return sqlite.Statement{SQL: "UPDATE preferences SET value_json=json_remove(value_json," + paths + "),updated_at=? WHERE key=?",
			Args: []any{at, e.EntityID}}, nil
	}
	fields, err := decodeSyncFields(t, e)
	if err != nil {
		return sqlite.Statement{}, err
	}
	var value *struct {
		FontSize    *float32 `json:"term_font_size"`
		MinContrast *float32 `json:"term_min_contrast"`
		Cursor      *string  `json:"term_cursor_style"`
		Blink       *bool    `json:"term_cursor_blink"`
	}
	if json.Unmarshal(fields["value"], &value) != nil || value == nil {
		return sqlite.Statement{}, errors.New("storage: 同步终端偏好设置格式无效")
	}
	// Merge only allowlisted fields into this device's existing preferences.
	return sqlite.Statement{SQL: `INSERT INTO preferences(key,value_json,updated_at)
		VALUES(?1,` + portableUIPreferenceJSON("?2") + `,?3)
		ON CONFLICT(key) DO UPDATE SET value_json=json_patch(preferences.value_json,excluded.value_json),
			updated_at=excluded.updated_at`, Args: []any{e.EntityID, string(fields["value"]), at}}, nil
}
