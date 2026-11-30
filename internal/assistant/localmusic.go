package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"quasarbridge/internal/llm"
	"quasarbridge/internal/sound"
)

// Локальный музыкальный каталог: поиск идёт скриптом пользователя, а играет
// найденный трек родной плеер колонки (инструмент play_music).
const (
	localMusicDefaultScript = "/data/opt/hitmotop_parse.sh"
	localMusicSearchTimeout = 25 * time.Second
	localMusicMaxQuery      = 200
	localMusicMaxTracks     = 20
)

// Строка списка из скрипта: «[N] Исполнитель — Название -- ссылка».
var localMusicTrackLine = regexp.MustCompile(`^\[(\d+)\]\s*(.*?)\s+--\s+(\S+)$`)

// toolSearchPaths — где на колонке обычно лежат утилиты. Сервис запускается с
// урезанным PATH, а Entware и сам пользовательский каталог в него не попадают,
// поэтому скрипту нужен рабочий PATH, иначе его curl не находится.
var toolSearchPaths = []string{"/opt/bin", "/data/opt/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin", "/system/bin"}

func searchMusicDefinition() llm.Tool {
	return definition("search_music",
		"Найти трек в музыкальном каталоге колонки. query — исполнитель и/или название. Возвращает нумерованный список: number и title. Чтобы включить трек, передай ту же поисковую фразу и найденный number инструменту play_music_track. Номера не выдумывай, бери только из выдачи. Для запросов «похожее», «в стиле», «радио» используй recommend_music.",
		map[string]any{"query": map[string]string{"type": "string"}},
		[]string{"query"})
}

func playMusicTrackDefinition() llm.Tool {
	return definition("play_music_track",
		"Управлять музыкой на колонке. action start (по умолчанию) включает трек: передай query и number из выдачи search_music. Остальные действия управляют текущим воспроизведением и не требуют ни query, ни number: stop — остановить, pause — пауза, resume — продолжить, next — следующий трек, previous — предыдущий, restart — начать текущий заново. Музыку играет родной плеер колонки, поэтому дальше работают и голосовые «стоп», «пауза», «громкость».",
		map[string]any{
			"action": map[string]any{"type": "string", "enum": []string{"start", "stop", "pause", "resume", "next", "previous", "restart"}},
			"query":  map[string]string{"type": "string"},
			"number": map[string]any{"type": "integer", "minimum": 1, "maximum": localMusicMaxTracks},
		}, nil)
}

