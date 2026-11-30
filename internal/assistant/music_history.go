package assistant

import (
	"bufio"
	"encoding/json/v2"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// musicHistoryLimit — сколько последних записей держим в памяти. Файл
// дописывается построчно и не переписывается, поэтому старая история остаётся
// на диске, а для рекомендаций достаточно хвоста.
const musicHistoryLimit = 500

// MusicHistoryEntry — один прослушанный трек.
type MusicHistoryEntry struct {
	Time     string `json:"time"`
	Artist   string `json:"artist,omitempty"`
	Title    string `json:"title,omitempty"`
	PlayedMS int64  `json:"played_ms,omitempty"`
	Complete bool   `json:"complete,omitempty"`
	Radio    bool   `json:"radio,omitempty"`
}

// MusicHistory хранит историю прослушивания в JSONL и в памяти. Пустой путь
// отключает запись, но не ломает вызовы.
type MusicHistory struct {
	path    string
	mu      sync.Mutex
	entries []MusicHistoryEntry
}

func NewMusicHistory(path string) *MusicHistory {
	h := &MusicHistory{path: path}
	h.load()
	return h
}

func (h *MusicHistory) load() {
	if h == nil || h.path == "" {
		return
	}
	file, err := os.Open(h.path)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("music_history_open", "error", err)
		}
		return
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for scanner.Scan() {
		var entry MusicHistoryEntry
		if json.Unmarshal(scanner.Bytes(), &entry) != nil {
			continue
		}
		h.entries = append(h.entries, entry)
		if len(h.entries) > musicHistoryLimit {
			h.entries = h.entries[len(h.entries)-musicHistoryLimit:]
		}
	}
	if err := scanner.Err(); err != nil {
		slog.Warn("music_history_read", "error", err)
	}
}

// Add дописывает запись в память и в файл. Ошибки записи не должны ломать
// воспроизведение, поэтому они только логируются.
func (h *MusicHistory) Add(entry MusicHistoryEntry) {
	if h == nil {
		return
	}
	if entry.Time == "" {
		entry.Time = time.Now().UTC().Format(time.RFC3339)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries = append(h.entries, entry)
	if len(h.entries) > musicHistoryLimit {
		h.entries = h.entries[len(h.entries)-musicHistoryLimit:]
	}
	if h.path == "" {
		return
	}
	if dir := filepath.Dir(h.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			slog.Warn("music_history_dir", "error", err)
			return
		}
	}
	file, err := os.OpenFile(h.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		slog.Warn("music_history_append", "error", err)
		return
	}
	defer file.Close()
	data, err := json.Marshal(entry)
	if err != nil {
		return
	}
	data = append(data, '\n')
	if _, err := file.Write(data); err != nil {
		slog.Warn("music_history_write", "error", err)
	}
}

// Recent отдаёт последние записи в хронологическом порядке.
func (h *MusicHistory) Recent(limit int) []MusicHistoryEntry {
	if h == nil || limit <= 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	start := len(h.entries) - limit
	if start < 0 {
		start = 0
	}
	return append([]MusicHistoryEntry(nil), h.entries[start:]...)
}

// Last отдаёт последнюю запись.
func (h *MusicHistory) Last() (MusicHistoryEntry, bool) {
	entries := h.Recent(1)
	if len(entries) == 0 {
		return MusicHistoryEntry{}, false
	}
	return entries[0], true
}
