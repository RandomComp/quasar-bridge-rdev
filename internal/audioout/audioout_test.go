package audioout

import (
	"strings"
	"testing"
)

func TestMountRootFindsBindSource(t *testing.T) {
	mountinfo := []byte("30 16 0:17 /data/opt/quasar-bridge/asound-loop.conf /etc/asound.conf rw,relatime - ubifs /dev/ubi1_0 rw\n")
	if got := mountRoot(mountinfo, "/etc/asound.conf"); got != "/data/opt/quasar-bridge/asound-loop.conf" {
		t.Fatalf("mountRoot = %q", got)
	}
	if got := mountRoot(mountinfo, "/etc/other.conf"); got != "" {
		t.Fatalf("mountRoot for another target = %q", got)
	}
}

func TestRelayTargetsBluetooth(t *testing.T) {
	args := strings.Join(relayArgs(60, false), " ")
	for _, want := range []string{"arecord", "hw:1,1,0", btPCM, "-filter:a volume=", "while :"} {
		if !strings.Contains(args, want) {
			t.Fatalf("в конвейере нет %q: %q", want, args)
		}
	}
}

// В режиме микрофона конвейер читает mic_bt, а не петлю.
func TestRelayMicReadsMicrophone(t *testing.T) {
	args := strings.Join(relayArgs(60, true), " ")
	for _, want := range []string{"arecord", "mic_bt", btPCM, "volume=", "while :"} {
		if !strings.Contains(args, want) {
			t.Fatalf("в микрофонном конвейере нет %q: %q", want, args)
		}
	}
	if strings.Contains(args, "hw:1,1,0") {
		t.Fatalf("микрофонный конвейер не должен читать петлю: %q", args)
	}
}

// Шкала громкости как в прошивке: −51 дБ на минимуме, 0 дБ на максимуме.
// Шкала линейная, как у усилителя станции.
func TestGainFollowsFirmwareScale(t *testing.T) {
	if got := gainFor(100); got != 1 {
		t.Fatalf("на максимуме ожидали 1.0, получили %v", got)
	}
	if got := gainFor(40); got < 0.39 || got > 0.41 {
		t.Fatalf("на 40%% ожидали около 0.4, получили %v", got)
	}
	if got := gainFor(0); got != 0 {
		t.Fatalf("на нуле ожидали тишину, получили %v", got)
	}
}

func TestWantActiveFollowsBluetooth(t *testing.T) {
	s := New(Config{Enabled: true}, t.TempDir())
	s.state = func() (bool, bool) { return false, true }
	if s.wantActive() {
		t.Fatal("без колонки звук не перенаправляем")
	}
	s.state = func() (bool, bool) { return true, true }
	if !s.wantActive() {
		t.Fatal("с колонкой должны перенаправлять")
	}
	s.mu.Lock()
	s.active = true
	s.mu.Unlock()
	s.state = func() (bool, bool) { return false, true }
	for i := 0; i < btMissLimit-1; i++ {
		if !s.wantActive() {
			t.Fatalf("пропуск %d не должен выключать Bluetooth", i+1)
		}
	}
	if s.wantActive() {
		t.Fatal("после нескольких пропусков должен вернуться встроенный выход")
	}
}

// Неуверенная проверка не должна выключать Bluetooth-выход.
func TestUnknownStateKeepsBluetooth(t *testing.T) {
	s := New(Config{Enabled: true}, t.TempDir())
	s.mu.Lock()
	s.active = true
	s.mu.Unlock()
	s.state = func() (bool, bool) { return false, false }
	for i := 0; i < 10; i++ {
		if !s.wantActive() {
			t.Fatalf("неизвестное состояние выключило выход на шаге %d", i+1)
		}
	}
}

// A2DP Playback без нашего намерения не должен делать станцию источником:
// иначе двухрежимный ПК, подключившийся сам, начинает получать звук станции.
func TestSinkDecisionRequiresIntentForPlayback(t *testing.T) {
	if source, known := sinkDecision(true, false, false); source || known {
		t.Fatalf("Playback без намерения — не отдача: source=%v known=%v", source, known)
	}
	if source, known := sinkDecision(true, false, true); !source || !known {
		t.Fatalf("со своим намерением отдаём: source=%v known=%v", source, known)
	}
	if source, known := sinkDecision(true, true, false); source || known {
		t.Fatalf("два транспорта без намерения — ответ неизвестен: source=%v known=%v", source, known)
	}
	if source, known := sinkDecision(false, true, false); source || !known {
		t.Fatalf("A2DP Capture — это приём: source=%v known=%v", source, known)
	}
	if _, known := sinkDecision(false, false, false); known {
		t.Fatal("без транспортов ответа нет")
	}
}

