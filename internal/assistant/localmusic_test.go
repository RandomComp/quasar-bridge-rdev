package assistant

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"quasarbridge/internal/sound"
)

// Скрипт печатает список со ссылками; модель должна видеть только номера и
// названия, поэтому адреса из выдачи выбрасываются.
func TestParseMusicList(t *testing.T) {
	output := "[1] Rammstein — Sonne -- https://hitmox.net/track/1\n" +
		"[2] Rammstein — Du Hast -- https://hitmox.net/track/2\n" +
		"мусор\n"
	tracks := parseMusicList(output)
	if len(tracks) != 2 {
		t.Fatalf("треков = %d", len(tracks))
	}
	if tracks[0]["number"] != 1 || tracks[0]["title"] != "Rammstein — Sonne" {
		t.Fatalf("первый трек = %v", tracks[0])
	}
	if tracks[1]["number"] != 2 || tracks[1]["title"] != "Rammstein — Du Hast" {
		t.Fatalf("второй трек = %v", tracks[1])
	}
}

// Скрипт печатает названия из JSON, поэтому кириллица приходит в виде
// \uXXXX; модель должна видеть читаемый текст.
func TestDecodeMusicTitle(t *testing.T) {
	if got := decodeMusicTitle(`Amadeus — \u0417\u0432\u0443\u043A\u0438 \u043F\u0440\u0438\u0440\u043E\u0434\u044B`); got != "Amadeus — Звуки природы" {
		t.Fatalf("декодирование = %q", got)
	}
	if got := decodeMusicTitle("Rammstein — Sonne"); got != "Rammstein — Sonne" {
		t.Fatalf("обычный текст изменён: %q", got)
	}
	if got := decodeMusicTitle(`\uZZZZ`); got != `\uZZZZ` {
		t.Fatalf("битую последовательность надо оставить: %q", got)
	}
	tracks := parseMusicList(`[1] Amadeus — \u0417\u0432\u0443\u043A\u0438 -- https://hitmox.net/x.mp3`)
	if len(tracks) != 1 || tracks[0]["title"] != "Amadeus — Звуки" {
		t.Fatalf("разбор с экранированием = %v", tracks)
	}
}

// Выдача инструмента поиска не содержит ссылок.
func TestSearchMusicHidesLinks(t *testing.T) {
	script := writeFakeMusicScript(t, `#!/bin/sh
echo "[1] Rammstein — Sonne -- https://hitmox.net/track/1"
echo "[2] Rammstein — Du Hast -- https://hitmox.net/track/2"
`)
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: script}}
	got, err := tools.Call(t.Context(), "search_music", `{"query":"rammstein"}`)
	if err != nil {
		t.Fatalf("search_music: %v", err)
	}
	result := got.(map[string]any)
	if result["count"] != 2 {
		t.Fatalf("count = %v", result["count"])
	}
	if strings.Contains(fmt.Sprintf("%v", result), "http") {
		t.Fatalf("в выдаче есть ссылки: %v", result)
	}
}

// Пустая выдача — это не ошибка: модель должна сказать, что ничего не нашлось.
func TestSearchMusicEmptyResult(t *testing.T) {
	script := writeFakeMusicScript(t, `#!/bin/sh
echo "Ничего не найдено."
`)
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: script}}
	got, err := tools.Call(t.Context(), "search_music", `{"query":"нет такого"}`)
	if err != nil {
		t.Fatalf("search_music: %v", err)
	}
	if got.(map[string]any)["count"] != 0 {
		t.Fatalf("count = %v", got)
	}
}

// Сбой утилит внутри скрипта должен быть виден по тексту ошибки.
func TestSearchMusicReportsScriptFailure(t *testing.T) {
	script := writeFakeMusicScript(t, `#!/bin/sh
echo "curl: command not found" >&2
exit 127
`)
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: script}}
	_, err := tools.Call(t.Context(), "search_music", `{"query":"rammstein"}`)
	if err == nil {
		t.Fatal("сбой скрипта не отдан ошибкой")
	}
	if !strings.Contains(err.Error(), "command not found") {
		t.Fatalf("ошибка без подробностей: %v", err)
	}
}

// Ссылка из скрипта уходит родному плееру: без голосового запроса он отвечает
// именно об этом, значит инструмент делегировал воспроизведение, а не играл сам.
func TestPlayMusicTrackDelegatesToNativePlayer(t *testing.T) {
	script := writeFakeMusicScript(t, `#!/bin/sh
if [ -n "$2" ]; then
  echo "https://cdn.example.org/song.mp3"
else
  echo "[1] Little Big — ADIDOG -- https://hitmox.net/x.mp3"
fi
`)
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: script, PlaySound: true}, Playback: &MusicPlayback{}}
	_, err := tools.Call(t.Context(), "play_music_track", `{"query":"rammstein","number":1}`)
	if err == nil || !strings.Contains(err.Error(), "speaker request") {
		t.Fatalf("ошибка = %v, ожидалась жалоба родного плеера", err)
	}
}

// Продиктованное по буквам слово каталог понимает только латиницей, поэтому
// инструмент сам перебирает варианты запроса.
func TestMusicQueryVariants(t *testing.T) {
	got := musicQueryVariants("а д и д о к")
	for _, want := range []string{"а д и д о к", "адидок", "adidok", "adidog"} {
		if !slices.Contains(got, want) {
			t.Fatalf("нет варианта %q в %v", want, got)
		}
	}
	if got := musicQueryVariants("сплин"); !slices.Contains(got, "splin") {
		t.Fatalf("нет транслитерации в %v", got)
	}
	if got := joinSpelledLetters("мафик"); got != "мафик" {
		t.Fatalf("обычное слово склеено: %q", got)
	}
	if got := voiceLastConsonant("adidok"); got != "adidog" {
		t.Fatalf("озвончение = %q", got)
	}
	if got := voiceLastConsonant("adidas"); got != "adidaz" {
		t.Fatalf("озвончение = %q", got)
	}
}

