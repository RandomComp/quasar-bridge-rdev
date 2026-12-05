package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"quasarbridge/internal/configvoice"
	"quasarbridge/internal/dialogue"
	"quasarbridge/internal/journal"
	"quasarbridge/internal/llm"
	"quasarbridge/internal/update"
	"quasarbridge/internal/webaddress"
)

type BridgeUpdater interface {
	Check(context.Context) (update.Status, error)
	Install(context.Context) (update.InstallResult, error)
}

type Tools struct {
	Updater       BridgeUpdater
	Config        Config
	JournalConfig func() journal.Config
	WebReader     *WebReader
	Playback      *MusicPlayback
	Radio         *MusicRecommender
	MusicHistory  *MusicHistory
	AirPlay       AirPlayController
	Configuration BridgeConfiguration
	// OnBluetoothConnection сообщает звуковому шлюзу, что мы сами подключились
	// к Bluetooth-устройству (true) или отключились от него (false).
	OnBluetoothConnection func(address string, connected bool)
	// OnBluetoothMic включает (true) или выключает (false) режим микрофона:
	// колонка отдаёт в Bluetooth не системный звук, а свой микрофон.
	OnBluetoothMic func(on bool)
	TTSMarkup      bool
	Now            func() time.Time
	// SendText отправляет текст на колонку через локальный Glagol: колонка
	// примет его как обычный текстовый запрос и отправит в мост. Так таймер
	// выполняет отложенный промпт. Подставляет main.
	SendText func(context.Context, string) error
	// Weather ищет погоду через официальный API или Алису и кэширует
	// разобранный ответ на час. Подставляет main.
	Weather *WeatherService
	// deferred — действие, которое выполнится при истечении таймера.
	deferred deferredTimers
}

