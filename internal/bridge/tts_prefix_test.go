package bridge

import "testing"

// llm_tts_prefix: the configured <speaker> tag is added to every synthesized
// answer, while an explicit tag written by the model keeps priority.
func TestTTSPrefixOnSynthesis(t *testing.T) {
	const prefix = `<speaker voice="zahar">`

	t.Run("added", func(t *testing.T) {
		n, up, _ := soundSession(t, nil)
		n.TTSPrefix = prefix
		p := &nativeRequest{ctx: t.Context(), ttsID: newID()}
		if err := n.synthesize(p, "Привет"); err != nil {
			t.Fatalf("synthesize: %v", err)
		}
		frame := nextSoundFrame(t, up)
		if got := frame.Client.GetEvent().GetTtsGenerate().GetText(); got != prefix+"Привет" {
			t.Fatalf("synthesized text = %q, want %q", got, prefix+"Привет")
		}
	})

	t.Run("model tag wins", func(t *testing.T) {
		n, up, _ := soundSession(t, nil)
		n.TTSPrefix = prefix
		const own = `<speaker is_whisper="true">Тихо`
		p := &nativeRequest{ctx: t.Context(), ttsID: newID()}
		if err := n.synthesize(p, own); err != nil {
			t.Fatalf("synthesize: %v", err)
		}
		frame := nextSoundFrame(t, up)
		if got := frame.Client.GetEvent().GetTtsGenerate().GetText(); got != own {
			t.Fatalf("synthesized text = %q, want %q", got, own)
		}
	})

	t.Run("empty prefix keeps voice", func(t *testing.T) {
		n, up, _ := soundSession(t, nil)
		p := &nativeRequest{ctx: t.Context(), ttsID: newID()}
		if err := n.synthesize(p, "Привет"); err != nil {
			t.Fatalf("synthesize: %v", err)
		}
		frame := nextSoundFrame(t, up)
		if got := frame.Client.GetEvent().GetTtsGenerate().GetText(); got != "Привет" {
			t.Fatalf("synthesized text = %q, want %q", got, "Привет")
		}
	})
}
