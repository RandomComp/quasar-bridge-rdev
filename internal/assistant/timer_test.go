package assistant

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSetTimerWritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "timer")
	tools := &Tools{Config: Config{Timer: true, TimerFile: path}}

	if _, err := tools.Call(t.Context(), "set_timer", `{"seconds":600}`); err != nil {
		t.Fatalf("set_timer: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read timer file: %v", err)
	}
	fields := strings.Fields(strings.TrimSpace(string(raw)))
	if len(fields) != 3 {
		t.Fatalf("строка таймера = %q", raw)
	}
	if fields[2] != "set" {
		t.Fatalf("действие = %q", fields[2])
	}
	ends, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		t.Fatalf("время окончания = %q", fields[1])
	}
	want := time.Now().Add(600 * time.Second).Unix()
	if diff := ends - want; diff < -5 || diff > 5 {
		t.Fatalf("окончание отличается на %d секунд", diff)
	}

	if _, err := tools.Call(t.Context(), "set_timer", `{"action":"cancel"}`); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	raw, _ = os.ReadFile(path)
	fields = strings.Fields(strings.TrimSpace(string(raw)))
	if fields[2] != "cancel" {
		t.Fatalf("после отмены действие = %q", fields[2])
	}
	if ends, _ := strconv.ParseInt(fields[1], 10, 64); ends > time.Now().Unix()+5 {
		t.Fatalf("отмена оставила будущее время окончания: %d", ends)
	}

	for _, bad := range []string{
		`{"seconds":5}`,
		`{"seconds":90000}`,
		`{"seconds":600,"action":"stop"}`,
		`{"seconds":600,"say":"текст"}`,
		`{"seconds":600,"extra":1}`,
		`{}`,
	} {
		if _, err := tools.Call(t.Context(), "set_timer", bad); err == nil {
			t.Fatalf("некорректный вызов принят: %s", bad)
		}
	}
}

// timerStub заменяет планировщик: запоминает запланированную функцию, чтобы
// тест мог «сработать» немедленно.
type timerStub struct{ fire func() }

func (s *timerStub) armed() bool { return s.fire != nil }

func (s *timerStub) run() {
	run := s.fire
	s.fire = nil
	if run != nil {
		run()
	}
}

func stubTimerSchedule(t *testing.T) *timerStub {
	t.Helper()
	restore := timerAfterFunc
	stub := &timerStub{}
	timerAfterFunc = func(_ time.Duration, run func()) *time.Timer {
		stub.fire = run
		return time.NewTimer(time.Hour)
	}
	t.Cleanup(func() { timerAfterFunc = restore })
	return stub
}

// Отложенный промпт: мост планирует его и в момент истечения отправляет на
// колонку как обычный текстовый запрос.
func TestSetTimerArmsDeferredPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "timer")
	tools := &Tools{Config: Config{Timer: true, TimerFile: path}}
	var prompts []string
	tools.SendText = func(_ context.Context, prompt string) error {
		prompts = append(prompts, prompt)
		return nil
	}

	stub := stubTimerSchedule(t)
	if _, err := tools.Call(t.Context(), "set_timer", `{"seconds":600,"prompt":"включи музыку"}`); err != nil {
		t.Fatalf("set_timer: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Пометка для демона: сигнал не играем, промпт выполняет мост.
	if !strings.Contains(string(raw), "set prompt") {
		t.Fatalf("в файле нет пометки промпта: %q", raw)
	}
	if !stub.armed() {
		t.Fatal("промпт не запланирован")
	}
	stub.run()
	if len(prompts) != 1 || prompts[0] != "включи музыку" {
		t.Fatalf("выполнено %v", prompts)
	}

	// Отмена снимает промпт: даже вызов сохранённого планировщика ничего не делает.
	stub = stubTimerSchedule(t)
	if _, err := tools.Call(t.Context(), "set_timer", `{"seconds":600,"prompt":"включи музыку"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.Call(t.Context(), "set_timer", `{"action":"cancel"}`); err != nil {
		t.Fatal(err)
	}
	stub.run()
	if len(prompts) != 1 {
		t.Fatalf("отменённый промпт выполнился: %v", prompts)
	}
}

func TestSetTimerSwitches(t *testing.T) {
	disabled := &Tools{Config: Config{Timer: false}}
	if strings.Contains(toolNames(disabled.Definitions()), "set_timer") {
		t.Fatal("выключенный таймер всё равно объявлен")
	}
	if _, err := disabled.Call(t.Context(), "set_timer", `{"seconds":600}`); err == nil {
		t.Fatal("выключенный таймер принял вызов")
	}
}

func TestTimerStatusReadsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "timer")
	tools := &Tools{Config: Config{Timer: true, TimerFile: path}}

	status, err := tools.Call(t.Context(), "timer_status", `{}`)
	if err != nil {
		t.Fatalf("timer_status: %v", err)
	}
	if active := status.(map[string]any)["active"]; active != false {
		t.Fatalf("без файла active = %v", active)
	}

	// 90 секунд — формат ММ:СС, как на экране.
	set := func(seconds int64, action string) {
		t.Helper()
		ends := time.Now().Unix() + seconds
		line := time.Now().UTC().Format(time.RFC3339) + " " + strconv.FormatInt(ends, 10) + " " + action + "\n"
		if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	set(90, "set")
	status, _ = tools.Call(t.Context(), "timer_status", `{}`)
	got := status.(map[string]any)
	if got["active"] != true || got["remaining"] != "01:30" {
		t.Fatalf("статус 90 секунд = %v", got)
	}
	if left, ok := got["remaining_seconds"].(int64); !ok || left < 85 || left > 90 {
		t.Fatalf("remaining_seconds = %v", got["remaining_seconds"])
	}

	set(7300, "set")
	status, _ = tools.Call(t.Context(), "timer_status", `{}`)
	if got := status.(map[string]any); got["remaining"] != "02:01" {
		t.Fatalf("статус больше часа = %v", got)
	}

	set(-30, "set")
	status, _ = tools.Call(t.Context(), "timer_status", `{}`)
	if got := status.(map[string]any); got["active"] != false {
		t.Fatalf("истёкший таймер = %v", got)
	}

	set(600, "cancel")
	status, _ = tools.Call(t.Context(), "timer_status", `{}`)
	if got := status.(map[string]any); got["active"] != false {
		t.Fatalf("отменённый таймер = %v", got)
	}

	if _, err := tools.Call(t.Context(), "timer_status", `{"extra":1}`); err == nil {
		t.Fatal("timer_status принял аргументы")
	}
}
