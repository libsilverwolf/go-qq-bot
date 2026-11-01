package goqqbot

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type capturedRequest struct {
	method string
	path   string
	auth   string
	body   map[string]any
}

func newTestClient(t *testing.T) (*QqBotClient, *capturedRequest) {
	t.Helper()

	got := &capturedRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		got.method = r.Method
		got.path = r.URL.Path
		got.auth = r.Header.Get("Authorization")
		if len(body) > 0 {
			if err := json.Unmarshal(body, &got.body); err != nil {
				t.Errorf("decode request body: %v", err)
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ROBOT1.0_sent","timestamp":"2026-07-21T10:30:00+08:00","ext_info":{"ref_idx":"REFIDX_test=="}}`))
	}))
	t.Cleanup(server.Close)

	client := NewQqBotClient()
	client.SetEndpoint(server.URL)
	client.SetAccessToken("test-token")

	return client, got
}

func TestNewQqBotClientUsesDefaultEndpoint(t *testing.T) {
	if got := NewQqBotClient().baseURL(); got != ENDPOINT {
		t.Fatalf("baseURL() = %q, want %q", got, ENDPOINT)
	}

	client := &QqBotClient{}
	if got := client.baseURL(); got != ENDPOINT {
		t.Fatalf("zero value baseURL() = %q, want %q", got, ENDPOINT)
	}
}

func TestSendPrivateMessage(t *testing.T) {
	client, got := newTestClient(t)

	resp, err := client.SendPrivateMessage("USER_OPENID", SendPrivateMessageRequest{
		MsgType: MessageTypeText,
		Content: "hello",
		MsgID:   "ROBOT1.0_source",
		MsgSeq:  1,
	})
	if err != nil {
		t.Fatalf("SendPrivateMessage() error = %v", err)
	}

	if got.method != http.MethodPost {
		t.Errorf("method = %q, want POST", got.method)
	}
	if want := "/v2/users/USER_OPENID/messages"; got.path != want {
		t.Errorf("path = %q, want %q", got.path, want)
	}
	if want := "QQBot test-token"; got.auth != want {
		t.Errorf("Authorization = %q, want %q", got.auth, want)
	}
	if content, _ := got.body["content"].(string); content != "hello" {
		t.Errorf("content = %v, want %q", got.body["content"], "hello")
	}
	if msgType, ok := got.body["msg_type"]; !ok || msgType != float64(MessageTypeText) {
		t.Errorf("msg_type = %v, want 0 (must not be omitted for text messages)", msgType)
	}
	if msgID, _ := got.body["msg_id"].(string); msgID != "ROBOT1.0_source" {
		t.Errorf("msg_id = %v, want %q", got.body["msg_id"], "ROBOT1.0_source")
	}

	if resp.ID != "ROBOT1.0_sent" {
		t.Errorf("resp.ID = %q, want %q", resp.ID, "ROBOT1.0_sent")
	}
	if resp.ExtInfo == nil || resp.ExtInfo.RefIdx != "REFIDX_test==" {
		t.Errorf("resp.ExtInfo = %+v, want ref_idx REFIDX_test==", resp.ExtInfo)
	}
}

func TestSendGroupMessageWithMarkdownKeyboard(t *testing.T) {
	client, got := newTestClient(t)

	_, err := client.SendGroupMessage("GROUP_OPENID", SendGroupMessageRequest{
		MsgType: MessageTypeMarkdown,
		Markdown: &MessageMarkdown{
			Content: "## done",
		},
		Keyboard: &Keyboard{Content: &KeyboardContent{Rows: []KeyboardRow{{Buttons: []KeyboardButton{{
			ID:         "btn_signin",
			RenderData: &ButtonRenderData{Label: "sign in", Style: 1},
			Action: &ButtonAction{
				Type:       ButtonActionCommand,
				Permission: &ButtonPermission{Type: ButtonPermissionEveryone},
				Data:       "/signin",
				Enter:      true,
			},
		}}}}}},
	})
	if err != nil {
		t.Fatalf("SendGroupMessage() error = %v", err)
	}

	if want := "/v2/groups/GROUP_OPENID/messages"; got.path != want {
		t.Errorf("path = %q, want %q", got.path, want)
	}
	if msgType, _ := got.body["msg_type"].(float64); msgType != float64(MessageTypeMarkdown) {
		t.Errorf("msg_type = %v, want 2", got.body["msg_type"])
	}
	if _, ok := got.body["content"]; ok {
		t.Errorf("content must be omitted when markdown is set, got %v", got.body["content"])
	}

	markdown, _ := got.body["markdown"].(map[string]any)
	if markdown["content"] != "## done" {
		t.Errorf("markdown.content = %v, want %q", markdown["content"], "## done")
	}

	keyboard, _ := got.body["keyboard"].(map[string]any)
	content, _ := keyboard["content"].(map[string]any)
	rows, _ := content["rows"].([]any)
	if len(rows) != 1 {
		t.Fatalf("keyboard rows = %v, want 1 row", content["rows"])
	}
	row, _ := rows[0].(map[string]any)
	buttons, _ := row["buttons"].([]any)
	button, _ := buttons[0].(map[string]any)
	action, _ := button["action"].(map[string]any)
	if action["type"] != float64(ButtonActionCommand) || action["data"] != "/signin" || action["enter"] != true {
		t.Errorf("button action = %v, want type 2, data %q, enter true", action, "/signin")
	}
}

func TestSendMessageWithoutAccessToken(t *testing.T) {
	client, got := newTestClient(t)
	client.SetAccessToken("")

	if _, err := client.SendPrivateMessage("USER_OPENID", SendPrivateMessageRequest{Content: "hello"}); err != nil {
		t.Fatalf("SendPrivateMessage() error = %v", err)
	}

	if got.auth != "" {
		t.Errorf("Authorization = %q, want empty header", got.auth)
	}
}

func TestQqBotClientLogsRequestsAtDebugLevel(t *testing.T) {
	var buf bytes.Buffer

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"sent-1","timestamp":"2026-07-21T10:30:00+08:00"}`))
	}))
	defer server.Close()

	client := NewQqBotClient()
	client.SetEndpoint(server.URL)
	client.SetAccessToken("test-token")
	client.SetLogger(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))

	if _, err := client.SendPrivateMessage("USER1", SendPrivateMessageRequest{Content: "hello"}); err != nil {
		t.Fatalf("SendPrivateMessage() error = %v", err)
	}

	logged := buf.String()
	for _, want := range []string{"qq bot request", "POST", "/v2/users/USER1/messages", "hello", "sent-1"} {
		if !strings.Contains(logged, want) {
			t.Errorf("debug log does not contain %q:\n%s", want, logged)
		}
	}
}

func TestQqBotClientLogsNothingAtInfoLevel(t *testing.T) {
	var buf bytes.Buffer

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"url":"wss://example.com/websocket"}`))
	}))
	defer server.Close()

	client := NewQqBotClient()
	client.SetEndpoint(server.URL)
	client.SetLogger(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))

	if _, err := client.GetWebsocketEndpoint(); err != nil {
		t.Fatalf("GetWebsocketEndpoint() error = %v", err)
	}

	if logged := buf.String(); logged != "" {
		t.Errorf("info level logger got %q, want nothing", logged)
	}
}
