package assistant

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShowDisplayWritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "display")
	tools := &Tools{Config: Config{Display: true, DisplayFile: path}}

	if _, err := tools.Call(t.Context(), "show_display", `{"text":"128"}`); err != nil {
		t.Fatalf("show_display: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read display file: %v", err)
	}
	line := strings.TrimSpace(string(raw))
	fields := strings.SplitN(line, " ", 4)
	if len(fields) != 4 {
		t.Fatalf("строка файла = %q, ожидались метка времени, секунды, прокрутка, текст", line)
	}
	if !strings.HasSuffix(fields[0], "Z") {
		t.Fatalf("метка времени = %q", fields[0])
	}
	if fields[1] != "8" || fields[2] != "0" || fields[3] != "128" {
		t.Fatalf("поля = %v, ожидались 8 0 128", fields)
	}

	// Длинный текст прокручивается сам, время ограничено.
	if _, err := tools.Call(t.Context(), "show_display", `{"text":"HELLO WORLD","seconds":999}`); err != nil {
		t.Fatalf("show_display: %v", err)
	}
	raw, _ = os.ReadFile(path)
	fields = strings.SplitN(strings.TrimSpace(string(raw)), " ", 4)
	if fields[1] != "60" || fields[2] != "1" || fields[3] != "HELLO WORLD" {
		t.Fatalf("поля = %v, ожидались 60 1 с текстом", fields)
	}

	if _, err := tools.Call(t.Context(), "show_display", `{"text":"7","seconds":1}`); err != nil {
		t.Fatalf("show_display: %v", err)
	}
	raw, _ = os.ReadFile(path)
	fields = strings.SplitN(strings.TrimSpace(string(raw)), " ", 4)
	if fields[1] != "2" {
		t.Fatalf("минимальное время не применилось: %v", fields)
	}

	if _, err := tools.Call(t.Context(), "show_display", `{"text":"   "}`); err == nil {
		t.Fatal("пустой текст принят")
	}
	if _, err := tools.Call(t.Context(), "show_display", `{}`); err == nil {
		t.Fatal("вызов без текста принят")
	}
}

func TestShowDisplaySwitches(t *testing.T) {
	disabled := &Tools{Config: Config{Display: false}}
	if strings.Contains(toolNames(disabled.Definitions()), "show_display") {
		t.Fatal("выключенный показ текста всё равно объявлен")
	}
	if _, err := disabled.Call(t.Context(), "show_display", `{"text":"1"}`); err == nil {
		t.Fatal("выключенный показ текста принял вызов")
	}
}

func TestDrawDisplayWritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "draw")
	tools := &Tools{Config: Config{Draw: true, DrawFile: path}}

	if _, err := tools.Call(t.Context(), "draw_display", `{"digits":["","abcdef","ABCDEF",""],"seconds":12,"dots":false}`); err != nil {
		t.Fatalf("draw_display: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read draw file: %v", err)
	}
	fields := strings.SplitN(strings.TrimSpace(string(raw)), " ", 4)
	if len(fields) != 4 || fields[1] != "12" || fields[2] != "0" {
		t.Fatalf("поля = %v, ожидались время 12 и нос 0", fields)
	}
	if fields[3] != "|ABCDEF|ABCDEF|" {
		t.Fatalf("фигура = %q", fields[3])
	}

	// Повторы убираются, время ограничивается, нос по умолчанию горит.
	if _, err := tools.Call(t.Context(), "draw_display", `{"digits":["AA","G","G",""],"seconds":999}`); err != nil {
		t.Fatalf("draw_display: %v", err)
	}
	raw, _ = os.ReadFile(path)
	fields = strings.SplitN(strings.TrimSpace(string(raw)), " ", 4)
	if fields[1] != "60" || fields[2] != "1" || fields[3] != "A|G|G|" {
		t.Fatalf("поля = %v", fields)
	}

	for _, bad := range []string{
		`{"digits":["A","B","C"]}`,
		`{"digits":["A","B","C","Z"]}`,
		`{"digits":["A","B","C","ABCDEFGHI"]}`,
		`{"digits":[]}`,
		`{}`,
	} {
		if _, err := tools.Call(t.Context(), "draw_display", bad); err == nil {
			t.Fatalf("некорректный вызов принят: %s", bad)
		}
	}
}

func TestDrawDisplaySwitches(t *testing.T) {
	disabled := &Tools{Config: Config{Draw: false}}
	if strings.Contains(toolNames(disabled.Definitions()), "draw_display") {
		t.Fatal("выключенная отрисовка всё равно объявлена")
	}
	if _, err := disabled.Call(t.Context(), "draw_display", `{"digits":["","","",""]}`); err == nil {
		t.Fatal("выключенная отрисовка приняла вызов")
	}
}
