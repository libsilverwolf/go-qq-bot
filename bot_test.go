package goqqbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestNewBotRequiresConfig(t *testing.T) {
	cases := []struct {
		name   string
		config BotConfig
	}{
		{name: "missing mux", config: BotConfig{AppID: "app", ClientSecret: "secret"}},
		{name: "missing credentials", config: BotConfig{Mux: NewMux()}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := NewBot(tc.config).RunContext(context.Background()); err == nil {
				t.Fatal("RunContext() error = nil, want a config error")
			}
		})
	}
}

func TestBotRunDispatchesGatewayEvents(t *testing.T) {
	readyPayload := WsPayload{
		Op:   OpDispatch,
		Seq:  1,
		Type: eventReady,
		Data: rawJSON(t, WsReady{Version: 1, SessionID: "session-bot", Shard: [2]int{0, 1}}),
	}
	messagePayload := WsPayload{
		Op:   OpDispatch,
		Seq:  2,
		Type: EventGroupMessageCreate,
		Data: rawJSON(t, map[string]any{
			"id":           "msg-1",
			"content":      "/ping alice bob",
			"group_openid": "GROUP1",
			"message_type": 0,
			"author":       map[string]any{"member_openid": "MEMBER1", "username": "alice"},
		}),
	}

	identifyToken := make(chan string, 1)
	server, _ := newFakeGateway(t, func(conn *websocket.Conn) {
		if err := conn.WriteJSON(WsPayload{Op: OpHello, Data: rawJSON(t, wsHelloData{HeartbeatInterval: 20})}); err != nil {
			t.Errorf("write hello: %v", err)

			return
		}

		identify, err := readPayloadFromClient(conn)
		if err != nil {
			t.Errorf("read identify: %v", err)

			return
		}
		var data wsIdentifyData
		if err := json.Unmarshal(identify.Data, &data); err != nil {
			t.Errorf("decode identify: %v", err)
		}
		identifyToken <- data.Token

		if err := writePayloadToClient(conn, readyPayload); err != nil {
			return
		}
		if err := writePayloadToClient(conn, messagePayload); err != nil {
			return
		}

		for {
			payload, err := readPayloadFromClient(conn)
			if err != nil {
				return
			}
			if payload.Op == OpHeartbeat {
				if err := conn.WriteJSON(WsPayload{Op: OpHeartbeatAck}); err != nil {
					return
				}
			}
		}
	})

	mux := NewMux()
	mux.Logger = muxTestLogger()

	contexts := make(chan *MuxContext, 1)
	mux.OnCommand("ping", func(ctx *MuxContext) { contexts <- ctx })

	bot := NewBot(BotConfig{mux, "app-id", "client-secret"})
	bot.Endpoint = server.URL
	bot.TokenEndpoint = server.URL + "/app/getAppAccessToken"
	bot.Logger = testLogger()

	if got := bot.Session(); got != nil {
		t.Error("Session() is not nil before Run")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runErr := make(chan error, 1)
	go func() { runErr <- bot.RunContext(ctx) }()

	select {
	case token := <-identifyToken:
		// The bot fetched its own token, so identify carries it instead of nothing.
		if token != "QQBot bot-token" {
			t.Errorf("identify token = %q, want %q", token, "QQBot bot-token")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("gateway was not identified within 5s")
	}

	select {
	case got := <-contexts:
		if got.Client == nil {
			t.Error("MuxContext.Client = nil, want the bot client")
		}
		if got.MessageEvent == nil || got.MessageEvent.GroupOpenID != "GROUP1" {
			t.Errorf("MuxContext.MessageEvent = %+v, want group GROUP1", got.MessageEvent)
		}
		if got.Params["1"] != "alice" || got.Params["2"] != "bob" {
			t.Errorf("MuxContext.Params = %v, want map[1:alice 2:bob]", got.Params)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no command handler call within 5s")
	}

	if bot.Session() == nil {
		t.Error("Session() is nil while running")
	}

	cancel()
	if err := <-runErr; !errors.Is(err, context.Canceled) {
		t.Errorf("RunContext() error = %v, want context.Canceled", err)
	}
}

func TestMuxContextReply(t *testing.T) {
	type sentRequest struct {
		path    string
		content string
		msgID   string
	}

	sent := make(chan sentRequest, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		var payload SendPrivateMessageRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		sent <- sentRequest{path: r.URL.Path, content: payload.Content, msgID: payload.MsgID}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"sent-1","timestamp":"2026-07-21T10:30:00+08:00"}`))
	}))
	defer server.Close()

	client := NewQqBotClient()
	client.SetEndpoint(server.URL)
	client.SetAccessToken("test-token")

	cases := []struct {
		name    string
		message *MessageEvent
		path    string
	}{
		{
			name:    "private",
			message: &MessageEvent{ID: "msg-1", Author: MessageAuthor{UserOpenID: "USER1"}},
			path:    "/v2/users/USER1/messages",
		},
		{
			name:    "group",
			message: &MessageEvent{ID: "msg-2", GroupOpenID: "GROUP1", Author: MessageAuthor{MemberOpenID: "MEMBER1"}},
			path:    "/v2/groups/GROUP1/messages",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &MuxContext{Client: client, MessageEvent: tc.message}
			if err := ctx.Reply("pong"); err != nil {
				t.Fatalf("Reply() error = %v", err)
			}

			select {
			case req := <-sent:
				if req.path != tc.path {
					t.Errorf("request path = %q, want %q", req.path, tc.path)
				}
				if req.content != "pong" {
					t.Errorf("content = %q, want pong", req.content)
				}
				if req.msgID != tc.message.ID {
					t.Errorf("msg_id = %q, want %q", req.msgID, tc.message.ID)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no message sent within 2s")
			}
		})
	}
}

func TestMuxContextReplyErrors(t *testing.T) {
	cases := []struct {
		name string
		ctx  *MuxContext
		want string
	}{
		{name: "no client", ctx: &MuxContext{MessageEvent: &MessageEvent{ID: "m1"}}, want: "no client"},
		{name: "not a message", ctx: &MuxContext{Client: NewQqBotClient()}, want: "not a message"},
		{name: "no id", ctx: &MuxContext{Client: NewQqBotClient(), MessageEvent: &MessageEvent{}}, want: "no id"},
		{
			name: "no openid",
			ctx:  &MuxContext{Client: NewQqBotClient(), MessageEvent: &MessageEvent{ID: "m1"}},
			want: "no openid",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.ctx.Reply("pong")
			if err == nil {
				t.Fatal("Reply() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Reply() error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// fakeGateway records what the bot asks for: every token request and every
// gateway authentication, so tests can observe the refresh schedule.
type fakeGateway struct {
	tokenRequests chan string
	authTypes     chan string
	// drop forces a disconnect when closed. Optional.
	drop chan struct{}
}

// newTokenGateway serves the token endpoint and a gateway. tokenFor and
// lifetimeFor decide what the issued-th token request returns, which is how a
// test varies expires_in between calls.
func newTokenGateway(t *testing.T, gw *fakeGateway, tokenFor func(issued int) string, lifetimeFor func(issued int) string) *httptest.Server {
	t.Helper()

	upgrader := websocket.Upgrader{}
	var serverURL string
	var issued int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/getAppAccessToken":
			issued++
			token := tokenFor(issued)
			gw.tokenRequests <- token
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"access_token":%q,"expires_in":%q}`, token, lifetimeFor(issued))
		case "/gateway":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GetWebsocketEndpointResponse{
				Url: "ws" + strings.TrimPrefix(serverURL, "http") + "/websocket",
			})
		default:
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Errorf("upgrade connection: %v", err)

				return
			}
			defer conn.Close()

			if err := conn.WriteJSON(WsPayload{Op: OpHello, Data: rawJSON(t, wsHelloData{HeartbeatInterval: 60000})}); err != nil {
				return
			}

			payload, err := readPayloadFromClient(conn)
			if err != nil {
				return
			}
			var data struct {
				Token string `json:"token"`
			}
			_ = json.Unmarshal(payload.Data, &data)
			gw.authTypes <- fmt.Sprintf("op=%d token=%s", payload.Op, data.Token)

			if gw.drop != nil {
				go func() {
					select {
					case <-gw.drop:
						_ = conn.Close()
					case <-time.After(30 * time.Second):
					}
				}()
			}

			if payload.Op == OpResume {
				_ = conn.WriteJSON(WsPayload{Op: OpDispatch, Seq: 5, Type: eventResumed, Data: rawJSON(t, "")})
			} else {
				_ = conn.WriteJSON(WsPayload{Op: OpDispatch, Seq: 1, Type: eventReady, Data: rawJSON(t, WsReady{SessionID: "session-x", Shard: [2]int{0, 1}})})
			}

			for {
				if _, err := readPayloadFromClient(conn); err != nil {
					return
				}
			}
		}
	}))
	serverURL = server.URL
	t.Cleanup(server.Close)

	return server
}

