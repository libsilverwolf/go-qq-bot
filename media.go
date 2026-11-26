package goqqbot

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxImageSize is the largest image the platform accepts, 10MB.
	MaxImageSize = 10 << 20
	// DefaultImageTTL is assumed when the platform does not report how long an
	// uploaded image stays usable.
	DefaultImageTTL = 10 * time.Minute
)

// imageExtensions maps the accepted MIME types to the file extensions they
// allow; the platform rejects a file whose extension does not match.
var imageExtensions = map[string][]string{
	"image/png":  {".png"},
	"image/jpeg": {".jpg", ".jpeg"},
	"image/gif":  {".gif"},
	"image/webp": {".webp"},
}

// ImageUploadOptions describes the image passed to UploadImage.
type ImageUploadOptions struct {
	// FileName is the name reported to the platform, e.g. "kline.png".
	// Its extension must match ContentType, and it is derived from the content
	// type when empty.
	FileName string
	// ContentType is one of image/png, image/jpeg, image/gif or image/webp.
	// When empty it is derived from FileName, or sniffed from the bytes.
	ContentType string
}

// MediaImage is an image stored by the platform, usable in Markdown messages as
// ![alt #widthpx #heightpx](<Url>).
//
// The reference uses a sliding window: every message that references it pushes
// the expiry back, and it dies after 90 unused days.
// https://bot.q.qq.com/wiki/develop/api-v2/server-inter/message/material-management.html
type MediaImage struct {
	ImageID    string `json:"image_id"`
	Url        string `json:"url"`           // qqbot-media://image/v1/<token>
	TTL        int64  `json:"ttl,omitempty"` // sliding window in seconds, from complete
	PreviewUrl string `json:"preview_url,omitempty"`
	FileName   string `json:"file_name,omitempty"` // from list
	CreatedAt  int64  `json:"created_at,omitempty"`
	ExpiresAt  int64  `json:"expires_at,omitempty"` // unix seconds, from list
}

// Lifetime returns how long the image reference stays usable, falling back to
// DefaultImageTTL when the platform did not report it.
func (img *MediaImage) Lifetime() time.Duration {
	if img.TTL > 0 {
		return time.Duration(img.TTL) * time.Second
	}
	if img.ExpiresAt > 0 && img.CreatedAt > 0 && img.ExpiresAt > img.CreatedAt {
		return time.Duration(img.ExpiresAt-img.CreatedAt) * time.Second
	}

	return DefaultImageTTL
}

// PrepareImageUploadRequest is the body of POST /v2/media-images/prepare.
type PrepareImageUploadRequest struct {
	FileName    string `json:"file_name"`    // with extension, e.g. kline.png
	FileSize    int64  `json:"file_size"`    // bytes
	ContentType string `json:"content_type"` // image/png, image/jpeg, image/gif, image/webp
	MD5         string `json:"md5"`          // 32 hex characters
	SHA1        string `json:"sha1"`         // 40 hex characters
}

// PrepareImageUploadResponse registers an upload task and hands out the URL the
// bytes are PUT to.
type PrepareImageUploadResponse struct {
	UploadID     string `json:"upload_id"`     // valid for 4 hours
	PresignedUrl string `json:"presigned_url"` // PUT the image binary here
	ExpiresIn    int64  `json:"expires_in"`    // presigned URL lifetime in seconds
}

// CompleteImageUploadRequest is the body of POST /v2/media-images/complete.
type CompleteImageUploadRequest struct {
	UploadID string `json:"upload_id"`
	MD5      string `json:"md5"` // ETag returned by the upload, 32 hex characters
}

// decodePlatformInt64 turns a JSON number or a JSON string holding a number into
// int64. The platform is not consistent here: the docs declare total as uint64
// while the API answers "total":"0", so every numeric field of the material APIs
// is decoded leniently.
func decodePlatformInt64(raw json.RawMessage) (int64, error) {
	value := strings.TrimSpace(string(raw))
	if value == "" || value == "null" {
		return 0, nil
	}

	value = strings.Trim(value, `"`)
	if value == "" {
		return 0, nil
	}

	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("media: decode int64 from %q: %w", value, err)
	}

	return parsed, nil
}

