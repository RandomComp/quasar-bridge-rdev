package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Официальный API Яндекс Погоды. REST-тарифы отвечают на v2, текущий
// GraphQL — на v3. Ключ передаётся в заголовке X-Yandex-Weather-Key.
// Бесплатная роль GraphQL отдаёт не все поля, поэтому по умолчанию
// используется REST v2. Название места ищет Nominatim: geo-suggest
// бесплатной роли Яндекса недоступен.
const (
	weatherGraphQLURL  = "https://api.weather.yandex.ru/graphql/query"
	weatherRestURL     = "https://api.weather.yandex.ru/v2/forecast"
	weatherGeocodeURL  = "https://nominatim.openstreetmap.org/search"
	weatherUserAgent   = "quasar-bridge/1.0 (+https://github.com/RandomComp/quasar-bridge-rdev)"
	weatherHTTPTimeout = 10 * time.Second
	weatherMaxBody     = 1 << 20
)

// WeatherAPI запрашивает погоду у Яндекса по ключу. Ошибки (в том числе
// превышение лимита и неверный тариф) возвращаются вызывающему, чтобы тот
// откатился на Алису.
type WeatherAPI struct {
	Key  string
	Mode string // graphql или rest
	Lat  *float64
	Lon  *float64
	HTTP *http.Client

	GraphQLURL, RestURL, GeocodeURL string
}

func NewWeatherAPI(key, mode string, lat, lon *float64) *WeatherAPI {
	if mode == "" {
		mode = "rest"
	}
	return &WeatherAPI{Key: key, Mode: mode, Lat: lat, Lon: lon, HTTP: newWeatherClient(),
		GraphQLURL: weatherGraphQLURL, RestURL: weatherRestURL, GeocodeURL: weatherGeocodeURL}
}

// newWeatherClient не переиспользует соединения: Яндекс иногда закрывает
// простаивающее HTTP/2-соединение, и следующий запрос получает EOF. Погода
// запрашивается редко, так что новое соединение дешевле повторной ошибки.
func newWeatherClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	return &http.Client{Timeout: weatherHTTPTimeout, Transport: transport}
}

// Lookup возвращает разобранную погоду. place может быть пустым, тогда
// используются координаты из конфига.
func (w *WeatherAPI) Lookup(ctx context.Context, place string) (WeatherReport, error) {
	if w == nil || w.Key == "" {
		return WeatherReport{}, errors.New("Yandex Weather API key is not configured")
	}
	name := ""
	lat, lon := 0.0, 0.0
	if place != "" {
		var err error
		name, lat, lon, err = w.geocode(ctx, place)
		if err != nil {
			return WeatherReport{}, err
		}
	} else {
		if w.Lat == nil || w.Lon == nil {
			return WeatherReport{}, errors.New("weather place is unknown and default coordinates are not configured")
		}
		lat, lon = *w.Lat, *w.Lon
	}
	var report WeatherReport
	var err error
	if w.Mode == "rest" {
		report, err = w.rest(ctx, lat, lon)
	} else {
		report, err = w.graphql(ctx, lat, lon)
	}
	if err != nil {
		return WeatherReport{}, err
	}
	report.Place = name
	return report, nil
}

func (w *WeatherAPI) get() *http.Client {
	if w.HTTP != nil {
		return w.HTTP
	}
	return newWeatherClient()
}

func (w *WeatherAPI) do(ctx context.Context, req *http.Request) ([]byte, error) {
	req = req.WithContext(ctx)
	req.Header.Set("X-Yandex-Weather-Key", w.Key)
	req.Header.Set("User-Agent", weatherUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := w.get().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, weatherMaxBody))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		// 403 — и исчерпанный лимит, и неверный тариф/ключ; вызывающий
		// в любом случае вернётся к Алисе.
		return nil, fmt.Errorf("Yandex Weather API returned HTTP %d", resp.StatusCode)
	}
	return body, nil
}

// geocode превращает название места в координаты через Nominatim.
// Ключ Яндекс Погоды сюда не отправляется: это сторонний сервис.
func (w *WeatherAPI) geocode(ctx context.Context, place string) (string, float64, float64, error) {
	u := w.GeocodeURL
	if u == "" {
		u = weatherGeocodeURL
	}
	q := url.Values{"q": {place}, "format": {"jsonv2"}, "limit": {"1"}, "accept-language": {"ru"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"?"+q.Encode(), nil)
	if err != nil {
		return "", 0, 0, err
	}
	req.Header.Set("User-Agent", weatherUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := w.get().Do(req)
	if err != nil {
		return "", 0, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, weatherMaxBody))
	if err != nil {
		return "", 0, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, 0, fmt.Errorf("Nominatim returned HTTP %d", resp.StatusCode)
	}
	var places []struct {
		Name        string `json:"name"`
		DisplayName string `json:"display_name"`
		Lat         string `json:"lat"`
		Lon         string `json:"lon"`
	}
	if json.Unmarshal(body, &places) != nil || len(places) == 0 {
		return "", 0, 0, errors.New("Nominatim did not find the place")
	}
	lat, errLat := strconv.ParseFloat(places[0].Lat, 64)
	lon, errLon := strconv.ParseFloat(places[0].Lon, 64)
	if errLat != nil || errLon != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return "", 0, 0, errors.New("Nominatim returned invalid coordinates")
	}
	name := strings.TrimSpace(places[0].Name)
	if name == "" {
		name, _, _ = strings.Cut(places[0].DisplayName, ",")
		name = strings.TrimSpace(name)
	}
	return name, lat, lon, nil
}

