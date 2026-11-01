package goqqbot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// rawJSON marshals a gateway payload body.
func rawJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()

	body, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	return body
}

// testLogger discards gateway lifecycle logs.
func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// writePayloadToClient sends one message to the session under test.
func writePayloadToClient(conn *websocket.Conn, payload WsPayload) error {
	return conn.WriteJSON(payload)
}

// readPayloadFromClient reads one message sent by the session under test.
func readPayloadFromClient(conn *websocket.Conn) (*WsPayload, error) {
	_, message, err := conn.ReadMessage()
	if err != nil {
		return nil, err
	}

	var payload WsPayload
	if err := json.Unmarshal(message, &payload); err != nil {
		return nil, err
	}

	return &payload, nil
}

// newFakeGateway serves /gateway and upgrades every other path to a websocket.
func newFakeGateway(t *testing.T, handler func(conn *websocket.Conn)) (*httptest.Server, *QqBotClient) {
	t.Helper()

	upgrader := websocket.Upgrader{}
	var url string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app/getAppAccessToken" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"bot-token","expires_in":"7200"}`))

			return
		}

		if r.URL.Path == "/gateway" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GetWebsocketEndpointResponse{
				Url: "ws" + strings.TrimPrefix(url, "http") + "/websocket",
			})

			return
		}

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade connection: %v", err)

			return
		}
		defer conn.Close()

		handler(conn)
	}))
	url = server.URL
	t.Cleanup(server.Close)

	client := NewQqBotClient()
	client.SetEndpoint(server.URL)
	client.SetAccessToken("test-token")

	return server, client
}

