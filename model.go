package goqqbot

type GetAppAccessTokenRequest struct {
	AppId        string `json:"appId"`
	ClientSecret string `json:"clientSecret"`
}

type GetAppAccessTokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   string `json:"expires_in"`
}

type GetWebsocketEndpointResponse struct {
	Url string `json:"url"`
}

type GetGatewayBotResponse struct {
	Url               string            `json:"url"`
	Shards            int               `json:"shards"`
	SessionStartLimit SessionStartLimit `json:"session_start_limit"`
}

type SessionStartLimit struct {
	Total          int `json:"total"`
	Remaining      int `json:"remaining"`
	ResetAfter     int `json:"reset_after"`
	MaxConcurrency int `json:"max_concurrency"`
}
