# ping example

The smallest useful bot: it listens to QQ private and group messages and replies
`pong` to every message that says `ping`. It is built on the `Bot` component, so
all it does is register handlers on a `Mux`.

## Run

```bash
export QQ_BOT_APP_ID=<your app id>
export QQ_BOT_CLIENT_SECRET=<your app secret>
go run ./example/ping
```

`QQ_BOT_APP_ID` / `QQ_BOT_CLIENT_SECRET` come from the QQ Open Platform console.
Stop the bot with `Ctrl+C`.

## How it works

```go
mux := goqqbot.NewMux()
mux.OnMessage(func(ctx *goqqbot.MuxContext) {
	if !isPing(ctx.MessageEvent.Content) {
		return
	}
	_ = ctx.Reply("pong")
})

bot := goqqbot.NewBot(goqqbot.BotConfig{Mux: mux, AppID: appID, ClientSecret: clientSecret})
if err := bot.Run(); err != nil {
	log.Fatal(err)
}
```

`NewBot` creates the HTTP client and hands it to the mux, so handlers registered
before the bot exists can reply through `MuxContext.Reply`. `Run` then:

1. fetches an app access token and renews it before it expires,
2. opens the gateway session with `IntentGroupAndC2C`, which covers
   `C2C_MESSAGE_CREATE`, `GROUP_AT_MESSAGE_CREATE` and `GROUP_MESSAGE_CREATE`,
3. dispatches events through `mux.EventHandler()` until `Ctrl+C`.

`ctx.Reply` uses the event `id` as `msg_id`, so the answer is a passive reply:
valid for 60 minutes in private chat (4 replies) and 5 minutes in group chat
(5 replies). Replying from a handler needs no chat type switch — the mux picks
`SendPrivateMessage` or `SendGroupMessage` from the event.

## Test

```bash
go test ./example/ping
```

The tests dispatch events into the example mux wired to a `httptest` server, so
no bot credentials or network access are needed.
