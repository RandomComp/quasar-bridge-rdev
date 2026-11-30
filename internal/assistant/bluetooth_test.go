package assistant

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeBluetoothctl подменяет bluetoothctl скриптом с состоянием в файлах.
func fakeBluetoothctl(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "bluetoothctl")
	body := `#!/bin/sh
case "$1" in
show) if [ -f "$BLUETOOTH_STATE" ]; then cat "$BLUETOOTH_STATE"; else echo "Powered: no"; fi ;;
power) if [ "$2" = on ]; then echo "Powered: yes" > "$BLUETOOTH_STATE"; else echo "Powered: no" > "$BLUETOOTH_STATE"; fi ;;
--timeout) exit 0 ;;
devices)
  if [ -f "$BLUETOOTH_DEVICES" ]; then
    if [ "$2" = Connected ]; then
      if [ "$(cat "$BLUETOOTH_LINK" 2>/dev/null)" = yes ]; then grep "Kitchen Speaker" "$BLUETOOTH_DEVICES"; fi
    else
      cat "$BLUETOOTH_DEVICES"
    fi
  fi ;;
connect) echo yes > "$BLUETOOTH_LINK" ;;
disconnect) echo no > "$BLUETOOTH_LINK" ;;
info) if [ "$(cat "$BLUETOOTH_LINK" 2>/dev/null)" = yes ]; then echo "Connected: yes"; else echo "Connected: no"; fi ;;
trust) exit 0 ;;
esac
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("BLUETOOTH_STATE", filepath.Join(dir, "state"))
	t.Setenv("BLUETOOTH_LINK", filepath.Join(dir, "link"))
	t.Setenv("BLUETOOTH_DEVICES", filepath.Join(dir, "devices"))
	return dir
}

func setFakeBluetoothDevices(t *testing.T, lines ...string) {
	t.Helper()
	if err := os.WriteFile(os.Getenv("BLUETOOTH_DEVICES"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestBluetoothToolTogglesAdapter(t *testing.T) {
	fakeBluetoothctl(t)
	tools := &Tools{Config: Config{Bluetooth: true}}
	ctx := context.Background()
	got, err := tools.Call(ctx, "set_bluetooth", `{"action":"on"}`)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := got.(map[string]any); !ok || m["powered"] != true {
		t.Fatalf("on: %#v", got)
	}
	got, err = tools.Call(ctx, "set_bluetooth", `{"action":"off"}`)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := got.(map[string]any); !ok || m["powered"] != false {
		t.Fatalf("off: %#v", got)
	}
	if _, err := tools.Call(ctx, "set_bluetooth", `{"action":"sideways"}`); err == nil {
		t.Fatal("unknown action accepted")
	}
	if _, err := tools.Call(ctx, "set_bluetooth", `{"action":"on","extra":1}`); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestBluetoothToolIsConfigGated(t *testing.T) {
	for _, def := range (&Tools{Config: DefaultConfig()}).Definitions() {
		if def.Function.Name == "set_bluetooth" {
			t.Fatal("bluetooth tool is enabled by default")
		}
	}
}

// Адаптер включается не мгновенно: проверка должна дождаться состояния.
func TestBluetoothWaitsForAdapter(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "bluetoothctl")
	body := `#!/bin/sh
case "$1" in
show)
  if [ -f "$COUNT" ]; then read n < "$COUNT"; else n=0; fi
  n=$((n+1)); echo "$n" > "$COUNT"
  if [ "$n" -lt 3 ]; then echo "Powered: no"; else echo "Powered: yes"; fi ;;
esac
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("COUNT", filepath.Join(dir, "count"))
	path, err := bluetoothctlPath()
	if err != nil {
		t.Fatal(err)
	}
	powered, err := waitBluetoothPowered(context.Background(), path, true)
	if err != nil || !powered {
		t.Fatalf("powered=%v error=%v", powered, err)
	}
}

func TestBluetoothScansAndConnects(t *testing.T) {
	fakeBluetoothctl(t)
	setFakeBluetoothDevices(t,
		"Device AA:BB:CC:DD:EE:FF Kitchen Speaker",
		"Device 11:22:33:44:55:66 Headphones",
	)
	tools := &Tools{Config: Config{Bluetooth: true}}
	ctx := context.Background()
	got, err := tools.Call(ctx, "set_bluetooth", `{"action":"scan"}`)
	if err != nil {
		t.Fatal(err)
	}
	devices, ok := got.(map[string]any)["devices"].([]bluetoothDevice)
	if !ok || len(devices) != 2 || devices[0].Name != "Kitchen Speaker" {
		t.Fatalf("scan: %#v", got)
	}
	got, err = tools.Call(ctx, "set_bluetooth", `{"action":"connect","device":"Kitchen Speaker"}`)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := got.(map[string]any); !ok || m["connected"] != true {
		t.Fatalf("connect: %#v", got)
	}
	if device, ok := got.(map[string]any)["device"].(bluetoothDevice); !ok || device.Address != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("connect picked wrong device: %#v", got)
	}
	got, err = tools.Call(ctx, "set_bluetooth", `{"action":"disconnect","device":"kitchen"}`)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := got.(map[string]any); !ok || m["connected"] != false {
		t.Fatalf("disconnect: %#v", got)
	}
}

func TestBluetoothRejectsAmbiguousDevice(t *testing.T) {
	fakeBluetoothctl(t)
	setFakeBluetoothDevices(t,
		"Device AA:BB:CC:DD:EE:FF Kitchen Speaker",
		"Device 11:22:33:44:55:66 Bedroom Speaker",
	)
	tools := &Tools{Config: Config{Bluetooth: true}}
	_, err := tools.Call(context.Background(), "set_bluetooth", `{"action":"connect","device":"Speaker"}`)
	if err == nil || !strings.Contains(err.Error(), "несколько") {
		t.Fatalf("ambiguous name accepted: %v", err)
	}
}
