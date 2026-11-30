package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"quasarbridge/internal/llm"
)

// bluealsa отдаёт по одному микшеру на подключённое устройство: имя контрола
// зависит от алиаса колонки, поэтому его приходится искать.
const bluealsaMixerDevice = "bluealsa"

func bluetoothVolumeDefinition() llm.Tool {
	return definition("set_bluetooth_volume",
		"Изменить громкость подключённой Bluetooth-колонки: action set (нужен percent от 0 до 100), up или down (шаг step в процентах, по умолчанию 10), get — узнать текущую. Вызывай, когда просят громче, тише или конкретную громкость именно у Bluetooth-колонки, а не у самой станции.",
		map[string]any{
			"action":  map[string]any{"type": "string", "enum": []string{"set", "up", "down", "get"}},
			"percent": map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
			"step":    map[string]any{"type": "integer", "minimum": 1, "maximum": controlMaxStep},
		}, []string{"action"})
}

func (t *Tools) setBluetoothVolume(ctx context.Context, args string) (any, error) {
	var p struct {
		Action  string `json:"action"`
		Percent *int   `json:"percent"`
		Step    *int   `json:"step"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("invalid set_bluetooth_volume arguments")
	}
	control, err := t.bluetoothVolumeControl(ctx)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(p.Action) {
	case "get":
		return t.bluetoothVolumeResult(ctx, control, "ok")
	case "set":
		if p.Percent == nil {
			return nil, errors.New("set_bluetooth_volume requires percent")
		}
		if err := t.setMixerControl(ctx, control, clampPercent(*p.Percent)); err != nil {
			return nil, err
		}
	case "up", "down":
		step := t.Config.VolumeStep
		if step == 0 {
			step = volumeDefaultStep
		}
		if p.Step != nil {
			step = *p.Step
		}
		if step < 1 || step > controlMaxStep {
			return nil, fmt.Errorf("bluetooth volume step must be 1..%d", controlMaxStep)
		}
		current, err := t.mixerControlPercent(ctx, control)
		if err != nil {
			return nil, err
		}
		delta := step
		if strings.ToLower(p.Action) == "down" {
			delta = -step
		}
		if err := t.setMixerControl(ctx, control, clampPercent(current+delta)); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("set_bluetooth_volume action must be set, up, down or get")
	}
	return t.bluetoothVolumeResult(ctx, control, "ok")
}

func (t *Tools) bluetoothVolumeResult(ctx context.Context, control, status string) (any, error) {
	percent, err := t.mixerControlPercent(ctx, control)
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": status, "percent": percent}, nil
}

// bluetoothVolumeControl ищет контрол громкости подключённой колонки.
func (t *Tools) bluetoothVolumeControl(ctx context.Context) (string, error) {
	out, err := t.runBluealsaMixer(ctx, "scontrols")
	if err != nil {
		return "", err
	}
	for _, name := range simpleControlNames(out) {
		if strings.Contains(strings.ToUpper(name), "A2DP") {
			return name + " Playback Volume", nil
		}
	}
	return "", errors.New("к станции не подключена Bluetooth-колонка")
}

func simpleControlNames(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		start := strings.Index(line, "'")
		if start < 0 {
			continue
		}
		if end := strings.Index(line[start+1:], "'"); end >= 0 {
			names = append(names, line[start+1:start+1+end])
		}
	}
	return names
}

func (t *Tools) mixerControlPercent(ctx context.Context, control string) (int, error) {
	out, err := t.runBluealsaMixer(ctx, "sget", control)
	if err != nil {
		return 0, err
	}
	matches := volumePercentPattern.FindAllStringSubmatch(out, -1)
	if len(matches) == 0 {
		return 0, errors.New("cannot read the bluetooth volume")
	}
	percent, err := strconv.Atoi(matches[0][1])
	if err != nil {
		return 0, errors.New("cannot read the bluetooth volume")
	}
	return clampPercent(percent), nil
}

func (t *Tools) setMixerControl(ctx context.Context, control string, percent int) error {
	_, err := t.runBluealsaMixer(ctx, "set", control, strconv.Itoa(percent)+"%")
	return err
}

func (t *Tools) runBluealsaMixer(ctx context.Context, args ...string) (string, error) {
	callCtx, cancel := context.WithTimeout(ctx, controlTimeout)
	defer cancel()
	full := append([]string{"-D", bluealsaMixerDevice}, args...)
	if len(args) > 0 && args[0] == "set" {
		full = append([]string{"-q", "-D", bluealsaMixerDevice}, args...)
	}
	cmd := exec.CommandContext(callCtx, mixerPath(), full...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), errors.New("cannot control the bluetooth mixer")
	}
	return string(out), nil
}
