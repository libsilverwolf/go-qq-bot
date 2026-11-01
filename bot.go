package goqqbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// tokenRefreshMargin renews the app access token this long before it expires.
const tokenRefreshMargin = time.Minute

// BotConfig is what NewBot needs: the handlers and the bot credentials.
//
// The field order matches the positional literal form:
//
//	bot := goqqbot.NewBot(goqqbot.BotConfig{mux, appID, clientSecret})
type BotConfig struct {
	// Mux holds the handlers the bot dispatches events to.
	Mux *Mux
	// AppID and ClientSecret come from the QQ Open Platform console.
	AppID        string
	ClientSecret string
}

// Bot wires the HTTP client, the access token, the gateway session and the mux
// into one runnable bot:
//
//	mux := goqqbot.NewMux()
//	mux.OnPrivateMessage(func(ctx *goqqbot.MuxContext) { _ = ctx.Reply("hi") })
//	mux.OnGroupMessage(func(ctx *goqqbot.MuxContext) { _ = ctx.Reply("hi") })
//
//	bot := goqqbot.NewBot(goqqbot.BotConfig{mux, appID, clientSecret})
//	if err := bot.Run(); err != nil {
//		panic(err)
//	}
type Bot struct {
	config BotConfig

	// Intents selects the subscribed events when the gateway session identifies.
	// Defaults to IntentGroupAndC2C, i.e. private and group chat messages.
	Intents int
	// Endpoint overrides the API endpoint, mainly useful for tests.
	Endpoint string
	// TokenEndpoint overrides the app access token endpoint, mainly useful for
	// tests. Empty keeps the public one.
	TokenEndpoint string
	// Logger receives lifecycle logs. nil discards them.
	Logger *slog.Logger

	client  *QqBotClient
	session *WsSession
}

// NewBot creates a bot. Nothing is sent and no connection is opened until Run.
// The mux may already have handlers registered; it receives the bot client, so
// handlers can reply through MuxContext.
func NewBot(config BotConfig) *Bot {
	client := NewQqBotClient()
	if config.Mux != nil {
		config.Mux.SetClient(client)
	}

	return &Bot{
		config:  config,
		Intents: IntentGroupAndC2C,
		client:  client,
	}
}

// Client returns the bot HTTP client, for sending messages outside a handler.
func (b *Bot) Client() *QqBotClient {
	return b.client
}

// Session returns the gateway session, nil before Run starts it.
func (b *Bot) Session() *WsSession {
	return b.session
}

// Run authenticates, connects to the gateway and dispatches events to the mux
// until the process receives SIGINT or SIGTERM, which returns nil.
func (b *Bot) Run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := b.RunContext(ctx)
	if errors.Is(err, context.Canceled) {
		b.log().Info("bot stopped")

		return nil
	}

	return err
}

// RunContext is Run with a caller supplied context, so tests and services can
// control the lifetime themselves.
func (b *Bot) RunContext(ctx context.Context) error {
	if err := b.init(); err != nil {
		return err
	}

	lifetime, err := b.refreshAccessToken()
	if err != nil {
		return err
	}
	b.log().Info("access token acquired", "expires_in", lifetime)
	go b.refreshAccessTokenLoop(ctx, lifetime)

	b.session = NewWsSession(b.client, WsConfig{Intents: b.Intents}, b.config.Mux.EventHandler())
	b.session.Logger = b.Logger

	b.log().Info("connecting to the qq bot gateway", "intents", b.Intents)

	return b.session.Run(ctx)
}

// init validates the config and installs it on the client.
func (b *Bot) init() error {
	if b.config.Mux == nil {
		return errors.New("bot: BotConfig.Mux must be set")
	}
	if b.config.AppID == "" || b.config.ClientSecret == "" {
		return errors.New("bot: BotConfig.AppID and BotConfig.ClientSecret must be set")
	}

	b.client.SetEndpoint(b.Endpoint)
	b.client.SetTokenEndpoint(b.TokenEndpoint)

	// Log request traces through the bot logger when one is configured.
	if b.Logger != nil {
		b.client.SetLogger(b.Logger)
	}

	// Hand the bot logger to the mux, so its debug event trace reaches the same
	// output as the rest of the bot, unless the caller wired one already.
	if b.config.Mux.Logger == nil {
		b.config.Mux.Logger = b.Logger
	}

	return nil
}

// refreshAccessToken fetches a new app access token and installs it on the client.
func (b *Bot) refreshAccessToken() (time.Duration, error) {
	resp, err := b.client.GetAppAccessToken(b.config.AppID, b.config.ClientSecret)
	if err != nil {
		return 0, fmt.Errorf("bot: get app access token: %w", err)
	}
	if resp.AccessToken == "" {
		return 0, errors.New("bot: get app access token: empty access token")
	}

	b.client.SetAccessToken(resp.AccessToken)

	lifetime, err := strconv.Atoi(resp.ExpiresIn)
	if err != nil {
		b.log().Warn("access token lifetime is not a number, token refresh disabled", "expires_in", resp.ExpiresIn)

		return 0, nil
	}

	return time.Duration(lifetime) * time.Second, nil
}

// refreshAccessTokenLoop renews the access token before it expires, so gateway
// reconnects never authenticate with a stale token.
func (b *Bot) refreshAccessTokenLoop(ctx context.Context, lifetime time.Duration) {
	interval := lifetime - tokenRefreshMargin
	if interval <= 0 {
		interval = lifetime / 2
	}
	if interval <= 0 {
		b.log().Warn("access token has no lifetime, token refresh disabled")

		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			next, err := b.refreshAccessToken()
			if err != nil {
				b.log().Error("refresh access token", "err", err)

				continue
			}

			b.log().Info("access token refreshed", "expires_in", next)
		}
	}
}

func (b *Bot) log() *slog.Logger {
	if b.Logger != nil {
		return b.Logger
	}

	return slog.New(slog.DiscardHandler)
}