// startBot runs the bot in the background against the fake gateway.
func startBot(t *testing.T, serverURL string, gw *fakeGateway) (*Bot, context.CancelFunc, chan error) {
	t.Helper()

	bot := NewBot(BotConfig{Mux: NewMux(), AppID: "app-id", ClientSecret: "client-secret"})
	bot.Endpoint = serverURL
	bot.TokenEndpoint = serverURL + "/app/getAppAccessToken"
	bot.Logger = testLogger()

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- bot.RunContext(ctx) }()

	return bot, cancel, runErr
}

// sequentialTokens issues token-1, token-2, ... and a fixed lifetime.
func sequentialTokens(issued int) string {
	return fmt.Sprintf("token-%d", issued)
}

func TestTokenRefreshDelay(t *testing.T) {
	cases := []struct {
		name     string
		lifetime time.Duration
		want     time.Duration
	}{
		{name: "default two hours", lifetime: 7200 * time.Second, want: 7140 * time.Second},
		{name: "one hour", lifetime: 3600 * time.Second, want: 3540 * time.Second},
		{name: "just above the margin", lifetime: 61 * time.Second, want: time.Second},
		{name: "equal to the margin", lifetime: 60 * time.Second, want: 30 * time.Second},
		{name: "unknown lifetime", lifetime: 0, want: tokenRetryDelay},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tokenRefreshDelay(tc.lifetime); got != tc.want {
				t.Errorf("tokenRefreshDelay(%v) = %v, want %v", tc.lifetime, got, tc.want)
			}
		})
	}
}

