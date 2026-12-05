package assistant

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const aliceWeatherSample = "Сейчас -6. Сегодня от -9 до -5. Будет снег с 12:00 до 13:00. Сейчас и днём будет слабый северо-восточный ветер 3-5 метров в секунду, порывы до 9 м/с. Влажность сейчас 97%, днём 84. Закат в 16:31."

func TestWeatherToolHiddenWithoutService(t *testing.T) {
	tools := &Tools{Config: Config{Weather: true}}
	for _, def := range tools.Definitions() {
		if def.Function.Name == "weather" {
			t.Fatal("weather must not be offered without a service")
		}
	}
}

func TestWeatherToolParsesAliceAnswer(t *testing.T) {
	var asked string
	tools := &Tools{Config: Config{Weather: true}, Weather: &WeatherService{Alice: func(_ context.Context, text string) (string, error) {
		asked = text
		return aliceWeatherSample, nil
	}}}
	result, err := tools.Call(context.Background(), "weather", `{"place":"  Москва  "}`)
	if err != nil {
		t.Fatal(err)
	}
	if asked != "Какая погода в Москва?" {
		t.Fatalf("question = %q", asked)
	}
	report, ok := result.(WeatherReport)
	if !ok {
		t.Fatalf("result type = %T", result)
	}
	if report.Source != "alice" || report.Place != "Москва" || report.Raw == "" {
		t.Fatalf("report = %+v", report)
	}
	if report.Now == nil || report.Now.TemperatureC == nil || *report.Now.TemperatureC != -6 {
		t.Fatalf("now = %+v", report.Now)
	}
	if report.Today == nil || *report.Today.MinC != -9 || *report.Today.MaxC != -5 {
		t.Fatalf("today = %+v", report.Today)
	}
	if report.Precipitation == nil || report.Precipitation.Type != "снег" || report.Precipitation.From != "12:00" || report.Precipitation.To != "13:00" {
		t.Fatalf("precipitation = %+v", report.Precipitation)
	}
	if report.Wind == nil || report.Wind.GustMS == nil || *report.Wind.GustMS != 9 || report.Wind.SpeedMS != "3-5" {
		t.Fatalf("wind = %+v", report.Wind)
	}
	if report.Humidity == nil || *report.Humidity.NowPercent != 97 || *report.Humidity.DayPercent != 84 {
		t.Fatalf("humidity = %+v", report.Humidity)
	}
	if report.Sunset != "16:31" {
		t.Fatalf("sunset = %q", report.Sunset)
	}
}

func TestWeatherToolWithoutPlace(t *testing.T) {
	var asked string
	tools := &Tools{Config: Config{Weather: true}, Weather: &WeatherService{Alice: func(_ context.Context, text string) (string, error) {
		asked = text
		return "Сейчас -7.", nil
	}}}
	for _, args := range []string{"", "{}", `{"place":""}`} {
		if _, err := tools.Call(context.Background(), "weather", args); err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		if asked != "Какая погода?" {
			t.Fatalf("%q: question = %q", args, asked)
		}
	}
}

func TestWeatherToolRejectsLongPlace(t *testing.T) {
	tools := &Tools{Config: Config{Weather: true}, Weather: &WeatherService{Alice: func(_ context.Context, _ string) (string, error) {
		return "", nil
	}}}
	long := `{"place":"` + strings.Repeat("я", weatherMaxPlaceChars+1) + `"}`
	if _, err := tools.Call(context.Background(), "weather", long); err == nil {
		t.Fatal("long place must be rejected")
	}
}

func TestWeatherCacheExpiresHourlyAndResetsOnRestart(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	calls := 0
	service := &WeatherService{Clock: func() time.Time { return now }, Alice: func(_ context.Context, _ string) (string, error) {
		calls++
		return aliceWeatherSample, nil
	}}
	first, err := service.Lookup(context.Background(), "Москва")
	if err != nil || first.Cached {
		t.Fatalf("first lookup = %+v, %v", first, err)
	}
	if _, err := service.Lookup(context.Background(), " москва "); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("cache miss: calls = %d", calls)
	}
	now = now.Add(weatherCacheTTL)
	if _, err := service.Lookup(context.Background(), "Москва"); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("cache must expire after an hour: calls = %d", calls)
	}
	restarted := &WeatherService{Clock: func() time.Time { return now }, Alice: func(_ context.Context, _ string) (string, error) {
		calls++
		return aliceWeatherSample, nil
	}}
	if _, err := restarted.Lookup(context.Background(), "Москва"); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("cache must reset on restart: calls = %d", calls)
	}
}

