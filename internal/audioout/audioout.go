// Package audioout отправляет звук станции в Bluetooth-колонку.
//
// Станция играет своим плеером (maind --mediad) в ALSA-устройство "default" и
// держит его. Поэтому подмена только одна: пока Bluetooth-колонка НЕ подключена,
// мы не трогаем ничего — станция работает как в штатной прошивке (громкость,
// индикатор, питч). Как только колонка подключилась, Bridge подкладывает свой
// конфиг: плеер пишет в виртуальную карту snd-aloop, а наш ретранслятор
// (arecord -> ffmpeg -> aplay) отдаёт звук в bluealsa. Колонка отключилась —
// конфиг снимается, и станция снова звучит сама.
package audioout

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Config включает перенаправление звука в Bluetooth-колонку.
type Config struct {
	Enabled bool `json:"enabled"`
	// Module — путь к snd-aloop.ko; пусто — подставляется по версии ядра.
	Module string `json:"module,omitempty"`
	// PlayerCommand — подстрока командной строки вендорного плеера, который
	// перезапускается, чтобы тот отпустил звуковое устройство.
	PlayerCommand string `json:"player_command,omitempty"`
	// VolumeFile — файл вендорной громкости 0..20: по нему считается громкость
	// для Bluetooth-колонки (её усилитель нашими кнопками не управляется).
	VolumeFile string `json:"volume_file,omitempty"`
}

const (
	// btPCM берёт последнее подключённое устройство, поэтому адрес колонки
	// указывать не нужно.
	btPCM = "bluealsa:PROFILE=a2dp"

	volumeDefaultFile = "/data/quasar/data/last_vendor_volume"
	volumeSteps       = 20

	asoundPath    = "/etc/asound.conf"
	confName      = "asound-loop.conf"
	defaultModule   = "kernel/sound/drivers/snd-aloop.ko"
	defaultPlayer   = "--mediad"
	defaultPlatform = "--platformd"
	// micGain поднимает тихий сырой сигнал PDM-микрофонов (~-33 dBFS).
	micGain = 6.0

	pollInterval    = 3 * time.Second
	btBlockDuration = time.Minute
	// btMissLimit — сколько подряд пропусков проверки терпим, не уходя с
	// Bluetooth: bluetoothctl иногда отвечает пусто, а снятие конфига рвёт звук.
	btMissLimit = 3

	// bluetoothIntentTTL — сколько помним, что к устройству подключились мы
	// сами: этого хватает, чтобы поднять звук до первого потока.
	bluetoothIntentTTL = 30 * time.Minute
)

// asoundLoopConf — конфиг ALSA, который подкладывается, пока колонка
// подключена: вывод плеера идёт в виртуальную карту snd-aloop, микрофон
// остаётся как на станции.
const asoundLoopConf = `# Управляется Quasar Bridge: пока подключена Bluetooth-колонка,
# вывод идёт в виртуальную карту snd-aloop, а Bridge отдаёт его в bluealsa.
# Микрофоны расшарены через dsnoop: вендор и ретранслятор читают PDM параллельно.
pcm.!default {
  type asym
  playback.pcm "spk_loop_plug"
  capture.pcm "multi_capture"
}

pcm.spk_loop_plug {
  type plug
  slave.pcm "spk_loop"
}

pcm.spk_loop {
  type dmix
  ipc_key 2048
  ipc_key_add_uid false
  ipc_perm 0666
  slave {
    pcm "hw:1,0,0"
    channels 2
    buffer_size 7680
    period_size 960
  }
}

pcm.pdm_dsnoop {
  type dsnoop
  ipc_key 4242
  ipc_key_add_uid false
  ipc_perm 0666
  slave {
    pcm "hw:0,1"
    channels 8
    rate 48000
    format S16_LE
    period_size 960
    periods 8
    buffer_size 7680
  }
}

pcm.mic_bt {
  type route
  slave {
    pcm "pdm_dsnoop"
    channels 8
  }
  ttable.0.0 1
  ttable.1.2 1
}

pcm.multi_capture {
  type multi
  slaves {
    mics { pcm "pdm_dsnoop"; channels 8 }
  }
  bindings {
    0 { slave mics; channel 0 }  # mic0 (PDM0)
    1 { slave mics; channel 2 }  # mic1 (PDM1)
    2 { slave mics; channel 6 }  # HW feedback (TDMB_IN0)
  }
}
`

