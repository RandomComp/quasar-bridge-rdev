package assistant

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetMoodWritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mood")
	tools := &Tools{Config: Config{Mood: true, MoodFile: path}}

	if _, err := tools.Call(t.Context(), "set_mood", `{"mood":"happy"}`); err != nil {
		t.Fatalf("set_mood: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read mood file: %v", err)
	}
	if !strings.HasPrefix(string(raw), "happy ") {
		t.Fatalf("mood file = %q, want the mood and its timestamp", raw)
	}
	if _, err := os.Stat(path); err != nil || !strings.HasSuffix(strings.TrimSpace(string(raw)), "Z") {
		t.Fatalf("mood file = %q, want an RFC3339 timestamp", raw)
	}

	if _, err := tools.Call(t.Context(), "set_mood", `{"mood":"meh"}`); err == nil {
		t.Fatal("an unknown mood was accepted")
	}
	if _, err := tools.Call(t.Context(), "set_mood", `{}`); err == nil {
		t.Fatal("a missing mood was accepted")
	}
	if _, err := tools.Call(t.Context(), "set_mood", `{"mood":"sad","extra":1}`); err == nil {
		t.Fatal("unknown members were accepted")
	}

	disabled := &Tools{Config: Config{Mood: false, MoodFile: path}}
	if _, err := disabled.Call(t.Context(), "set_mood", `{"mood":"sad"}`); err == nil {
		t.Fatal("a disabled tool accepted a call")
	}
	if len(disabled.Definitions()) != 0 {
		t.Fatal("a disabled tool was advertised to the model")
	}
}
