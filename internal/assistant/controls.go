package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Пределы управления громкостью и яркостью экрана колонки.
const (
	controlMaxStep          = 50
	controlTimeout          = 5 * time.Second
	brightnessDefaultFile   = "brightness"
	brightnessDefaultValue  = 200 // совпадает с BR демона экрана
	brightnessMax           = 255
	volumeDefaultStep       = 10
	brightnessDefaultStep   = 20
	amplifierMixerControl   = "Master"
	volumePercentExpression = `\[(\d+)%\]`
)

var volumePercentPattern = regexp.MustCompile(volumePercentExpression)

// Шкала громкости колонки: уровень 0 — тишина, дальше 20 уровней с шагом 5%.
// Значения взяты из volume_manager_settings.platformToAlsaMap её конфига:
// уровень 1 — 49 из 255, уровень 20 — максимум.
const (
	volumeDeviceLevels = 20
	volumeDeviceRawMin = 49
	volumeDeviceRawMax = 255
)

// deviceLevel переводит проценты в родной уровень колонки. Округление то же,
// что у самой колонки: шаг 5%, поэтому в ответе не появляется «48 процентов»,
// которых у неё не бывает.
func deviceLevel(percent int) int {
	level := (clampPercent(percent) + 2) / 5
	if level > volumeDeviceLevels {
		level = volumeDeviceLevels
	}
	return level
}

// deviceRaw переводит уровень в значение усилителя. Директива колонке и наша
// прямая правка должны давать одно и то же число, иначе в конце ответа
// громкость скакнёт.
func deviceRaw(level int) int {
	if level <= 0 {
		return 0
	}
	if level > volumeDeviceLevels {
		level = volumeDeviceLevels
	}
	return volumeDeviceRawMin + (level-1)*(volumeDeviceRawMax-volumeDeviceRawMin)/(volumeDeviceLevels-1)
}

// VolumeTarget принимает громкость, которую инструмент просит поставить.
// Мост кладёт его в контекст голосового запроса: тогда громкость меняет
// родная служба колонки, и усилитель, состояние и кнопки не расходятся.
type VolumeTarget interface {
	SetVolumePercent(percent int)
}

type volumeTargetKey struct{}

// WithVolumeTarget кладёт приёмник в контекст голосового запроса.
func WithVolumeTarget(ctx context.Context, target VolumeTarget) context.Context {
	return context.WithValue(ctx, volumeTargetKey{}, target)
}

// VolumeTargetFrom достаёт из контекста запроса приёмник громкости.
// nil означает, что родного пути нет: например, ручная проверка из консоли.
func VolumeTargetFrom(ctx context.Context) VolumeTarget {
	target, _ := ctx.Value(volumeTargetKey{}).(VolumeTarget)
	return target
}

// setVolume меняет громкость усилителя через системный микшер.
// action set принимает percent 0..100, up и down — шаг step в процентах.
func (t *Tools) setVolume(ctx context.Context, args string) (any, error) {
	var p struct {
		Action  string `json:"action"`
		Percent *int   `json:"percent"`
		Step    int    `json:"step"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("set_volume requires action")
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "set"
	}
	step := p.Step
	if step == 0 {
		step = t.Config.VolumeStep
	}
	if step == 0 {
		step = volumeDefaultStep
	}
	if step < 1 || step > controlMaxStep {
		return nil, fmt.Errorf("volume step must be 1..%d", controlMaxStep)
	}
	if action == "get" {
		current, err := t.currentVolumePercent(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": "ok", "action": action, "percent": current}, nil
	}

	var level int
	switch action {
	case "set":
		if p.Percent == nil {
			return nil, errors.New("volume action set requires percent")
		}
	case "up", "down":
	default:
		return nil, errors.New("volume action must be set, up, down or get")
	}
	current, err := t.currentVolumePercent(ctx)
	if err != nil {
		return nil, err
	}
	switch {
	case p.Percent != nil:
		level = *p.Percent
	case action == "up":
		level = current + step
	default:
		level = current - step
	}
	level = clampPercent(level)
	// Голосовой запрос: родную директиву колонка применяет уже после ответа,
	// поэтому усилитель меняем сразу сами. Директива уходит с тем же уровнем
	// и выравнивает сохранённое состояние — расхождения не остаётся.
	applied := "mixer"
	if target := VolumeTargetFrom(ctx); target != nil {
		applied = "device"
		nativeLevel := deviceLevel(level)
		level = nativeLevel * 5
		if err := t.setMixerRaw(ctx, deviceRaw(nativeLevel)); err != nil {
			slog.Warn("assistant_volume_mixer_failed", "error", err)
		}
		target.SetVolumePercent(level)
	} else if err := t.setMixerPercent(ctx, level); err != nil {
		return nil, err
	}
	return map[string]any{
		"status":           "ok",
		"action":           action,
		"percent":          level,
		"previous_percent": current,
		"applied":          applied,
	}, nil
}

// setBrightness записывает яркость в файл, который читает демон экрана.
// 0 — экран погашен, 100 — максимальная яркость.
func (t *Tools) setBrightness(args string) (any, error) {
	var p struct {
		Action  string `json:"action"`
		Percent *int   `json:"percent"`
		Step    int    `json:"step"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("set_brightness requires action")
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "set"
	}
	step := p.Step
	if step == 0 {
		step = t.Config.BrightnessStep
	}
	if step == 0 {
		step = brightnessDefaultStep
	}
	if step < 1 || step > controlMaxStep {
		return nil, fmt.Errorf("brightness step must be 1..%d", controlMaxStep)
	}

	path := t.Config.BrightnessFile
	if path == "" {
		path = brightnessDefaultFile
	}
	current := t.brightnessPercent()
	if action == "get" {
		return map[string]any{"status": "ok", "action": action, "percent": current}, nil
	}
	level := current
	switch action {
	case "set":
		if p.Percent == nil {
			return nil, errors.New("brightness action set requires percent")
		}
		level = *p.Percent
	case "up":
		if p.Percent != nil {
			level = *p.Percent
		} else {
			level = current + step
		}
	case "down":
		if p.Percent != nil {
			level = *p.Percent
		} else {
			level = current - step
		}
	default:
		return nil, errors.New("brightness action must be set, up, down or get")
	}
	level = clampPercent(level)
	value := level * brightnessMax / 100
	if err := os.WriteFile(path, []byte(strconv.Itoa(value)+"\n"), 0o600); err != nil {
		return nil, errors.New("cannot write the brightness file")
	}
	return map[string]any{
		"status":           "ok",
		"action":           action,
		"percent":          level,
		"value":            value,
		"previous_percent": current,
	}, nil
}