// searchMusic спрашивает список треков у скрипта пользователя. Ссылки в выдачу
// не отдаём: модель выбирает номер, а не копирует длинный адрес.
func (t *Tools) searchMusic(ctx context.Context, args string) (any, error) {
	var p struct {
		Query string `json:"query"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("search_music requires query")
	}
	query := strings.TrimSpace(p.Query)
	if query == "" || len(query) > localMusicMaxQuery {
		return nil, errors.New("search_music query must be 1..200 characters")
	}
	tracks, used, err := t.musicTracks(ctx, query)
	if len(tracks) == 0 {
		if err != nil {
			return nil, err
		}
		return map[string]any{"count": 0, "tracks": []any{}}, nil
	}
	result := map[string]any{"count": len(tracks), "tracks": tracks}
	if !strings.EqualFold(used, query) {
		result["query_used"] = used
	}
	return result, nil
}

// musicTracks перебирает варианты запроса и возвращает нумерованную выдачу
// без ссылок: модель выбирает номер, а не копирует длинный адрес.
func (t *Tools) musicTracks(ctx context.Context, query string) (tracks []map[string]any, used string, err error) {
	links, used, err := t.musicSearch(ctx, query)
	if len(links) == 0 {
		return nil, "", err
	}
	tracks = make([]map[string]any, 0, len(links))
	for i, link := range links {
		tracks = append(tracks, map[string]any{"number": i + 1, "title": link.Title})
	}
	return tracks, used, nil
}

// musicSearch перебирает варианты запроса. Каталог ищет по точному совпадению
// букв: русские названия находятся кириллицей, а англоязычные — только
// латиницей, тогда как распознавание речи почти всегда даёт кириллицу.
// Поэтому при пустом результате пробуем транслитерацию, а затем озвончение
// последней согласной: «адидок» — это «adidog».
func (t *Tools) musicSearch(ctx context.Context, query string) (tracks []WebLink, used string, err error) {
	// Каталог отвечает выдачей и на неточный запрос: «ню ау» возвращает чужие
	// треки этого исполнителя. Поэтому перебираем варианты не до первого
	// непустого ответа, а до лучшего совпадения с запросом.
	tokens := musicQueryTokens(query)
	bestScore := -1
	var lastErr error
	for _, variant := range musicQueryVariants(query) {
		out, runErr := t.runMusicScript(ctx, variant)
		found := parseMusicLinks(out)
		if len(found) == 0 {
			if runErr != nil && lastErr == nil {
				lastErr = fmt.Errorf("music catalog search failed: %s", musicSnippet(out))
			}
			continue
		}
		if score := musicMatchScore(found, tokens); score > bestScore {
			tracks, bestScore, used = found, score, variant
		}
		if bestScore >= len(tokens) {
			break
		}
	}
	if len(tracks) == 0 {
		return nil, "", lastErr
	}
	return tracks, used, nil
}

// musicQueryTokens — слова запроса в латинице: так сравниваются кириллица
// и стилизованные имена вроде «NЮ».
func musicQueryTokens(query string) []string {
	var tokens []string
	for _, field := range strings.Fields(joinSpelledLetters(strings.Join(strings.Fields(query), " "))) {
		if token := strings.ToLower(translitRussian(field)); token != "" {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

// musicMatchScore считает, сколько слов запроса есть в названиях выдачи.
func musicMatchScore(tracks []WebLink, tokens []string) int {
	if len(tokens) == 0 {
		return 0
	}
	titles := make([]string, 0, len(tracks))
	for _, track := range tracks {
		titles = append(titles, strings.ToLower(translitRussian(track.Title)))
	}
	score := 0
	for _, token := range tokens {
		for _, title := range titles {
			if strings.Contains(title, token) {
				score++
				break
			}
		}
	}
	return score
}

// musicQueryVariants перечисляет варианты запроса по убыванию вероятности.
func musicQueryVariants(query string) []string {
	var variants []string
	add := func(candidate string) {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			return
		}
		for _, existing := range variants {
			if existing == candidate {
				return
			}
		}
		variants = append(variants, candidate)
	}
	base := strings.Join(strings.Fields(query), " ")
	joined := joinSpelledLetters(base)
	add(base)
	add(joined)
	// Стилизованные имена («NЮ») каталог находит только в смешанном
	// написании, поэтому пробуем его раньше полной транслитерации.
	add(latinFirstLetter(joined))
	for _, source := range []string{joined, base} {
		latin := translitRussian(source)
		add(latin)
		add(voiceLastConsonant(latin))
	}
	return variants
}

// latinFirstLetter переводит первую букву первого слова в латиницу: так
// каталог находит стилизованные имена вроде «NЮ», тогда как распознавание
// речи всегда даёт кириллицу.
func latinFirstLetter(query string) string {
	fields := strings.Fields(query)
	if len(fields) == 0 {
		return ""
	}
	letters := []rune(fields[0])
	if len(letters) == 0 {
		return ""
	}
	lower := unicode.ToLower(letters[0])
	latin, ok := russianLatin[lower]
	if !ok || latin == "" {
		return ""
	}
	if unicode.IsUpper(letters[0]) {
		latin = strings.ToUpper(latin)
	}
	fields[0] = latin + string(letters[1:])
	return strings.Join(fields, " ")
}

// joinSpelledLetters склеивает продиктованное по буквам слово: «а д и д о к».
func joinSpelledLetters(query string) string {
	fields := strings.Fields(query)
	if len(fields) < 2 {
		return query
	}
	for _, field := range fields {
		if len([]rune(field)) != 1 {
			return query
		}
	}
	return strings.Join(fields, "")
}

var russianLatin = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e",
	'ж': "zh", 'з': "z", 'и': "i", 'й': "y", 'к': "k", 'л': "l", 'м': "m",
	'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u",
	'ф': "f", 'х': "h", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch",
	'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya",
}

// translitRussian переводит кириллицу в латиницу, остальное оставляет как есть.
func translitRussian(query string) string {
	var out strings.Builder
	for _, symbol := range query {
		if latin, ok := russianLatin[unicode.ToLower(symbol)]; ok {
			out.WriteString(latin)
			continue
		}
		out.WriteRune(symbol)
	}
	return out.String()
}

// voiceLastConsonant озвончает последнюю согласную: в русской речи конечные
// согласные оглушаются, поэтому «дог» на слух становится «док».
var voicedLast = map[byte]byte{'k': 'g', 'p': 'b', 't': 'd', 's': 'z', 'f': 'v'}

func voiceLastConsonant(query string) string {
	if query == "" {
		return query
	}
	last := query[len(query)-1]
	voiced, ok := voicedLast[last]
	if !ok {
		return query
	}
	return query[:len(query)-1] + string(voiced)
}

// playMusicTrack находит прямую ссылку и отдаёт её родному плееру колонки.
func (t *Tools) playMusicTrack(ctx context.Context, args string) (any, error) {
	var p struct {
		Action string `json:"action"`
		Query  string `json:"query"`
		Number int    `json:"number"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("play_music_track takes action, query with number or url")
	}
	action := strings.ToLower(strings.TrimSpace(p.Action))
	if action == "" {
		action = "start"
	}
	switch action {
	case "start", "stop", "pause", "resume", "next", "previous", "restart":
	default:
		return nil, errors.New("play_music_track action must be start, stop, pause, resume, next, previous or restart")
	}
	// Управление идёт тем же способом, что и голосовые «стоп» и «пауза»:
	// этим занимается родной плеер колонки.
	if action != "start" {
		if t.Playback == nil {
			return nil, errors.New("music playback is unavailable on this speaker")
		}
		// Своей очереди может и не быть: например, колонку перезапустили, и
		// очередь в памяти моста пропала, или играет музыка Яндекса. Тогда
		// глушим воспроизведение напрямую той же директивой, что и Алиса.
		if (action == "stop" || action == "pause") && !t.Playback.Active(ctx) {
			if err := sound.Play(ctx, sound.Request{Command: action}); err != nil {
				return nil, err
			}
			message := "Воспроизведение остановлено."
			if action == "pause" {
				message = "Воспроизведение на паузе."
			}
			return map[string]any{"status": "ok", "action": action, "message": message}, nil
		}
		message, err := t.Playback.Control(ctx, action)
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": "ok", "action": action, "message": message}, nil
	}
	query := strings.TrimSpace(p.Query)
	if query == "" || len(query) > localMusicMaxQuery || p.Number < 1 || p.Number > localMusicMaxTracks {
		return nil, errors.New("play_music_track requires query and number from search_music")
	}
	// Номера должны совпадать с выдачей search_music, поэтому перебираем те же
	// варианты запроса и берём трек по номеру. Ссылка уже есть в выдаче, так
	// что второй запуск скрипта не нужен.
	tracks, _, searchErr := t.musicSearch(ctx, query)
	if len(tracks) == 0 {
		if searchErr != nil {
			return nil, searchErr
		}
		return nil, errors.New("music catalog has no track for this query")
	}
	if p.Number > len(tracks) {
		return nil, fmt.Errorf("в выдаче по этому запросу всего %d треков", len(tracks))
	}
	link := tracks[p.Number-1]
	payload, err := json.Marshal(map[string]string{"source": link.URL, "title": link.Title})
	if err != nil {
		return nil, err
	}
	result, err := t.playMusic(ctx, string(payload))
	if err != nil {
		return nil, err
	}
	if answer, ok := result.(map[string]any); ok {
		answer["query"] = query
		answer["number"] = p.Number
	}
	return result, nil
}

