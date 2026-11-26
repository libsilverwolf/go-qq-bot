package goqqbot

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestUploadImageRunsPreparePutComplete(t *testing.T) {
	image := []byte("\x89PNG\r\n\x1a\n not really a png, but the platform only checks the header")

	var (
		prepare        map[string]any
		prepareAuth    string
		putBody        []byte
		putContentType string
		putAuth        string
		complete       map[string]any
	)

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/media-images/prepare":
			prepareAuth = r.Header.Get("Authorization")
			_ = json.NewDecoder(r.Body).Decode(&prepare)
			_ = json.NewEncoder(w).Encode(PrepareImageUploadResponse{
				UploadID:     "upload-1",
				PresignedUrl: server.URL + "/cos/image",
				ExpiresIn:    3600,
			})
		case "/cos/image":
			if r.Method != http.MethodPut {
				t.Errorf("storage method = %s, want PUT", r.Method)
			}
			putContentType = r.Header.Get("Content-Type")
			putAuth = r.Header.Get("Authorization")
			putBody, _ = io.ReadAll(r.Body)
			sum := md5.Sum(putBody)
			// The storage returns the md5 as a quoted ETag.
			w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
			w.WriteHeader(http.StatusOK)
		case "/v2/media-images/complete":
			_ = json.NewDecoder(r.Body).Decode(&complete)
			_ = json.NewEncoder(w).Encode(MediaImage{
				ImageID: "img-1",
				Url:     "qqbot-media://image/v1/token",
				TTL:     7776000,
			})
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
	}))
	defer server.Close()

	client := NewQqBotClient()
	client.SetEndpoint(server.URL)
	client.SetAccessToken("test-token")

	got, err := client.UploadImage(context.Background(), bytes.NewReader(image), ImageUploadOptions{FileName: "kline.png"})
	if err != nil {
		t.Fatalf("UploadImage() error = %v", err)
	}

	md5sum := md5.Sum(image)
	sha1sum := sha1.Sum(image)

	if prepareAuth != "QQBot test-token" {
		t.Errorf("prepare Authorization = %q, want %q", prepareAuth, "QQBot test-token")
	}
	if prepare["file_name"] != "kline.png" {
		t.Errorf("prepare file_name = %v, want kline.png", prepare["file_name"])
	}
	if size, _ := prepare["file_size"].(float64); int(size) != len(image) {
		t.Errorf("prepare file_size = %v, want %d", prepare["file_size"], len(image))
	}
	if prepare["content_type"] != "image/png" {
		t.Errorf("prepare content_type = %v, want image/png", prepare["content_type"])
	}
	if prepare["md5"] != hex.EncodeToString(md5sum[:]) {
		t.Errorf("prepare md5 = %v, want %s", prepare["md5"], hex.EncodeToString(md5sum[:]))
	}
	if prepare["sha1"] != hex.EncodeToString(sha1sum[:]) {
		t.Errorf("prepare sha1 = %v, want %s", prepare["sha1"], hex.EncodeToString(sha1sum[:]))
	}

	if putContentType != "image/png" {
		t.Errorf("upload Content-Type = %q, want image/png", putContentType)
	}
	if !bytes.Equal(putBody, image) {
		t.Errorf("upload body = %d bytes, want the image bytes", len(putBody))
	}
	if putAuth != "" {
		t.Errorf("upload Authorization = %q, want no credentials on the storage call", putAuth)
	}

	// The quoted ETag must reach complete as a bare md5.
	if complete["upload_id"] != "upload-1" {
		t.Errorf("complete upload_id = %v, want upload-1", complete["upload_id"])
	}
	if complete["md5"] != hex.EncodeToString(md5sum[:]) {
		t.Errorf("complete md5 = %v, want %s", complete["md5"], hex.EncodeToString(md5sum[:]))
	}

	if got.ImageID != "img-1" {
		t.Errorf("image id = %q, want img-1", got.ImageID)
	}
	if !strings.HasPrefix(got.Url, "qqbot-media://image/v1/") {
		t.Errorf("image url = %q, want a qqbot-media reference", got.Url)
	}
	if got.Lifetime() != 90*24*time.Hour {
		t.Errorf("Lifetime() = %v, want 90 days", got.Lifetime())
	}
}

