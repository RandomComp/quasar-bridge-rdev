package assistant

import (
	"context"
	"strings"
	"sync"
	"time"
)

// weatherCacheTTL — сколько держим ответ, чтобы не тратить лимит API и не
// дёргать Алису на каждый вопрос. Кэш живёт в памяти и очищается при
// перезапуске бриджа.
const weatherCacheTTL = time.Hour

type weatherEntry struct {
	report WeatherReport
	at     time.Time
}

// WeatherService объединяет официальный API и Алису: сначала API (если задан
// ключ), при любой ошибке — откат на Алису. Успешные ответы кэшируются.
type WeatherService struct {
	API   *WeatherAPI
	Alice func(context.Context, string) (string, error)
	Clock func() time.Time

	mu      sync.Mutex
	entries map[string]weatherEntry
}

func (s *WeatherService) now() time.Time {
	if s.Clock != nil {
		return s.Clock()
	}
	return time.Now()
}

// Lookup возвращает разобранную погоду для места. place может быть пустым —
// тогда используется погода по текущему местоположению колонки.
func (s *WeatherService) Lookup(ctx context.Context, place string) (WeatherReport, error) {
	key := strings.ToLower(strings.Join(strings.Fields(place), " "))
	if report, ok := s.cached(key); ok {
		return report, nil
	}
	report, err := s.fetch(ctx, place)
	if err != nil {
		return WeatherReport{}, err
	}
	report.Place = place
	s.store(key, report)
	return report, nil
}

func (s *WeatherService) cached(key string) (WeatherReport, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[key]
	if !ok || s.now().Sub(entry.at) >= weatherCacheTTL {
		if ok {
			delete(s.entries, key)
		}
		return WeatherReport{}, false
	}
	report := entry.report
	report.Cached = true
	return report, true
}

func (s *WeatherService) store(key string, report WeatherReport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]weatherEntry)
	}
	s.entries[key] = weatherEntry{report: report, at: s.now()}
}

func (s *WeatherService) fetch(ctx context.Context, place string) (WeatherReport, error) {
	if s.API != nil && s.API.Key != "" {
		if report, err := s.API.Lookup(ctx, place); err == nil {
			report.Source = "yandex_api"
			return report, nil
		}
	}
	if s.Alice == nil {
		return WeatherReport{}, errWeatherUnavailable
	}
	text, err := s.Alice(ctx, weatherQuestion(place))
	if err != nil {
		return WeatherReport{}, err
	}
	report := parseAliceWeather(text)
	report.Source = "alice"
	return report, nil
}

func weatherQuestion(place string) string {
	if place == "" {
		return "Какая погода?"
	}
	return "Какая погода в " + place + "?"
}

// WeatherReport — структурированный ответ инструмента. Поля необязательные:
// LLM сама решает, что из них нужно для ответа пользователю.
type WeatherReport struct {
	Place    string `json:"place,omitempty"`
	Source   string `json:"source"`
	CachedAt string `json:"cached_at,omitempty"`
	Cached   bool   `json:"cached,omitempty"`

	Now           *WeatherNow      `json:"now,omitempty"`
	Today         *WeatherToday    `json:"today,omitempty"`
	Precipitation *WeatherPrecip   `json:"precipitation,omitempty"`
	Wind          *WeatherWind     `json:"wind,omitempty"`
	Humidity      *WeatherHumidity `json:"humidity,omitempty"`
	Sunset        string           `json:"sunset,omitempty"`
	Raw           string           `json:"raw,omitempty"`
}

type WeatherNow struct {
	TemperatureC *float64 `json:"temperature_c,omitempty"`
	FeelsLikeC   *float64 `json:"feels_like_c,omitempty"`
	Condition    string   `json:"condition,omitempty"`
	PressureMM   *float64 `json:"pressure_mm,omitempty"`
}

type WeatherToday struct {
	MinC      *float64 `json:"min_c,omitempty"`
	MaxC      *float64 `json:"max_c,omitempty"`
	Condition string   `json:"condition,omitempty"`
}

type WeatherPrecip struct {
	Summary string `json:"summary,omitempty"`
	Type    string `json:"type,omitempty"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
}

type WeatherWind struct {
	Summary   string   `json:"summary,omitempty"`
	Direction string   `json:"direction,omitempty"`
	SpeedMS   string   `json:"speed_ms,omitempty"`
	GustMS    *float64 `json:"gust_ms,omitempty"`
}

type WeatherHumidity struct {
	NowPercent *float64 `json:"now_percent,omitempty"`
	DayPercent *float64 `json:"day_percent,omitempty"`
}

func ptr(v float64) *float64 { return &v }
