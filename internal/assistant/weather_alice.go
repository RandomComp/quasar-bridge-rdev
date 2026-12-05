package assistant

import (
	"regexp"
	"strconv"
	"strings"
)

// Алиса отвечает о погоде шаблонными фразами. Разбираем их в поля, чтобы
// модель брала только нужное; исходный текст сохраняем в raw.
var (
	aliceNowTemp     = regexp.MustCompile(`Сейчас\s+(-?\d+(?:[.,]\d+)?)`)
	aliceToday       = regexp.MustCompile(`Сегодня\s+от\s+(-?\d+(?:[.,]\d+)?)\s+до\s+(-?\d+(?:[.,]\d+)?)`)
	alicePrecipWin   = regexp.MustCompile(`([А-Яа-яЁё][^.]+?)\s+с\s+(\d{1,2}:\d{2})\s+до\s+(\d{1,2}:\d{2})`)
	aliceNoPrecip    = regexp.MustCompile(`(?i)осадков\s+не\s+ожидается`)
	aliceWind        = regexp.MustCompile(`ветер\s+([^.]*)`)
	aliceWindSpeed   = regexp.MustCompile(`(\d+(?:[.,]\d+)?(?:\s*-\s*\d+(?:[.,]\d+)?)?)\s*(?:метр[а-яё]*|м/с)`)
	aliceGusts       = regexp.MustCompile(`порывы\s+до\s+(\d+(?:[.,]\d+)?)`)
	aliceHumidity    = regexp.MustCompile(`Влажность\s+сейчас\s+(\d+)\s*%?[^.]*?днём\s+(\d+)\s*%?`)
	aliceHumidityNow = regexp.MustCompile(`Влажность\s+сейчас\s+(\d+)\s*%?`)
	aliceHumidityDay = regexp.MustCompile(`днём\s+(\d+)\s*%`)
	aliceSunset      = regexp.MustCompile(`Закат\s+в\s+(\d{1,2}:\d{2})`)
)

func parseAliceWeather(text string) WeatherReport {
	report := WeatherReport{Raw: strings.TrimSpace(text)}
	text = strings.NewReplacer("−", "-", "–", "-", "—", "-").Replace(text)

	if m := aliceNowTemp.FindStringSubmatch(text); len(m) == 2 {
		if v, ok := parseWeatherNumber(m[1]); ok {
			report.Now = &WeatherNow{TemperatureC: ptr(v)}
		}
	}
	if m := aliceToday.FindStringSubmatch(text); len(m) == 3 {
		min, okMin := parseWeatherNumber(m[1])
		max, okMax := parseWeatherNumber(m[2])
		if okMin && okMax {
			report.Today = &WeatherToday{MinC: ptr(min), MaxC: ptr(max)}
		}
	}
	if m := alicePrecipWin.FindStringSubmatch(text); len(m) == 4 {
		summary := strings.TrimSpace(m[1])
		for _, prefix := range []string{"Будет ", "Ожидается ", "Возможен "} {
			summary = strings.TrimPrefix(summary, prefix)
		}
		report.Precipitation = &WeatherPrecip{Summary: summary, Type: precipType(summary), From: m[2], To: m[3]}
	} else if aliceNoPrecip.MatchString(text) {
		report.Precipitation = &WeatherPrecip{Summary: "осадков не ожидается"}
	} else if t := precipType(text); t != "" {
		report.Precipitation = &WeatherPrecip{Type: t}
	}
	if m := aliceWind.FindStringSubmatch(text); len(m) == 2 {
		summary := strings.TrimSpace(strings.Trim(m[1], " ,"))
		wind := &WeatherWind{Summary: summary}
		if s := aliceWindSpeed.FindStringSubmatch(summary); len(s) == 2 {
			wind.SpeedMS = strings.ReplaceAll(s[1], " ", "")
			if idx := strings.Index(summary, s[0]); idx > 0 {
				wind.Direction = directionWords(summary[:idx])
			}
		}
		if g := aliceGusts.FindStringSubmatch(summary); len(g) == 2 {
			if v, ok := parseWeatherNumber(g[1]); ok {
				wind.GustMS = ptr(v)
			}
		}
		report.Wind = wind
	}
	if m := aliceHumidity.FindStringSubmatch(text); len(m) == 3 {
		humidity := &WeatherHumidity{}
		if v, ok := parseWeatherNumber(m[1]); ok {
			humidity.NowPercent = ptr(v)
		}
		if v, ok := parseWeatherNumber(m[2]); ok {
			humidity.DayPercent = ptr(v)
		}
		report.Humidity = humidity
	} else {
		humidity := &WeatherHumidity{}
		if m := aliceHumidityNow.FindStringSubmatch(text); len(m) == 2 {
			if v, ok := parseWeatherNumber(m[1]); ok {
				humidity.NowPercent = ptr(v)
			}
		}
		if m := aliceHumidityDay.FindStringSubmatch(text); len(m) == 2 {
			if v, ok := parseWeatherNumber(m[1]); ok {
				humidity.DayPercent = ptr(v)
			}
		}
		if humidity.NowPercent != nil || humidity.DayPercent != nil {
			report.Humidity = humidity
		}
	}
	if m := aliceSunset.FindStringSubmatch(text); len(m) == 2 {
		report.Sunset = m[1]
	}
	return report
}

func parseWeatherNumber(raw string) (float64, bool) {
	raw = strings.ReplaceAll(strings.TrimSpace(raw), ",", ".")
	v, err := strconv.ParseFloat(raw, 64)
	return v, err == nil
}

func precipType(text string) string {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "дождь со снегом"), strings.Contains(lower, "мокрый снег"):
		return "дождь со снегом"
	case strings.Contains(lower, "снег"):
		return "снег"
	case strings.Contains(lower, "лив"):
		return "ливень"
	case strings.Contains(lower, "гроз"):
		return "гроза"
	case strings.Contains(lower, "град"):
		return "град"
	case strings.Contains(lower, "дожд"):
		return "дождь"
	default:
		return ""
	}
}

var windIntensity = map[string]bool{"слабый": true, "слабая": true, "умеренный": true, "сильный": true, "очень": true}

func directionWords(prefix string) string {
	words := strings.Fields(strings.TrimSpace(strings.Trim(prefix, " ,")))
	for len(words) > 0 && windIntensity[words[0]] {
		words = words[1:]
	}
	return strings.Join(words, " ")
}
