package bridge

import (
	"context"
	"testing"
)

// «Повтори» произносит прошлый ответ без обращения к модели.
func TestRepeatCommandRepeatsLastAnswer(t *testing.T) {
	n := &Native{}
	n.storeAnswer("Привет, это прошлый ответ.", "Привет, это прошлый ответ.", nil)

	// Обычные фразы не считаем просьбой повторить.
	for _, phrase := range []string{"включи музыку", "включи ещё раз ту песню", "повтори за мной стихотворение"} {
		if _, ok := n.repeatCommand(phrase); ok {
			t.Fatalf("фраза %q принята за просьбу повторить", phrase)
		}
	}
	// А эти — считаем, и ответ берём из памяти.
	for _, phrase := range []string{"Повтори", "повтори, пожалуйста", "Алиса, повтори ещё раз", "скажи ещё раз", "ещё раз", "что ты сказала"} {
		result, ok := n.repeatCommand(phrase)
		if !ok {
			t.Fatalf("фраза %q не распознана как просьба повторить", phrase)
		}
		if result.Answer != "Привет, это прошлый ответ." {
			t.Fatalf("фраза %q: ответ %q", phrase, result.Answer)
		}
	}

	// Пустой ответ повторять нечем.
	empty := &Native{}
	if _, ok := empty.repeatCommand("повтори"); ok {
		t.Fatal("повторил пустой ответ")
	}
	// Пустую строку не запоминаем.
	n.storeAnswer("   ", "   ", nil)
	if _, ok := empty.repeatCommand("повтори"); ok {
		t.Fatal("запомнил пустой ответ")
	}
}

// «Повтори» возвращает вызовы инструментов прошлого ответа и проигрывает их.
func TestRepeatCommandReplaysTools(t *testing.T) {
	n := &Native{}
	ran := 0
	n.storeAnswer("Готово.", "", func(context.Context) { ran++ })
	result, ok := n.repeatCommand("повтори")
	if !ok || result.Replay == nil {
		t.Fatal("повтор не сохранил вызовы инструментов")
	}
	result.Replay(context.Background())
	if ran != 1 {
		t.Fatalf("вызовы инструментов проиграны %d раз", ran)
	}
	// У облачного ответа инструментов нет — повторять нечего.
	n.storeAnswerLocked("Облако", "", true, func(context.Context) { ran++ })
	if result, ok := n.repeatCommand("повтори"); !ok || result.Replay != nil {
		t.Fatal("облачный повтор не должен исполнять инструменты")
	}
}
