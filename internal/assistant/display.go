package assistant

import (
	"encoding/json/v2"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

// Пределы показа текста на семисегментном экране колонки.
const (
	displayMaxChars        = 64
	displayDefaultSeconds  = 8
	displayMinSeconds      = 2
	displayMaxSeconds      = 60
	displayDefaultFile     = "display"
	displayDefaultDrawFile = "draw"
	displayScrollAbove     = 4 // в экран влезает четыре разряда, дальше прокрутка
	displayDigits          = 4
	displaySegments        = 8
)

// drawDisplay рисует на экране колонки произвольную фигуру из сегментов:
// четыре разряда, в каждом буквы A..H. Демон читает файл и держит кадр
// указанное время, затем возвращается к часам.
func (t *Tools) drawDisplay(args string) (any, error) {
	var p struct {
		Digits  []string `json:"digits"`
		Dots    *bool    `json:"dots"`
		Seconds int      `json:"seconds"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("draw_display requires digits")
	}
	if len(p.Digits) != displayDigits {
		return nil, errors.New("draw_display requires exactly four digits")
	}
	digits := make([]string, displayDigits)
	for i, value := range p.Digits {
		segments, err := cleanSegments(value)
		if err != nil {
			return nil, err
		}
		digits[i] = segments
	}
	seconds := clampDisplaySeconds(p.Seconds)
	nose := "1"
	if p.Dots != nil && !*p.Dots {
		nose = "0"
	}
	path := t.Config.DrawFile
	if path == "" {
		path = displayDefaultDrawFile
	}
	line := time.Now().UTC().Format(time.RFC3339) + " " + strconv.Itoa(seconds) + " " + nose + " " + strings.Join(digits, "|") + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		return nil, errors.New("cannot write the draw file")
	}
	return map[string]any{"status": "ok", "seconds": seconds, "digits": digits}, nil
}

// cleanSegments приводит набор сегментов к каноническому виду: только буквы
// A..H, без повторов, в верхнем регистре.
func cleanSegments(value string) (string, error) {
	seen := make(map[rune]bool, displaySegments)
	out := make([]rune, 0, displaySegments)
	for _, r := range strings.ToUpper(strings.TrimSpace(value)) {
		if r == ' ' || r == ',' {
			continue
		}
		if !strings.ContainsRune("ABCDEFGH", r) {
			return "", errors.New("segments must be letters A..H")
		}
		if seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	return string(out), nil
}

func clampDisplaySeconds(value int) int {
	if value == 0 {
		return displayDefaultSeconds
	}
	if value < displayMinSeconds {
		return displayMinSeconds
	}
	if value > displayMaxSeconds {
		return displayMaxSeconds
	}
	return value
}
func (t *Tools) showDisplay(args string) (any, error) {
	var p struct {
		Text    string `json:"text"`
		Scroll  bool   `json:"scroll"`
		Seconds int    `json:"seconds"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("show_display requires text")
	}
	text := strings.TrimSpace(p.Text)
	if text == "" {
		return nil, errors.New("show_display requires text")
	}
	if runes := []rune(text); len(runes) > displayMaxChars {
		text = string(runes[:displayMaxChars])
	}
	seconds := p.Seconds
	if seconds == 0 {
		seconds = displayDefaultSeconds
	}
	if seconds < displayMinSeconds {
		seconds = displayMinSeconds
	}
	if seconds > displayMaxSeconds {
		seconds = displayMaxSeconds
	}
	scroll := p.Scroll || len([]rune(text)) > displayScrollAbove

	path := t.Config.DisplayFile
	if path == "" {
		path = displayDefaultFile
	}
	scrollFlag := "0"
	if scroll {
		scrollFlag = "1"
	}
	line := time.Now().UTC().Format(time.RFC3339) + " " + strconv.Itoa(seconds) + " " + scrollFlag + " " + text + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		return nil, errors.New("cannot write the display file")
	}
	return map[string]any{"status": "ok", "seconds": seconds, "scroll": scroll}, nil
}