// mediaImageJSON is MediaImage with its numeric fields left raw, because they
// may arrive as numbers or as quoted numbers.
type mediaImageJSON struct {
	ImageID    string          `json:"image_id"`
	Url        string          `json:"url"`
	TTL        json.RawMessage `json:"ttl"`
	PreviewUrl string          `json:"preview_url"`
	FileName   string          `json:"file_name"`
	CreatedAt  json.RawMessage `json:"created_at"`
	ExpiresAt  json.RawMessage `json:"expires_at"`
}

// UnmarshalJSON accepts ttl, created_at and expires_at as numbers or as quoted
// numbers.
func (img *MediaImage) UnmarshalJSON(data []byte) error {
	var raw mediaImageJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	var err error
	if img.TTL, err = decodePlatformInt64(raw.TTL); err != nil {
		return err
	}
	if img.CreatedAt, err = decodePlatformInt64(raw.CreatedAt); err != nil {
		return err
	}
	if img.ExpiresAt, err = decodePlatformInt64(raw.ExpiresAt); err != nil {
		return err
	}

	img.ImageID = raw.ImageID
	img.Url = raw.Url
	img.PreviewUrl = raw.PreviewUrl
	img.FileName = raw.FileName

	return nil
}

// ListMediaImagesResponse is the result of GET /v2/media-images.
type ListMediaImagesResponse struct {
	Images     []MediaImage `json:"images"`
	NextCursor string       `json:"next_cursor"` // empty on the last page
	Total      int64        `json:"total"`
}

