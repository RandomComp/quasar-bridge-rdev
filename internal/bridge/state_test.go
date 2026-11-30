package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// display_state_file: the LED scripts on the speaker read the current phase.
func TestWriteStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	n, _, _ := soundSession(t, nil)

	// Без настроенного файла запись ничего не делает и не падает.
	n.writeState("listening", 10*time.Second)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("state file was written while disabled")
	}

	n.StateFile = path
	n.writeState("listening", 10*time.Second)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	// Демон считает секунды от своего времени, чтобы не зависеть от часового
	// пояса колонки.
	if string(raw) != "listening 10\n" {
		t.Fatalf("state file = %q, ожидалась фаза и секунды удержания", raw)
	}
}

// Оценка длительности речи: короткий ответ держится дольше своего минимума,
// длинный — пропорционально длине.
func TestSpeechHold(t *testing.T) {
	if got := speechHold("Хорошо."); got != 5*time.Second {
		t.Fatalf("короткий ответ = %v", got)
	}
	long := strings.Repeat("слово ", 60)
	if got := speechHold(long); got <= 5*time.Second {
		t.Fatalf("длинный ответ = %v", got)
	}
}