func TestBotRefreshesAccessToken(t *testing.T) {
	// 61 seconds of lifetime means the refresh delay is 1 second, because the
	// loop renews one minute before expiry.
	gw := &fakeGateway{
		tokenRequests: make(chan string, 8),
		authTypes:     make(chan string, 8),
		drop:          make(chan struct{}),
	}
	server := newTokenGateway(t, gw, sequentialTokens, func(int) string { return "61" })

	bot, cancel, runErr := startBot(t, server.URL, gw)
	defer cancel()

	first := <-gw.tokenRequests

	select {
	case auth := <-gw.authTypes:
		if want := "op=2 token=QQBot " + first; auth != want {
			t.Errorf("identify = %q, want %q", auth, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("gateway was not identified within 5s")
	}

	// The refresh loop must fetch a second token without any reconnect.
	var refreshed string
	select {
	case refreshed = <-gw.tokenRequests:
	case <-time.After(5 * time.Second):
		t.Fatal("no access token refresh within 5s")
	}

	if refreshed == first {
		t.Fatalf("refreshed token = %q, want a new one", refreshed)
	}

	deadline := time.Now().Add(2 * time.Second)
	for bot.Client().token() != refreshed {
		if time.Now().After(deadline) {
			t.Fatalf("client token = %q, want the refreshed %q", bot.Client().token(), refreshed)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A reconnect after the refresh must authenticate with the refreshed token.
	close(gw.drop)

	select {
	case auth := <-gw.authTypes:
		const resumePrefix = "op=6 token=QQBot "
		if !strings.HasPrefix(auth, resumePrefix) {
			t.Fatalf("reconnect auth = %q, want an op=6 resume", auth)
		}

		token := strings.TrimPrefix(auth, resumePrefix)
		if token == first {
			t.Errorf("resume used the stale token %q, want a refreshed one", token)
		}

		resumedSeq, err := strconv.Atoi(strings.TrimPrefix(token, "token-"))
		if err != nil {
			t.Fatalf("resume token = %q, want the token-N format", token)
		}
		refreshedSeq, _ := strconv.Atoi(strings.TrimPrefix(refreshed, "token-"))
		if resumedSeq < refreshedSeq {
			t.Errorf("resume token = %q, want token-%d or newer", token, refreshedSeq)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reconnect within 5s")
	}

	cancel()
	if err := <-runErr; !errors.Is(err, context.Canceled) {
		t.Errorf("RunContext() error = %v, want context.Canceled", err)
	}
}

func TestBotReschedulesRefreshFromLatestLifetime(t *testing.T) {
	gw := &fakeGateway{
		tokenRequests: make(chan string, 8),
		authTypes:     make(chan string, 8),
	}
	// The first token lives 61s, so it is renewed after 1s. The platform then
	// reports 121s, so the next renewal must move out to about 61s and must not
	// stay on the original 1s schedule.
	lifetimeFor := func(issued int) string {
		if issued == 1 {
			return "61"
		}

		return "121"
	}
	server := newTokenGateway(t, gw, sequentialTokens, lifetimeFor)

	_, cancel, runErr := startBot(t, server.URL, gw)
	defer cancel()

	<-gw.tokenRequests
	<-gw.authTypes

	select {
	case <-gw.tokenRequests:
	case <-time.After(5 * time.Second):
		t.Fatal("first refresh did not happen within 5s")
	}

	select {
	case token := <-gw.tokenRequests:
		t.Fatalf("token %q was refreshed again within 2s, want the schedule to follow the 121s lifetime", token)
	case <-time.After(2500 * time.Millisecond):
	}

	cancel()
	if err := <-runErr; !errors.Is(err, context.Canceled) {
		t.Errorf("RunContext() error = %v, want context.Canceled", err)
	}
}

func TestBotRetriesWhenTokenDoesNotRotate(t *testing.T) {
	gw := &fakeGateway{
		tokenRequests: make(chan string, 8),
		authTypes:     make(chan string, 8),
	}
	// The platform returns the same token until it is close to expiry, so the
	// loop must retry after tokenRetryDelay instead of spinning every second.
	server := newTokenGateway(t, gw, func(int) string { return "static-token" }, func(int) string { return "61" })

	_, cancel, runErr := startBot(t, server.URL, gw)
	defer cancel()

	<-gw.tokenRequests
	<-gw.authTypes

	select {
	case <-gw.tokenRequests:
	case <-time.After(5 * time.Second):
		t.Fatal("no refresh attempt within 5s")
	}

	select {
	case token := <-gw.tokenRequests:
		t.Fatalf("requested %q again within 2.5s, want a %v retry", token, tokenRetryDelay)
	case <-time.After(2500 * time.Millisecond):
	}

	cancel()
	if err := <-runErr; !errors.Is(err, context.Canceled) {
		t.Errorf("RunContext() error = %v, want context.Canceled", err)
	}
}