func (w *WeatherAPI) rest(ctx context.Context, lat, lon float64) (WeatherReport, error) {
	u := w.RestURL
	if u == "" {
		u = weatherRestURL
	}
	q := url.Values{"lat": {fmt.Sprintf("%f", lat)}, "lon": {fmt.Sprintf("%f", lon)}, "lang": {"ru_RU"}, "limit": {"2"}, "hours": {"false"}}
	req, err := http.NewRequest(http.MethodGet, u+"?"+q.Encode(), nil)
	if err != nil {
		return WeatherReport{}, err
	}
	body, err := w.do(ctx, req)
	if err != nil {
		return WeatherReport{}, err
	}
	var out struct {
		Fact struct {
			Temp       float64 `json:"temp"`
			FeelsLike  float64 `json:"feels_like"`
			Condition  string  `json:"condition"`
			WindSpeed  float64 `json:"wind_speed"`
			WindDir    string  `json:"wind_dir"`
			WindGust   float64 `json:"wind_gust"`
			PressureMM float64 `json:"pressure_mm"`
			Humidity   float64 `json:"humidity"`
		} `json:"fact"`
		Forecasts []struct {
			Sunset string `json:"sunset"`
			Parts  struct {
				Day struct {
					TempMin   *float64 `json:"temp_min"`
					TempMax   *float64 `json:"temp_max"`
					Condition string   `json:"condition"`
				} `json:"day"`
				DayShort struct {
					TempMin   *float64 `json:"temp_min"`
					Temp      *float64 `json:"temp"`
					Condition string   `json:"condition"`
				} `json:"day_short"`
			} `json:"parts"`
		} `json:"forecasts"`
	}
	if json.Unmarshal(body, &out) != nil {
		return WeatherReport{}, errors.New("invalid Yandex Weather REST response")
	}
	now := &WeatherNow{TemperatureC: ptr(out.Fact.Temp), Condition: restCondition(out.Fact.Condition)}
	if out.Fact.FeelsLike != out.Fact.Temp {
		now.FeelsLikeC = ptr(out.Fact.FeelsLike)
	}
	if out.Fact.PressureMM > 0 {
		now.PressureMM = ptr(out.Fact.PressureMM)
	}
	report := WeatherReport{Now: now}
	if out.Fact.WindSpeed > 0 || out.Fact.WindDir != "" {
		report.Wind = &WeatherWind{Direction: restWind(out.Fact.WindDir), SpeedMS: trimFloat(out.Fact.WindSpeed)}
		if out.Fact.WindGust > 0 {
			report.Wind.GustMS = ptr(out.Fact.WindGust)
		}
	}
	if out.Fact.Humidity > 0 {
		report.Humidity = &WeatherHumidity{NowPercent: ptr(out.Fact.Humidity)}
	}
	if len(out.Forecasts) > 0 {
		day := out.Forecasts[0]
		min, max := day.Parts.Day.TempMin, day.Parts.Day.TempMax
		condition := day.Parts.Day.Condition
		if min == nil {
			min = day.Parts.DayShort.TempMin
		}
		if max == nil {
			max = day.Parts.DayShort.Temp
		}
		if condition == "" {
			condition = day.Parts.DayShort.Condition
		}
		if min != nil && max != nil {
			report.Today = &WeatherToday{MinC: min, MaxC: max, Condition: restCondition(condition)}
		}
		if day.Sunset != "" {
			report.Sunset = day.Sunset
		}
	}
	return report, nil
}

