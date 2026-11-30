package assistant

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	lastFMDefaultBase = "https://ws.audioscrobbler.com/2.0/"
	lastFMLimitBytes  = 1 << 20
)

// LastFMTrack — пара исполнитель/название из ответа Last.fm.
type LastFMTrack struct {
	Artist string
	Title  string
}

// LastFMClient — минимальный клиент Last.fm: похожие треки и исполнители.
// Ключ бесплатный, но нужен для любого запроса.
type LastFMClient struct {
	key  string
	base string
	http *http.Client
}

// NewLastFM создаёт клиент. proxy — необязательный HTTP(S)-прокси: Last.fm
// закрыт по региону, поэтому станция ходит к нему через локальный прокси.
func NewLastFM(key, proxy string) *LastFMClient {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if proxy = strings.TrimSpace(proxy); proxy != "" {
		parsed, err := url.Parse(proxy)
		if err != nil {
			return nil
		}
		transport.Proxy = http.ProxyURL(parsed)
	}
	transport.ResponseHeaderTimeout = 8 * time.Second
	return &LastFMClient{
		key:  key,
		base: lastFMDefaultBase,
		http: &http.Client{Transport: transport, Timeout: 10 * time.Second},
	}
}

func (c *LastFMClient) call(ctx context.Context, params url.Values) ([]byte, error) {
	params.Set("api_key", c.key)
	params.Set("format", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"?"+params.Encode(), nil)
	if err != nil {
		return nil, errors.New("last.fm request could not be built")
	}
	req.Header.Set("User-Agent", "QuasarBridge/0.3 (music recommendations)")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("last.fm request failed")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, lastFMLimitBytes))
	if err != nil {
		return nil, errors.New("last.fm response could not be read")
	}
	var apiErr struct {
		Error   int    `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &apiErr) == nil && apiErr.Error != 0 {
		if apiErr.Message == "" {
			apiErr.Message = "unknown error"
		}
		return nil, fmt.Errorf("last.fm: %s", apiErr.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("last.fm returned HTTP %d", resp.StatusCode)
	}
	return body, nil
}

// SimilarArtists ищет исполнителей, похожих на трек или исполнителя. Сначала
// пробуем похожие треки (точнее), затем похожих исполнителей. Last.fm плохо
// знает кириллические названия, поэтому ошибки не фатальны: вызывающий код
// откатывается на историю прослушивания.
func (c *LastFMClient) SimilarArtists(ctx context.Context, artist, title string, limit int) ([]string, error) {
	if c == nil || strings.TrimSpace(artist) == "" {
		return nil, errors.New("last.fm needs an artist")
	}
	if limit < 1 {
		limit = 1
	}
	var lastErr error
	if strings.TrimSpace(title) != "" {
		names, err := c.similarTrackArtists(ctx, artist, title, limit)
		if err == nil && len(names) > 0 {
			return names, nil
		}
		lastErr = err
	}
	names, err := c.similarArtistNames(ctx, artist, limit)
	if err == nil && len(names) > 0 {
		return names, nil
	}
	if err != nil {
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("last.fm found no similar artists")
	}
	return nil, lastErr
}

func (c *LastFMClient) similarTrackArtists(ctx context.Context, artist, title string, limit int) ([]string, error) {
	body, err := c.call(ctx, url.Values{
		"method":      {"track.getsimilar"},
		"artist":      {artist},
		"track":       {title},
		"limit":       {strconv.Itoa(limit * 4)},
		"autocorrect": {"1"},
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Similar struct {
			Track []struct {
				Name   string `json:"name"`
				Artist struct {
					Name string `json:"name"`
				} `json:"artist"`
			} `json:"track"`
		} `json:"similartracks"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("last.fm returned an unexpected response")
	}
	var names []string
	seen := map[string]bool{strings.ToLower(strings.TrimSpace(artist)): true}
	for _, track := range resp.Similar.Track {
		name := strings.TrimSpace(track.Artist.Name)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		names = append(names, name)
		if len(names) >= limit {
			break
		}
	}
	return names, nil
}

func (c *LastFMClient) similarArtistNames(ctx context.Context, artist string, limit int) ([]string, error) {
	body, err := c.call(ctx, url.Values{
		"method":      {"artist.getsimilar"},
		"artist":      {artist},
		"limit":       {strconv.Itoa(limit * 4)},
		"autocorrect": {"1"},
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Similar struct {
			Artist []struct {
				Name string `json:"name"`
			} `json:"artist"`
		} `json:"similarartists"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("last.fm returned an unexpected response")
	}
	var names []string
	seen := map[string]bool{strings.ToLower(strings.TrimSpace(artist)): true}
	for _, similar := range resp.Similar.Artist {
		name := strings.TrimSpace(similar.Name)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		names = append(names, name)
		if len(names) >= limit {
			break
		}
	}
	return names, nil
}