func TestUploadImageContentTypeFromFileName(t *testing.T) {
	cases := []struct {
		fileName string
		want     string
	}{
		{fileName: "photo.jpeg", want: "image/jpeg"},
		{fileName: "photo.JPG", want: "image/jpeg"},
		{fileName: "anim.gif", want: "image/gif"},
		{fileName: "pic.webp", want: "image/webp"},
	}

	for _, tc := range cases {
		t.Run(tc.fileName, func(t *testing.T) {
			var prepare map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v2/media-images/prepare":
					_ = json.NewDecoder(r.Body).Decode(&prepare)
					_ = json.NewEncoder(w).Encode(PrepareImageUploadResponse{UploadID: "u", PresignedUrl: "", ExpiresIn: 1})
				}
			}))
			defer server.Close()

			client := NewQqBotClient()
			client.SetEndpoint(server.URL)
			client.SetAccessToken("test-token")

			// The empty presigned url fails the PUT, which is fine: the content
			// type sent to prepare is what this test checks.
			_, _ = client.UploadImage(context.Background(), strings.NewReader("bytes"), ImageUploadOptions{FileName: tc.fileName})

			if prepare["content_type"] != tc.want {
				t.Errorf("prepare content_type = %v, want %s", prepare["content_type"], tc.want)
			}
		})
	}
}

func TestUploadImageRejectsBadInput(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client := NewQqBotClient()
	client.SetEndpoint(server.URL)
	client.SetAccessToken("test-token")

	oversized := make([]byte, MaxImageSize+1)

	cases := []struct {
		name    string
		reader  io.Reader
		options ImageUploadOptions
		want    string
	}{
		{name: "nil reader", reader: nil, options: ImageUploadOptions{FileName: "kline.png"}, want: "must not be nil"},
		{name: "empty image", reader: strings.NewReader(""), options: ImageUploadOptions{FileName: "kline.png"}, want: "empty"},
		{name: "too large", reader: bytes.NewReader(oversized), options: ImageUploadOptions{FileName: "kline.png"}, want: "larger than"},
		{name: "unsupported type", reader: strings.NewReader("data"), options: ImageUploadOptions{FileName: "notes.txt"}, want: "unsupported content type"},
		{name: "extension mismatch", reader: strings.NewReader("data"), options: ImageUploadOptions{FileName: "kline.jpg", ContentType: "image/png"}, want: "must end with"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := client.UploadImage(context.Background(), tc.reader, tc.options)
			if err == nil {
				t.Fatal("UploadImage() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("UploadImage() error = %v, want it to contain %q", err, tc.want)
			}
		})
	}

	if requests != 0 {
		t.Errorf("made %d requests, want none before validation passes", requests)
	}
}

func TestUploadImageSurfacesStorageFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/media-images/prepare" {
			_ = json.NewEncoder(w).Encode(PrepareImageUploadResponse{
				UploadID:     "upload-1",
				PresignedUrl: "http://" + r.Host + "/cos/image",
				ExpiresIn:    3600,
			})

			return
		}

		http.Error(w, "signature mismatch", http.StatusForbidden)
	}))
	defer server.Close()

	client := NewQqBotClient()
	client.SetEndpoint(server.URL)
	client.SetAccessToken("test-token")

	_, err := client.UploadImage(context.Background(), strings.NewReader("data"), ImageUploadOptions{FileName: "kline.png"})
	if err == nil {
		t.Fatal("UploadImage() error = nil, want a storage error")
	}
	if !strings.Contains(err.Error(), "403") {
		t.Errorf("UploadImage() error = %v, want it to mention status 403", err)
	}
}

func TestListAndDeleteMediaImages(t *testing.T) {
	var (
		listPath   string
		deletePath string
		deleteAuth string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v2/media-images":
			listPath = r.URL.RequestURI()
			_ = json.NewEncoder(w).Encode(ListMediaImagesResponse{
				Images: []MediaImage{{
					ImageID:   "img-1",
					Url:       "qqbot-media://image/v1/token",
					FileName:  "kline.png",
					CreatedAt: 1792051409,
					ExpiresAt: 1792656210,
				}},
				NextCursor: "next",
				Total:      1,
			})
		case strings.HasPrefix(r.URL.Path, "/v2/media-images/") && strings.HasSuffix(r.URL.Path, "/delete"):
			if r.Method != http.MethodDelete {
				t.Errorf("delete method = %s, want DELETE", r.Method)
			}
			deletePath = r.URL.Path
			deleteAuth = r.Header.Get("Authorization")
			_ = json.NewEncoder(w).Encode(map[string]any{})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	client := NewQqBotClient()
	client.SetEndpoint(server.URL)
	client.SetAccessToken("test-token")

	page, err := client.ListMediaImages(context.Background(), "cursor value")
	if err != nil {
		t.Fatalf("ListMediaImages() error = %v", err)
	}
	if !strings.Contains(listPath, "cursor=cursor+value") && !strings.Contains(listPath, "cursor=cursor%20value") {
		t.Errorf("list URI = %q, want the cursor query parameter", listPath)
	}
	if len(page.Images) != 1 || page.Images[0].ImageID != "img-1" {
		t.Errorf("images = %+v, want img-1", page.Images)
	}
	if page.NextCursor != "next" || page.Total != 1 {
		t.Errorf("page = %+v, want next_cursor next and total 1", page)
	}

	if err := client.DeleteMediaImage(context.Background(), "img-1"); err != nil {
		t.Fatalf("DeleteMediaImage() error = %v", err)
	}
	if deletePath != "/v2/media-images/img-1/delete" {
		t.Errorf("delete path = %q, want /v2/media-images/img-1/delete", deletePath)
	}
	if deleteAuth != "QQBot test-token" {
		t.Errorf("delete Authorization = %q, want %q", deleteAuth, "QQBot test-token")
	}

	if err := client.DeleteMediaImage(context.Background(), ""); err == nil {
		t.Error("DeleteMediaImage(\"\") error = nil, want an error")
	}
}

func TestMediaImageLifetime(t *testing.T) {
	cases := []struct {
		name  string
		image MediaImage
		want  time.Duration
	}{
		{name: "ttl from complete", image: MediaImage{TTL: 7776000}, want: 90 * 24 * time.Hour},
		{name: "expiry from list", image: MediaImage{CreatedAt: 100, ExpiresAt: 700}, want: 600 * time.Second},
		{name: "unknown", image: MediaImage{}, want: DefaultImageTTL},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.image.Lifetime(); got != tc.want {
				t.Errorf("Lifetime() = %v, want %v", got, tc.want)
			}
		})
	}

	if DefaultImageTTL != 10*time.Minute {
		t.Errorf("DefaultImageTTL = %v, want 10m", DefaultImageTTL)
	}
}