func (w *WeatherAPI) graphql(ctx context.Context, lat, lon float64) (WeatherReport, error) {
	u := w.GraphQLURL
	if u == "" {
		u = weatherGraphQLURL
	}
	// Бесплатная роль GraphQL запрещает humidity, pressure, precType,
	// precStrength и cloudiness: при одном запрещённом поле весь ответ
	// приходит с data:null. Поэтому по умолчанию просим только разрешённые
	// поля, а полный набор доступен в режиме graphql-full.
	fields := "temperature feelsLike windSpeed windDirection"
	if w.Mode == "graphql-full" {
		fields = "temperature feelsLike humidity pressure precType precStrength cloudiness windSpeed windDirection"
	}
	query := fmt.Sprintf(`{ weatherByPoint(request: {lat: %f, lon: %f}) { now { %s } } }`, lat, lon, fields)
	payload, err := json.Marshal(map[string]string{"query": query})
	if err != nil {
		return WeatherReport{}, err
	}
	req, err := http.NewRequest(http.MethodPost, u, strings.NewReader(string(payload)))
	if err != nil {
		return WeatherReport{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	body, err := w.do(ctx, req)
	if err != nil {
		return WeatherReport{}, err
	}
	var out struct {
		Data struct {
			WeatherByPoint struct {
				Now struct {
					Temperature   float64  `json:"temperature"`
					FeelsLike     *float64 `json:"feelsLike"`
					Humidity      float64  `json:"humidity"`
					Pressure      float64  `json:"pressure"`
					PrecType      string   `json:"precType"`
					PrecStrength  string   `json:"precStrength"`
					Cloudiness    string   `json:"cloudiness"`
					WindSpeed     float64  `json:"windSpeed"`
					WindDirection string   `json:"windDirection"`
				} `json:"now"`
			} `json:"weatherByPoint"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &out) != nil {
		return WeatherReport{}, errors.New("invalid Yandex Weather GraphQL response")
	}
	if len(out.Errors) > 0 {
		return WeatherReport{}, fmt.Errorf("Yandex Weather GraphQL: %s", out.Errors[0].Message)
	}
	now := out.Data.WeatherByPoint.Now
	report := WeatherReport{Now: &WeatherNow{TemperatureC: ptr(now.Temperature), Condition: graphqlCondition(now.Cloudiness, now.PrecType, now.PrecStrength)}}
	if now.FeelsLike != nil && *now.FeelsLike != now.Temperature {
		report.Now.FeelsLikeC = now.FeelsLike
	}
	if now.Pressure > 0 {
		report.Now.PressureMM = ptr(now.Pressure)
	}
	if now.WindSpeed > 0 || now.WindDirection != "" {
		report.Wind = &WeatherWind{Direction: graphqlWind(now.WindDirection), SpeedMS: trimFloat(now.WindSpeed)}
	}
	if now.Humidity > 0 {
		report.Humidity = &WeatherHumidity{NowPercent: ptr(now.Humidity)}
	}
	if text := graphqlPrecip(now.PrecType, now.PrecStrength); text != "" {
		report.Precipitation = &WeatherPrecip{Type: text}
	}
	return report, nil
}

func trimFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

var restConditions = map[string]string{
	"clear": "ясно", "partly-cloudy": "малооблачно", "cloudy": "облачно с прояснениями", "overcast": "пасмурно",
	"light-rain": "небольшой дождь", "rain": "дождь", "heavy-rain": "сильный дождь", "showers": "ливень",
	"wet-snow": "дождь со снегом", "light-snow": "небольшой снег", "snow": "снег", "snow-showers": "снегопад", "hail": "град",
	"thunderstorm": "гроза", "thunderstorm-with-rain": "дождь с грозой", "thunderstorm-with-hail": "гроза с градом",
}

func restCondition(code string) string {
	if text, ok := restConditions[code]; ok {
		return text
	}
	return strings.TrimSpace(code)
}

var restWinds = map[string]string{"nw": "северо-западный", "n": "северный", "ne": "северо-восточный", "e": "восточный", "se": "юго-восточный", "s": "южный", "sw": "юго-западный", "w": "западный", "c": "штиль"}

func restWind(code string) string { return restWinds[code] }

var graphqlClouds = map[string]string{"CLEAR": "ясно", "PARTLY_CLOUDY": "малооблачно", "CLOUDY": "облачно", "OVERCAST": "пасмурно"}

func graphqlCloud(code string) string { return graphqlClouds[code] }

var graphqlPrecTypes = map[string]string{"RAIN": "дождь", "SNOW": "снег", "SLEET": "дождь со снегом", "HAIL": "град"}

func graphqlPrecip(kind, strength string) string {
	if strength == "" || strength == "ZERO" {
		return ""
	}
	text := graphqlPrecTypes[kind]
	if text == "" {
		return ""
	}
	switch strength {
	case "LIGHT":
		return "слабый " + text
	case "HEAVY", "VERY_HEAVY":
		return "сильный " + text
	}
	return text
}

func graphqlCondition(cloud, kind, strength string) string {
	if text := graphqlPrecip(kind, strength); text != "" {
		return text
	}
	return graphqlCloud(cloud)
}

var graphqlWinds = map[string]string{"NORTH": "северный", "NORTH_EAST": "северо-восточный", "EAST": "восточный", "SOUTH_EAST": "юго-восточный", "SOUTH": "южный", "SOUTH_WEST": "юго-западный", "WEST": "западный", "NORTH_WEST": "северо-западный", "CALM": "штиль"}

func graphqlWind(code string) string { return graphqlWinds[code] }
