package assistant

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func newLastFMTestClient(t *testing.T, handler http.HandlerFunc) *LastFMClient {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &LastFMClient{key: "test", base: server.URL, http: server.Client()}
}

func TestLastFMSimilarArtistsFromTracks(t *testing.T) {
	client := newLastFMTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "test" {
			t.Errorf("api_key = %q", r.URL.Query().Get("api_key"))
		}
		switch r.URL.Query().Get("method") {
		case "track.getsimilar":
			fmt.Fprint(w, `{"similartracks":{"track":[
				{"name":"A","artist":{"name":"One"}},
				{"name":"B","artist":{"name":"One"}},
				{"name":"C","artist":{"name":"Seed"}}
			]}}`)
		default:
			t.Errorf("неожиданный метод %q", r.URL.Query().Get("method"))
		}
	})
	names, err := client.SimilarArtists(context.Background(), "Seed", "Song", 5)
	if err != nil || len(names) != 1 || names[0] != "One" {
		t.Fatalf("похожие исполнители = %v, ошибка = %v", names, err)
	}
}

func TestLastFMFallsBackToArtistSimilar(t *testing.T) {
	client := newLastFMTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("method") {
		case "track.getsimilar":
			fmt.Fprint(w, `{"error":6,"message":"Track not found"}`)
		case "artist.getsimilar":
			fmt.Fprint(w, `{"similarartists":{"artist":[{"name":"Two"},{"name":"Three"}]}}`)
		default:
			t.Errorf("неожиданный метод %q", r.URL.Query().Get("method"))
		}
	})
	names, err := client.SimilarArtists(context.Background(), "Seed", "Song", 5)
	if err != nil || len(names) != 2 || names[0] != "Two" || names[1] != "Three" {
		t.Fatalf("похожие исполнители = %v, ошибка = %v", names, err)
	}
}

func TestLastFMReportsAPIError(t *testing.T) {
	client := newLastFMTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"error":10,"message":"Invalid API key"}`)
	})
	if _, err := client.SimilarArtists(context.Background(), "Seed", "", 5); err == nil {
		t.Fatal("ожидалась ошибка Last.fm")
	}
}

func TestLastFMUsesConfiguredProxy(t *testing.T) {
	client := NewLastFM("key", "http://127.0.0.1:7890")
	if client == nil {
		t.Fatal("клиент с ключом не создан")
	}
	transport, ok := client.http.Transport.(*http.Transport)
	if !ok {
		t.Fatal("нестандартный транспорт")
	}
	req, err := http.NewRequest(http.MethodGet, "https://ws.audioscrobbler.com/2.0/", nil)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := transport.Proxy(req)
	if err != nil || proxy == nil || proxy.Host != "127.0.0.1:7890" {
		t.Fatalf("прокси = %v, ошибка = %v", proxy, err)
	}
	if NewLastFM("", "http://127.0.0.1:7890") != nil {
		t.Fatal("без ключа клиент не нужен")
	}
}