// Supervisor поднимает петлю, пока подключена Bluetooth-колонка, и держит
// ретранслятор в актуальном состоянии.
type Supervisor struct {
	cfg Config
	// dir — каталог состояния (рядом с конфигом Bridge), там же наш asound.conf.
	dir string
	now func() time.Time
	// state сообщает, есть ли подключённая колонка и известен ли ответ вообще.
	state func() (bool, bool)

	mu     sync.Mutex
	active bool
	mic    bool
	volume int
	misses int
	btOff  time.Time
	// intent — устройство, к которому подключились мы сами, и когда именно.
	// Для устройств с двумя профилями только это решает, играем мы или оно.
	intent   string
	intentAt time.Time
	cmd      *exec.Cmd
	done     chan struct{}
	stop     chan struct{}
	once     sync.Once
}

func New(cfg Config, dir string) *Supervisor {
	s := &Supervisor{cfg: cfg, dir: dir, now: time.Now, stop: make(chan struct{})}
	s.state = s.detectBluetooth
	return s
}

// Start включает наблюдение. Пока колонка не подключена, станция не тронута.
func (s *Supervisor) Start(ctx context.Context) error {
	if s == nil || !s.cfg.Enabled {
		return nil
	}
	s.cleanup()
	go s.watch(ctx)
	slog.Info("audio_output_watching")
	return nil
}

// cleanup снимает петлю, оставшуюся от прошлого запуска: после падения моста
// станция иначе писала бы звук в никуда до следующего подключения по Bluetooth.
func (s *Supervisor) cleanup() {
	mountinfo, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil || mountRoot(mountinfo, asoundPath) != s.confPath() {
		return
	}
	if err := s.unmount(); err != nil {
		slog.Warn("audio_output_unmount_failed", "error", err)
		return
	}
	// Плеер держал петлю: возвращаем его на встроенное устройство.
	s.restartPlayer()
	slog.Info("audio_output_cleaned")
}

// Stop возвращает станции штатный звук.
func (s *Supervisor) Stop() {
	if s == nil || !s.cfg.Enabled {
		return
	}
	s.once.Do(func() { close(s.stop) })
	s.deactivate()
}

func (s *Supervisor) watch(ctx context.Context) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.wantActive() {
				s.activate()
				continue
			}
			s.deactivate()
		}
	}
}

// wantActive решает, должен ли звук сейчас идти в Bluetooth-колонку.
// Неуверенную проверку не считаем отключением: иначе мигание рвёт звук.
func (s *Supervisor) wantActive() bool {
	s.mu.Lock()
	blocked := s.now().Before(s.btOff)
	active := s.active
	s.mu.Unlock()
	if blocked {
		return false
	}
	connected, known := s.state()
	if !known && active {
		return true
	}
	if connected {
		s.mu.Lock()
		s.misses = 0
		s.mu.Unlock()
		return true
	}
	if active {
		s.mu.Lock()
		s.misses++
		misses := s.misses
		s.mu.Unlock()
		return misses < btMissLimit
	}
	return false
}

// detectBluetooth отвечает, есть ли кому отдавать звук, и известен ли ответ.
func (s *Supervisor) detectBluetooth() (connected, known bool) {
	if connected, known = s.sinkState(); known {
		return connected, known
	}
	return s.peerState()
}

// transportDirection разбирает имена BlueALSA-контролов: A2DP Playback означает,
// что музыку отдаём мы, A2DP Capture — что её отдаёт устройство. SCO относится к
// телефонии: его контролы BlueALSA заводит уже при подключении, поэтому «SCO
// Playback» нельзя считать признаком того, что звук отдаём мы.
func transportDirection(controls string) (source, sink bool) {
	for _, line := range strings.Split(controls, "\n") {
		switch {
		case strings.Contains(line, "A2DP Playback"):
			source = true
		case strings.Contains(line, "A2DP Capture"):
			sink = true
		}
	}
	return source, sink
}

