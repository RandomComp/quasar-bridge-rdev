package assistant

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// Lite-версия DuckDuckGo отдаёт разметку без скриптов и не требует ключа.
// Полная страница html.duckduckgo.com отвечает челленджем, поэтому берём lite.
const (
	searchEndpoint  = "https://lite.duckduckgo.com/lite/?q="
	searchUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
	searchMaxQuery  = 256
	searchDefaultN  = 5
	searchMaxN      = 10
)

type SearchResult struct {
	Title   string `json:"title,omitempty"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
}

// webSearch ищет страницы и возвращает заголовки, адреса и описания. Модель
// решает сама, когда поиск нужен; найденную страницу можно открыть read_webpage.
func (t *Tools) webSearch(ctx context.Context, args string) (any, error) {
	var p struct {
		Query string `json:"query"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("web_search requires a query")
	}
	query := strings.TrimSpace(p.Query)
	if query == "" {
		return nil, errors.New("web_search requires a query")
	}
	if runes := []rune(query); len(runes) > searchMaxQuery {
		query = string(runes[:searchMaxQuery])
	}
	body, err := t.WebReader.Fetch(ctx, searchEndpoint+url.QueryEscape(query), searchUserAgent)
	if err != nil {
		return nil, err
	}
	results := parseSearchResults(body, t.searchLimit())
	if len(results) == 0 {
		return nil, errors.New("поиск не вернул результатов")
	}
	return map[string]any{"query": query, "results": results}, nil
}

func (t *Tools) searchLimit() int {
	limit := t.Config.SearchLimit
	if limit <= 0 {
		return searchDefaultN
	}
	if limit > searchMaxN {
		return searchMaxN
	}
	return limit
}

// parseSearchResults разбирает страницу выдачи lite.duckduckgo.com: заголовки и
// адреса лежат в <a class="result-link">, описания — в <td class="result-snippet">.
// Результаты и описания чередуются в одном порядке, поэтому описание относится
// к последнему разобранному результату.
func parseSearchResults(raw []byte, limit int) []SearchResult {
	if limit <= 0 {
		limit = searchDefaultN
	}
	var (
		results []SearchResult
		z       = html.NewTokenizer(bytes.NewReader(raw))
		inLink  bool
		inSnip  bool
		title   strings.Builder
		snippet strings.Builder
		href    string
	)
	for {
		switch z.Next() {
		case html.ErrorToken:
			return results
		case html.StartTagToken:
			name, hasAttr := z.TagName()
			class := ""
			href = ""
			for hasAttr {
				key, value, more := z.TagAttr()
				switch string(key) {
				case "class":
					class = string(value)
				case "href":
					href = string(value)
				}
				hasAttr = more
			}
			if string(name) == "a" && strings.Contains(class, "result-link") {
				inLink = true
				title.Reset()
			}
			if string(name) == "td" && strings.Contains(class, "result-snippet") {
				inSnip = true
				snippet.Reset()
			}
		case html.TextToken:
			if inLink {
				title.Write(z.Text())
			}
			if inSnip {
				snippet.Write(z.Text())
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "a":
				if inLink {
					inLink = false
					if address := searchResultURL(href); address != "" && len(results) < limit {
						results = append(results, SearchResult{Title: cleanText(title.String()), URL: address})
					}
				}
			case "td":
				if inSnip {
					inSnip = false
					if n := len(results); n > 0 && results[n-1].Snippet == "" {
						results[n-1].Snippet = cleanText(snippet.String())
					}
				}
			}
		}
	}
}

// searchResultURL разворачивает переход вида //duckduckgo.com/l/?uddg=…
func searchResultURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(u.Hostname()), "duckduckgo.com") && u.Path == "/l/" {
		if target := u.Query().Get("uddg"); target != "" {
			return target
		}
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return raw
}

func cleanText(value string) string {
	return strings.Join(strings.Fields(value), " ")
}