func TestWeatherFallsBackToAliceWhenAPILimitExceeded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	api := NewWeatherAPI("key", "graphql", nil, nil)
	api.GeocodeURL = server.URL + "/geo"
	api.GraphQLURL = server.URL + "/graphql"
	aliceCalls := 0
	service := &WeatherService{API: api, Alice: func(_ context.Context, _ string) (string, error) {
		aliceCalls++
		return aliceWeatherSample, nil
	}}
	report, err := service.Lookup(context.Background(), "Москва")
	if err != nil {
		t.Fatal(err)
	}
	if aliceCalls != 1 || report.Source != "alice" {
		t.Fatalf("fallback failed: calls = %d, report = %+v", aliceCalls, report)
	}
}

func TestWeatherGraphQLModesRequestExpectedFields(t *testing.T) {
	for _, tc := range []struct {
		mode       string
		wantFields []string
		denyFields []string
	}{
		{"graphql", []string{"temperature", "feelsLike", "windSpeed", "windDirection"}, []string{"humidity", "pressure", "precType"}},
		{"graphql-full", []string{"temperature", "humidity", "pressure", "precType", "cloudiness"}, nil},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/geo":
					w.Write([]byte(`[{"name":"Москва","lat":"55.75","lon":"37.61"}]`))
				case "/graphql":
					body, _ := io.ReadAll(r.Body)
					for _, field := range tc.wantFields {
						if !strings.Contains(string(body), field) {
							t.Errorf("query does not mention %s: %s", field, body)
						}
					}
					for _, field := range tc.denyFields {
						if strings.Contains(string(body), field) {
							t.Errorf("query must not mention %s: %s", field, body)
						}
					}
					w.Write([]byte(`{"data":{"weatherByPoint":{"now":{"temperature":-6,"feelsLike":-11,"windSpeed":3.7,"windDirection":"NORTH_EAST"}}}}`))
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer server.Close()
			api := NewWeatherAPI("key", tc.mode, nil, nil)
			api.GeocodeURL = server.URL + "/geo"
			api.GraphQLURL = server.URL + "/graphql"
			report, err := api.Lookup(context.Background(), "Москва")
			if err != nil {
				t.Fatal(err)
			}
			if report.Now == nil || *report.Now.TemperatureC != -6 || report.Now.FeelsLikeC == nil || *report.Now.FeelsLikeC != -11 {
				t.Fatalf("now = %+v", report.Now)
			}
			if report.Wind == nil || report.Wind.Direction != "северо-восточный" || report.Wind.SpeedMS != "3.7" {
				t.Fatalf("wind = %+v", report.Wind)
			}
		})
	}
}

func TestWeatherAPIStructuredResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/geo":
			if r.Header.Get("X-Yandex-Weather-Key") != "" {
				t.Error("API key must not leak to the geocoder")
			}
			w.Write([]byte(`[{"name":"Москва","display_name":"Москва, Россия","lat":"55.75","lon":"37.61"}]`))
		case "/rest":
			if r.Header.Get("X-Yandex-Weather-Key") != "key" {
				t.Error("missing API key header")
			}
			w.Write([]byte(`{"fact":{"temp":-6,"feels_like":-11,"condition":"light-snow","wind_speed":3,"wind_dir":"ne","wind_gust":9,"pressure_mm":750,"humidity":97},"forecasts":[{"sunset":"16:31","parts":{"day":{"temp_min":-10,"temp_max":-4,"condition":"snow"},"day_short":{"temp_min":-9,"temp":-5,"condition":"light-snow"}}}]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	api := NewWeatherAPI("key", "rest", nil, nil)
	api.GeocodeURL = server.URL + "/geo"
	api.RestURL = server.URL + "/rest"
	service := &WeatherService{API: api, Alice: func(context.Context, string) (string, error) {
		t.Fatal("Alice must not be called when API works")
		return "", errors.New("unexpected")
	}}
	report, err := service.Lookup(context.Background(), "Москва")
	if err != nil {
		t.Fatal(err)
	}
	if report.Source != "yandex_api" || report.Place != "Москва" {
		t.Fatalf("report = %+v", report)
	}
	if report.Now == nil || *report.Now.TemperatureC != -6 || report.Now.Condition != "небольшой снег" {
		t.Fatalf("now = %+v", report.Now)
	}
	if report.Today == nil || *report.Today.MinC != -10 || *report.Today.MaxC != -4 {
		t.Fatalf("today = %+v", report.Today)
	}
	if report.Wind == nil || *report.Wind.GustMS != 9 || report.Wind.Direction != "северо-восточный" {
		t.Fatalf("wind = %+v", report.Wind)
	}
	if report.Sunset != "16:31" {
		t.Fatalf("sunset = %q", report.Sunset)
	}
}
