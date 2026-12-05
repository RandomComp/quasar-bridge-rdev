// Package assistant runs built-in and configured MCP tools for LLM answers.
package assistant

import (
	"errors"
	"net/url"
	"strings"
	"time"
	_ "time/tzdata" // Speaker firmware may not have an IANA zoneinfo database.
)

type Config struct {
	MCPServers      []MCPServerConfig `json:"mcp_servers,omitempty"`
	Enabled         bool              `json:"enabled"`
	Web             bool              `json:"web"`
	WebSearch       bool              `json:"web_search"`
	SearchLimit     int               `json:"search_limit"`
	Mood            bool              `json:"mood"`
	MoodFile        string            `json:"mood_file,omitempty"`
	Display         bool              `json:"display"`
	DisplayFile     string            `json:"display_file,omitempty"`
	Draw            bool              `json:"draw"`
	DrawFile        string            `json:"draw_file,omitempty"`
	Timer           bool              `json:"timer"`
	TimerFile       string            `json:"timer_file,omitempty"`
	Volume          bool              `json:"volume"`
	VolumeStep      int               `json:"volume_step,omitempty"`
	VolumeStateFile string            `json:"volume_state_file,omitempty"`
	Brightness      bool              `json:"brightness"`
	BrightnessFile  string            `json:"brightness_file,omitempty"`
	BrightnessStep  int               `json:"brightness_step,omitempty"`
	Bluetooth       bool              `json:"bluetooth"`
	BluetoothVolume bool              `json:"bluetooth_volume"`
	BluetoothMic    bool              `json:"bluetooth_mic"`
	History         bool              `json:"history"`
	Time            bool              `json:"time"`
	Weather         bool              `json:"weather"`
	// WeatherAPIKey включает официальный API Яндекс Погоды. Без ключа
	// инструмент спрашивает Алису, как раньше.
	WeatherAPIKey string `json:"weather_api_key,omitempty"`
	// WeatherAPI выбирает протокол: rest (v2 forecast), graphql (v3,
	// только поля бесплатной роли) или graphql-full (v3, все поля).
	WeatherAPI string `json:"weather_api,omitempty"`
	// WeatherLat/WeatherLon — координаты по умолчанию для запросов без места.
	WeatherLat       *float64 `json:"weather_lat,omitempty"`
	WeatherLon       *float64 `json:"weather_lon,omitempty"`
	Updates          bool     `json:"updates"`
	Configuration    bool     `json:"configuration"`
	PlaySound        bool     `json:"play_sound"`
	LocalMusic       bool     `json:"local_music"`
	LocalMusicScript string   `json:"local_music_script,omitempty"`
	MusicBaseURL     string   `json:"music_base_url,omitempty"`
	MusicHistoryFile string   `json:"music_history_file,omitempty"`
	LastFMAPIKey     string   `json:"lastfm_api_key,omitempty"`
	LastFMProxy      string   `json:"lastfm_proxy,omitempty"`
	Timezone         string   `json:"timezone"`
	MaxRounds        int      `json:"max_rounds"`
	MaxCalls         int      `json:"max_calls"`
	WebTimeoutMS     int      `json:"web_timeout_ms"`
	WebMaxBytes      int      `json:"web_max_bytes"`
	WebMaxChars      int      `json:"web_max_chars"`
	HistoryMaxScanMB int      `json:"history_max_scan_mb"`
}