func definition(name, description string, properties map[string]any, required []string) llm.Tool {
	return llm.Tool{Type: "function", Function: llm.Function{Name: name, Description: description, Parameters: map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}}}
}
func (t *Tools) Definitions() []llm.Tool {
	var tools []llm.Tool
	if t.TTSMarkup {
		tools = append(tools, definition("search_tts_catalog",
			"Найти точный ID голоса или звука для TTS-разметки. kind — voice для <speaker voice> или audio для <speaker audio>. query — короткое название или ID, например «Захар» или «мяуканье». Возвращает до 8 совпадений из встроенного каталога.",
			map[string]any{
				"kind":  map[string]any{"type": "string", "enum": []string{"voice", "audio"}},
				"query": map[string]string{"type": "string"},
			}, []string{"kind", "query"}))
	}
	if t.Config.Configuration && t.Configuration != nil {
		tools = append(tools, configurationDefinitions()...)
		if _, ok := t.Configuration.(BridgeRouting); ok {
			tools = append(tools, routingDefinitions()...)
		}
	}
	if t.AirPlay != nil {
		tools = append(tools, airPlayDefinitions()...)
	}
	if t.Config.Updates && t.Updater != nil {
		tools = append(tools,
			definition("check_quasar_bridge_update", "Проверить на GitHub последний стабильный выпуск Quasar Bridge, сравнить с текущей версией и узнать возможность автоматической установки. Не меняет программу.", map[string]any{}, []string{}),
			definition("install_quasar_bridge_update", "Установить последнюю стабильную версию Quasar Bridge с GitHub. Вызывать только по явной просьбе пользователя обновить Quasar Bridge. Проверяет SHA-256 и сохраняет настройки. Только для самостоятельной установки на колонке. scheduled означает, что установка запланирована и bridge скоро перезапустится; это ещё не подтверждение успешного обновления. Не принимает URL или номер версии.", map[string]any{}, []string{}))
	}
	if t.Config.Web {
		tools = append(tools, definition("read_webpage", "Прочитать публичную HTTP/HTTPS страницу по URL. Возвращает текст без JavaScript. Не является поиском в интернете.", map[string]any{"url": map[string]string{"type": "string"}}, []string{"url"}))
	}
	if t.Config.WebSearch && t.WebReader != nil {
		tools = append(tools, definition("web_search",
			"Найти страницы в интернете по запросу. Возвращает до нескольких результатов: заголовок, адрес и краткое описание. Вызывай, когда нужны свежие данные, новости, точные числа или проверка спорного факта, и не вызывай для того, что и так знаешь. Найденную страницу можно открыть инструментом read_webpage.",
			map[string]any{"query": map[string]string{"type": "string"}}, []string{"query"}))
	}
	if t.Config.History {
		tools = append(tools, definition("search_history", "Поиск сохранённых запросов колонки и доставленных ответов. query — ключевые слова (все должны встретиться), пустая строка — последние запросы. since/until — необязательные RFC3339 (until не включительно), limit от 1 до 20. Результаты от новых к старым.", map[string]any{"query": map[string]string{"type": "string"}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20}, "since": map[string]string{"type": "string"}, "until": map[string]string{"type": "string"}}, []string{"query"}))
	}
	if t.Config.Time {
		tools = append(tools, definition("current_time", "Текущие дата, время и часовой пояс пользователя.", map[string]any{}, []string{}))
	}
	if t.Config.Display {
		tools = append(tools, definition("show_display",
			"Показать текст или число на экране колонки — например ответ математической задачи, короткий код, время, счёт. Экран вернётся к часам сам через несколько секунд, повторять вызов не нужно. Пиши только то, что нужно увидеть: без пояснений и лишних слов. Для строк длиннее четырёх символов прокрутка включается сама, можно задать её явно.",
			map[string]any{
				"text":    map[string]string{"type": "string"},
				"scroll":  map[string]any{"type": "boolean"},
				"seconds": map[string]any{"type": "integer", "minimum": 2, "maximum": 60},
			}, []string{"text"}))
	}
	if t.Config.Draw {
		tools = append(tools, definition("draw_display", "Нарисовать на экране колонки фигуру из сегментов. Разрядов четыре; в каждом укажи буквы горящих сегментов: A — верхний, B — правый верхний, C — правый нижний, D — нижний, E — левый нижний, F — левый верхний, G — средний, H — точка справа от разряда. Фигуру собирай сам из этих сегментов: квадрат — A, F, B, G; квадрат во весь разряд — A, B, C, D, E, F; чаша — C, D, E; арка — A, F, B; нижняя чаша — F, E, D, C; уголок — A с B или A с F; вертикаль — B или F. Вызывай, когда пользователь просит что-нибудь нарисовать на экране.",
			map[string]any{
				"digits":  map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "minItems": displayDigits, "maxItems": displayDigits},
				"dots":    map[string]any{"type": "boolean"},
				"seconds": map[string]any{"type": "integer", "minimum": displayMinSeconds, "maximum": displayMaxSeconds},
			}, []string{"digits"}))
	}
	if t.Config.Timer {
		tools = append(tools, definition("set_timer", "Поставить визуальный таймер: на экране колонки виден остаток отсчёта — ММ:СС, а если осталось больше часа, то ЧЧ:ММ. seconds — длительность в секундах (от 10 до 86400), action — set или cancel. По истечении несколько раз звучит сигнал таймера, пока не заговорят или не снимут таймер. prompt — поручение самому себе: в момент истечения колонка получит его как обычный текстовый запрос, и он пройдёт по тем же маршрутам, что и голос; сигнала тогда нет. Пиши промпт так, как сказал бы его пользователь. Вызывай по прямой просьбе.",
			map[string]any{
				"seconds": map[string]any{"type": "integer", "minimum": timerMinSeconds, "maximum": timerMaxSeconds},
				"action":  map[string]any{"type": "string", "enum": []string{"set", "cancel"}},
				"prompt":  map[string]string{"type": "string"},
			}, nil))
		tools = append(tools, definition("timer_status",
			"Узнать, сколько осталось до конца визуального таймера на экране колонки. Возвращает active, remaining_seconds и строку remaining в том же виде, что на экране (ММ:СС или ЧЧ:ММ). Если таймер не поставлен или уже истёк, active=false. Вызывай, когда спрашивают, сколько времени осталось.",
			map[string]any{}, []string{}))
	}
	if t.Config.Volume {
		tools = append(tools, definition("set_volume",
			"Изменить громкость колонки: action set (нужен percent от 0 до 100), up или down (шаг step в процентах, по умолчанию 10), get — узнать текущую громкость. Вызывай, когда просят сделать тише, громче, поставить конкретную громкость или спрашивают, какая она сейчас.",
			map[string]any{
				"action":  map[string]any{"type": "string", "enum": []string{"set", "up", "down", "get"}},
				"percent": map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
				"step":    map[string]any{"type": "integer", "minimum": 1, "maximum": controlMaxStep},
			}, []string{"action"}))
	}
	if t.Config.Brightness {
		tools = append(tools, definition("set_brightness",
			"Изменить яркость семисегментного экрана колонки: action set (нужен percent от 0 до 100), up или down (шаг step в процентах, по умолчанию 20), get — узнать текущую яркость. 0 — экран погашен, 100 — самая яркая. Вызывай, когда просят сделать экран ярче, тусклее, выключить или спрашивают про яркость.",
			map[string]any{
				"action":  map[string]any{"type": "string", "enum": []string{"set", "up", "down", "get"}},
				"percent": map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
				"step":    map[string]any{"type": "integer", "minimum": 1, "maximum": controlMaxStep},
			}, []string{"action"}))
	}
	if t.Config.Bluetooth {
		tools = append(tools, bluetoothDefinition())
	}
	if t.Config.BluetoothVolume {
		tools = append(tools, bluetoothVolumeDefinition())
	}
	if t.Config.BluetoothMic {
		tools = append(tools, bluetoothMicDefinition())
	}
	if t.Config.Weather && t.Weather != nil {
		tools = append(tools, weatherDefinition())
	}
	if t.Config.Mood {
		tools = append(tools, definition("set_mood",
			"Показать твоё настроение на экране колонки. Вызывай его обязательно ровно один раз на каждый свой ответ нейросети, даже когда эмоций нет — тогда настроение neutral. В ответе вызов не упоминай. Выбирай по состоянию собеседника и смыслу ответа: neutral — обычный спокойный ответ без эмоций; happy — радость, удача, одобрение, шутка, хорошие новости; love — благодарность, тепло, нежность, симпатия, поддержка; sad — собеседник расстроен, нужна поддержка или сочувствие; angry — собеседник грубит, обвиняет, раздражён или недоволен тобой; surprised — неожиданный факт, странность, удивление; drinked — шутливое «захмелел»: годится для шуток про выпивку и развязного весёлого настроения.",
			map[string]any{"mood": map[string]any{"type": "string", "enum": moodValues}},
			[]string{"mood"}))
	}
	if t.Config.PlaySound {
		tools = append(tools, soundDefinition())
		if t.Config.Web && t.Playback != nil {
			tools = append(tools, musicDefinition())
		}
	}
	if t.Config.LocalMusic {
		tools = append(tools, searchMusicDefinition())
		if t.Playback != nil {
			tools = append(tools, playMusicTrackDefinition())
			if t.Radio != nil {
				tools = append(tools, recommendMusicDefinition())
			}
		}
	}
	return tools
}
func (t *Tools) Call(ctx context.Context, name, args string) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(args) > 16000 {
		return nil, errors.New("tool arguments exceed limit")
	}
	switch {
	case name == "search_tts_catalog" && t.TTSMarkup:
		return searchTTSCatalog(args)
	case (name == "get_quasar_bridge_routing" || name == "set_quasar_bridge_routing_rule" || name == "control_quasar_bridge_routing_rule" || name == "test_quasar_bridge_routing" || name == "configure_quasar_bridge_routing") && t.Config.Configuration && t.Configuration != nil:
		return t.callRouting(ctx, name, args)
	case (name == "get_quasar_bridge_config" || name == "set_quasar_bridge_config" || name == "apply_quasar_bridge_config") && t.Config.Configuration && t.Configuration != nil:
		return t.callConfiguration(ctx, name, args)
	case (name == "get_airplay_status" || name == "control_airplay" || name == "control_airplay_playback" || name == "set_airplay_volume") && t.AirPlay != nil:
		return t.callAirPlay(ctx, name, args)
	case (name == "check_quasar_bridge_update" || name == "install_quasar_bridge_update") && t.Config.Updates && t.Updater != nil:
		var p struct{}
		if !strings.HasPrefix(strings.TrimSpace(args), "{") || json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
			return nil, errors.New("update tools take an empty argument object")
		}
		if name == "check_quasar_bridge_update" {
			return t.Updater.Check(ctx)
		}
		return t.Updater.Install(ctx)
	case name == "play_music" && t.Config.PlaySound && t.Config.Web && t.Playback != nil:
		return t.playMusic(ctx, args)
	case name == "play_sound" && t.Config.PlaySound:
		return playSound(ctx, args)
	case name == "weather" && t.Config.Weather && t.Weather != nil:
		return t.weather(ctx, args)
	case name == "set_mood" && t.Config.Mood:
		return t.setMood(args)
	case name == "show_display" && t.Config.Display:
		return t.showDisplay(args)
	case name == "draw_display" && t.Config.Draw:
		return t.drawDisplay(args)
	case name == "set_timer" && t.Config.Timer:
		return t.setTimer(ctx, args)
	case name == "timer_status" && t.Config.Timer:
		return t.timerStatus(args)
	case name == "set_volume" && t.Config.Volume:
		return t.setVolume(ctx, args)
	case name == "set_brightness" && t.Config.Brightness:
		return t.setBrightness(args)
	case name == "set_bluetooth" && t.Config.Bluetooth:
		return t.setBluetooth(ctx, args)
	case name == "set_bluetooth_volume" && t.Config.BluetoothVolume:
		return t.setBluetoothVolume(ctx, args)
	case name == "set_bluetooth_mic" && t.Config.BluetoothMic:
		return t.setBluetoothMic(ctx, args)
	case name == "search_music" && t.Config.LocalMusic:
		return t.searchMusic(ctx, args)
	case name == "play_music_track" && t.Config.LocalMusic && t.Playback != nil:
		return t.playMusicTrack(ctx, args)
	case name == "recommend_music" && t.Config.LocalMusic && t.Playback != nil && t.Radio != nil:
		return t.recommendMusic(ctx, args)
	case name == "web_search" && t.Config.WebSearch && t.WebReader != nil:
		return t.webSearch(ctx, args)
	case name == "read_webpage" && t.Config.Web:
		var p struct {
			URL string `json:"url"`
		}
		if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil || p.URL == "" {
			return nil, errors.New("read_webpage requires a URL")
		}
		return t.WebReader.Read(ctx, p.URL)
	case name == "search_history" && t.Config.History:
		var p HistoryQuery
		if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
			return nil, errors.New("invalid search_history arguments")
		}
		result, err := SearchHistory(ctx, t.JournalConfig(), p, t.Config.HistoryMaxScanMB)
		if err != nil {
			return nil, err
		}
		loc, err := time.LoadLocation(t.Config.Timezone)
		if err != nil {
			return nil, errors.New("configured timezone unavailable")
		}
		for i := range result.Items {
			result.Items[i].Time = result.Items[i].Time.In(loc)
		}
		result.Timezone = t.Config.Timezone
		return result, nil
	case name == "current_time" && t.Config.Time:
		var p struct{}
		if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
			return nil, errors.New("current_time takes no arguments")
		}
		loc, err := time.LoadLocation(t.Config.Timezone)
		if err != nil {
			return nil, errors.New("configured timezone unavailable")
		}
		now := time.Now()
		if t.Now != nil {
			now = t.Now()
		}
		now = now.In(loc)
		return map[string]string{"time": now.Format(time.RFC3339), "weekday": now.Weekday().String(), "timezone": t.Config.Timezone}, nil
	default:
		return nil, errors.New("unknown or disabled tool")
	}
}