// UnmarshalJSON accepts total as a number or as a quoted number, because the
// platform answers "total":"0" while the docs declare uint64.
func (r *ListMediaImagesResponse) UnmarshalJSON(data []byte) error {
	var raw struct {
		Images     []MediaImage    `json:"images"`
		NextCursor string          `json:"next_cursor"`
		Total      json.RawMessage `json:"total"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	total, err := decodePlatformInt64(raw.Total)
	if err != nil {
		return err
	}

	r.Images = raw.Images
	r.NextCursor = raw.NextCursor
	r.Total = total

	return nil
}

// PrepareImageUpload registers an image upload, the first step of the
// prepare/put/complete flow. UploadImage runs the whole flow for you.
// https://bot.q.qq.com/wiki/develop/api-v2/server-inter/message/material-management.html
func (c *QqBotClient) PrepareImageUpload(ctx context.Context, req PrepareImageUploadRequest) (*PrepareImageUploadResponse, error) {
	var resp PrepareImageUploadResponse
	if err := c.requestContext(ctx, "/v2/media-images/prepare", req, http.MethodPost, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// CompleteImageUpload finishes an upload and returns the markdown reference.
func (c *QqBotClient) CompleteImageUpload(ctx context.Context, req CompleteImageUploadRequest) (*MediaImage, error) {
	var resp MediaImage
	if err := c.requestContext(ctx, "/v2/media-images/complete", req, http.MethodPost, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// ListMediaImages lists the images that are still valid, newest first. Pass the
// previous NextCursor to page; an empty cursor asks for the first page.
func (c *QqBotClient) ListMediaImages(ctx context.Context, cursor string) (*ListMediaImagesResponse, error) {
	path := "/v2/media-images"
	if cursor != "" {
		path += "?cursor=" + url.QueryEscape(cursor)
	}

	var resp ListMediaImagesResponse
	if err := c.requestContext(ctx, path, nil, http.MethodGet, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// DeleteMediaImage removes an image and frees its quota slot. The reference
// stops working for new messages, already sent messages keep their copy.
func (c *QqBotClient) DeleteMediaImage(ctx context.Context, imageID string) error {
	if imageID == "" {
		return errors.New("media: image id must not be empty")
	}

	path := "/v2/media-images/" + url.PathEscape(imageID) + "/delete"

	return c.requestContext(ctx, path, nil, http.MethodDelete, nil)
}

// UploadImage uploads one image read from reader and returns its markdown
// reference. It runs the whole flow: prepare, PUT the bytes to the presigned
// URL, complete.
//
// The bytes are buffered in memory, because the prepare step needs the size and
// both md5 and sha1 of the content; images are limited to MaxImageSize (10MB).
// The lifetime of the reference is reported by MediaImage.TTL, or
// DefaultImageTTL (10 minutes) when the platform does not report one.
//
// Reference: https://bot.q.qq.com/wiki/develop/api-v2/server-inter/message/material-management.html
func (c *QqBotClient) UploadImage(ctx context.Context, reader io.Reader, options ImageUploadOptions) (*MediaImage, error) {
	if reader == nil {
		return nil, errors.New("media: reader must not be nil")
	}

	data, err := io.ReadAll(io.LimitReader(reader, MaxImageSize+1))
	if err != nil {
		return nil, fmt.Errorf("media: read image: %w", err)
	}
	if len(data) == 0 {
		return nil, errors.New("media: image is empty")
	}
	if len(data) > MaxImageSize {
		return nil, fmt.Errorf("media: image is larger than %d bytes", MaxImageSize)
	}

	fileName, contentType, err := imageFile(options, data)
	if err != nil {
		return nil, err
	}

	md5sum := md5.Sum(data)
	sha1sum := sha1.Sum(data)
	md5hex := hex.EncodeToString(md5sum[:])

	prepared, err := c.PrepareImageUpload(ctx, PrepareImageUploadRequest{
		FileName:    fileName,
		FileSize:    int64(len(data)),
		ContentType: contentType,
		MD5:         md5hex,
		SHA1:        hex.EncodeToString(sha1sum[:]),
	})
	if err != nil {
		return nil, fmt.Errorf("media: prepare upload: %w", err)
	}

	etag, err := putImage(ctx, prepared.PresignedUrl, contentType, data)
	if err != nil {
		return nil, err
	}

	// The ETag is the md5 of the uploaded object; fall back to the local digest
	// when the upload endpoint did not return one.
	uploadedMD5 := etag
	if uploadedMD5 == "" {
		uploadedMD5 = md5hex
	}

	image, err := c.CompleteImageUpload(ctx, CompleteImageUploadRequest{
		UploadID: prepared.UploadID,
		MD5:      uploadedMD5,
	})
	if err != nil {
		return nil, fmt.Errorf("media: complete upload: %w", err)
	}

	return image, nil
}

// imageFile resolves the file name and content type the platform expects, and
// rejects anything the platform would refuse with 40035001.
func imageFile(options ImageUploadOptions, data []byte) (string, string, error) {
	fileName := strings.TrimSpace(options.FileName)
	contentType := strings.TrimSpace(options.ContentType)

	extension := strings.ToLower(filepath.Ext(fileName))
	if contentType == "" && extension != "" {
		contentType = mime.TypeByExtension(extension)
	}
	contentType = strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if contentType == "" {
		contentType = strings.ToLower(strings.Split(http.DetectContentType(data), ";")[0])
	}

	extensions, ok := imageExtensions[contentType]
	if !ok {
		return "", "", fmt.Errorf("media: unsupported content type %q, want image/png, image/jpeg, image/gif or image/webp", contentType)
	}

	if fileName == "" {
		fileName = "image" + extensions[0]
		extension = extensions[0]
	}

	matched := false
	for _, allowed := range extensions {
		if extension == allowed {
			matched = true

			break
		}
	}
	if !matched {
		return "", "", fmt.Errorf("media: file name %q must end with %s for content type %s",
			fileName, strings.Join(extensions, " or "), contentType)
	}

	return fileName, contentType, nil
}

// putImage uploads the bytes to the presigned URL. It is a storage call, so no
// bot credentials are attached, and the Content-Type must match the one declared
// by prepare.
func putImage(ctx context.Context, presignedURL, contentType string, data []byte) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, presignedURL, bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("media: build upload request: %w", err)
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("media: upload image: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))

		return "", fmt.Errorf("media: upload image: unexpected status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	return strings.Trim(strings.TrimSpace(resp.Header.Get("ETag")), `"`), nil
}
