package main

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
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

// sentMessage is one request the example bot made to the fake API.
type sentMessage struct {
	path     string
	msgType  int
	content  string
	markdown string
	msgID    string
}

// fakePng renders a small but valid PNG.
func fakePng(t *testing.T) []byte {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 0xFF, A: 0xFF})

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}

	return buf.Bytes()
}

// newPingMuxWithFakeServers wires the example mux to a fake image host and a
// fake bot API, and reports the messages the bot sent.
func newPingMuxWithFakeServers(t *testing.T) (*goqqbot.Mux, <-chan sentMessage, *[]map[string]any) {
	t.Helper()

	imageBytes := fakePng(t)

	// Random image host: the demo points imageSourceURL here.
	imageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(imageBytes)
	}))
	t.Cleanup(imageServer.Close)

	previousSource := imageSourceURL
	imageSourceURL = imageServer.URL
	t.Cleanup(func() { imageSourceURL = previousSource })

	sent := make(chan sentMessage, 8)
	prepares := &[]map[string]any{}

	var apiServer *httptest.Server
	apiServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.URL.Path == "/v2/media-images/prepare":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			*prepares = append(*prepares, body)

			_ = json.NewEncoder(w).Encode(goqqbot.PrepareImageUploadResponse{
				UploadID:     "upload-1",
				PresignedUrl: apiServer.URL + "/cos/upload",
				ExpiresIn:    3600,
			})
		case r.URL.Path == "/cos/upload":
			data, _ := io.ReadAll(r.Body)
			sum := md5.Sum(data)
			w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/v2/media-images/complete":
			var body struct {
				UploadID string `json:"upload_id"`
				MD5      string `json:"md5"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)

			_ = json.NewEncoder(w).Encode(goqqbot.MediaImage{
				ImageID: "img-1",
				Url:     "qqbot-media://image/v1/token",
				TTL:     7776000,
			})
		default:
			var body struct {
				MsgType  int    `json:"msg_type"`
				Content  string `json:"content"`
				MsgID    string `json:"msg_id"`
				Markdown struct {
					Content string `json:"content"`
				} `json:"markdown"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)

			sent <- sentMessage{
				path:     r.URL.Path,
				msgType:  body.MsgType,
				content:  body.Content,
				markdown: body.Markdown.Content,
				msgID:    body.MsgID,
			}

			_ = json.NewEncoder(w).Encode(goqqbot.SendMessageResponse{
				ID:        "sent-1",
				Timestamp: "2026-07-21T10:30:00+08:00",
			})
		}
	}))
	t.Cleanup(apiServer.Close)

	client := goqqbot.NewQqBotClient()
	client.SetEndpoint(apiServer.URL)
	client.SetAccessToken("test-token")

	mux := newPingMux()
	mux.SetClient(client)

	return mux, sent, prepares
}

// expectMessages collects count sent messages, failing when they are missing.
func expectMessages(t *testing.T, sent <-chan sentMessage, count int) []sentMessage {
	t.Helper()

	messages := make([]sentMessage, 0, count)
	for range count {
		select {
		case message := <-sent:
			messages = append(messages, message)
		case <-time.After(3 * time.Second):
			t.Fatalf("got %d of %d messages within 3s", len(messages), count)
		}
	}

	return messages
}

func TestPingRepliesWithOneMarkdownImage(t *testing.T) {
	mux, sent, prepares := newPingMuxWithFakeServers(t)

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

			messages := expectMessages(t, sent, 1)

			if messages[0].path != tc.path {
				t.Errorf("reply path = %q, want %q", messages[0].path, tc.path)
			}
			if messages[0].msgType != goqqbot.MessageTypeMarkdown {
				t.Errorf("reply msg_type = %d, want %d", messages[0].msgType, goqqbot.MessageTypeMarkdown)
			}
			want := `pong ![img](qqbot-media://image/v1/token)`
			if messages[0].markdown != want {
				t.Errorf("reply markdown = %q, want %q", messages[0].markdown, want)
			}
			if messages[0].msgID == "" {
				t.Error("reply has no msg_id, want a passive reply")
			}

			// Only one message per ping: nothing else may follow.
			select {
			case extra := <-sent:
				t.Errorf("unexpected second message: %+v", extra)
			case <-time.After(200 * time.Millisecond):
			}
		})
	}

	if len(*prepares) != 2 {
		t.Fatalf("prepare calls = %d, want 2", len(*prepares))
	}
	for _, prepare := range *prepares {
		if prepare["content_type"] != "image/png" {
			t.Errorf("prepare content_type = %v, want image/png", prepare["content_type"])
		}
		if prepare["file_name"] != "ping.png" {
			t.Errorf("prepare file_name = %v, want ping.png", prepare["file_name"])
		}
		if size, _ := prepare["file_size"].(float64); size == 0 {
			t.Error("prepare file_size = 0, want the downloaded image size")
		}
	}
}

func TestPingMuxIgnoresEverythingElse(t *testing.T) {
	mux, sent, prepares := newPingMuxWithFakeServers(t)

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
		t.Fatalf("unexpected message sent: %+v", got)
	case <-time.After(200 * time.Millisecond):
	}

	if len(*prepares) != 0 {
		t.Errorf("prepare calls = %d, want none", len(*prepares))
	}
}

func TestImageExtension(t *testing.T) {
	cases := map[string]string{
		"image/png":  ".png",
		"image/gif":  ".gif",
		"image/webp": ".webp",
		"image/jpeg": ".jpg",
		"":           ".jpg",
	}

	for contentType, want := range cases {
		if got := imageExtension(contentType); got != want {
			t.Errorf("imageExtension(%q) = %q, want %q", contentType, got, want)
		}
	}
}

func TestPingRepliesWithoutImageWhenDownloadFails(t *testing.T) {
	mux, sent, prepares := newPingMuxWithFakeServers(t)

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer failing.Close()

	// The bot API still works, only the image download fails.
	imageSourceURL = failing.URL

	mux.Dispatch(&goqqbot.Event{
		Type: goqqbot.EventC2CMessageCreate,
		Data: json.RawMessage(`{"id":"m1","content":"ping","author":{"user_openid":"USER1"}}`),
	})

	// A Markdown "pong" still goes out, only the image is missing.
	messages := expectMessages(t, sent, 1)

	if messages[0].msgType != goqqbot.MessageTypeMarkdown {
		t.Errorf("reply msg_type = %d, want %d", messages[0].msgType, goqqbot.MessageTypeMarkdown)
	}
	if messages[0].markdown != replyContent {
		t.Errorf("reply markdown = %q, want %q", messages[0].markdown, replyContent)
	}

	if len(*prepares) != 0 {
		t.Errorf("prepare calls = %d, want none when the download fails", len(*prepares))
	}
}