// sinkState смотрит транспорты BlueALSA: направление важнее факта подключения.
// known=false означает, что ответа нет и решать по нему нельзя.
func (s *Supervisor) sinkState() (source, known bool) {
	out, err := exec.Command("amixer", "-D", "bluealsa", "controls").Output()
	if err != nil {
		return false, false
	}
	fromUs, toUs := transportDirection(string(out))
	return sinkDecision(fromUs, toUs, s.bluetoothIntentLive())
}

// sinkDecision решает по транспортам BlueALSA, отдаём ли мы звук. A2DP Playback
// без нашего намерения отдачей не считаем: двухрежимное устройство (ПК, телефон,
// станция) при переподключении заводит его само, и тогда ответ неизвестен —
// решение принимает peerState, уже с учётом профилей и намерения.
func sinkDecision(fromUs, toUs, intentLive bool) (source, known bool) {
	if fromUs {
		if !intentLive {
			return false, false
		}
		return true, true
	}
	if toUs {
		return false, true
	}
	// Транспортов нет: возможно, соединение ещё не подняло профиль.
	return false, false
}

// bluetoothIntentLive сообщает, что подключение к устройству затеяли мы сами и
// недавно: по нему отличается «звук отдаём мы» от «устройство завело профиль».
func (s *Supervisor) bluetoothIntentLive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.intent != "" && s.now().Sub(s.intentAt) < bluetoothIntentTTL
}

// NoteBluetoothConnection запоминает, что к Bluetooth-устройству подключились
// мы сами (connected=true) или отключились от него. Для устройств с профилями
// и Audio Sink, и Audio Source только это отличает «звук отдаём мы» от «звук
// отдаёт устройство» (телефон, ПК, другая станция).
func (s *Supervisor) NoteBluetoothConnection(address string, connected bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if connected {
		s.intent, s.intentAt = address, s.now()
		return
	}
	if strings.EqualFold(s.intent, address) {
		s.intent, s.intentAt = "", time.Time{}
	}
}

// bluetoothIntentActive сообщает, что подключение к address затеяли мы сами и
// недавно: иначе устройство могло прийти к колонке само.
func (s *Supervisor) bluetoothIntentActive(address string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.intent != "" &&
		strings.EqualFold(s.intent, address) &&
		s.now().Sub(s.intentAt) < bluetoothIntentTTL
}

// peerState смотрит подключённые устройства и их профили: это единственный
// способ понять, стоит ли вообще поднимать транспорт.
func (s *Supervisor) peerState() (sink bool, known bool) {
	connected, err := exec.Command("bluetoothctl", "devices", "Connected").Output()
	if err != nil {
		return false, false
	}
	for _, line := range strings.Split(string(connected), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "Device" {
			continue
		}
		info, err := exec.Command("bluetoothctl", "info", fields[1]).Output()
		if err != nil {
			// Профиль не узнать: не считаем это отключением.
			return false, false
		}
		text := string(info)
		if s.bluetoothSink(text, fields[1]) {
			return true, true
		}
		if !strings.Contains(text, "UUID:") {
			// Профиль не разобран: тоже не считаем отключением.
			return false, false
		}
	}
	// Подключённых нет либо все они могут играть сами.
	return false, true
}

// bluetoothSink решает, направлять ли звук станции на устройство. Чистый
// приёмник (наушники, колонка) — всегда да. Если устройство умеет и отдавать
// звук (телефон, ПК, другая станция), то только когда к нему подключились мы;
// пришло само — играет оно, и звук идёт родным путём.
func (s *Supervisor) bluetoothSink(info, address string) bool {
	sink, source := audioRoles(info)
	return sink && (!source || s.bluetoothIntentActive(address))
}

// audioRoles разбирает профили устройства из вывода bluetoothctl info.
func audioRoles(info string) (sink, source bool) {
	sink = strings.Contains(info, "Audio Sink") || strings.Contains(info, "0000110b")
	source = strings.Contains(info, "Audio Source") || strings.Contains(info, "0000110a")
	return sink, source
}

