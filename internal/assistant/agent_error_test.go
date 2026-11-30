package assistant

import (
	"context"
	"errors"
	"strings"
	"testing"

	"quasarbridge/internal/llm"
)

type failingTools struct{}

func (failingTools) Definitions() []llm.Tool {
	return []llm.Tool{{Type: "function", Function: llm.Function{Name: "set_bluetooth"}}}
}

func (failingTools) Call(context.Context, string, string) (any, error) {
	return nil, errors.New("bluetoothctl power off failed: no adapter")
}

// Модель должна получить текст ошибки инструмента, а не только факт сбоя.
func TestAgentShowsToolErrorToModel(t *testing.T) {
	round := 0
	toolContent := ""
	chat := chatFunc(func(_ context.Context, messages []llm.Message, _ []llm.Tool) (llm.Message, error) {
		round++
		if round == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "bt", Type: "function", Function: llm.FunctionCall{Name: "set_bluetooth", Arguments: `{"action":"off"}`}}}}, nil
		}
		for _, message := range messages {
			if message.Role == "tool" {
				toolContent = message.Content
			}
		}
		return llm.Message{Role: "assistant", Content: "Не удалось выключить Bluetooth."}, nil
	})
	agent := &Agent{Client: chat, Tools: failingTools{}, MaxRounds: 2, MaxCalls: 2}
	if _, err := agent.Complete(t.Context(), []llm.Message{{Role: "user", Content: "выключи блютуз"}}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(toolContent, "no adapter") {
		t.Fatalf("модель не увидела текст ошибки: %q", toolContent)
	}
}