// runMusicScript запускает скрипт пользователя с рабочим окружением и
// возвращает объединённый вывод: по нему видно и треки, и ошибку утилит.
func (t *Tools) runMusicScript(ctx context.Context, args ...string) (string, error) {
	script := t.Config.LocalMusicScript
	if script == "" {
		script = localMusicDefaultScript
	}
	callCtx, cancel := context.WithTimeout(ctx, localMusicSearchTimeout)
	defer cancel()
	cmd := exec.CommandContext(callCtx, script, args...)
	cmd.Env = append(os.Environ(), "PATH="+musicScriptPath())
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// musicSnippet — короткая первая строка вывода для сообщения об ошибке.
func musicSnippet(out string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			if len(line) > 120 {
				line = line[:120]
			}
			return line
		}
	}
	return "нет вывода"
}

// musicScriptPath собирает PATH из существующих каталогов с утилитами.
func musicScriptPath() string {
	var dirs []string
	for _, dir := range toolSearchPaths {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			dirs = append(dirs, dir)
		}
	}
	if current := os.Getenv("PATH"); current != "" {
		dirs = append(dirs, current)
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// parseMusicList разбирает вывод скрипта, отбрасывая адреса.
func parseMusicList(text string) []map[string]any {
	var tracks []map[string]any
	for _, line := range strings.Split(text, "\n") {
		match := localMusicTrackLine.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}
		number, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		title := decodeMusicTitle(strings.Join(strings.Fields(match[2]), " "))
		tracks = append(tracks, map[string]any{"number": number, "title": title})
		if len(tracks) >= localMusicMaxTracks {
			break
		}
	}
	return tracks
}