// activate подкладывает конфиг с петлёй и запускает ретранслятор в bluealsa.
func (s *Supervisor) activate() {
	s.mu.Lock()
	if s.active {
		volume := s.volume
		s.mu.Unlock()
		s.apply(volume)
		return
	}
	s.active = true
	s.mu.Unlock()

	if err := s.ensureModule(); err != nil {
		slog.Error("audio_output_module_failed", "error", err)
		s.mu.Lock()
		s.active = false
		s.mu.Unlock()
		return
	}
	if err := s.ensureMount(); err != nil {
		slog.Error("audio_output_failed", "error", err)
		s.mu.Lock()
		s.active = false
		s.mu.Unlock()
		return
	}
	// Плеер уже мог открыть прежнее устройство: перезапускаем, чтобы он взял
	// петлю. Это единственный разрыв звука, и он происходит при подключении.
	s.restartPlayer()
	s.mu.Lock()
	s.volume = -1
	s.mu.Unlock()
	s.apply(s.volumePercent())
}

// deactivate возвращает станции штатный звук: ретранслятор выключается,
// конфиг снимается, плеер перезапускается на своё устройство.
func (s *Supervisor) deactivate() {
	s.mu.Lock()
	if !s.active {
		s.mu.Unlock()
		return
	}
	s.active = false
	s.mu.Unlock()
	s.stopRelay()
	if err := s.unmount(); err != nil {
		slog.Warn("audio_output_unmount_failed", "error", err)
	}
	s.restartPlayer()
	slog.Info("audio_output_stopped")
}

// SetMic включает (true) или выключает (false) режим микрофона: ретранслятор
// начинает отдавать в Bluetooth сырой микрофон вместо системного звука. При
// включении перезапускаем вендорный platformd, чтобы он открыл захват через
// dsnoop — так Алиса продолжает слышать, а ретранслятор читает тот же поток.
func (s *Supervisor) SetMic(on bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	changed := s.mic != on
	s.mic = on
	active := s.active
	s.mu.Unlock()
	if !changed || !active {
		return
	}
	if on {
		s.restartPlatform()
	}
	s.mu.Lock()
	s.volume = -1
	s.mu.Unlock()
	s.startRelay(s.volumePercent())
}

// MicEnabled сообщает, включён ли режим микрофона.
func (s *Supervisor) MicEnabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mic
}

// restartPlatform перезапускает вендорный platformd: так он отпускает PDM и
// открывает захват заново уже через dsnoop из нашего asound.conf.
func (s *Supervisor) restartPlatform() {
	pid := playerPID(defaultPlatform)
	if pid == 0 {
		slog.Warn("audio_output_platform_missing")
		return
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	_ = process.Signal(syscall.SIGTERM)
	slog.Info("audio_output_platform_restarted", "pid", pid)
}

// volumePercent читает вендорную шкалу громкости и переводит её в проценты.
func (s *Supervisor) volumePercent() int {
	path := s.cfg.VolumeFile
	if path == "" {
		path = volumeDefaultFile
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 100
	}
	level, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || level < 0 || level > volumeSteps {
		return 100
	}
	return level * (100 / volumeSteps)
}

// apply перезапускает ретранслятор, если сменилась громкость. Пока плеер пишет
// в петлю, не трогаем: перезапуск рвёт поток и «плывёт» питч. Изменение
// применится в паузе.
func (s *Supervisor) apply(percent int) {
	s.mu.Lock()
	same := s.volume == percent
	alive := s.cmd != nil
	mic := s.mic
	busy := alive && !mic && playbackBusy()
	s.volume = percent
	s.mu.Unlock()
	if (same && alive) || busy {
		return
	}
	s.startRelay(percent)
}

// playbackBusy сообщает, пишет ли вендорный плеер в петлю прямо сейчас.
func playbackBusy() bool {
	raw, err := os.ReadFile("/proc/asound/card1/pcm0p/sub0/status")
	if err != nil {
		return false
	}
	state := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
	return state != "" && state != "closed"
}

func (s *Supervisor) relayAlive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cmd != nil
}

