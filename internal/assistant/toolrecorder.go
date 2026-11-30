package assistant

import (
	"context"
	"slices"
	"sync"

	"quasarbridge/internal/llm"
)

// ToolRecorder запоминает инструменты, которые модель вызвала для ответа.
// По «повтори» мост исполняет их заново: экран, настроение и прочие действия
// возвращаются, хотя голос берётся из памяти и модель не спрашивается.
type ToolRecorder struct {
	mu     sync.Mutex
	calls  []llm.FunctionCall
	replay func(context.Context, []llm.FunctionCall)
}

type toolRecorderKey struct{}

// WithToolRecorder кладёт приёмник вызовов в контекст запроса.
func WithToolRecorder(ctx context.Context, r *ToolRecorder) context.Context {
	return context.WithValue(ctx, toolRecorderKey{}, r)
}

// ToolRecorderFrom достаёт приёмник из контекста; nil, если его нет.
func ToolRecorderFrom(ctx context.Context) *ToolRecorder {
	r, _ := ctx.Value(toolRecorderKey{}).(*ToolRecorder)
	return r
}

// Record добавляет успешный вызов модели и запоминает, как исполнять пачку.
func (r *ToolRecorder) Record(call llm.FunctionCall, replay func(context.Context, []llm.FunctionCall)) {
	if r == nil || call.Name == "" || !replayable(call.Name) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
	r.replay = replay
}

// Replay повторяет записанные вызовы в новом запросе. Если вызовов не было,
// ничего не делает.
func (r *ToolRecorder) Replay(ctx context.Context) {
	if r == nil {
		return
	}
	r.mu.Lock()
	replay, calls := r.replay, slices.Clone(r.calls)
	r.mu.Unlock()
	if replay == nil || len(calls) == 0 {
		return
	}
	replay(ctx, calls)
}

// replayBlocked — действия, которые нельзя исполнять второй раз по «повтори»:
// установка обновления, изменение настроек и повторная постановка таймера.
var replayBlocked = map[string]bool{
	"install_quasar_bridge_update":       true,
	"set_quasar_bridge_config":           true,
	"apply_quasar_bridge_config":         true,
	"set_quasar_bridge_routing_rule":     true,
	"control_quasar_bridge_routing_rule": true,
	"configure_quasar_bridge_routing":    true,
	"set_timer":                          true,
}

func replayable(name string) bool {
	return !replayBlocked[name]
}
