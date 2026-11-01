// Command ping is the smallest useful bot: it replies "pong" to every "ping"
// message, in private chat and in group chat.
//
// Usage:
//
//	export QQ_BOT_APP_ID=<your app id>
//	export QQ_BOT_CLIENT_SECRET=<your app secret>
//	go run ./example/ping
package main

import (
	"log/slog"
	"os"
	"strings"

	goqqbot "github.com/libsilverwolf/go-qq-bot"
)

const (
	// triggerWord is the message content that makes the bot answer.
	triggerWord = "ping"
	// replyContent is what the bot sends back.
	replyContent = "pong"
)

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

// newPingMux returns a mux that answers "pong" to every "ping" message, in
// private chat and in group chat. MessageEvent is never nil inside handlers.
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

		if err := ctx.Reply(replyContent); err != nil {
			slog.Error("send pong", "err", err)
		}
	}

	mux.OnPrivateMessage(reply)
	mux.OnGroupMessage(reply)

	mux.OnCommand("开播at我", func(ctx *goqqbot.MuxContext) {
		ctx.Reply("hello world 命令测试喵")
	})

	return mux
}

// isPing reports whether the message content asks for a pong.
// Group messages arrive with surrounding spaces, e.g. " ping ".
func isPing(content string) bool {
	return strings.EqualFold(strings.TrimSpace(content), triggerWord)
}