func (s *Supervisor) startRelay(percent int) {
	s.stopRelay()
	s.mu.Lock()
	mic := s.mic
	s.mu.Unlock()
	cmd := exec.Command("sh", "-c", strings.Join(relayArgs(percent, mic), " "))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		slog.Warn("audio_output_relay_failed", "error", err)
		return
	}
	done := make(chan struct{})
	s.mu.Lock()
	s.cmd = cmd
	s.done = done
	s.mu.Unlock()
	slog.Info("audio_output_relay", "volume", percent, "pid", cmd.Process.Pid)
	go func() {
		err := cmd.Wait()
		close(done)
		s.mu.Lock()
		if s.cmd == cmd {
			s.cmd = nil
		}
		s.mu.Unlock()
		text := strings.TrimSpace(stderr.String())
		if strings.Contains(strings.ToLower(text), "bluealsa") {
			// Демон умеет зависать: тогда падает и создание сокета, и открытие
			// PCM. Перезапускаем его — конвейер сам откроется в следующем круге.
			s.recoverBluealsa(text)
		}
		if text != "" {
			slog.Warn("audio_output_relay_error", "error", text)
		}
		if err != nil {
			slog.Warn("audio_output_relay_exit", "error", err)
		}
	}()
}

func (s *Supervisor) stopRelay() {
	s.mu.Lock()
	cmd, done := s.cmd, s.done
	s.cmd, s.done = nil, nil
	s.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}
	// Убиваем всю группу: в конвейере несколько процессов.
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

// relayArgs собирает конвейер петля -> громкость -> bluealsa. Инструменты
// берём по абсолютным путям: служба стартует с урезанным PATH без /opt/bin.
// Конвейер заворачиваем в повтор: bluealsa не всегда успевает поднять
// A2DP-транспорт с первого раза, и aplay тогда падает.
func relayArgs(percent int, mic bool) []string {
	arecord := toolPath("arecord", "/usr/bin/arecord", "/opt/bin/arecord")
	ffmpeg := toolPath("ffmpeg", "/opt/bin/ffmpeg", "/usr/bin/ffmpeg")
	aplay := toolPath("aplay", "/usr/bin/aplay", "/opt/bin/aplay")
	// Буферы держим короткими: по умолчанию arecord/aplay берут около полусекунды,
	// и ответ колонки начинал звучать с заметной задержкой.
	source, rate, gain := "hw:1,1,0", "44100", gainFor(percent)
	if mic {
		// Режим микрофона: читаем сырые PDM-каналы (mic0=ch0, mic1=ch2) из dsnoop
		// и поднимаем их усилением — сигнал заметно тише системного звука.
		source, rate, gain = "mic_bt", "48000", micGain
	}
	pipeline := strings.Join([]string{
		arecord + " -q -D " + source + " -f S16_LE -r " + rate + " -c 2 -B 60000 -F 10000 -t raw -",
		"|",
		ffmpeg + " -hide_banner -loglevel error -fflags nobuffer -flags low_delay",
		" -f s16le -ar " + rate + " -ac 2 -i -",
		"-filter:a volume=" + strconv.FormatFloat(gain, 'f', 3, 64),
		"-f s16le -ar " + rate + " -ac 2 -",
		"|",
		aplay + " -q -D '" + btPCM + "' -f S16_LE -r " + rate + " -c 2 -B 60000 -F 10000 -t raw -",
	}, " ")
	return []string{"while :; do " + pipeline + "; sleep 1; done"}
}

