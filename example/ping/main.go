// Command ping is the smallest useful bot: every "ping" message is answered with
// one Markdown message that contains the text and a random image, in private
// chat and in group chat.
//
// Usage:
//
//	export QQ_BOT_APP_ID=<your app id>
//	export QQ_BOT_CLIENT_SECRET=<your app secret>
//	go run ./example/ping
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"

	goqqbot "github.com/libsilverwolf/go-qq-bot"
)

const (
	// triggerWord is the message content that makes the bot answer.
	triggerWord = "ping"
	// replyContent is the text part of the Markdown reply.
	replyContent = "pong"
	// defaultImageSourceURL returns a random image on every request.
	defaultImageSourceURL = "https://picsum.photos/200/300"
)

// imageSourceURL is where the demo downloads its random image from. It is a
// variable so tests can point it at a local server.
var imageSourceURL = defaultImageSourceURL

func main() {
	// Show every event the gateway pushes, not just the bot lifecycle.
	slog.SetLogLoggerLevel(slog.LevelDebug)

	bot := goqqbot.NewBot(goqqbot.BotConfig{
		Mux:          newPingMux(),
		AppID:        os.Getenv("QQ_BOT_APP_ID"),
		ClientSecret: os.Getenv("QQ_BOT_CLIENT_SECRET"),
	})
	bot.Logger = slog.Default()

	if err := bot.Run(); err != nil {
		slog.Error("ping bot stopped", "err", err)
		os.Exit(1)
	}
}

// newPingMux returns a mux that answers every "ping" with one Markdown message
// holding the text "pong" and a random image. MessageEvent is never nil inside
// handlers.
func newPingMux() *goqqbot.Mux {
	mux := goqqbot.NewMux()

	reply := func(ctx *goqqbot.MuxContext) {
		if !isPing(ctx.MessageEvent.Content) {
			return
		}

		slog.Info("ping received",
			"group_openid", ctx.MessageEvent.GroupOpenID,
			"member_openid", ctx.MessageEvent.Author.MemberOpenID,
			"user_openid", ctx.MessageEvent.Author.UserOpenID,
		)

		replyPongWithImage(ctx)
	}

	mux.OnPrivateMessage(reply)
	mux.OnGroupMessage(reply)

	return mux
}

// replyPongWithImage downloads a random image, uploads it as bot material and
// replies with a single Markdown message:
//
//	pong ![img](qqbot-media://image/v1/<token>)
//
// The upload exercises the whole material management flow: download -> prepare
// -> PUT to the presigned url -> complete.
func replyPongWithImage(ctx *goqqbot.MuxContext) {
	// Mux handlers get no context, so a fresh one is used here.
	runCtx := context.Background()

	markdown := replyContent

	body, fileName, contentType, err := fetchRandomImage(runCtx)
	if err != nil {
		slog.Error("download random image", "err", err)
	}
	if err == nil {
		defer body.Close()

		image, uploadErr := ctx.Client.UploadImage(runCtx, body, goqqbot.ImageUploadOptions{
			FileName:    fileName,
			ContentType: contentType,
		})
		if uploadErr != nil {
			slog.Error("upload random image", "err", uploadErr)
		} else {
			slog.Info("image uploaded", "image_id", image.ImageID, "lifetime", image.Lifetime())
			markdown = fmt.Sprintf("%s ![img](%s)", replyContent, image.Url)
		}
	}

	// A failure still answers "pong", so the user is never left without a reply.
	if err := replyMarkdown(ctx, markdown); err != nil {
		slog.Error("send reply", "err", err)
	}
}

// fetchRandomImage returns the image bytes plus the name and content type the
// upload needs, so the reader can be streamed straight into UploadImage.
func fetchRandomImage(ctx context.Context) (io.ReadCloser, string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageSourceURL, nil)
	if err != nil {
		return nil, "", "", fmt.Errorf("build image request: %w", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, "", "", fmt.Errorf("download image: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()

		return nil, "", "", fmt.Errorf("download image: unexpected status %d", resp.StatusCode)
	}

	contentType := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if contentType == "" {
		contentType = "image/jpeg"
	}

	return resp.Body, "ping" + imageExtension(contentType), contentType, nil
}

// imageExtension maps the accepted image content types to a file extension.
func imageExtension(contentType string) string {
	switch contentType {
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ".jpg"
	}
}

// replyMarkdown sends one Markdown message back to the conversation of the
// event. MuxContext.Reply only sends plain text, so the request is built here.
func replyMarkdown(ctx *goqqbot.MuxContext, content string) error {
	message := ctx.MessageEvent
	if message == nil {
		return errors.New("no message event")
	}

	markdown := &goqqbot.MessageMarkdown{Content: content}

	if message.GroupOpenID != "" {
		_, err := ctx.Client.SendGroupMessage(message.GroupOpenID, goqqbot.SendGroupMessageRequest{
			MsgType:  goqqbot.MessageTypeMarkdown,
			Markdown: markdown,
			MsgID:    message.ID,
			MsgSeq:   1,
		})

		return err
	}

	_, err := ctx.Client.SendPrivateMessage(message.Author.UserOpenID, goqqbot.SendPrivateMessageRequest{
		MsgType:  goqqbot.MessageTypeMarkdown,
		Markdown: markdown,
		MsgID:    message.ID,
		MsgSeq:   1,
	})

	return err
}

// isPing reports whether the message content asks for a pong.
// Group messages arrive with surrounding spaces, e.g. " ping ".
func isPing(content string) bool {
	return strings.EqualFold(strings.TrimSpace(content), triggerWord)
}
