package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strings"

	"quasarbridge/internal/llm"
)

func bluetoothMicDefinition() llm.Tool {
	return definition("set_bluetooth_mic",
		"Режим микрофона по Bluetooth: колонка отдаёт подключённому устройству (например, компьютеру) свой микрофон как вход. action on — включить, off — выключить, status — узнать состояние. Включай по прямой просьбе вроде «включи микрофон в блютуз», «сделай колонку микрофоном». Микрофон отдаётся вместо системного звука; Алиса продолжает слышать.",
		map[string]any{
			"action": map[string]any{"type": "string", "enum": []string{"on", "off", "status"}},
		}, []string{"action"})
}

func (t *Tools) setBluetoothMic(ctx context.Context, args string) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var p struct {
		Action string `json:"action"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("invalid set_bluetooth_mic arguments")
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	switch action {
	case "on", "off", "status":
	default:
		return nil, errors.New("set_bluetooth_mic action must be on, off or status")
	}
	if t.OnBluetoothMic == nil {
		return nil, errors.New("microphone mode is not available")
	}
	if action == "status" {
		return map[string]any{"status": "ok"}, nil
	}
	t.OnBluetoothMic(action == "on")
	return map[string]any{"status": "ok", "mic": action == "on"}, nil
}
