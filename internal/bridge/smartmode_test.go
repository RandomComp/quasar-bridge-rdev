package bridge

import "testing"

func TestSmartModeCommand(t *testing.T) {
	on := []string{
		"включи умный режим",
		"Алиса, включи умный режим",
		"алиса, пожалуйста, включи умный режим",
		"переключись на нейросеть",
		"переключи меня на умный режим",
		"перейди на нейросеть",
		"включи режим нейросети",
		"включи мозги",
		"Алиса, включи мозги",
		"вруби мозг",
	}
	for _, text := range on {
		if got := SmartModeCommand(text); got != SmartModeOn {
			t.Errorf("SmartModeCommand(%q) = %q, want %q", text, got, SmartModeOn)
		}
	}
	off := []string{
		"вернись",
		"Алиса, вернись",
		"вернись к алисе",
		"обратно к алисе",
		"выключи умный режим",
		"отключи нейросеть",
		"выйди из умного режима",
		"вернись в обычный режим",
		"выключи мозги",
		"Алиса, выключи мозги",
		"отключи мозг",
	}
	for _, text := range off {
		if got := SmartModeCommand(text); got != SmartModeOff {
			t.Errorf("SmartModeCommand(%q) = %q, want %q", text, got, SmartModeOff)
		}
	}
	inert := []string{
		"",
		"расскажи про умный режим",
		"что такое нейросеть",
		"мне нравится умный режим",
		"включи музыку",
		"вернись ко мне во сне",
	}
	for _, text := range inert {
		if got := SmartModeCommand(text); got != "" {
			t.Errorf("SmartModeCommand(%q) = %q, want no command", text, got)
		}
	}
}

func TestSmartModeSticksUntilDisabled(t *testing.T) {
	e := &Engine{}
	if got := e.Decide(t.Context(), "Алиса, включи умный режим"); got.Route != "smart_mode" || got.Source != "smart_mode_on" {
		t.Fatalf("enable: got route=%q source=%q", got.Route, got.Source)
	}
	for _, text := range []string{"какая завтра погода", "включи музыку", "совершенно любой вопрос"} {
		if got := e.Decide(t.Context(), text); got.Route != "llm" || got.Source != "smart_mode" {
			t.Errorf("%q in smart mode: got route=%q source=%q, want llm/smart_mode", text, got.Route, got.Source)
		}
	}
	if got := e.Decide(t.Context(), "Алиса, вернись"); got.Route != "smart_mode" || got.Source != "smart_mode_off" {
		t.Fatalf("disable: got route=%q source=%q", got.Route, got.Source)
	}
	if got := e.Decide(t.Context(), "какая завтра погода"); got.Route != "yandex" {
		t.Errorf("after disable: got route=%q, want yandex", got.Route)
	}
}

func TestSmartModeEnableIsIdempotent(t *testing.T) {
	e := &Engine{}
	e.Decide(t.Context(), "включи умный режим")
	if got := e.Decide(t.Context(), "включи умный режим"); got.Source != "smart_mode_on" {
		t.Errorf("second enable: got source=%q", got.Source)
	}
	if !e.smartMode.Load() {
		t.Error("smart mode should stay on")
	}
}
