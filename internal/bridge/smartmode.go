package bridge

import (
	"regexp"
	"strings"
)

// Smart mode is a sticky routing preference. While it is on, every request
// except the mode's own control phrases goes to the LLM instead of Yandex.
const (
	SmartModeOn  = "on"
	SmartModeOff = "off"
)

// The same polite prefix Yandex ASR may keep in the transcript.
const smartModePrefix = `(?i)^\s*(?:алиса[,\s]+)?(?:пожалуйста[,\s]+)?`

var smartModeOffPattern = regexp.MustCompile(smartModePrefix + `(?:` +
	`вернись(?:\s+(?:к\s+алисе|обратно|в\s+обычный\s+режим))?` +
	`|обратно\s+к\s+алисе` +
	`|(?:выключи|отключи|деактивируй)\s+(?:умный\s+режим|режим\s+(?:умной\s+)?нейросети|(?:умную\s+)?нейросеть|мозг(?:и)?)` +
	`|выйди\s+из\s+умного\s+режима` +
	`)(?:[,\s]+пожалуйста)?[.!?]*\s*$`)

var smartModeOnPattern = regexp.MustCompile(smartModePrefix + `(?:` +
	`(?:включи|вруби|активируй|запусти)\s+(?:умный\s+режим|режим\s+(?:умной\s+)?нейросети|умную\s+алису|мозг(?:и)?)` +
	`|(?:переключи(?:сь)?|перейди)(?:\s+меня)?(?:\s+на)?\s+(?:умный\s+режим|режим\s+(?:умной\s+)?нейросети|нейросеть|умную\s+алису)` +
	`)(?:[,\s]+пожалуйста)?[.!?]*\s*$`)

// SmartModeCommand reports a whole, explicit mode command in text. Chatter
// about the mode ("расскажи про умный режим") stays inert.
func SmartModeCommand(text string) string {
	text = strings.TrimSpace(text)
	if smartModeOffPattern.MatchString(text) {
		return SmartModeOff
	}
	if smartModeOnPattern.MatchString(text) {
		return SmartModeOn
	}
	return ""
}
