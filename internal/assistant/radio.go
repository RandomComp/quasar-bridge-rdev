package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"strings"
	"time"

	"quasarbridge/internal/llm"
)

const (
	musicRadioBatch   = 5
	musicRadioArtists = 6
	musicRadioTimeout = 40 * time.Second
)

// MusicRecommender подбирает похожие треки через Last.fm и ищет их в каталоге
// колонки. Без ключа Last.fm откатывается на историю прослушивания.
type MusicRecommender struct {
	tools   *Tools
	lastfm  *LastFMClient
	history *MusicHistory
}

func NewMusicRecommender(tools *Tools, lastfm *LastFMClient, history *MusicHistory) *MusicRecommender {
	return &MusicRecommender{tools: tools, lastfm: lastfm, history: history}
}

func recommendMusicDefinition() llm.Tool {
	return definition("recommend_music",
		"Включить музыку, похожую на исполнителя или трек. query — исполнитель или «исполнитель — трек»; если не указан, берётся последний прослушанный трек. count — сколько треков поставить (1..10, по умолчанию 5). radio — продолжать ли очередь похожими треками автоматически (по умолчанию да; false — остановиться после count). Используй, когда просят «включи похожее», «включи что-нибудь в стиле…», «включи радио по…».",
		map[string]any{
			"query": map[string]string{"type": "string"},
			"count": map[string]any{"type": "integer", "minimum": 1, "maximum": 10},
			"radio": map[string]any{"type": "boolean"},
		}, nil)
}

func (t *Tools) recommendMusic(ctx context.Context, args string) (any, error) {
	var p struct {
		Query string `json:"query"`
		Count int    `json:"count"`
		Radio *bool  `json:"radio"`
	}
	if json.Unmarshal([]byte(args), &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("invalid recommend_music arguments")
	}
	if t.Radio == nil || t.Playback == nil {
		return nil, errors.New("music recommendations are unavailable on this speaker")
	}
	query := strings.TrimSpace(p.Query)
	if len(query) > localMusicMaxQuery {
		return nil, errors.New("recommend_music query is too long")
	}
	count := p.Count
	if count == 0 {
		count = musicRadioBatch
	}
	if count < 1 || count > 10 {
		return nil, errors.New("recommend_music count must be 1..10")
	}
	callCtx, cancel := context.WithTimeout(ctx, musicRadioTimeout)
	defer cancel()
	tracks, seed, err := t.Radio.Recommend(callCtx, query, count)
	if err != nil {
		return nil, err
	}
	if len(tracks) == 0 {
		return nil, errors.New("похожих треков в каталоге не нашлось")
	}
	radio := p.Radio == nil || *p.Radio
	if radio {
		err = t.Playback.StartRadio(ctx, tracks)
	} else {
		err = t.Playback.Start(ctx, tracks)
	}
	if err != nil {
		return nil, err
	}
	titles := make([]string, len(tracks))
	for i, track := range tracks {
		titles[i] = track.Title
	}
	return map[string]any{"status": "queued", "count": len(tracks), "tracks": titles, "seed": seed, "radio": radio}, nil
}

// Recommend подбирает треки по запросу пользователя или по последнему
// прослушанному треку.
func (r *MusicRecommender) Recommend(ctx context.Context, query string, count int) ([]WebLink, string, error) {
	if r == nil || r.tools == nil {
		return nil, "", errors.New("music recommendations are unavailable")
	}
	artist, title := splitMusicTitle(query)
	if artist == "" && r.history != nil {
		if last, ok := r.history.Last(); ok {
			artist, title = last.Artist, last.Title
		}
	}
	if artist == "" {
		return nil, "", errors.New("нет истории прослушивания: назовите исполнителя или трек")
	}
	seed := artist
	if title != "" {
		seed = artist + " — " + title
	}
	artists := r.similarArtists(ctx, artist, title)
	if len(artists) == 0 {
		artists = r.fallbackArtists(artist)
	}
	tracks := r.catalogTracks(ctx, artists, nil, count)
	return tracks, seed, nil
}

// Next продолжает радио: берёт последний трек очереди как затравку и
// возвращает следующую порцию похожих.
func (r *MusicRecommender) Next(ctx context.Context, played []WebLink) []WebLink {
	if r == nil || r.tools == nil || len(played) == 0 {
		return nil
	}
	artist, title := splitMusicTitle(played[len(played)-1].Title)
	if artist == "" {
		return nil
	}
	artists := r.similarArtists(ctx, artist, title)
	if len(artists) == 0 {
		artists = r.fallbackArtists(artist)
	}
	return r.catalogTracks(ctx, artists, played, musicRadioBatch)
}

func (r *MusicRecommender) similarArtists(ctx context.Context, artist, title string) []string {
	if r.lastfm == nil || artist == "" {
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	names, err := r.lastfm.SimilarArtists(callCtx, artist, title, musicRadioArtists)
	if err != nil {
		slog.Warn("music_radio_lastfm", "error", err)
		return nil
	}
	return names
}

// fallbackArtists — история прослушивания, когда Last.fm недоступен или
// ничего не нашёл. Первым идёт текущий исполнитель: его треки каталог знает
// точно.
func (r *MusicRecommender) fallbackArtists(artist string) []string {
	var names []string
	seen := map[string]bool{}
	add := func(name string) {
		name = strings.TrimSpace(name)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			return
		}
		seen[key] = true
		names = append(names, name)
	}
	add(artist)
	if r.history != nil {
		entries := r.history.Recent(50)
		for i := len(entries) - 1; i >= 0; i-- {
			add(entries[i].Artist)
			if len(names) >= musicRadioArtists {
				break
			}
		}
	}
	return names
}

// catalogTracks ищет каждого исполнителя в каталоге и набирает треки, которых
// ещё не было в очереди.
func (r *MusicRecommender) catalogTracks(ctx context.Context, artists []string, played []WebLink, want int) []WebLink {
	if want <= 0 {
		return nil
	}
	seen := map[string]bool{}
	for _, link := range played {
		if key := musicTrackKey(link.Title); key != "" {
			seen[key] = true
		}
	}
	var out []WebLink
	perArtistLimit := 2
	if len(artists) == 1 {
		// Без Last.fm остаётся один исполнитель: берём из каталога больше,
		// иначе очередь из двух треков закончится слишком быстро.
		perArtistLimit = want
	}
	for _, artist := range artists {
		if len(out) >= want || ctx.Err() != nil {
			break
		}
		found, _, err := r.tools.musicSearch(ctx, artist)
		if err != nil || len(found) == 0 {
			continue
		}
		perArtist := 0
		for _, link := range found {
			key := musicTrackKey(link.Title)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, link)
			perArtist++
			if len(out) >= want || perArtist >= perArtistLimit {
				break
			}
		}
	}
	return out
}

// musicTrackKey сравнивает треки без учёта регистра и алфавита.
func musicTrackKey(title string) string {
	title = strings.TrimSpace(strings.ToLower(translitRussian(title)))
	return strings.Join(strings.Fields(title), " ")
}
