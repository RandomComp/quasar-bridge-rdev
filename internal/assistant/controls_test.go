package assistant

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Яркость живёт в файле: проценты переводятся в 0..255, ступени
// упираются в границы, а битые значения не ломают инструмент.
func TestSetBrightnessWritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brightness")
	tools := &Tools{Config: Config{Brightness: true, BrightnessFile: path, BrightnessStep: 20}}

	// Без файла стартуем от яркости по умолчанию (200 из 255 — это 78%).
	got, err := tools.Call(t.Context(), "set_brightness", `{"action":"set","percent":50}`)
	if err != nil {
		t.Fatalf("set_brightness: %v", err)
	}
	if percent := got.(map[string]any)["previous_percent"]; percent != 78 {
		t.Fatalf("previous_percent = %v, ожидалось 78", percent)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "127\n" {
		t.Fatalf("файл = %q, ожидалось 127", raw)
	}

	got, err = tools.Call(t.Context(), "set_brightness", `{"action":"up"}`)
	if err != nil || got.(map[string]any)["percent"] != 70 {
		t.Fatalf("шаг вверх = %v, ошибка %v", got, err)
	}

	got, err = tools.Call(t.Context(), "set_brightness", `{"action":"down","step":50}`)
	if err != nil || got.(map[string]any)["percent"] != 20 {
		t.Fatalf("шаг вниз = %v, ошибка %v", got, err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "51\n" {
		t.Fatalf("файл = %q, ожидалось 51", raw)
	}

	// Выше ста процентов не поднимаемся.
	got, err = tools.Call(t.Context(), "set_brightness", `{"action":"set","percent":150}`)
	if err != nil || got.(map[string]any)["percent"] != 100 {
		t.Fatalf("ограничение = %v, ошибка %v", got, err)
	}

	// Битое содержимое файла — яркость по умолчанию, а не ошибка.
	os.WriteFile(path, []byte("мусор\n"), 0o600)
	got, err = tools.Call(t.Context(), "set_brightness", `{"action":"set","percent":100}`)
	if err != nil || got.(map[string]any)["previous_percent"] != 78 {
		t.Fatalf("битый файл = %v, ошибка %v", got, err)
	}

	// get отдаёт текущую яркость и не пишет файл.
	os.WriteFile(path, []byte("153\n"), 0o600)
	got, err = tools.Call(t.Context(), "set_brightness", `{"action":"get"}`)
	if err != nil || got.(map[string]any)["percent"] != 60 {
		t.Fatalf("чтение яркости = %v, ошибка %v", got, err)
	}
}

func TestSetBrightnessRejectsBadArguments(t *testing.T) {
	tools := &Tools{Config: Config{Brightness: true, BrightnessFile: filepath.Join(t.TempDir(), "brightness")}}
	for _, args := range []string{
		`{}`,
		`{"action":"set"}`,
		`{"action":"sideways"}`,
		`{"action":"up","step":100}`,
		`{"action":"up","extra":1}`,
	} {
		if _, err := tools.Call(t.Context(), "set_brightness", args); err == nil {
			t.Fatalf("принял плохие аргументы %s", args)
		}
	}
}

// Громкость идёт через amixer: подменяем его скриптом в PATH.
func TestSetVolumeUsesMixer(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "amixer")
	body := `#!/bin/sh
echo "$*" >> ` + filepath.Join(dir, "calls") + `
case "$*" in
  *sget*) echo "  Front Left: Playback 157 [62%] [-23.06dB]" ;;
esac
exit 0
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	tools := &Tools{Config: Config{Volume: true, VolumeStep: 10}}
	got, err := tools.Call(context.Background(), "set_volume", `{"action":"down"}`)
	if err != nil {
		t.Fatalf("set_volume: %v", err)
	}
	status := got.(map[string]any)
	if status["percent"] != 52 || status["previous_percent"] != 62 {
		t.Fatalf("понижение = %v", status)
	}

	got, err = tools.Call(context.Background(), "set_volume", `{"action":"up","step":20}`)
	if err != nil || got.(map[string]any)["percent"] != 82 {
		t.Fatalf("повышение = %v, ошибка %v", got, err)
	}

	// Чтение микшера без -q: с ним amixer не печатает уровень.
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		if strings.Contains(line, "sget") && strings.Contains(line, "-q") {
			t.Fatalf("чтение микшера с -q: %s", line)
		}
	}

	// get отдаёт текущий уровень и ничего не меняет.
	got, err = tools.Call(context.Background(), "set_volume", `{"action":"get"}`)
	if err != nil || got.(map[string]any)["percent"] != 62 {
		t.Fatalf("чтение громкости = %v, ошибка %v", got, err)
	}
}

// В голосовом запросе громкость меняет и микшер (сразу), и директива
// (выравнивает состояние колонки). Значение усилителя берётся в родной шкале,
// чтобы на конце ответа ничего не скакнуло.
func TestSetVolumeUsesRequestTarget(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "amixer")
	log := filepath.Join(dir, "calls")
	body := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  *sget*) echo "  Front Left: Playback 157 [62%] [-23.06dB]" ;;
esac
exit 0
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	tools := &Tools{Config: Config{Volume: true, VolumeStep: 10}}
	target := &fakeVolumeTarget{}
	got, err := tools.Call(WithVolumeTarget(context.Background(), target), "set_volume", `{"action":"set","percent":35}`)
	if err != nil {
		t.Fatalf("set_volume: %v", err)
	}
	if got.(map[string]any)["applied"] != "device" {
		t.Fatalf("путь применения = %v", got)
	}
	if target.percent == nil || *target.percent != 35 {
		t.Fatalf("приёмник получил %v", target.percent)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	// Уровень 7 — это 114 из 255, а не «35%»: так прямое изменение совпадёт
	// с директивой.
	if !strings.Contains(string(raw), "set Master 114") {
		t.Fatalf("усилитель не получил родное значение:\n%s", raw)
	}
	if strings.Contains(string(raw), "set Master 35%") {
		t.Fatalf("усилитель получил проценты вместо уровня:\n%s", raw)
	}
}

// Шкала колонки: шаг 5%, уровень 1 — 49, уровень 20 — максимум.
func TestVolumeDeviceScale(t *testing.T) {
	for _, tc := range []struct{ percent, level, raw int }{
		{0, 0, 0},
		{35, 7, 114},
		{50, 10, 146},
		{100, 20, 255},
		{150, 20, 255},
	} {
		if level := deviceLevel(tc.percent); level != tc.level {
			t.Fatalf("deviceLevel(%d) = %d, ожидалось %d", tc.percent, level, tc.level)
		}
		if raw := deviceRaw(tc.level); raw != tc.raw {
			t.Fatalf("deviceRaw(%d) = %d, ожидалось %d", tc.level, raw, tc.raw)
		}
	}
}

type fakeVolumeTarget struct{ percent *int }

func (f *fakeVolumeTarget) SetVolumePercent(percent int) { f.percent = new(percent) }

// С включённым файлом уровня громкость читается в родной шкале колонки:
// уровень 10 — это 50%, а не проценты микшера.
func TestVolumeReadsDeviceScale(t *testing.T) {
	state := filepath.Join(t.TempDir(), "last_vendor_volume")
	if err := os.WriteFile(state, []byte("10\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir()) // amixer недоступен: шкала берётся из файла
	tools := &Tools{Config: Config{Volume: true, VolumeStep: 10, VolumeStateFile: state}}

	got, err := tools.Call(t.Context(), "set_volume", `{"action":"get"}`)
	if err != nil || got.(map[string]any)["percent"] != 50 {
		t.Fatalf("чтение = %v, ошибка %v", got, err)
	}
	got, err = tools.Call(WithVolumeTarget(context.Background(), &fakeVolumeTarget{}), "set_volume", `{"action":"up"}`)
	if err != nil || got.(map[string]any)["percent"] != 60 {
		t.Fatalf("шаг вверх = %v, ошибка %v", got, err)
	}

	// Битый файл — возвращаемся к микшеру.
	if err := os.WriteFile(state, []byte("мусор\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.Call(t.Context(), "set_volume", `{"action":"get"}`); err == nil {
		t.Fatal("битый уровень не отправил читать микшер")
	}
}

func TestSetVolumeRejectsBadArguments(t *testing.T) {
	tools := &Tools{Config: Config{Volume: true}}
	for _, args := range []string{
		`{}`,
		`{"action":"set"}`,
		`{"action":"sideways"}`,
		`{"action":"up","step":100}`,
	} {
		if _, err := tools.Call(t.Context(), "set_volume", args); err == nil {
			t.Fatalf("принял плохие аргументы %s", args)
		}
	}
}

// Выключенные инструменты не объявляются и не вызываются.
func TestControlsSwitches(t *testing.T) {
	off := &Tools{Config: Config{Volume: false, Brightness: false}}
	defs := toolNames(off.Definitions())
	for _, name := range []string{"set_volume", "set_brightness"} {
		if strings.Contains(defs, name) {
			t.Fatalf("%s объявлен при выключенной настройке", name)
		}
	}
	if _, err := off.Call(t.Context(), "set_volume", `{"action":"up"}`); err == nil {
		t.Fatal("выключенная громкость приняла вызов")
	}
	if _, err := off.Call(t.Context(), "set_brightness", `{"action":"up"}`); err == nil {
		t.Fatal("выключенная яркость приняла вызов")
	}
}
