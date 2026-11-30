package assistant

import (
	"context"
	"testing"

	"quasarbridge/internal/llm"
)

type replayTools struct{ calls []string }

func (r *replayTools) Definitions() []llm.Tool {
	return []llm.Tool{{Type: "function", Function: llm.Function{Name: "show_display"}}}
}

func (r *replayTools) Call(_ context.Context, name, args string) (any, error) {
	r.calls = append(r.calls, name+" "+args)
	return map[string]string{"status": "ok"}, nil
}

func TestToolRecorderReplaysModelCalls(t *testing.T) {
	tools := new(replayTools)
	round := 0
	chat := chatFunc(func(context.Context, []llm.Message, []llm.Tool) (llm.Message, error) {
		round++
		if round == 1 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "display", Type: "function", Function: llm.FunctionCall{Name: "show_display", Arguments: `{"text":"42"}`}}}}, nil
		}
		return llm.Message{Role: "assistant", Content: "Готово."}, nil
	})
	recorder := new(ToolRecorder)
	ctx := WithToolRecorder(t.Context(), recorder)
	agent := &Agent{Client: chat, Tools: tools, MaxRounds: 2, MaxCalls: 2}
	answer, err := agent.Complete(ctx, []llm.Message{{Role: "user", Content: "покажи 42"}}, false)
	if err != nil || answer != "Готово." || len(tools.calls) != 1 {
		t.Fatalf("answer %q calls %v error %v", answer, tools.calls, err)
	}
	recorder.Replay(ctx)
	if len(tools.calls) != 2 || tools.calls[1] != tools.calls[0] {
		t.Fatalf("replay did not repeat the display call: %v", tools.calls)
	}
}

func TestToolRecorderSkipsDestructiveCalls(t *testing.T) {
	recorder := new(ToolRecorder)
	ran := 0
	replay := func(context.Context, []llm.FunctionCall) { ran++ }
	recorder.Record(llm.FunctionCall{Name: "install_quasar_bridge_update"}, replay)
	recorder.Record(llm.FunctionCall{Name: "show_display", Arguments: "{}"}, replay)
	recorder.Replay(context.Background())
	if ran != 1 {
		t.Fatalf("replay ran %d times", ran)
	}
}
