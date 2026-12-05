package bridge

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// LoadSmartMode восстанавливает «умный режим» после перезапуска. Без файла
// состояния режим выключен — как у обычной установки; main создаёт файл,
// когда пользователь включает режим впервые.
func (e *Engine) LoadSmartMode() {
	if e.SmartModeFile == "" {
		return
	}
	data, err := os.ReadFile(e.SmartModeFile)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("smart_mode_state_unreadable", "path", e.SmartModeFile, "error", err)
		}
		return
	}
	e.smartMode.Store(strings.TrimSpace(string(data)) != SmartModeOff)
}

// saveSmartMode пишет состояние на диск, чтобы оно пережило перезапуск.
// Ошибка записи не должна ломать ответ: режим продолжает работать в памяти.
func (e *Engine) saveSmartMode(on bool) {
	if e.SmartModeFile == "" {
		return
	}
	value := SmartModeOff
	if on {
		value = SmartModeOn
	}
	if err := os.MkdirAll(filepath.Dir(e.SmartModeFile), 0o700); err != nil {
		slog.Warn("smart_mode_state_unwritable", "path", e.SmartModeFile, "error", err)
		return
	}
	tmp := e.SmartModeFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(value+"\n"), 0o600); err != nil {
		slog.Warn("smart_mode_state_unwritable", "path", e.SmartModeFile, "error", err)
		return
	}
	if err := os.Rename(tmp, e.SmartModeFile); err != nil {
		slog.Warn("smart_mode_state_unwritable", "path", e.SmartModeFile, "error", err)
	}
}
