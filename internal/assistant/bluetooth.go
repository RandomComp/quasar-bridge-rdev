package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"quasarbridge/internal/llm"
)

const (
	bluetoothTimeout        = 15 * time.Second
	bluetoothScanSeconds    = 15
	bluetoothConnectTimeout = 60 * time.Second
)

type bluetoothDevice struct {
	Address   string `json:"address"`
	Name      string `json:"name,omitempty"`
	Paired    bool   `json:"paired,omitempty"`
	Connected bool   `json:"connected,omitempty"`
}

func bluetoothDefinition() llm.Tool {
	return definition("set_bluetooth",
		"Управление Bluetooth на колонке. action on/off — включить или выключить адаптер, status — состояние. scan — поиск устройств рядом (около 15 секунд), devices — список известных устройств, connect — подключиться (device — имя или MAC из списка), disconnect — отключиться. Когда просят найти Bluetooth-колонку или наушники, вызови scan и назови найденные имена. Для подключения передай точное имя из списка.",
		map[string]any{
			"action": map[string]any{"type": "string", "enum": []string{"on", "off", "status", "scan", "devices", "connect", "disconnect"}},
			"device": map[string]any{"type": "string"},
		}, []string{"action"})
}

func (t *Tools) setBluetooth(ctx context.Context, args string) (any, error) {
	var p struct {
		Action string `json:"action"`
		Device string `json:"device"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("invalid set_bluetooth arguments")
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	switch action {
	case "on", "off", "status", "scan", "devices", "connect", "disconnect":
	default:
		return nil, errors.New("set_bluetooth action must be on, off, status, scan, devices, connect or disconnect")
	}
	path, err := bluetoothctlPath()
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, bluetoothConnectTimeout)
	defer cancel()
	switch action {
	case "scan":
		return bluetoothScan(callCtx, path)
	case "devices":
		devices, err := listBluetoothDevices(callCtx, path)
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": "ok", "devices": devices}, nil
	case "connect":
		return bluetoothConnect(callCtx, path, p.Device, t.OnBluetoothConnection)
	case "disconnect":
		return bluetoothDisconnect(callCtx, path, p.Device, t.OnBluetoothConnection)
	}
	if action != "status" {
		if _, err := runBluetoothctl(callCtx, path, "power", action); err != nil {
			// Демон мог быть остановлен: поднимаем его и пробуем ещё раз
			// с новым таймаутом — старый контекст уже мог истечь.
			startBluetoothDaemon(ctx)
			retryCtx, retryCancel := context.WithTimeout(ctx, bluetoothTimeout)
			defer retryCancel()
			if _, err := runBluetoothctl(retryCtx, path, "power", action); err != nil {
				return nil, err
			}
		}
	}
	if action == "status" {
		powered, err := bluetoothPowered(callCtx, path)
		if err != nil {
			return map[string]any{"status": "ok", "powered": false, "available": false}, nil
		}
		return map[string]any{"status": "ok", "powered": powered}, nil
	}
	// bluetoothd переключает адаптер не мгновенно: power on отвечает сразу,
	// а Powered становится yes через секунду-две. Ждём нужное состояние.
	want := action == "on"
	powered, err := waitBluetoothPowered(callCtx, path, want)
	if err != nil {
		if action == "off" {
			// Выключенный адаптер может пропасть из вывода bluetoothctl —
			// это и есть выключенное состояние.
			return map[string]any{"status": "ok", "powered": false}, nil
		}
		return nil, err
	}
	return map[string]any{"status": "ok", "powered": powered}, nil
}

// bluetoothScan ищет устройства рядом и возвращает всё, что видит BlueZ.
func bluetoothScan(ctx context.Context, path string) (any, error) {
	if _, err := runBluetoothctl(ctx, path, "--timeout", strconv.Itoa(bluetoothScanSeconds), "scan", "on"); err != nil {
		return nil, err
	}
	devices, err := listBluetoothDevices(ctx, path)
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": "ok", "devices": devices}, nil
}

func bluetoothConnect(ctx context.Context, path, query string, onConnection func(string, bool)) (any, error) {
	// Адаптер мог быть выключен: подключение тогда сразу падает с
	// br-connection-adapter-not-powered.
	if err := ensureBluetoothPowered(ctx, path); err != nil {
		return nil, err
	}
	device, err := findBluetoothDevice(ctx, path, query)
	if err != nil {
		// Устройство могло ещё не попасть в список: ищем рядом и пробуем снова.
		if _, scanErr := runBluetoothctl(ctx, path, "--timeout", strconv.Itoa(bluetoothScanSeconds), "scan", "on"); scanErr != nil {
			return nil, err
		}
		if device, err = findBluetoothDevice(ctx, path, query); err != nil {
			return nil, err
		}
	}
	// Удалённая сторона может не ответить на первый пейджинг: делаем вторую
	// попытку, прежде чем сообщать об ошибке.
	if _, err := runBluetoothctl(ctx, path, "connect", device.Address); err != nil {
		time.Sleep(2 * time.Second)
		if _, retryErr := runBluetoothctl(ctx, path, "connect", device.Address); retryErr != nil {
			return nil, err
		}
	}
	connected, err := waitBluetoothConnected(ctx, path, device.Address, true)
	if err != nil {
		return nil, err
	}
	// Доверяем устройству, чтобы оно переподключалось само.
	_, _ = runBluetoothctl(ctx, path, "trust", device.Address)
	if onConnection != nil {
		onConnection(device.Address, true)
	}
	return map[string]any{"status": "ok", "connected": connected, "device": device}, nil
}

// ensureBluetoothPowered включает адаптер, если он был выключен.
func ensureBluetoothPowered(ctx context.Context, path string) error {
	if powered, err := bluetoothPowered(ctx, path); err == nil && powered {
		return nil
	}
	if _, err := runBluetoothctl(ctx, path, "power", "on"); err != nil {
		// Демон мог быть остановлен: поднимаем его и пробуем ещё раз.
		startBluetoothDaemon(ctx)
		if _, err := runBluetoothctl(ctx, path, "power", "on"); err != nil {
			return err
		}
	}
	if _, err := waitBluetoothPowered(ctx, path, true); err != nil {
		return err
	}
	return nil
}

func bluetoothDisconnect(ctx context.Context, path, query string, onConnection func(string, bool)) (any, error) {
	device, err := findBluetoothDevice(ctx, path, query)
	if err != nil {
		return nil, err
	}
	if _, err := runBluetoothctl(ctx, path, "disconnect", device.Address); err != nil {
		return nil, err
	}
	connected, err := waitBluetoothConnected(ctx, path, device.Address, false)
	if err != nil {
		return nil, err
	}
	if onConnection != nil {
		onConnection(device.Address, false)
	}
	return map[string]any{"status": "ok", "connected": connected, "device": device}, nil
}

func findBluetoothDevice(ctx context.Context, path, query string) (bluetoothDevice, error) {
	devices, err := listBluetoothDevices(ctx, path)
	if err != nil {
		return bluetoothDevice{}, err
	}
	return resolveBluetoothDevice(devices, query)
}

// resolveBluetoothDevice ищет устройство по MAC, полному имени или его части.
func resolveBluetoothDevice(devices []bluetoothDevice, query string) (bluetoothDevice, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return bluetoothDevice{}, errors.New("bluetooth device name or address is required")
	}
	for _, device := range devices {
		if strings.EqualFold(device.Address, query) || (device.Name != "" && strings.EqualFold(device.Name, query)) {
			return device, nil
		}
	}
	lower := strings.ToLower(query)
	var matches []bluetoothDevice
	for _, device := range devices {
		if device.Name != "" && strings.Contains(strings.ToLower(device.Name), lower) {
			matches = append(matches, device)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		names := make([]string, 0, len(matches))
		for _, device := range matches {
			names = append(names, device.Name+" ("+device.Address+")")
		}
		return bluetoothDevice{}, fmt.Errorf("несколько устройств подходят: %s; уточни название", strings.Join(names, ", "))
	}
	return bluetoothDevice{}, fmt.Errorf("bluetooth device %q not found", query)
}

func listBluetoothDevices(ctx context.Context, path string) ([]bluetoothDevice, error) {
	out, err := runBluetoothctl(ctx, path, "devices")
	if err != nil {
		return nil, err
	}
	devices := parseBluetoothDevices(out)
	paired := bluetoothAddressSet(ctx, path, "Paired")
	connected := bluetoothAddressSet(ctx, path, "Connected")
	for i := range devices {
		devices[i].Paired = paired[devices[i].Address]
		devices[i].Connected = connected[devices[i].Address]
	}
	return devices, nil
}

func parseBluetoothDevices(out string) []bluetoothDevice {
	var devices []bluetoothDevice
	for _, line := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "Device ")
		if !ok {
			continue
		}
		address, name, _ := strings.Cut(rest, " ")
		devices = append(devices, bluetoothDevice{Address: address, Name: strings.TrimSpace(name)})
	}
	return devices
}

func bluetoothAddressSet(ctx context.Context, path, filter string) map[string]bool {
	set := map[string]bool{}
	out, err := runBluetoothctl(ctx, path, "devices", filter)
	if err != nil {
		return set
	}
	for _, device := range parseBluetoothDevices(out) {
		set[device.Address] = true
	}
	return set
}

func waitBluetoothConnected(ctx context.Context, path, address string, want bool) (bool, error) {
	deadline := time.Now().Add(10 * time.Second)
	var connected bool
	var lastErr error
	for {
		connected, lastErr = bluetoothConnected(ctx, path, address)
		if lastErr == nil && connected == want {
			return connected, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if lastErr != nil {
				return connected, lastErr
			}
			if want {
				return connected, errors.New("bluetooth device did not connect")
			}
			return connected, errors.New("bluetooth device did not disconnect")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func bluetoothConnected(ctx context.Context, path, address string) (bool, error) {
	out, err := runBluetoothctl(ctx, path, "info", address)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(out, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "Connected:"); ok {
			return strings.EqualFold(strings.TrimSpace(value), "yes"), nil
		}
	}
	return false, nil
}

// bluetoothctlPath ищет утилиту BlueZ в PATH и по обычным абсолютным путям:
// служба может стартовать с урезанным окружением.
func bluetoothctlPath() (string, error) {
	if path, err := exec.LookPath("bluetoothctl"); err == nil {
		return path, nil
	}
	for _, path := range []string{"/usr/bin/bluetoothctl", "/bin/bluetoothctl"} {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", errors.New("bluetoothctl is not available on this speaker")
}

func runBluetoothctl(ctx context.Context, path string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err == nil {
		return text, nil
	}
	if text == "" {
		text = err.Error()
	}
	return text, fmt.Errorf("bluetoothctl %s failed: %s", strings.Join(args, " "), text)
}

// bluetoothPowered читает состояние адаптера у bluetoothd.
func bluetoothPowered(ctx context.Context, path string) (bool, error) {
	out, err := runBluetoothctl(ctx, path, "show")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(out, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "Powered:"); ok {
			return strings.EqualFold(strings.TrimSpace(value), "yes"), nil
		}
	}
	return false, errors.New("bluetooth adapter is not available")
}

// waitBluetoothPowered ждёт, пока адаптер придёт в нужное состояние.
func waitBluetoothPowered(ctx context.Context, path string, want bool) (bool, error) {
	deadline := time.Now().Add(8 * time.Second)
	var powered bool
	var lastErr error
	for {
		var err error
		powered, err = bluetoothPowered(ctx, path)
		if err == nil && powered == want {
			return powered, nil
		}
		if err != nil {
			lastErr = err
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if lastErr != nil {
				return powered, lastErr
			}
			if want {
				return powered, errors.New("bluetooth did not turn on")
			}
			return powered, errors.New("bluetooth did not turn off")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// startBluetoothDaemon поднимает bluetoothd, если он был остановлен вручную.
func startBluetoothDaemon(ctx context.Context) {
	for _, script := range []string{"/etc/init.d/S51bluetoothd", "/etc/init.d/bluetooth"} {
		if info, err := os.Stat(script); err != nil || info.IsDir() {
			continue
		}
		_ = exec.CommandContext(ctx, script, "start").Run()
		return
	}
}
