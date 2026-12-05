package assistant

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestWeatherAPILive проверяет реальный REST-ответ и геокодер. Запускается
// только с ключом: YANDEX_WEATHER_KEY=... go test ./internal/assistant -run Live
func TestWeatherAPILive(t *testing.T) {
	key := os.Getenv("YANDEX_WEATHER_KEY")
	if key == "" {
		t.Skip("YANDEX_WEATHER_KEY is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	api := NewWeatherAPI(key, "rest", nil, nil)
	report, err := api.Lookup(ctx, "Сочи")
	if err != nil {
		t.Fatal(err)
	}
	if report.Place == "" || report.Now == nil || report.Now.TemperatureC == nil {
		t.Fatalf("incomplete report: %+v", report)
	}
	if report.Today == nil || report.Today.MinC == nil || report.Today.MaxC == nil {
		t.Fatalf("missing forecast: %+v", report)
	}
	if report.Wind == nil || report.Wind.Direction == "" {
		t.Fatalf("missing wind: %+v", report)
	}
}