// brightnessPercent читает текущую яркость из файла демона.
// Без файла считается яркость по умолчанию — та же, что у демона.
func (t *Tools) brightnessPercent() int {
	path := t.Config.BrightnessFile
	if path == "" {
		path = brightnessDefaultFile
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return brightnessDefaultValue * 100 / brightnessMax
	}
	value, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || value < 0 || value > brightnessMax {
		return brightnessDefaultValue * 100 / brightnessMax
	}
	return (value*100 + brightnessMax/2) / brightnessMax
}

func clampPercent(percent int) int {
	if percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return percent
}

// currentVolumePercent спрашивает громкость у колонки: сначала родная шкала
// уровня (та же, что у Алисы, шаг 5%), а без неё — микшер.
func (t *Tools) currentVolumePercent(ctx context.Context) (int, error) {
	if percent, ok := t.deviceVolumePercent(); ok {
		return percent, nil
	}
	return t.mixerPercent(ctx)
}

// deviceVolumePercent читает сохранённый службой громкости уровень 0..20.
// Проценты у него такие же, как в ответах Алисы, поэтому числа не расходятся
// с тем, что показывает сама колонка.
func (t *Tools) deviceVolumePercent() (int, bool) {
	if t.Config.VolumeStateFile == "" {
		return 0, false
	}
	raw, err := os.ReadFile(t.Config.VolumeStateFile)
	if err != nil {
		return 0, false
	}
	level, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || level < 0 || level > 20 {
		return 0, false
	}
	return level * 5, true
}

// mixerPercent спрашивает у amixer текущую громкость усилителя в процентах.
func (t *Tools) mixerPercent(ctx context.Context) (int, error) {
	out, err := t.runMixer(ctx, "sget", amplifierMixerControl)
	if err != nil {
		return 0, err
	}
	matches := volumePercentPattern.FindAllStringSubmatch(out, -1)
	if len(matches) == 0 {
		return 0, errors.New("cannot read the mixer volume")
	}
	percent, err := strconv.Atoi(matches[0][1])
	if err != nil {
		return 0, errors.New("cannot read the mixer volume")
	}
	return clampPercent(percent), nil
}

func (t *Tools) setMixerPercent(ctx context.Context, percent int) error {
	_, err := t.runMixer(ctx, "set", amplifierMixerControl, strconv.Itoa(percent)+"%")
	if err != nil {
		return err
	}
	return nil
}

// setMixerRaw ставит усилителю точное значение 0..255: так прямое изменение
// совпадает с тем, что применит директива, и не слышно двойного скачка.
func (t *Tools) setMixerRaw(ctx context.Context, raw int) error {
	_, err := t.runMixer(ctx, "set", amplifierMixerControl, strconv.Itoa(raw))
	return err
}

func (t *Tools) runMixer(ctx context.Context, args ...string) (string, error) {
	callCtx, cancel := context.WithTimeout(ctx, controlTimeout)
	defer cancel()
	// -q глушит вывод, поэтому при чтении его не передаём.
	full := args
	if len(args) > 0 && args[0] == "set" {
		full = append([]string{"-q"}, args...)
	}
	cmd := exec.CommandContext(callCtx, mixerPath(), full...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", errors.New("cannot control the mixer")
	}
	return string(out), nil
}

// mixerPath ищет amixer в PATH, а если сервис запущен с пустым окружением —
// в обычных местах установки.
func mixerPath() string {
	if path, err := exec.LookPath("amixer"); err == nil {
		return path
	}
	for _, path := range []string{"/usr/bin/amixer", "/opt/bin/amixer", "/system/bin/amixer"} {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return "amixer"
}
