package assistant

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func writeRecommendationScript(t *testing.T) string {
	t.Helper()
	return writeFakeMusicScript(t, `#!/bin/sh
case "$1" in
  "Similar One")
    echo "[1] Similar One — First -- https://audio.example/one.mp3"
    echo "[2] Similar One — Second -- https://audio.example/two.mp3"
    ;;
  "Similar Two")
    echo "[1] Similar Two — Third -- https://audio.example/three.mp3"
    ;;
  *)
    echo "Ничего не найдено."
    exit 1
    ;;
esac
`)
}

func newRecommendationClient(t *testing.T) *LastFMClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("method") {
		case "artist.getsimilar":
			fmt.Fprint(w, `{"similarartists":{"artist":[{"name":"Similar One"},{"name":"Similar Two"}]}}`)
		default:
			fmt.Fprint(w, `{"similartracks":{"track":[]}}`)
		}
	}))
	t.Cleanup(server.Close)
	return &LastFMClient{key: "test", base: server.URL, http: server.Client()}
}

func TestMusicRecommenderQueuesSimilarTracks(t *testing.T) {
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: writeRecommendationScript(t)}}
	radio := NewMusicRecommender(tools, newRecommendationClient(t), NewMusicHistory(""))
	tracks, seed, err := radio.Recommend(context.Background(), "Seed — Song", 3)
	if err != nil {
		t.Fatalf("Recommend: %v", err)
	}
	if seed != "Seed — Song" {
		t.Fatalf("затравка = %q", seed)
	}
	if len(tracks) != 3 {
		t.Fatalf("треков = %d, ожидалось 3: %+v", len(tracks), tracks)
	}
	if tracks[0].Title != "Similar One — First" || tracks[2].Title != "Similar Two — Third" {
		t.Fatalf("порядок или подписи треков неверны: %+v", tracks)
	}
}

func TestMusicRecommenderNextSkipsPlayedTracks(t *testing.T) {
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: writeRecommendationScript(t)}}
	radio := NewMusicRecommender(tools, newRecommendationClient(t), NewMusicHistory(""))
	played := []WebLink{{URL: "https://audio.example/one.mp3", Title: "Similar One — First"}}
	tracks := radio.Next(context.Background(), played)
	if len(tracks) != 1 || tracks[0].Title != "Similar Two — Third" {
		t.Fatalf("добавка = %+v, ожидался только трек Similar Two", tracks)
	}
	for _, track := range tracks {
		if track.Title == "Similar One — First" {
			t.Fatalf("сыгранный трек попал в добавку: %+v", tracks)
		}
	}
}

func TestMusicRecommenderFallsBackToHistory(t *testing.T) {
	history := NewMusicHistory("")
	history.Add(MusicHistoryEntry{Artist: "Similar One", Title: "First"})
	tools := &Tools{Config: Config{LocalMusic: true, LocalMusicScript: writeRecommendationScript(t)}}
	radio := NewMusicRecommender(tools, nil, history)
	tracks, seed, err := radio.Recommend(context.Background(), "", 2)
	if err != nil {
		t.Fatalf("Recommend: %v", err)
	}
	if seed != "Similar One — First" {
		t.Fatalf("затравка из истории = %q", seed)
	}
	if len(tracks) != 2 {
		t.Fatalf("история дала %d треков, ожидалось 2: %+v", len(tracks), tracks)
	}
}

func TestRecommendMusicToolRegistered(t *testing.T) {
	tools := &Tools{Config: Config{LocalMusic: true}, Playback: &MusicPlayback{}, Radio: &MusicRecommender{}}
	if !strings.Contains(toolNames(tools.Definitions()), "recommend_music") {
		t.Fatal("recommend_music не попал в список инструментов")
	}
	withoutRadio := &Tools{Config: Config{LocalMusic: true}, Playback: &MusicPlayback{}}
	if strings.Contains(toolNames(withoutRadio.Definitions()), "recommend_music") {
		t.Fatal("recommend_music зарегистрирован без рекомендателя")
	}
}
