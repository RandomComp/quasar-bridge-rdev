package assistant

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"quasarbridge/internal/llm"
)

// Если модель не вызвала set_mood, экран всё равно должен отреагировать:
// мост ставит нейтральное настроение сам.
func TestAgentDefaultsMoodToNeutral(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mood")
	tools := &Tools{Config: Config{Mood: true, MoodFile: path, Time: true}}
	agent := Agent{Tools: tools, MaxRounds: 2, MaxCalls: 2, Client: chatFunc(func(context.Context, []llm.Message, []llm.Tool) (llm.Message, error) {
		return llm.Message{Role: "assistant", Content: "обычный ответ"}, nil
	})}

	answer, err := agent.Complete(context.Background(), []llm.Message{{Role: "user", Content: "привет"}}, false)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if answer != "обычный ответ" {
		t.Fatalf("ответ = %q", answer)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("настроение не записано: %v", err)
	}
	if !strings.HasPrefix(string(raw), "neutral ") {
		t.Fatalf("настроение = %q, ожидалось neutral", raw)
	}
}

// Если модель сама поставила настроение, нейтральное его не перетирает.
func TestAgentKeepsModelMood(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mood")
	tools := &Tools{Config: Config{Mood: true, MoodFile: path, Time: true}}
	calls := 0
	agent := Agent{Tools: tools, MaxRounds: 3, MaxCalls: 3, Client: chatFunc(func(context.Context, []llm.Message, []llm.Tool) (llm.Message, error) {
		calls++
		if calls == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "mood", Type: "function", Function: llm.FunctionCall{Name: "set_mood", Arguments: `{"mood":"happy"}`}}}}, nil
		}
		return llm.Message{Role: "assistant", Content: "радостный ответ"}, nil
	})}

	if _, err := agent.Complete(context.Background(), []llm.Message{{Role: "user", Content: "привет"}}, false); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("настроение не записано: %v", err)
	}
	if !strings.HasPrefix(string(raw), "happy ") {
		t.Fatalf("настроение = %q, ожидалось happy", raw)
	}
}

// Без включённого настроения файл не создаётся вовсе.
func TestAgentSkipsMoodWhenDisabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mood")
	tools := &Tools{Config: Config{Mood: false, MoodFile: path, Time: true}}
	agent := Agent{Tools: tools, MaxRounds: 2, MaxCalls: 2, Client: chatFunc(func(context.Context, []llm.Message, []llm.Tool) (llm.Message, error) {
		return llm.Message{Role: "assistant", Content: "ответ"}, nil
	})}

	if _, err := agent.Complete(context.Background(), []llm.Message{{Role: "user", Content: "привет"}}, false); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("файл настроения создан при выключенной настройке")
	}
}
