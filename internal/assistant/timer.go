package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Пределы визуального таймера на экране колонки.
const (
	timerDefaultFile = "timer"
	timerMinSeconds  = 10
	timerMaxSeconds  = 86400
)

// timerStatus отвечает, сколько осталось до конца визуального таймера.
// Строки те же, что на экране: ММ:СС меньше часа и ЧЧ:ММ больше.
func (t *Tools) timerStatus(args string) (any, error) {
	var p struct{}
	if !strings.HasPrefix(strings.TrimSpace(args), "{") || json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("timer_status takes an empty argument object")
	}
	path := t.Config.TimerFile
	if path == "" {
		path = timerDefaultFile
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{"active": false}, nil
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 3 {
		return map[string]any{"active": false}, nil
	}
	ends, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return map[string]any{"active": false}, nil
	}
	left := ends - time.Now().Unix()
	if fields[2] == "cancel" || left <= 0 {
		return map[string]any{"active": false, "remaining_seconds": 0}, nil
	}
	return map[string]any{
		"active":            true,
		"remaining_seconds": left,
		"remaining":         formatTimerLeft(left),
		"ends_at":           time.Unix(ends, 0).UTC().Format(time.RFC3339),
	}, nil
}

// formatTimerLeft повторяет форматирование экрана: ЧЧ:ММ от часа и ММ:СС ниже.
func formatTimerLeft(left int64) string {
	if left >= 3600 {
		return fmt.Sprintf("%02d:%02d", left/3600, (left%3600)/60)
	}
	return fmt.Sprintf("%02d:%02d", left/60, left%60)
}

// колонке: остаток меньше часа показывается как ММ:СС, больше — как ЧЧ:ММ.
// Звонка у этого таймера нет: звук играет демон экрана, и только когда
// отложенного действия нет — иначе действие заменяет звук.
func (t *Tools) setTimer(_ context.Context, args string) (any, error) {
	var p struct {
		Seconds int    `json:"seconds"`
		Action  string `json:"action"`
		Prompt  string `json:"prompt"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("set_timer requires seconds")
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "set"
	}
	if action != "set" && action != "cancel" {
		return nil, errors.New("timer action must be set or cancel")
	}
	// Новый таймер или отмена снимают прежний отложенный промпт: активным
	// остаётся только последний.
	t.disarmTimer()
	prompt := strings.TrimSpace(p.Prompt)
	now := time.Now().UTC()
	ends := now
	if action == "set" {
		if p.Seconds < timerMinSeconds || p.Seconds > timerMaxSeconds {
			return nil, fmt.Errorf("timer seconds must be %d..%d", timerMinSeconds, timerMaxSeconds)
		}
		ends = now.Add(time.Duration(p.Seconds) * time.Second)
	}
	path := t.Config.TimerFile
	if path == "" {
		path = timerDefaultFile
	}
	mark := ""
	if action == "set" && prompt != "" {
		// Пометка для демона: сигнал не играем, вместо него при истечении
		// колонка получит промпт обычным текстовым запросом.
		mark = " prompt"
	}
	line := now.Format(time.RFC3339) + " " + strconv.FormatInt(ends.Unix(), 10) + " " + action + mark + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		return nil, errors.New("cannot write the timer file")
	}
	result := map[string]any{"status": "ok", "action": action, "ends_at": ends.Format(time.RFC3339)}
	if action == "set" && prompt != "" {
		t.armTimer(ends.Unix(), prompt)
		result["prompt"] = prompt
	}
	return result, nil
}

// timerAfterFunc подменяется в тестах, чтобы не ждать реальное время.
var timerAfterFunc = time.AfterFunc

// deferredTimers помнит промпт, который мост отправит колонке при истечении
// таймера.
type deferredTimers struct {
	mu     sync.Mutex
	ends   int64
	prompt string
	timer  *time.Timer
}

func (t *Tools) armTimer(ends int64, prompt string) {
	t.deferred.mu.Lock()
	defer t.deferred.mu.Unlock()
	if t.deferred.timer != nil {
		t.deferred.timer.Stop()
	}
	wait := time.Until(time.Unix(ends, 0))
	if wait < 0 {
		wait = 0
	}
	t.deferred.ends, t.deferred.prompt = ends, prompt
	t.deferred.timer = timerAfterFunc(wait, func() { t.fireTimer(ends) })
}

func (t *Tools) disarmTimer() {
	t.deferred.mu.Lock()
	defer t.deferred.mu.Unlock()
	if t.deferred.timer != nil {
		t.deferred.timer.Stop()
	}
	t.deferred.ends, t.deferred.prompt, t.deferred.timer = 0, "", nil
}

// fireTimer отправляет промпт ровно один раз: повторные срабатывания
// отсекаются по времени окончания.
func (t *Tools) fireTimer(ends int64) {
	t.deferred.mu.Lock()
	if t.deferred.ends != ends {
		t.deferred.mu.Unlock()
		return
	}
	prompt := t.deferred.prompt
	t.deferred.ends, t.deferred.prompt, t.deferred.timer = 0, "", nil
	t.deferred.mu.Unlock()
	if prompt == "" {
		return
	}
	if t.SendText == nil {
		slog.Warn("timer_prompt_unavailable", "reason", "no text sender")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := t.SendText(ctx, prompt); err != nil {
		slog.Warn("timer_prompt_failed", "error", err)
		return
	}
	slog.Info("timer_prompt_sent", "text_bytes", len(prompt))
}