// parseMusicLinks разбирает ту же выдачу, но сохраняет ссылки: они нужны
// рекомендациям, чтобы поставить в очередь сразу пачку треков.
func parseMusicLinks(text string) []WebLink {
	var tracks []WebLink
	for _, line := range strings.Split(text, "\n") {
		match := localMusicTrackLine.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}
		if _, err := strconv.Atoi(match[1]); err != nil {
			continue
		}
		u, err := url.Parse(match[3])
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			continue
		}
		title := decodeMusicTitle(strings.Join(strings.Fields(match[2]), " "))
		tracks = append(tracks, WebLink{URL: match[3], Title: title})
		if len(tracks) >= localMusicMaxTracks {
			break
		}
	}
	return tracks
}

// splitMusicTitle делит подпись каталога «Исполнитель — Название» на части.
// Если разделителя нет, вся строка считается исполнителем.
func splitMusicTitle(title string) (artist, track string) {
	title = strings.TrimSpace(title)
	for _, separator := range []string{" — ", " – ", " - "} {
		if left, right, ok := strings.Cut(title, separator); ok {
			return strings.TrimSpace(left), strings.TrimSpace(right)
		}
	}
	return title, ""
}

// decodeMusicTitle превращает JSON-экранированные символы в текст. Скрипт
// печатает названия как есть из JSON, поэтому кириллица приходит в виде
// \u0417\u0432\u0443..., и модель читает этот мусор вместо названия.
func decodeMusicTitle(title string) string {
	if !strings.Contains(title, `\u`) {
		return title
	}
	var out strings.Builder
	for i := 0; i < len(title); {
		if title[i] == '\\' && i+6 <= len(title) && title[i+1] == 'u' {
			if code, err := strconv.ParseUint(title[i+2:i+6], 16, 32); err == nil {
				if r := rune(code); utf8.ValidRune(r) {
					out.WriteRune(r)
					i += 6
					continue
				}
			}
		}
		out.WriteByte(title[i])
		i++
	}
	return out.String()
}

// firstMusicLink берёт первую ссылку из вывода скрипта: в этом режиме он
// печатает только адрес трека.
func firstMusicLink(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
			return line
		}
	}
	return ""
}

func jsonQuote(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return value
	}
	return strings.Trim(string(encoded), `"`)
}