func TestWsSessionIdentifyThenDispatch(t *testing.T) {
	readyPayload := WsPayload{
		Op:   OpDispatch,
		Seq:  1,
		Type: eventReady,
		Data: rawJSON(t, WsReady{
			Version:   1,
			SessionID: "session-1",
			User:      WsReadyUser{ID: "bot-1", Username: "tester", Bot: true},
			Shard:     [2]int{0, 1},
		}),
	}
	messagePayload := WsPayload{
		Op:   OpDispatch,
		Seq:  2,
		Type: "C2C_MESSAGE_CREATE",
		Data: rawJSON(t, map[string]any{"id": "msg-1", "content": "hello"}),
	}

	var (
		mu          sync.Mutex
		gotIdentify wsIdentifyData
	)
	heartbeatSeen := make(chan int64, 8)

	_, client := newFakeGateway(t, func(conn *websocket.Conn) {
		if err := conn.WriteJSON(WsPayload{Op: OpHello, Data: rawJSON(t, wsHelloData{HeartbeatInterval: 20})}); err != nil {
			t.Errorf("write hello: %v", err)

			return
		}

		identify, err := readPayloadFromClient(conn)
		if err != nil {
			t.Errorf("read identify: %v", err)

			return
		}
		if identify.Op != OpIdentify {
			t.Errorf("first client opcode = %d, want identify (%d)", identify.Op, OpIdentify)

			return
		}
		var data wsIdentifyData
		if err := json.Unmarshal(identify.Data, &data); err != nil {
			t.Errorf("decode identify: %v", err)
		}
		mu.Lock()
		gotIdentify = data
		mu.Unlock()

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
			if payload.Op != OpHeartbeat {
				t.Errorf("client opcode = %d, want heartbeat (%d)", payload.Op, OpHeartbeat)

				return
			}

			var seq int64
			if len(payload.Data) > 0 && string(payload.Data) != "null" {
				if err := json.Unmarshal(payload.Data, &seq); err != nil {
					t.Errorf("decode heartbeat payload: %v", err)
				}
			}
			heartbeatSeen <- seq

			if err := conn.WriteJSON(WsPayload{Op: OpHeartbeatAck}); err != nil {
				return
			}
		}
	})

	events := make(chan *Event, 4)
	session := NewWsSession(client, WsConfig{Intents: IntentGroupAndC2C}, func(event *Event) error {
		events <- event

		return nil
	})
	session.Logger = testLogger()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runErr := make(chan error, 1)
	go func() { runErr <- session.Run(ctx) }()

	select {
	case event := <-events:
		if event.Type != "C2C_MESSAGE_CREATE" {
			t.Errorf("event type = %q, want C2C_MESSAGE_CREATE", event.Type)
		}
		if event.Seq != 2 {
			t.Errorf("event seq = %d, want 2", event.Seq)
		}
		var body struct{ Content string }
		if err := json.Unmarshal(event.Data, &body); err != nil {
			t.Errorf("decode event data: %v", err)
		}
		if body.Content != "hello" {
			t.Errorf("event content = %q, want hello", body.Content)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no event dispatched within 3s")
	}

	select {
	case seq := <-heartbeatSeen:
		if seq != 2 {
			t.Errorf("heartbeat seq = %d, want the last handled seq 2", seq)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no heartbeat within 3s")
	}

	mu.Lock()
	identify := gotIdentify
	mu.Unlock()

	if identify.Token != "QQBot test-token" {
		t.Errorf("identify token = %q, want %q", identify.Token, "QQBot test-token")
	}
	if identify.Intents != IntentGroupAndC2C {
		t.Errorf("identify intents = %d, want %d", identify.Intents, IntentGroupAndC2C)
	}
	if identify.Shard != [2]int{0, 1} {
		t.Errorf("identify shard = %v, want [0 1]", identify.Shard)
	}
	if identify.Properties["$browser"] == "" {
		t.Errorf("identify properties = %v, want default properties", identify.Properties)
	}

	if got := session.SessionID(); got != "session-1" {
		t.Errorf("SessionID() = %q, want session-1", got)
	}

	cancel()
	if err := <-runErr; !errors.Is(err, context.Canceled) {
		t.Errorf("Run() error = %v, want context.Canceled", err)
	}
}

func TestWsSessionResumesAfterDisconnect(t *testing.T) {
	readyPayload := WsPayload{
		Op:   OpDispatch,
		Seq:  1,
		Type: eventReady,
		Data: rawJSON(t, WsReady{Version: 1, SessionID: "session-2", Shard: [2]int{0, 1}}),
	}
	resumedPayload := WsPayload{Op: OpDispatch, Seq: 5, Type: eventResumed, Data: rawJSON(t, "")}

	var connections int32
	resumes := make(chan wsResumeData, 1)

	_, client := newFakeGateway(t, func(conn *websocket.Conn) {
		if err := conn.WriteJSON(WsPayload{Op: OpHello, Data: rawJSON(t, wsHelloData{HeartbeatInterval: 60000})}); err != nil {
			t.Errorf("write hello: %v", err)

			return
		}

		first := atomic.AddInt32(&connections, 1) == 1

		payload, err := readPayloadFromClient(conn)
		if err != nil {
			t.Errorf("read auth message: %v", err)

			return
		}

		if first {
			if payload.Op != OpIdentify {
				t.Errorf("first connection opcode = %d, want identify (%d)", payload.Op, OpIdentify)
			}
			if err := writePayloadToClient(conn, readyPayload); err != nil {
				return
			}

			// Drop the connection so the client has to resume.
			_ = conn.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseAbnormalClosure, "drop"),
				time.Now().Add(time.Second))

			return
		}

		if payload.Op != OpResume {
			t.Errorf("reconnect opcode = %d, want resume (%d)", payload.Op, OpResume)

			return
		}
		var resume wsResumeData
		if err := json.Unmarshal(payload.Data, &resume); err != nil {
			t.Errorf("decode resume: %v", err)
		}
		resumes <- resume

		if err := writePayloadToClient(conn, resumedPayload); err != nil {
			return
		}

		// Keep the connection open until the test cancels the context.
		for {
			if _, err := readPayloadFromClient(conn); err != nil {
				return
			}
		}
	})

	session := NewWsSession(client, WsConfig{Intents: IntentGroupAndC2C}, nil)
	session.Logger = testLogger()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runErr := make(chan error, 1)
	go func() { runErr <- session.Run(ctx) }()

	select {
	case resume := <-resumes:
		if resume.Token != "QQBot test-token" {
			t.Errorf("resume token = %q, want %q", resume.Token, "QQBot test-token")
		}
		if resume.SessionID != "session-2" {
			t.Errorf("resume session_id = %q, want session-2", resume.SessionID)
		}
		if resume.Seq != 1 {
			t.Errorf("resume seq = %d, want the last handled seq 1", resume.Seq)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no resume within 5s")
	}

	cancel()
	if err := <-runErr; !errors.Is(err, context.Canceled) {
		t.Errorf("Run() error = %v, want context.Canceled", err)
	}
}

func TestWsSessionStopsOnFatalCloseCode(t *testing.T) {
	_, client := newFakeGateway(t, func(conn *websocket.Conn) {
		if err := conn.WriteJSON(WsPayload{Op: OpHello, Data: rawJSON(t, wsHelloData{HeartbeatInterval: 60000})}); err != nil {
			t.Errorf("write hello: %v", err)

			return
		}
		if _, err := readPayloadFromClient(conn); err != nil {
			t.Errorf("read identify: %v", err)

			return
		}

		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(4915, "bot banned"),
			time.Now().Add(time.Second))
	})

	session := NewWsSession(client, WsConfig{Intents: IntentGroupAndC2C}, nil)
	session.Logger = testLogger()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := session.Run(ctx)
	if err == nil {
		t.Fatal("Run() error = nil, want a fatal close error")
	}
	if !strings.Contains(err.Error(), "4915") {
		t.Errorf("Run() error = %v, want it to mention close code 4915", err)
	}
}

func TestWsConfigShardDefaults(t *testing.T) {
	if got := (WsConfig{}).shard(); got != [2]int{0, 1} {
		t.Errorf("zero config shard = %v, want [0 1]", got)
	}

	if got := (WsConfig{ShardID: 2, ShardCount: 4}).shard(); got != [2]int{2, 4} {
		t.Errorf("shard = %v, want [2 4]", got)
	}
}
