package goqqbot

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

const ENDPOINT = "https://api.sgroup.qq.com"

// TOKEN_ENDPOINT issues app access tokens. It lives on a different host than
// the bot OpenAPI, so it is not built from ENDPOINT.
// https://bot.q.qq.com/wiki/develop/api-v2/dev-prepare/interface-framework/api-use.html
const TOKEN_ENDPOINT = "https://bots.qq.com/app/getAppAccessToken"

type QqBotClient struct {
	mu            sync.RWMutex
	accessToken   string
	endpoint      string
	tokenEndpoint string
	logger        *slog.Logger
}

func NewQqBotClient() *QqBotClient {
	return &QqBotClient{endpoint: ENDPOINT, logger: slog.Default()}
}

// SetLogger replaces the logger used for request tracing. Requests are logged
// at debug level, so set the handler level accordingly to see them.
// A nil logger falls back to slog.Default.
func (c *QqBotClient) SetLogger(logger *slog.Logger) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.logger = logger
}

// log returns the configured logger, falling back to slog.Default.
func (c *QqBotClient) log() *slog.Logger {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.logger == nil {
		return slog.Default()
	}

	return c.logger
}

// SetAccessToken sets the token sent as "Authorization: QQBot <token>".
// Obtain one with GetAppAccessToken; it is safe to call while the client is in use,
// which is how a long running session refreshes an expiring token.
func (c *QqBotClient) SetAccessToken(accessToken string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.accessToken = accessToken
}

// token returns the current access token.
func (c *QqBotClient) token() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.accessToken
}

// SetEndpoint overrides the API endpoint, mainly useful for tests.
// An empty endpoint falls back to ENDPOINT.
func (c *QqBotClient) SetEndpoint(endpoint string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.endpoint = endpoint
}

// SetTokenEndpoint overrides the app access token endpoint, mainly useful for
// tests and for private deployments. An empty value falls back to TOKEN_ENDPOINT.
func (c *QqBotClient) SetTokenEndpoint(endpoint string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.tokenEndpoint = endpoint
}

// tokenURL returns the configured token endpoint, falling back to TOKEN_ENDPOINT.
func (c *QqBotClient) tokenURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.tokenEndpoint != "" {
		return c.tokenEndpoint
	}

	return TOKEN_ENDPOINT
}

// baseURL returns the configured API endpoint, falling back to ENDPOINT.
func (c *QqBotClient) baseURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.endpoint != "" {
		return c.endpoint
	}

	return ENDPOINT
}

func (c *QqBotClient) request(path string, body any, method string, response any) error {
	return c.requestContext(context.Background(), path, body, method, response)
}

// requestContext is request with a caller supplied context, used by the calls
// that stream data or may take longer, e.g. the material management upload.
func (c *QqBotClient) requestContext(ctx context.Context, path string, body any, method string, response any) error {
	var bodyBytes []byte
	if body != nil {
		var err error
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}

	if !strings.HasPrefix(path, "http") {
		path = c.baseURL() + path
	}

	req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	if token := c.token(); token != "" {
		req.Header.Set("Authorization", "QQBot "+token)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	c.log().Debug("qq bot request",
		"method", method,
		"url", path,
		"status", resp.StatusCode,
		"body", string(bodyBytes),
		"response", string(respBodyBytes),
	)

	if response != nil {
		if err := json.Unmarshal(respBodyBytes, &response); err != nil {
			return err
		}
	}

	return nil
}

// https://bot.q.qq.com/wiki/develop/api-v2/dev-prepare/interface-framework/api-use.html
func (c *QqBotClient) GetAppAccessToken(appId string, clientSecret string) (*GetAppAccessTokenResponse, error) {
	req := GetAppAccessTokenRequest{
		AppId:        appId,
		ClientSecret: clientSecret,
	}

	var resp GetAppAccessTokenResponse
	err := c.request(c.tokenURL(), req, "POST", &resp)
	if err != nil {
		return nil, err
	}

	return &resp, nil
}

// https://bot.q.qq.com/wiki/develop/api-v2/openapi/wss/url_get.html
func (c *QqBotClient) GetWebsocketEndpoint() (*GetWebsocketEndpointResponse, error) {
	var resp GetWebsocketEndpointResponse
	err := c.request("/gateway", nil, "GET", &resp)
	if err != nil {
		return nil, err
	}

	return &resp, nil
}

// SendPrivateMessage sends a message to a user, private chat.
// Passive replies to a C2C_MESSAGE_CREATE event must carry req.MsgID and are
// valid for 60 minutes, up to 4 replies per message.
// https://bot.q.qq.com/wiki/develop/api-v2/autogen/api/v2_users_user_openid_messages.post.html
func (c *QqBotClient) SendPrivateMessage(userOpenID string, req SendPrivateMessageRequest) (*SendMessageResponse, error) {
	var resp SendMessageResponse
	path := "/v2/users/" + url.PathEscape(userOpenID) + "/messages"
	err := c.request(path, req, "POST", &resp)
	if err != nil {
		return nil, err
	}

	return &resp, nil
}

// SendGroupMessage sends a message to a group chat.
// Passive replies to a GROUP_AT_MESSAGE_CREATE event must carry req.MsgID and
// are valid for 5 minutes, up to 5 replies per message.
// https://bot.q.qq.com/wiki/develop/api-v2/autogen/api/v2_groups_group_openid_messages.post.html
func (c *QqBotClient) SendGroupMessage(groupOpenID string, req SendGroupMessageRequest) (*SendMessageResponse, error) {
	var resp SendMessageResponse
	path := "/v2/groups/" + url.PathEscape(groupOpenID) + "/messages"
	err := c.request(path, req, "POST", &resp)
	if err != nil {
		return nil, err
	}

	return &resp, nil
}

// GetGatewayBot returns the sharded gateway url and the shard/connection limits
// recommended for this bot.
// https://bot.q.qq.com/wiki/develop/api-v2/dev-prepare/interface-framework/event-emit.html
func (c *QqBotClient) GetGatewayBot() (*GetGatewayBotResponse, error) {
	var resp GetGatewayBotResponse
	err := c.request("/gateway/bot", nil, "GET", &resp)
	if err != nil {
		return nil, err
	}

	return &resp, nil
}
