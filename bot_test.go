package goqqbot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
