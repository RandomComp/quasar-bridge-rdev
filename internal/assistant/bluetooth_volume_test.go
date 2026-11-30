package assistant

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeAmixer подменяет amixer: помнит громкость bluealsa-контрола в файле и
// умеет притворяться, что Bluetooth-колонки нет.
func fakeAmixer(t *testing.T, control string) {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "amixer")
	body := `#!/bin/sh
while [ "$1" = "-q" ] || [ "$1" = "-D" ] || [ "$1" = "bluealsa" ]; do shift; done
case "$1" in
  scontrols)
    [ -n "$AMIXER_CONTROL" ] && echo "Simple mixer control '$AMIXER_CONTROL',0" ; exit 0 ;;
  sget)
    n=$(cat "$AMIXER_STATE" 2>/dev/null || echo 30)
    echo "Front Left: Playback $n [$n%] [-35.00dB] [on]" ;;
  set)
    echo "$3" | tr -d '%' > "$AMIXER_STATE"
    echo "Simple mixer control '$2',0" ;;
esac
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("AMIXER_CONTROL", control)
	t.Setenv("AMIXER_STATE", filepath.Join(dir, "volume"))
}

func TestBluetoothVolumeTool(t *testing.T) {
	fakeAmixer(t, "Яндекс Лайт 2 A2DP")
	tools := &Tools{Config: Config{BluetoothVolume: true}}
	ctx := t.Context()

	got, err := tools.Call(ctx, "set_bluetooth_volume", `{"action":"get"}`)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := got.(map[string]any); !ok || m["percent"] != 30 {
		t.Fatalf("get: %#v", got)
	}
	got, err = tools.Call(ctx, "set_bluetooth_volume", `{"action":"set","percent":55}`)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := got.(map[string]any); !ok || m["percent"] != 55 {
		t.Fatalf("set: %#v", got)
	}
	got, err = tools.Call(ctx, "set_bluetooth_volume", `{"action":"down","step":10}`)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := got.(map[string]any); !ok || m["percent"] != 45 {
		t.Fatalf("down: %#v", got)
	}
	if _, err := tools.Call(ctx, "set_bluetooth_volume", `{"action":"sideways"}`); err == nil {
		t.Fatal("unknown action accepted")
	}
	if _, err := tools.Call(ctx, "set_bluetooth_volume", `{"action":"set"}`); err == nil {
		t.Fatal("set without percent accepted")
	}
}

func TestBluetoothVolumeToolWithoutSpeaker(t *testing.T) {
	fakeAmixer(t, "")
	tools := &Tools{Config: Config{BluetoothVolume: true}}
	if _, err := tools.Call(t.Context(), "set_bluetooth_volume", `{"action":"get"}`); err == nil {
		t.Fatal("без подключённой колонки инструмент должен сообщать об ошибке")
	}
}

func TestBluetoothVolumeToolIsConfigGated(t *testing.T) {
	for _, def := range (&Tools{Config: DefaultConfig()}).Definitions() {
		if def.Function.Name == "set_bluetooth_volume" {
			t.Fatal("инструмент громкости Bluetooth включён по умолчанию")
		}
	}
}