func TestListMediaImagesResponseDecodesQuotedNumbers(t *testing.T) {
	// The platform answers total as a quoted number and mixes quoted and plain
	// numbers for the per image timestamps.
	const body = `{
		"total": "2",
		"next_cursor": "cursor-1",
		"images": [
			{
				"image_id": "1",
				"url": "qqbot-media://image/v1/a",
				"file_name": "a.png",
				"created_at": "1792051409",
				"expires_at": "1792656210"
			},
			{
				"image_id": "2",
				"url": "qqbot-media://image/v1/b",
				"created_at": 1792051409,
				"expires_at": 1799656210,
				"ttl": "7776000"
			}
		]
	}`

	var resp ListMediaImagesResponse
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatalf("decode list response: %v", err)
	}

	if resp.Total != 2 {
		t.Errorf("Total = %d, want 2", resp.Total)
	}
	if resp.NextCursor != "cursor-1" {
		t.Errorf("NextCursor = %q, want cursor-1", resp.NextCursor)
	}
	if len(resp.Images) != 2 {
		t.Fatalf("len(Images) = %d, want 2", len(resp.Images))
	}

	first := resp.Images[0]
	if first.CreatedAt != 1792051409 {
		t.Errorf("Images[0].CreatedAt = %d, want 1792051409", first.CreatedAt)
	}
	if first.ExpiresAt != 1792656210 {
		t.Errorf("Images[0].ExpiresAt = %d, want 1792656210", first.ExpiresAt)
	}
	if want := time.Duration(1792656210-1792051409) * time.Second; first.Lifetime() != want {
		t.Errorf("Images[0].Lifetime() = %v, want %v", first.Lifetime(), want)
	}

	second := resp.Images[1]
	if second.TTL != 7776000 {
		t.Errorf("Images[1].TTL = %d, want 7776000", second.TTL)
	}
	if want := time.Duration(7776000) * time.Second; second.Lifetime() != want {
		t.Errorf("Images[1].Lifetime() = %v, want %v", second.Lifetime(), want)
	}
}

func TestListMediaImagesResponseRejectsBadNumbers(t *testing.T) {
	var resp ListMediaImagesResponse
	err := json.Unmarshal([]byte(`{"total":"abc","images":[]}`), &resp)
	if err == nil {
		t.Fatal("decode total \"abc\" = nil error, want a decode error")
	}
	if !strings.Contains(err.Error(), "abc") {
		t.Errorf("error = %v, want it to mention the offending value", err)
	}
}

func TestMediaImageDecodesCompleteResponse(t *testing.T) {
	const body = `{
		"image_id": "102083127_3f9a1c4b7d2e8065",
		"url": "qqbot-media://image/v1/token",
		"ttl": 7776000,
		"preview_url": "https://example.com/p.png"
	}`

	var img MediaImage
	if err := json.Unmarshal([]byte(body), &img); err != nil {
		t.Fatalf("decode media image: %v", err)
	}

	if img.ImageID != "102083127_3f9a1c4b7d2e8065" || img.TTL != 7776000 || img.PreviewUrl != "https://example.com/p.png" {
		t.Errorf("decoded image = %+v", img)
	}
	if want := time.Duration(7776000) * time.Second; img.Lifetime() != want {
		t.Errorf("Lifetime() = %v, want %v", img.Lifetime(), want)
	}
}