// toolPath ищет утилиту в PATH и по обычным абсолютным путям.
func toolPath(name string, fallbacks ...string) string {
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	for _, path := range fallbacks {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return name
}

// gainFor переводит проценты в амплитуду: для Bluetooth-колонки повторяем
// линейную шкалу станции (как её усилитель: шаг 0..20 → 0..100%), поэтому
// громкость ведёт себя привычно и не проваливается на низких шагах.
func gainFor(percent int) float64 {
	if percent <= 0 {
		return 0
	}
	if percent > 100 {
		percent = 100
	}
	return float64(percent) / 100
}

func (s *Supervisor) ensureModule() error {
	if loopbackLoaded() {
		return nil
	}
	module := s.cfg.Module
	if module == "" {
		uname, err := exec.Command("uname", "-r").Output()
		if err != nil {
			return fmt.Errorf("audio output: cannot detect kernel version: %w", err)
		}
		module = filepath.Join("/lib/modules", strings.TrimSpace(string(uname)), defaultModule)
	}
	if err := exec.Command("insmod", module).Run(); err != nil {
		return fmt.Errorf("audio output: cannot load %s: %w", module, err)
	}
	for i := 0; i < 20; i++ {
		if loopbackLoaded() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("audio output: loopback card did not appear")
}

func loopbackLoaded() bool {
	cards, err := os.ReadFile("/proc/asound/cards")
	return err == nil && strings.Contains(string(cards), "Loopback")
}

func (s *Supervisor) confPath() string { return filepath.Join(s.dir, confName) }

func (s *Supervisor) ensureMount() error {
	path := s.confPath()
	if current, err := os.ReadFile(path); err != nil || string(current) != asoundLoopConf {
		if err := os.WriteFile(path, []byte(asoundLoopConf), 0o600); err != nil {
			return fmt.Errorf("audio output: cannot write %s: %w", path, err)
		}
	}
	mountinfo, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return fmt.Errorf("audio output: cannot read mountinfo: %w", err)
	}
	if mountRoot(mountinfo, asoundPath) == path {
		// Мог остаться прежний bind-mount (например, файл подменили через mv):
		// снимаем и ставим заново, чтобы конфиг точно совпадал с текущим.
		_ = exec.Command("umount", asoundPath).Run()
	}
	if err := exec.Command("mount", "--bind", path, asoundPath).Run(); err != nil {
		return fmt.Errorf("audio output: cannot bind %s: %w", asoundPath, err)
	}
	slog.Info("audio_output_mounted", "config", path)
	return nil
}

func (s *Supervisor) unmount() error {
	mountinfo, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	if mountRoot(mountinfo, asoundPath) != s.confPath() {
		return nil
	}
	return exec.Command("umount", asoundPath).Run()
}

// mountRoot отдаёт источник bind-mount для точки монтирования.
func mountRoot(mountinfo []byte, target string) string {
	for _, line := range strings.Split(string(mountinfo), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[4] != target {
			continue
		}
		return fields[3]
	}
	return ""
}

// recoverBluealsa перезапускает зависший демон bluealsa. Без него не работает
// ни A2DP-сокет, ни открытие PCM, и звук в колонку пропадает.
func (s *Supervisor) recoverBluealsa(reason string) {
	slog.Warn("audio_output_bluealsa_recover", "error", reason)
	for _, needle := range []string{"/usr/bin/bluealsa-aplay", "/usr/bin/bluealsa"} {
		for _, pid := range pidsMatching(needle) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	for _, script := range []string{"/etc/init.d/S52bluealsa", "/etc/init.d/S53bluealsa-aplay"} {
		if info, err := os.Stat(script); err != nil || info.IsDir() {
			continue
		}
		cmd := exec.Command(script, "start")
		// У скрипта свой PATH: служба стартует с урезанным окружением.
		cmd.Env = append(os.Environ(), "PATH=/sbin:/usr/sbin:/bin:/usr/bin:/opt/bin")
		if err := cmd.Run(); err != nil {
			slog.Warn("audio_output_bluealsa_start_failed", "script", script, "error", err)
		}
	}
}

// pidsMatching ищет процессы по подстроке командной строки.
func pidsMatching(needle string) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var pids []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		if strings.Contains(strings.ReplaceAll(string(raw), "\x00", " "), needle) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// restartPlayer перезапускает вендорный плеер: так он отпускает прежнее
// звуковое устройство и открывает уже новое.
func (s *Supervisor) restartPlayer() {
	needle := s.cfg.PlayerCommand
	if needle == "" {
		needle = defaultPlayer
	}
	pid := playerPID(needle)
	if pid == 0 {
		slog.Warn("audio_output_player_missing", "command", needle)
		return
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	_ = process.Signal(syscall.SIGTERM)
	slog.Info("audio_output_player_restarted", "pid", pid)
}

// playerPID ищет процесс плеера по подстроке командной строки.
func playerPID(needle string) int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 1 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		cmdline := strings.ReplaceAll(string(raw), "\x00", " ")
		if strings.Contains(cmdline, needle) {
			return pid
		}
	}
	return 0
}
