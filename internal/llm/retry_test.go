package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const chatOK = `{"choices":[{"index":0,"message":{"role":"assistant","content":"готово"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`

type countedHandler func(w http.ResponseWriter, r *http.Request, calls int32)

func retryClient(t *testing.T, handler countedHandler) (*Client, *int32) {
	t.Helper()
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(w, r, atomic.AddInt32(&calls, 1))
	}))
	t.Cleanup(server.Close)
	return &Client{BaseURL: server.URL, Model: "test/model", API: "chat_completions", HTTP: server.Client(), RetryTransient: true}, &calls
}

func sendChat(client *Client) (string, error) {
	return client.Complete(context.Background(), []Message{{Role: "user", Content: "привет"}}, false)
}

func TestPostRetriesServerErrors(t *testing.T) {
	client, calls := retryClient(t, func(w http.ResponseWriter, r *http.Request, call int32) {
		if call < 3 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatOK))
	})

	answer, err := sendChat(client)
	if err != nil {
		t.Fatalf("после повторов получена ошибка: %v", err)
	}
	if answer != "готово" {
		t.Fatalf("ответ = %q", answer)
	}
	if got := atomic.LoadInt32(calls); got != 3 {
		t.Fatalf("запросов %d, ожидалось 3", got)
	}
}

func TestPostRetriesRateLimit(t *testing.T) {
	client, calls := retryClient(t, func(w http.ResponseWriter, r *http.Request, call int32) {
		if call == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(chatOK))
	})

	if _, err := sendChat(client); err != nil {
		t.Fatalf("ошибка после повтора при 429: %v", err)
	}
	if got := atomic.LoadInt32(calls); got != 2 {
		t.Fatalf("запросов %d, ожидалось 2", got)
	}
}

func TestPostDoesNotRetryClientError(t *testing.T) {
	client, calls := retryClient(t, func(w http.ResponseWriter, r *http.Request, call int32) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad request"}}`))
	})

	if _, err := sendChat(client); err == nil {
		t.Fatal("ошибка 400 не проброшена")
	}
	if got := atomic.LoadInt32(calls); got != 1 {
		t.Fatalf("запросов %d, ожидался 1: 400 повторять нельзя", got)
	}
}

func TestPostGivesUpAfterRetries(t *testing.T) {
	client, calls := retryClient(t, func(w http.ResponseWriter, r *http.Request, call int32) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"unavailable"}}`))
	})

	if _, err := sendChat(client); err == nil {
		t.Fatal("постоянная ошибка не проброшена")
	}
	if got := atomic.LoadInt32(calls); got != 3 {
		t.Fatalf("запросов %d, ожидалось 3", got)
	}
}

const chatEmpty = `{"choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"stop"}],"usage":{}}`

func TestChatRetriesEmptyAnswer(t *testing.T) {
	client, calls := retryClient(t, func(w http.ResponseWriter, r *http.Request, call int32) {
		w.Header().Set("Content-Type", "application/json")
		if call < 3 {
			_, _ = w.Write([]byte(chatEmpty))
			return
		}
		_, _ = w.Write([]byte(chatOK))
	})

	answer, err := sendChat(client)
	if err != nil {
		t.Fatalf("пустой ответ не переспрошен: %v", err)
	}
	if answer != "готово" {
		t.Fatalf("ответ = %q", answer)
	}
	if got := atomic.LoadInt32(calls); got != 3 {
		t.Fatalf("запросов %d, ожидалось 3", got)
	}
}

func TestChatDoesNotRetryServiceMarkup(t *testing.T) {
	const markup = `{"choices":[{"index":0,"message":{"role":"assistant","content":"<|tool_call|> мусор"},"finish_reason":"stop"}],"usage":{}}`
	client, calls := retryClient(t, func(w http.ResponseWriter, r *http.Request, call int32) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(markup))
	})

	if _, err := sendChat(client); err == nil {
		t.Fatal("служебная разметка не распознана")
	}
	if got := atomic.LoadInt32(calls); got != 1 {
		t.Fatalf("запросов %d, ожидался 1: разметку повторять нельзя", got)
	}
}
