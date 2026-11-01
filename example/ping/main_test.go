package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	goqqbot "github.com/libsilverwolf/go-qq-bot"
)

func TestIsPing(t *testing.T) {
	cases := []struct {
		content string
		want    bool
	}{
		{"ping", true},
		{" PING ", true},
		{"Ping", true},
		{" ping ping ", false},
		{"pong", false},
		{"", false},
	}

	for _, tc := range cases {
		if got := isPing(tc.content); got != tc.want {
			t.Errorf("isPing(%q) = %v, want %v", tc.content, got, tc.want)
		}
	}
}

// newPingMuxWithFakeClient returns the example mux wired to a fake API server
// that records the sent messages.
func newPingMuxWithFakeClient(t *testing.T) (*goqqbot.Mux, <-chan map[string]string) {
	t.Helper()

	sent := make(chan map[string]string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}

		var payload goqqbot.SendPrivateMessageRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode request body: %v", err)
		}

		sent <- map[string]string{"path": r.URL.Path, "content": payload.Content, "msg_id": payload.MsgID}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"pong-id","timestamp":"2026-07-21T10:30:00+08:00"}`))
	}))
	t.Cleanup(server.Close)

	client := goqqbot.NewQqBotClient()
	client.SetEndpoint(server.URL)
	client.SetAccessToken("test-token")

	mux := newPingMux()
	mux.SetClient(client)

	return mux, sent
}

func TestPingMuxRepliesWithPong(t *testing.T) {
	mux, sent := newPingMuxWithFakeClient(t)

	cases := []struct {
		name      string
		eventType string
		payload   string
		path      string
	}{
		{
			name:      "private",
			eventType: goqqbot.EventC2CMessageCreate,
			payload:   `{"id":"msg-1","content":"ping","author":{"user_openid":"USER1"}}`,
			path:      "/v2/users/USER1/messages",
		},
		{
			name:      "group",
			eventType: goqqbot.EventGroupMessageCreate,
			payload:   `{"id":"msg-2","content":" ping ","group_openid":"GROUP1","author":{"member_openid":"MEMBER1"}}`,
			path:      "/v2/groups/GROUP1/messages",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux.Dispatch(&goqqbot.Event{Type: tc.eventType, Data: json.RawMessage(tc.payload)})

			select {
			case got := <-sent:
				if got["path"] != tc.path {
					t.Errorf("request path = %q, want %q", got["path"], tc.path)
				}
				if got["content"] != replyContent {
					t.Errorf("content = %q, want %q", got["content"], replyContent)
				}
				if got["msg_id"] == "" {
					t.Error("msg_id is empty, want the event id of a passive reply")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no message sent within 2s")
			}
		})
	}
}

func TestPingMuxIgnoresEverythingElse(t *testing.T) {
	mux, sent := newPingMuxWithFakeClient(t)

	events := []*goqqbot.Event{
		{Type: goqqbot.EventC2CMessageCreate, Data: json.RawMessage(`{"id":"m1","content":"pong","author":{"user_openid":"USER1"}}`)},
		{Type: goqqbot.EventGroupMessageCreate, Data: json.RawMessage(`{"id":"m2","content":"","group_openid":"GROUP1"}`)},
		{Type: "GROUP_ADD_ROBOT", Data: json.RawMessage(`{}`)},
		{Type: goqqbot.EventC2CMessageCreate, Data: json.RawMessage(`{"content":`)},
	}

	for _, event := range events {
		mux.Dispatch(event)
	}

	select {
	case got := <-sent:
		t.Fatalf("unexpected message sent: %v", got)
	case <-time.After(200 * time.Millisecond):
	}
}
