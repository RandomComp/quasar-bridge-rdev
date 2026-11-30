// Package glagol sends text commands to the station's local Glagol endpoint.
// The station turns them into ordinary TextInput requests for the bridge, so a
// deferred timer prompt reaches the same handlers as a spoken request.
package glagol

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	// DefaultURL is the local Glagol WebSocket. It listens on all interfaces,
	// but the bridge only needs loopback.
	DefaultURL = "wss://127.0.0.1:1961"
	// DefaultAccountFile stores the station's OAuth tokens as binary protobuf;
	// the y0_ tokens are found by pattern.
	DefaultAccountFile = "/data/quasar/account_storage.dat"
	DefaultDevicesFile = "/data/quasar/devices.json"
	DefaultTokenURL    = "https://quasar.yandex.ru/glagol/token"

	tokenTimeout = 15 * time.Second
	sendTimeout  = 20 * time.Second
)

// Client sends text to the station. Zero values fall back to the defaults, so
// New is convenient but not required.
type Client struct {
	URL         string
	AccountFile string
	DevicesFile string
	TokenURL    string
	// HTTP performs token requests. A nil value uses a client with a timeout.
	HTTP *http.Client
}

func New() *Client {
	return &Client{URL: DefaultURL, AccountFile: DefaultAccountFile, DevicesFile: DefaultDevicesFile, TokenURL: DefaultTokenURL}
}

var accountTokenPattern = regexp.MustCompile(`y0_[A-Za-z0-9_-]{20,}`)

type devices struct {
	Devices []struct {
		ID       string `json:"id"`
		Platform string `json:"platform"`
	} `json:"devices"`
}

type tokenReply struct {
	Status string `json:"status"`
	Token  string `json:"token"`
	Error  string `json:"error"`
}

type outbound struct {
	ConversationToken string  `json:"conversationToken"`
	ID                string  `json:"id"`
	Payload           payload `json:"payload"`
	SentTime          int64   `json:"sentTime"`
}

type payload struct {
	Command string `json:"command"`
	Text    string `json:"text,omitempty"`
}

type reply struct {
	Status    string `json:"status"`
	ErrorCode string `json:"errorCode"`
	Error     string `json:"error"`
}

// SendText asks the station to process text as if it had been heard through
// the microphone. The station sends TextInput to the bridge and speaks the
// answer itself.
func (c *Client) SendText(ctx context.Context, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("glagol: text is required")
	}
	deviceID, platform, err := c.device()
	if err != nil {
		return err
	}
	token, err := c.token(ctx, deviceID, platform)
	if err != nil {
		return err
	}
	dialCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	// The station's certificate is self-signed.
	dialClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	conn, _, err := websocket.Dial(dialCtx, c.url(), &websocket.DialOptions{
		HTTPClient: dialClient,
		HTTPHeader: http.Header{"Origin": []string{"http://yandex.ru/"}},
	})
	if err != nil {
		return fmt.Errorf("glagol: dial: %w", err)
	}
	defer conn.CloseNow()

	message := outbound{
		ConversationToken: token,
		ID:                deviceID,
		Payload:           payload{Command: "sendText", Text: text},
		SentTime:          time.Now().UnixMilli(),
	}
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if err := conn.Write(dialCtx, websocket.MessageText, data); err != nil {
		return fmt.Errorf("glagol: send: %w", err)
	}
	for {
		_, data, err := conn.Read(dialCtx)
		if err != nil {
			return fmt.Errorf("glagol: reply: %w", err)
		}
		var status reply
		if json.Unmarshal(data, &status) != nil || status.Status == "" {
			continue
		}
		switch status.Status {
		case "SUCCESS":
			return nil
		default:
			reason := status.ErrorCode
			if reason == "" {
				reason = status.Error
			}
			if reason == "" {
				reason = status.Status
			}
			return fmt.Errorf("glagol: %s", reason)
		}
	}
}

func (c *Client) url() string {
	if c.URL == "" {
		return DefaultURL
	}
	return c.URL
}

func (c *Client) accountFile() string {
	if c.AccountFile == "" {
		return DefaultAccountFile
	}
	return c.AccountFile
}

func (c *Client) devicesFile() string {
	if c.DevicesFile == "" {
		return DefaultDevicesFile
	}
	return c.DevicesFile
}

func (c *Client) tokenURL() string {
	if c.TokenURL == "" {
		return DefaultTokenURL
	}
	return c.TokenURL
}

func (c *Client) device() (string, string, error) {
	raw, err := os.ReadFile(c.devicesFile())
	if err != nil {
		return "", "", fmt.Errorf("glagol: read devices: %w", err)
	}
	var parsed devices
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Devices) == 0 {
		return "", "", errors.New("glagol: devices file has no devices")
	}
	device := parsed.Devices[0]
	if device.ID == "" {
		return "", "", errors.New("glagol: device id is missing")
	}
	return device.ID, device.Platform, nil
}

// token asks the cloud for a short-lived conversation token. It tries every
// y0_ token in the account storage until one is accepted; tokens are never
// logged.
func (c *Client) token(ctx context.Context, deviceID, platform string) (string, error) {
	raw, err := os.ReadFile(c.accountFile())
	if err != nil {
		return "", fmt.Errorf("glagol: read account storage: %w", err)
	}
	seen := make(map[string]bool)
	for _, match := range accountTokenPattern.FindAll(raw, -1) {
		candidate := string(match)
		if seen[candidate] {
			continue
		}
		seen[candidate] = true
		token, err := c.requestToken(ctx, candidate, deviceID, platform)
		if err == nil && token != "" {
			return token, nil
		}
	}
	return "", errors.New("glagol: no valid account token")
}

func (c *Client) requestToken(ctx context.Context, account, deviceID, platform string) (string, error) {
	endpoint, err := url.Parse(c.tokenURL())
	if err != nil {
		return "", err
	}
	query := endpoint.Query()
	query.Set("device_id", deviceID)
	query.Set("platform", platform)
	endpoint.RawQuery = query.Encode()

	ctx, cancel := context.WithTimeout(ctx, tokenTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "OAuth "+account)
	client := c.HTTP
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("glagol: token endpoint returned %s", resp.Status)
	}
	var parsed tokenReply
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", err
	}
	if parsed.Status != "ok" || parsed.Token == "" {
		return "", errors.New("glagol: token rejected")
	}
	return parsed.Token, nil
}