// Пустая выдача по кириллице не должна закрывать поиск: инструмент пробует
// латиницу и находит трек.
func TestSearchMusicFallsBackToLatin(t *testing.T) {
	script := writeFakeMusicScript(t, `#!/bin/sh
case "$1" in
  adidog) echo "[1] Little Big — ADIDOG -- https://hitmox.net/x.mp3" ;;
  *) exit 1 ;;
esac
`)
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: script}}
	got, err := tools.Call(t.Context(), "search_music", `{"query":"а д и д о к"}`)
	if err != nil {
		t.Fatalf("search_music: %v", err)
	}
	result := got.(map[string]any)
	if result["count"] != 1 {
		t.Fatalf("count = %v", result["count"])
	}
	if result["query_used"] != "adidog" {
		t.Fatalf("query_used = %v", result["query_used"])
	}
}

// Каталог на кириллический запрос отвечает чужой выдачей, а стилизованное имя
// («NЮ») находит только в смешанном написании: инструмент должен выбрать
// вариант, где совпало больше слов запроса.
func TestSearchMusicPrefersBetterMatch(t *testing.T) {
	script := writeFakeMusicScript(t, `#!/bin/sh
case "$1" in
  "ню ау") echo "[1] НЮ — Ай крик между ребрами сжат -- https://hitmox.net/1.mp3" ;;
  "nю ау") echo "[1] NЮ — АУ -- https://hitmox.net/2.mp3" ;;
  *) exit 1 ;;
esac
`)
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: script}}
	got, err := tools.Call(t.Context(), "search_music", `{"query":"ню ау"}`)
	if err != nil {
		t.Fatalf("search_music: %v", err)
	}
	result := got.(map[string]any)
	if result["count"] != 1 {
		t.Fatalf("count = %v", result["count"])
	}
	if result["query_used"] != "nю ау" {
		t.Fatalf("query_used = %v", result["query_used"])
	}
	if tracks := fmt.Sprintf("%v", result["tracks"]); !strings.Contains(tracks, "АУ") {
		t.Fatalf("выдана чужая выдача: %v", tracks)
	}
}

func TestPlayMusicTrackRejectsBadArguments(t *testing.T) {
	script := writeFakeMusicScript(t, "#!/bin/sh\nexit 0\n")
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: script}, Playback: &MusicPlayback{}}
	for _, args := range []string{`{}`, `{"query":"a"}`, `{"number":1}`, `{"query":"a","number":0}`, `{"extra":1}`, `{"action":"sideways"}`} {
		if _, err := tools.Call(t.Context(), "play_music_track", args); err == nil {
			t.Fatalf("принял плохие аргументы %s", args)
		}
	}
}

// Управление воспроизведением уходит в родной плеер. Своей очереди может не
// быть (мост перезапускали), тогда stop и pause всё равно глушат звук напрямую.
func TestPlayMusicTrackControlsPlayback(t *testing.T) {
	script := writeFakeMusicScript(t, "#!/bin/sh\nexit 0\n")
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: script, PlaySound: true}, Playback: &MusicPlayback{}}

	for _, action := range []string{"stop", "pause"} {
		var played sound.Request
		ctx := sound.WithPlayer(t.Context(), func(_ context.Context, request sound.Request) error {
			played = request
			return nil
		})
		got, err := tools.Call(ctx, "play_music_track", `{"action":"`+action+`"}`)
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if played.Command != action {
			t.Fatalf("%s: команда = %q", action, played.Command)
		}
		if message, ok := got.(map[string]any)["message"].(string); !ok || message == "" {
			t.Fatalf("%s: нет ответа: %v", action, got)
		}
	}

	// Без очереди переключать нечего — об этом и сообщаем.
	for _, action := range []string{"resume", "next", "previous", "restart"} {
		ctx := sound.WithPlayer(t.Context(), func(context.Context, sound.Request) error { return nil })
		got, err := tools.Call(ctx, "play_music_track", `{"action":"`+action+`"}`)
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if message, _ := got.(map[string]any)["message"].(string); !strings.Contains(message, "очеред") {
			t.Fatalf("%s: %v", action, got)
		}
	}

	// Без плеера управление недоступно.
	plain := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: script}}
	if _, err := plain.Call(t.Context(), "play_music_track", `{"action":"stop"}`); err == nil {
		t.Fatal("управление сработало без плеера")
	}
}

// Инструменты объявляются только при включённой настройке, а воспроизведение —
// ещё и при живом плеере.
func TestMusicToolsSwitches(t *testing.T) {
	off := &Tools{Config: Config{LocalMusic: false}}
	if strings.Contains(toolNames(off.Definitions()), "search_music") {
		t.Fatal("search_music объявлен при выключенной настройке")
	}
	searchOnly := &Tools{Config: Config{LocalMusic: true, Web: true}}
	defs := toolNames(searchOnly.Definitions())
	if !strings.Contains(defs, "search_music") {
		t.Fatal("search_music не объявлен")
	}
	if strings.Contains(defs, "play_music_track") {
		t.Fatal("play_music_track объявлен без плеера")
	}
}

func writeFakeMusicScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hitmotop_parse.sh")
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}
