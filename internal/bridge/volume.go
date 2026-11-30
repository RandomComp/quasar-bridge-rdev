package bridge

import (
	directives "github.com/skrashevich/quasar-go-genproto/proto/alice/protos/api/alicekit/directives"
	endpoint "github.com/skrashevich/quasar-go-genproto/proto/alice/protos/endpoint"
	volume "github.com/skrashevich/quasar-go-genproto/proto/alice/protos/endpoint/capabilities/volume"
	"google.golang.org/protobuf/proto"
)

// volumeDirective собирает родную директиву громкости из значения, которое
// запросил инструмент set_volume. Директиву применяет штатная служба колонки,
// поэтому усилитель, сохранённый уровень и кнопки остаются согласованными —
// в отличие от прямой установки микшера.
func volumeDirective(result Resolution) *directives.TDirective {
	if result.VolumePercent == nil {
		return nil
	}
	level := *result.VolumePercent
	if level < 0 {
		level = 0
	}
	if level > 100 {
		level = 100
	}
	payload, err := proto.Marshal(&volume.TVolumeCapability_TVolumeSetDirective{
		PercentLevel: float32(level),
		Source:       volume.TVolumeCapability_ESourceVoice,
		Stream:       volume.TVolumeCapability_MEDIA,
	})
	if err != nil {
		return nil
	}
	return &directives.TDirective{
		Type:          "client_action",
		Name:          "volume_set",
		AnalyticsType: "volume_set",
		DirectiveType: endpoint.TCapability_VolumeSetDirectiveType,
		IsLedSilent:   true,
		// Параллельно: иначе колонка меняет громкость после того, как
		// договорит ответ, и это слышно как «сделала тише в конце».
		IsParallel:  true,
		PayloadType: &directives.TDirective_PayloadRaw{PayloadRaw: payload},
	}
}

// takeVolume отдаёт директиву громкости ровно один раз: ответ бывает
// потоковым, и повторная выдача сдвинула бы громкость ещё раз.
func (n *Native) takeVolume(p *nativeRequest) []*directives.TDirective {
	n.mu.Lock()
	defer n.mu.Unlock()
	p.volumeSealed = true
	if p.canceled || p.ctx.Err() != nil || p.volumeDirective == nil {
		return nil
	}
	directive := p.volumeDirective
	p.volumeDirective = nil
	return []*directives.TDirective{directive}
}
