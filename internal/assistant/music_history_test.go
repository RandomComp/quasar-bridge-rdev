package assistant

import (
	"path/filepath"
	"testing"
)

func TestMusicHistoryPersistsAndLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "music_history.jsonl")
	history := NewMusicHistory(path)
	history.Add(MusicHistoryEntry{Artist: "NЮ", Title: "АУ", PlayedMS: 1000, Complete: true})
	history.Add(MusicHistoryEntry{Artist: "Сплин", Title: "Выхода нет", PlayedMS: 500})

	last, ok := history.Last()
	if !ok || last.Artist != "Сплин" || last.Title != "Выхода нет" || last.Time == "" {
		t.Fatalf("последняя запись = %+v, ok=%v", last, ok)
	}
	reloaded := NewMusicHistory(path)
	recent := reloaded.Recent(10)
	if len(recent) != 2 || recent[0].Artist != "NЮ" || !recent[0].Complete {
		t.Fatalf("история не восстановилась: %+v", recent)
	}
	for i := 0; i < musicHistoryLimit+10; i++ {
		history.Add(MusicHistoryEntry{Title: "трек"})
	}
	if got := history.Recent(musicHistoryLimit + 50); len(got) != musicHistoryLimit {
		t.Fatalf("в памяти %d записей, ожидалось %d", len(got), musicHistoryLimit)
	}
}

func TestMusicHistoryEmptyPathKeepsMemoryOnly(t *testing.T) {
	history := NewMusicHistory("")
	history.Add(MusicHistoryEntry{Artist: "A", Title: "B"})
	if last, ok := history.Last(); !ok || last.Artist != "A" {
		t.Fatalf("запись без файла потерялась: %+v", last)
	}
}