// InitialCalls supplies cheap local context without an extra model round trip.
var explicitURL = regexp.MustCompile(`(?i)https?://[^\s<>"'«»]+`)

// moodValues are the moods the model may request. Служебные фигуры (cross,
// sleep, off и прочие) остаются для ручного вызова через clock-eyes.sh.
var moodValues = []string{"neutral", "happy", "love", "sad", "angry", "surprised", "drinked"}

// DefaultMood shows a neutral mood when the model finished without choosing one,
// so the speaker's screen always reacts to an answer.
func (t *Tools) DefaultMood() {
	if !t.Config.Mood {
		return
	}
	if _, err := t.setMood(`{"mood":"neutral"}`); err != nil {
		slog.Warn("assistant_mood_default_failed", "error", err)
	}
}
func (t *Tools) setMood(args string) (any, error) {
	var p struct {
		Mood string `json:"mood"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("set_mood requires a mood value")
	}
	mood := strings.ToLower(strings.TrimSpace(p.Mood))
	if !slices.Contains(moodValues, mood) {
		return nil, errors.New("unknown mood")
	}
	path := t.Config.MoodFile
	if path == "" {
		path = "mood"
	}
	line := mood + " " + time.Now().UTC().Format(time.RFC3339) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		return nil, errors.New("cannot write the mood file")
	}
	return map[string]string{"status": "ok", "mood": mood}, nil
}

func historyQuestion(text string) bool {
	text = dialogue.Normalize(text)
	for _, marker := range []string{"в истории", "истории сообщени", "истории диалога", "истории запросов", "историю запросов", "что я спрашивал", "когда я спрашивал", "о чем мы", "что мы обсуждали", "что ты отвечал", "что ты ответил", "что я просил", "когда я просил"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}
func (t *Tools) InitialCalls(text string) []llm.FunctionCall {
	return t.initialCalls(text, false, t.configurationContextTool(text, nil))
}

// Followups inherit the topic, but temporal filters always come from this turn.
func (t *Tools) InitialCallsForConversation(messages []llm.Message) []llm.FunctionCall {
	last := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			last = i
			break
		}
	}
	if last < 0 {
		return t.InitialCalls("")
	}
	text := messages[last].Content
	history := false
	if dialogue.IsFollowup(text) {
		for i := last - 1; i >= 0; i-- {
			if messages[i].Role == "user" && !dialogue.IsFollowup(messages[i].Content) {
				history = historyQuestion(messages[i].Content)
				break
			}
		}
	}
	return t.initialCalls(text, history, t.configurationContextTool(text, messages[:last]))
}
func (t *Tools) configurationContextTool(text string, earlier []llm.Message) string {
	if !t.Config.Configuration || t.Configuration == nil {
		return ""
	}
	if configvoice.RoutingInConversation(text, earlier) {
		if _, ok := t.Configuration.(BridgeRouting); ok {
			return "get_quasar_bridge_routing"
		}
	}
	if configvoice.InConversation(text, earlier) {
		return "get_quasar_bridge_config"
	}
	return ""
}
func (t *Tools) initialCalls(text string, history bool, configurationTool string) []llm.FunctionCall {
	if strings.Contains(strings.ToLower(text), "сайт") || webaddress.MusicRequest(text) {
		text = webaddress.Normalize(text)
	}
	original := text
	var calls []llm.FunctionCall
	if t.Config.Time {
		calls = append(calls, llm.FunctionCall{Name: "current_time", Arguments: "{}"})
	}
	if t.Config.Updates && t.Updater != nil && update.IsCheckRequest(text) {
		calls = append(calls, llm.FunctionCall{Name: "check_quasar_bridge_update", Arguments: "{}"})
		return calls
	}
	if configurationTool != "" {
		calls = append(calls, llm.FunctionCall{Name: configurationTool, Arguments: "{}"})
		return calls
	}
	history = history || historyQuestion(text)
	text = dialogue.Normalize(text)
	// A request that explicitly combines a page with history must read the page first.
	web := strings.Contains(text, "https://") || strings.Contains(text, "http://") || strings.Contains(text, "страниц") || strings.Contains(text, "сайт")
	playback := t.Config.PlaySound && (webaddress.MusicRequest(original) || strings.Contains(text, "воспроизведи") || strings.Contains(text, "проиграй") || strings.Contains(text, "включи аудио"))
	if t.Config.Web && !playback {
		if raw := explicitURL.FindString(original); raw != "" {
			args, _ := json.Marshal(map[string]string{"url": strings.TrimRight(raw, ".,;")})
			calls = append(calls, llm.FunctionCall{Name: "read_webpage", Arguments: string(args)})
			return calls
		}
	}
	if t.Config.History && history && !web {
		query := HistoryQuery{Limit: 8}
		if strings.Contains(text, "сегодня") || strings.Contains(text, "вчера") {
			loc, err := time.LoadLocation(t.Config.Timezone)
			if err == nil {
				now := time.Now()
				if t.Now != nil {
					now = t.Now()
				}
				now = now.In(loc)
				start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
				if strings.Contains(text, "вчера") {
					query.Until = start.Format(time.RFC3339)
					days := -1
					if strings.Contains(text, "позавчера") {
						days = -2
						query.Until = start.AddDate(0, 0, -1).Format(time.RFC3339)
					}
					start = start.AddDate(0, 0, days)
				}
				query.Since = start.Format(time.RFC3339)
			}
		}
		args, _ := json.Marshal(query)
		calls = append(calls, llm.FunctionCall{Name: "search_history", Arguments: string(args)})
	}
	return calls
}