func TestDisabledSupervisorDoesNothing(t *testing.T) {
	s := New(Config{}, t.TempDir())
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.Stop()
	if s.relayAlive() {
		t.Fatal("при выключенном флаге ретранслятор не должен запускаться")
	}
}

func TestLoopConfigKeepsMicrophoneAndLoop(t *testing.T) {
	for _, want := range []string{"hw:1,0,0", "multi_capture", "pcm.spk_loop_plug"} {
		if !strings.Contains(asoundLoopConf, want) {
			t.Fatalf("в конфиге петли нет %q", want)
		}
	}
}

// Профили из bluetoothctl: чистый приёмник — только Audio Sink; телефон, ПК и
// станция умеют ещё и отдавать звук (Audio Source).
func TestAudioRolesFromProfiles(t *testing.T) {
	cases := []struct {
		name         string
		info         string
		sink, source bool
	}{
		{"наушники", "UUID: Audio Sink                (0000110b-0000-1000-8000-00805f9b34fb)", true, false},
		{"ПК", "UUID: Audio Source (0000110a-...)\nUUID: Audio Sink (0000110b-...)", true, true},
		{"источник", "UUID: Audio Source (0000110a-0000-1000-8000-00805f9b34fb)", false, true},
		{"не аудио", "UUID: Generic Access Profile    (00001800-0000-1000-8000-00805f9b34fb)", false, false},
	}
	for _, tc := range cases {
		sink, source := audioRoles(tc.info)
		if sink != tc.sink || source != tc.source {
			t.Fatalf("%s: sink=%v source=%v, ожидали sink=%v source=%v", tc.name, sink, source, tc.sink, tc.source)
		}
	}
}

// Устройству с двумя профилями играем только тогда, когда подключились мы сами.
func TestBluetoothSinkFollowsInitiator(t *testing.T) {
	s := New(Config{Enabled: true}, t.TempDir())
	headphones := "34:31:8F:4F:EF:72"
	both := "48:45:E6:62:A8:9A"
	bothInfo := "UUID: Audio Source (0000110a-...)\nUUID: Audio Sink (0000110b-...)"
	if !s.bluetoothSink("UUID: Audio Sink (0000110b-...)", headphones) {
		t.Fatal("на чистом приёмнике должны играть всегда")
	}
	if s.bluetoothSink(bothInfo, both) {
		t.Fatal("устройство с двумя профилями, пришедшее само, играет родным путём")
	}
	s.NoteBluetoothConnection(both, true)
	if !s.bluetoothSink(bothInfo, both) {
		t.Fatal("если подключились мы, должны играть")
	}
	if s.bluetoothSink(bothInfo, headphones) {
		t.Fatal("намерение не должно переноситься на другое устройство")
	}
	s.NoteBluetoothConnection(both, false)
	if s.bluetoothSink(bothInfo, both) {
		t.Fatal("после отключения правило не должно держаться")
	}
}

// Реальный вывод amixer для ПК, который сам шлёт звук на колонку: A2DP Capture
// плюс телефонийные SCO. Раньше «SCO Playback» принимали за «играем мы».
func TestTransportDirectionReadsA2DPOnly(t *testing.T) {
	pc := `numid=1,iface=MIXER,name='rdev-pc A2DP Capture Switch'
numid=2,iface=MIXER,name='rdev-pc A2DP Capture Volume'
numid=5,iface=MIXER,name='rdev-pc SCO Capture Switch'
numid=3,iface=MIXER,name='rdev-pc SCO Playback Switch'`
	source, sink := transportDirection(pc)
	if source {
		t.Fatal("SCO Playback и A2DP Capture — это приём, а не отдача")
	}
	if !sink {
		t.Fatal("A2DP Capture должен означать приём")
	}
	source, sink = transportDirection("numid=1,iface=MIXER,name='AirPods A2DP Playback Switch'")
	if !source || sink {
		t.Fatalf("A2DP Playback должен означать отдачу: source=%v sink=%v", source, sink)
	}
}
