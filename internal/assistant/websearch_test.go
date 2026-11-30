package assistant

import (
	"strings"
	"testing"

	"quasarbridge/internal/llm"
)

// Разметка повторяет страницу lite.duckduckgo.com: результат с переходом через
// редирект duckduckgo и прямой результат, у каждого своё описание.
const searchFixture = `<html><body><table>
<tr><td>1.&nbsp;</td><td><a rel="nofollow" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2F&amp;rut=abc" class='result-link'>Example Domain</a></td></tr>
<tr><td>&nbsp;</td><td class='result-snippet'>Пример <b>заглушки</b> для документации.</td></tr>
<tr><td>2.&nbsp;</td><td><a rel="nofollow" href="https://go.dev/" class='result-link'>The Go Programming Language</a></td></tr>
<tr><td>&nbsp;</td><td class='result-snippet'>Официальный сайт.</td></tr>
<tr><td>3.&nbsp;</td><td><a rel="nofollow" href="javascript:void(0)" class='result-link'>Мусор</a></td></tr>
</table></body></html>`

func TestParseSearchResults(t *testing.T) {
	results := parseSearchResults([]byte(searchFixture), 5)
	if len(results) != 2 {
		t.Fatalf("результатов %d, ожидалось 2 (javascript-ссылка не должна попасть)", len(results))
	}
	if results[0].URL != "https://example.com/" || results[0].Title != "Example Domain" {
		t.Fatalf("первый результат = %+v", results[0])
	}
	if results[0].Snippet != "Пример заглушки для документации." {
		t.Fatalf("описание первого результата = %q", results[0].Snippet)
	}
	if results[1].URL != "https://go.dev/" || results[1].Snippet != "Официальный сайт." {
		t.Fatalf("второй результат = %+v", results[1])
	}

	if limited := parseSearchResults([]byte(searchFixture), 1); len(limited) != 1 {
		t.Fatalf("ограничение не сработало: %d результатов", len(limited))
	}
}

func TestSearchResultURL(t *testing.T) {
	cases := map[string]string{
		"//duckduckgo.com/l/?uddg=https%3A%2F%2Fhabr.com%2Fru%2F&amp;rut=x": "https://habr.com/ru/",
		"https://go.dev/":                   "https://go.dev/",
		"javascript:void(0)":                "",
		"//duckduckgo.com/l/?rut=no-target": "",
		"":                                  "",
	}
	for raw, want := range cases {
		if got := searchResultURL(raw); got != want {
			t.Errorf("searchResultURL(%q) = %q, ожидалось %q", raw, got, want)
		}
	}
}

func TestWebSearchToolSwitches(t *testing.T) {
	reader := &WebReader{config: Config{WebTimeoutMS: 1000, WebMaxBytes: 1 << 20}}

	on := &Tools{Config: Config{WebSearch: true}, WebReader: reader}
	names := toolNames(on.Definitions())
	if !strings.Contains(names, "web_search") {
		t.Fatalf("инструмент поиска не объявлен: %s", names)
	}

	off := &Tools{Config: Config{WebSearch: false}, WebReader: reader}
	if strings.Contains(toolNames(off.Definitions()), "web_search") {
		t.Fatal("выключенный поиск всё равно объявлен")
	}

	noReader := &Tools{Config: Config{WebSearch: true}}
	if strings.Contains(toolNames(noReader.Definitions()), "web_search") {
		t.Fatal("поиск объявлен без читателя страниц")
	}
	if _, err := noReader.Call(t.Context(), "web_search", `{"query":"тест"}`); err == nil {
		t.Fatal("вызов без читателя страниц прошёл")
	}
}

func toolNames(tools []llm.Tool) string {
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Function.Name)
	}
	return strings.Join(names, ",")
}