func DefaultConfig() Config {
	return Config{Enabled: false, Configuration: true, Updates: true, Web: true, History: true, Time: true, MoodFile: "mood", VolumeStep: volumeDefaultStep, BrightnessFile: brightnessDefaultFile, BrightnessStep: brightnessDefaultStep, Timezone: "UTC", MaxRounds: 3, MaxCalls: 4, WebTimeoutMS: 8000, WebMaxBytes: 1 << 20, WebMaxChars: 12000, HistoryMaxScanMB: 16}
}
func (c Config) Validate() error {
	if c.MusicBaseURL != "" {
		u, err := url.Parse(c.MusicBaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(c.MusicBaseURL, "#\r\n") || (u.Path != "" && u.Path != "/") {
			return errors.New("assistant_tools.music_base_url must be an HTTP/HTTPS origin without credentials, path, query or fragment")
		}
	}
	if err := validateMCP(c.MCPServers); err != nil {
		return err
	}
	switch c.WeatherAPI {
	case "", "graphql", "graphql-full", "rest":
	default:
		return errors.New("assistant_tools.weather_api must be rest, graphql or graphql-full")
	}
	if (c.WeatherLat == nil) != (c.WeatherLon == nil) {
		return errors.New("assistant_tools.weather_lat and weather_lon must be set together")
	}
	if c.WeatherLat != nil && (*c.WeatherLat < -90 || *c.WeatherLat > 90) {
		return errors.New("assistant_tools.weather_lat must be between -90 and 90")
	}
	if c.WeatherLon != nil && (*c.WeatherLon < -180 || *c.WeatherLon > 180) {
		return errors.New("assistant_tools.weather_lon must be between -180 and 180")
	}
	if strings.ContainsAny(c.WeatherAPIKey, " \t\r\n") {
		return errors.New("assistant_tools.weather_api_key must not contain whitespace")
	}
	if strings.Contains(c.MoodFile, "..") {
		return errors.New("assistant_tools.mood_file must not contain ..")
	}
	if strings.Contains(c.DisplayFile, "..") {
		return errors.New("assistant_tools.display_file must not contain ..")
	}
	if strings.Contains(c.DrawFile, "..") {
		return errors.New("assistant_tools.draw_file must not contain ..")
	}
	if strings.Contains(c.TimerFile, "..") {
		return errors.New("assistant_tools.timer_file must not contain ..")
	}
	if strings.Contains(c.BrightnessFile, "..") {
		return errors.New("assistant_tools.brightness_file must not contain ..")
	}
	if strings.Contains(c.VolumeStateFile, "..") {
		return errors.New("assistant_tools.volume_state_file must not contain ..")
	}
	if strings.Contains(c.LocalMusicScript, "..") {
		return errors.New("assistant_tools.local_music_script must not contain ..")
	}
	if strings.Contains(c.MusicHistoryFile, "..") {
		return errors.New("assistant_tools.music_history_file must not contain ..")
	}
	if strings.ContainsAny(c.LastFMAPIKey, "\r\n") || len(c.LastFMAPIKey) > 64 {
		return errors.New("assistant_tools.lastfm_api_key is invalid")
	}
	if c.LastFMProxy != "" {
		u, err := url.Parse(c.LastFMProxy)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.ContainsAny(c.LastFMProxy, "#\r\n") {
			return errors.New("assistant_tools.lastfm_proxy must be an HTTP/HTTPS proxy URL")
		}
	}
	if c.VolumeStep < 0 || c.VolumeStep > controlMaxStep || c.BrightnessStep < 0 || c.BrightnessStep > controlMaxStep {
		return errors.New("assistant_tools volume_step and brightness_step must be 0..50")
	}
	if c.SearchLimit < 0 || c.SearchLimit > searchMaxN {
		return errors.New("assistant_tools.search_limit must be 0..10")
	}
	for _, server := range c.MCPServers {
		if !server.Disabled && !c.Enabled {
			return errors.New("MCP servers require assistant_tools.enabled")
		}
	}
	if c.MaxRounds < 1 || c.MaxRounds > 5 || c.MaxCalls < 1 || c.MaxCalls > 10 || c.WebTimeoutMS < 100 || c.WebTimeoutMS > 20000 || c.WebMaxBytes < 1024 || c.WebMaxBytes > 2<<20 || c.WebMaxChars < 100 || c.WebMaxChars > 20000 || c.HistoryMaxScanMB < 1 || c.HistoryMaxScanMB > 64 {
		return errors.New("invalid assistant_tools limits")
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return errors.New("invalid assistant_tools timezone")
	}
	return nil
}
