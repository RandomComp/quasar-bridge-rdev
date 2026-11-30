package bridge

import (
	"context"
	"testing"

	endpoint "github.com/skrashevich/quasar-go-genproto/proto/alice/protos/endpoint"
	volume "github.com/skrashevich/quasar-go-genproto/proto/alice/protos/endpoint/capabilities/volume"
	"google.golang.org/protobuf/proto"

	"quasarbridge/internal/assistant"
	"quasarbridge/internal/llm"
)

// Директива громкости должна нести процент в поле PercentLevel и опознаваться
// колонкой как родная volume_set.
func TestVolumeDirectiveEncodesPercent(t *testing.T) {
	if got := volumeDirective(Resolution{}); got != nil {
		t.Fatalf("без громкости директивы нет, получено %v", got)
	}
	level := 35
	d := volumeDirective(Resolution{VolumePercent: &level})
	if d == nil {
		t.Fatal("директива не собрана")
	}
	if d.GetType() != "client_action" || d.GetName() != "volume_set" {
		t.Fatalf("тип/имя = %s/%s", d.GetType(), d.GetName())
	}
	if d.GetDirectiveType() != endpoint.TCapability_VolumeSetDirectiveType {
		t.Fatalf("directive_type = %v", d.GetDirectiveType())
	}
	var msg volume.TVolumeCapability_TVolumeSetDirective
	if err := proto.Unmarshal(d.GetPayloadRaw(), &msg); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if msg.GetPercentLevel() != 35 {
		t.Fatalf("percent_level = %v", msg.GetPercentLevel())
	}
	if msg.GetSource() != volume.TVolumeCapability_ESourceVoice {
		t.Fatalf("source = %v", msg.GetSource())
	}
}

// Значения вне 0..100 в директиву не попадают.
func TestVolumeDirectiveClamps(t *testing.T) {
	high := 150
	d := volumeDirective(Resolution{VolumePercent: &high})
	var msg volume.TVolumeCapability_TVolumeSetDirective
	if err := proto.Unmarshal(d.GetPayloadRaw(), &msg); err != nil {
		t.Fatal(err)
	}
	if msg.GetPercentLevel() != 100 {
		t.Fatalf("percent_level = %v", msg.GetPercentLevel())
	}
}

// Директива выдаётся ровно один раз: ответ может быть потоковым.
func TestTakeVolumeOnce(t *testing.T) {
	level := 40
	n := &Native{}
	p := &nativeRequest{ctx: context.Background(), volumeDirective: volumeDirective(Resolution{VolumePercent: &level})}
	if got := n.takeVolume(p); len(got) != 1 {
		t.Fatalf("первая выдача = %d директив", len(got))
	}
	if got := n.takeVolume(p); len(got) != 0 {
		t.Fatalf("повторная выдача = %d директив", len(got))
	}
}

type volumeCompleter struct{}

func (volumeCompleter) Complete(ctx context.Context, _ []llm.Message, _ bool) (string, error) {
	if target := assistant.VolumeTargetFrom(ctx); target != nil {
		target.SetVolumePercent(20)
	}
	return "Стало тише.", nil
}

// Движок обязан передать приёмник громкости в контекст ответа модели,
// иначе инструмент не сможет попросить устройство сменить громкость.
func TestFallbackCarriesRequestedVolume(t *testing.T) {
	e := &Engine{Assistant: volumeCompleter{}}
	res, err := e.Fallback(context.Background(), "сделай потише")
	if err != nil {
		t.Fatalf("Fallback: %v", err)
	}
	if res.Answer != "Стало тише." {
		t.Fatalf("ответ = %q", res.Answer)
	}
	if res.VolumePercent == nil || *res.VolumePercent != 20 {
		t.Fatalf("громкость в ответе = %v", res.VolumePercent)
	}
	if d := volumeDirective(res); d == nil {
		t.Fatal("из ответа не собралась директива")
	}
}

// Без обращения к инструменту громкость не меняется.
func TestFallbackWithoutVolumeKeepsNil(t *testing.T) {
	e := &Engine{Assistant: plainCompleter{}}
	res, err := e.Fallback(context.Background(), "привет")
	if err != nil {
		t.Fatalf("Fallback: %v", err)
	}
	if res.VolumePercent != nil {
		t.Fatalf("громкость = %v, ожидалось nil", res.VolumePercent)
	}
}

type plainCompleter struct{}

func (plainCompleter) Complete(context.Context, []llm.Message, bool) (string, error) {
	return "Привет.", nil
}
