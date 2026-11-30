package bridge

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
)

// repeatPattern — просьба повторить прошлый ответ. Проверяется по всей фразе,
// чтобы «включи ещё раз ту песню» не превратилось в повторение.
var repeatPattern = regexp.MustCompile(`^(?:алиса[,\s]+)?(?:пожалуйста[,\s]+)?(?:` +
	`повтори(?:те)?(?:\s+ещё\s+раз)?` +
	`|скажи(?:те)?\s+ещё\s+раз` +
	`|ещё\s+раз` +
	`|что\s+ты\s+сказал(?:а)?` +
	`|повтори\s+ответ` +
	`)(?:[,\s]+пожалуйста)?[.!?]*$`)

// storeAnswer запоминает отданный ответ: и наш, и облачный. По «повтори» мост
// произносит его заново, не спрашивая модель, и повторяет вызовы инструментов.
func (n *Native) storeAnswer(answer, speech string, replay func(context.Context)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.storeAnswerLocked(answer, speech, false, replay)
}

// storeAnswerLocked — то же, но для мест, где мьютекс уже удерживается.
// cloud отмечает ответы Яндекса: их голос подставлять не надо, а повторять
// инструменты нечего.
func (n *Native) storeAnswerLocked(answer, speech string, cloud bool, replay func(context.Context)) {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return
	}
	n.lastAnswer = answer
	n.lastSpeech = strings.TrimSpace(speech)
	n.lastCloud = cloud
	if cloud {
		replay = nil
	}
	n.lastReplay = replay
}

// repeatCommand собирает ответ из памяти, если фраза — просьба повторить.
func (n *Native) repeatCommand(text string) (Resolution, bool) {
	matched := repeatPattern.MatchString(strings.ToLower(strings.TrimSpace(text)))
	n.mu.Lock()
	defer n.mu.Unlock()
	// Пишем в лог: иначе не отличить «не распознали просьбу» от «нечего повторять».
	slog.Info("native_repeat_check", "matched", matched, "stored_bytes", len(n.lastAnswer), "text_bytes", len(text))
	if !matched || n.lastAnswer == "" {
		return Resolution{}, false
	}
	return Resolution{Route: "llm", Answer: n.lastAnswer, speech: n.lastSpeech, keepDefaultVoice: n.lastCloud, Replay: n.lastReplay}, true
}
