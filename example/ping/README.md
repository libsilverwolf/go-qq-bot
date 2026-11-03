# ping example

A minimal bot built on `Bot` + `Mux`. Every `ping` message gets exactly one
Markdown reply:

```
pong ![img](qqbot-media://image/v1/<token>)
```

The image is downloaded from <https://picsum.photos/200/300> (a new random photo
per request), uploaded as bot material and referenced in that Markdown message.
It works in private chat and in group chat.

## Run

```bash
export QQ_BOT_APP_ID=<your app id>
export QQ_BOT_CLIENT_SECRET=<your app secret>
go run ./example/ping
```

`QQ_BOT_APP_ID` / `QQ_BOT_CLIENT_SECRET` come from the QQ Open Platform console.
Stop the bot with `Ctrl+C`. Logs are at debug level, so every gateway event and
every HTTP request is printed.

## How it works

```go
mux := goqqbot.NewMux()
mux.OnPrivateMessage(reply)
mux.OnGroupMessage(reply)

bot := goqqbot.NewBot(goqqbot.BotConfig{Mux: mux, AppID: appID, ClientSecret: clientSecret})
if err := bot.Run(); err != nil {
	log.Fatal(err)
}
```

`NewBot` creates the HTTP client and hands it to the mux, so handlers registered
before the bot exists can send through `MuxContext.Client`. `Run` then fetches the
access token, renews it, opens the gateway session with `IntentGroupAndC2C`, and
dispatches events through `mux.EventHandler()` until `Ctrl+C`.

The `reply` handler calls `replyPongWithImage`, which builds that single message:

1. `http.Get` the image from `imageSourceURL` and read its `Content-Type`;
2. `client.UploadImage(ctx, body, ImageUploadOptions{...})` streams those bytes
   through the material management flow: `prepare` → `PUT` presigned url →
   `complete`, returning a `qqbot-media://` reference;
3. send one `msg_type=2` message with `SendGroupMessage` / `SendPrivateMessage`.

`MuxContext.Reply` only sends plain text, so the Markdown message is built by hand
in `replyMarkdown`. It carries the event `id` as `msg_id`, so it is a passive
reply: valid for 60 minutes in private chat (4 replies) and 5 minutes in group
chat (5 replies).

If the download or the upload fails, the error is logged and a plain Markdown
`pong` is sent instead — the user always gets an answer and a broken image never
takes down the session.

## Tweaking

| What | Where |
| --- | --- |
| Trigger word / text | `triggerWord`, `replyContent` |
| Image source | `imageSourceURL` |
| Log level | `slog.SetLogLoggerLevel(slog.LevelDebug)` in `main` |

## Test

```bash
go test ./example/ping
```

The tests replace `imageSourceURL` with an `httptest` server and point the client
at a fake API (`prepare` / `PUT` / `complete` / send), so the whole flow runs
without credentials or network access:

- `TestPingRepliesWithOneMarkdownImage` — private and group: exactly one
  `msg_type=2` message containing `pong ![img](qqbot-media://...)`, and the
  prepare call carries `ping.png` + `image/png`
- `TestPingMuxIgnoresEverythingElse` — non-ping content, other events and broken
  payloads send nothing
- `TestPingRepliesWithoutImageWhenDownloadFails` — a failing image host still
  yields a plain Markdown `pong` and no upload
- `TestImageExtension`, `TestIsPing` — small unit checks
