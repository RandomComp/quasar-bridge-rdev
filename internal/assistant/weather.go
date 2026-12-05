package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strings"
	"unicode/utf8"

	"quasarbridge/internal/llm"
)

// weatherMaxPlaceChars ограничивает место, которое уходит в запрос к Алисе.
const weatherMaxPlaceChars = 80

var errWeatherUnavailable = errors.New("weather is unavailable")

func weatherDefinition() llm.Tool {
	return definition("weather",
		"Узнать погоду. Возвращает структуру: now (температура, ощущается, состояние, давление), today (минимум и максимум), precipitation (что и когда), wind, humidity, sunset. Бери только те поля, которые нужны для ответа. place — город или страна словами, например «Москва»; оставь пустым для погоды по текущему местоположению колонки. Источник: official API Яндекс Погоды, при недоступности — Алиса. Вызывай, когда спрашивают о погоде.",
		map[string]any{"place": map[string]string{"type": "string"}}, nil)
}

func (t *Tools) weather(ctx context.Context, args string) (any, error) {
	if t.Weather == nil {
		return nil, errWeatherUnavailable
	}
	var p struct {
		Place string `json:"place"`
	}
	if trimmed := strings.TrimSpace(args); trimmed != "" && trimmed != "{}" {
		if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
			return nil, errors.New("invalid weather arguments")
		}
	}
	place := strings.Join(strings.Fields(p.Place), " ")
	if utf8.RuneCountInString(place) > weatherMaxPlaceChars {
		return nil, errors.New("weather place is too long")
	}
	report, err := t.Weather.Lookup(ctx, place)
	if err != nil {
		return nil, err
	}
	return report, nil
}
