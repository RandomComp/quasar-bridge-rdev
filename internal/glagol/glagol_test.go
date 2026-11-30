package glagol

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func writeStationFiles(t *testing.T) (account, devices string) {
	t.Helper()
	dir := t.TempDir()
	account = filepath.Join(dir, "account_storage.dat")
	devices = filepath.Join(dir, "devices.json")
	if err := os.WriteFile(account, []byte("junk y0_"+strings.Repeat("A", 30)+" tail"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"devices": []map[string]string{{"id": "L015485007R5FN", "platform": "plum"}}})
	if err := os.WriteFile(devices, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return account, devices
}

func tokenServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("device_id") != "L015485007R5FN" || r.URL.Query().Get("platform") != "plum" {
			t.Errorf("token query = %s", r.URL.RawQuery)
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "OAuth y0_") {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"status":"ok","token":"conversation-token"}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestSendText(t *testing.T) {
	account, devices := writeStationFiles(t)
	tokens := tokenServer(t)
	var got outbound
	station := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		defer conn.CloseNow()
		_, data, err := conn.Read(r.Context())
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		if err := json.Unmarshal(data, &got); err != nil {
			t.Errorf("unmarshal: %v", err)
		}
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"status":"SUCCESS"}`))
	}))
	t.Cleanup(station.Close)

	client := &Client{
		URL:         "wss://" + strings.TrimPrefix(station.URL, "https://"),
		AccountFile: account,
		DevicesFile: devices,
		TokenURL:    tokens.URL,
	}
	if err := client.SendText(context.Background(), "привет"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	if got.ConversationToken != "conversation-token" || got.ID != "L015485007R5FN" || got.Payload.Command != "sendText" || got.Payload.Text != "привет" {
		t.Fatalf("message = %+v", got)
	}
	if got.SentTime == 0 {
		t.Fatal("sentTime is empty")
	}
}

func TestSendTextReportsRejection(t *testing.T) {
	account, devices := writeStationFiles(t)
	tokens := tokenServer(t)
	station := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if _, _, err := conn.Read(r.Context()); err != nil {
			return
		}
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"status":"ERROR","errorCode":"Invalid token"}`))
	}))
	t.Cleanup(station.Close)

	client := &Client{
		URL:         "wss://" + strings.TrimPrefix(station.URL, "https://"),
		AccountFile: account,
		DevicesFile: devices,
		TokenURL:    tokens.URL,
	}
	if err := client.SendText(context.Background(), "привет"); err == nil || !strings.Contains(err.Error(), "Invalid token") {
		t.Fatalf("error = %v", err)
	}
}

func TestSendTextRequiresText(t *testing.T) {
	client := new(Client)
	if err := client.SendText(context.Background(), "   "); err == nil {
		t.Fatal("empty text accepted")
	}
}
