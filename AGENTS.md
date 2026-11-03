# AGENTS.md

## Project Summary

A Go client library for the QQ Bot OpenAPI v2. The package (`goqqbot`) wraps the
official HTTP API at `https://api.sgroup.qq.com` and the WebSocket gateway, with
typed request/response models. Current surface: app access token, gateway URL,
sending private/group messages, a gateway session that identifies, sends
heartbeats and resumes after disconnects, an event mux for splitting features
apart, and a `Bot` that wires all of it into one runnable component.

## Tech Stack

- **Go 1.25** (per `go.mod` `go` directive).
- **Standard library**: `net/http`, `encoding/json`, `bytes`, `log/slog`.
  All logging is `log/slog`; a nil logger means silent unless documented
  otherwise (`QqBotClient` falls back to `slog.Default()`).
- **`github.com/gorilla/websocket`** — the only third-party dependency, used by
  `ws.go`. Do not add more dependencies without a concrete need.
- **QQ Bot OpenAPI v2** — OpenAPI base URL `https://api.sgroup.qq.com`, app
  access token URL `https://bots.qq.com/app/getAppAccessToken`, auth header
  `Authorization: QQBot <access_token>`, gateway identify token
  `QQBot <access_token>`.

## Project Structure

```
go-qq-bot/
├── bot.go          # Bot: BotConfig + token lifecycle + session + mux, Run()/RunContext()
├── client.go       # QqBotClient, request() helper, access token/gateway/message endpoints
├── message.go      # message request/response models (msg_type, markdown, keyboard, card, ...)
├── event.go        # message create event types and the parsed MessageEvent/MessageAuthor
├── media.go        # material management: prepare/PUT/complete image upload, list, delete
├── mux.go          # Mux: routes events to On/OnGroupMessage/OnPrivateMessage/OnCommand handlers
├── model.go        # GetAppAccessTokenRequest/Response, GetWebsocketEndpointResponse, GetGatewayBotResponse
├── ws.go           # WsSession: gateway opcodes, intents, identify/resume, heartbeat, dispatch
├── bot_test.go     # end-to-end bot test against a fake gateway, MuxContext.Reply tests
├── client_test.go  # httptest-based tests for the client and message endpoints
├── ws_test.go      # fake-gateway tests for identify, dispatch, resume and fatal close codes
├── mux_test.go     # command parsing and routing tests
├── media_test.go   # upload flow, input validation and list/delete tests
├── example/ping/   # runnable bot: replies "pong" to "ping" in private and group chats
├── go.mod          # module github.com/libsilverwolf/go-qq-bot
└── go.sum
```

- `client.go` holds the transport logic. All endpoints go through
  `QqBotClient.request(path, body, method, response)`, which marshals the body
  to JSON, sets `Content-Type`/`Authorization`, and decodes into `response`.
  A path starting with `http` is used as an absolute URL (the token endpoint).
  `requestContext(ctx, ...)` is the context-aware variant used by `media.go`.
- `QqBotClient` carries its own `endpoint`, `tokenEndpoint` and `accessToken`,
  all guarded by a mutex so a session can refresh its token while running.
  Configure them with `SetEndpoint(url)`, `SetTokenEndpoint(url)` (both default
  to the constants, mainly for tests), `SetAccessToken(token)` and
  `SetLogger(*slog.Logger)`; every request is traced at debug level, including
  method, url, status, body and response.
- `bot.go` is the entry point for downstream users: `NewBot(BotConfig{mux,
  appID, clientSecret})` fetches the access token, refreshes it before it
  expires, and runs the gateway with `mux.EventHandler()`. The platform returns a
  different `expires_in` on every call, so the next refresh is rescheduled from
  the lifetime just received (a minute before expiry); a failed refresh, or one
  that did not rotate the token, retries after a minute. `Run()` shuts down on
  SIGINT/SIGTERM, `RunContext(ctx)` takes a caller context. The bot logger is
  propagated to the mux when the mux has none.
- `ws.go` is the gateway client: `Run(ctx)` dials, reads hello, identifies (or
  resumes when a session id is still valid), heartbeats on the interval and
  reconnects with exponential backoff. Fatal close codes are returned instead of
  retried; `EventHandler` errors also stop the session. `Close()` stops it.
- `mux.go` is the routing layer for downstream bots: `NewMux()` then `On`,
  `OnGroupMessage` / `OnPrivateMessage` and `OnCommand` handlers, and hand
  `mux.EventHandler()` to `NewWsSession` or `NewBot`. Dispatch order is `On` →
  group/private message → `OnCommand`;
  handlers return nothing so one failing feature cannot stop the session.
  Commands are `/name arg1 arg2`, exposed as `MuxContext.Params{"1", "2", ...}`;
  a leading mention of the bot (`<@openid> /cmd`) is dropped by looking up the
  `mentions` entry with `is_you=true`.
  `MuxContext.Reply(content)` sends a passive reply with the injected client.
  `Dispatch` logs every received event (type/id/seq/data) at debug level; a nil
  `Logger` discards logs, `NewBot` fills it from `Bot.Logger`.
- `media.go` wraps 素材管理: `UploadImage(ctx, io.Reader, ImageUploadOptions)` runs
  prepare → PUT to the presigned URL → complete and returns a `qqbot-media://`
  reference; `ListMediaImages` / `DeleteMediaImage` manage the quota. The reader
  is buffered because prepare needs size, md5 and sha1; images are capped at
  `MaxImageSize` (10MB) and the lifetime falls back to `DefaultImageTTL`
  (10 minutes) when the platform reports none.
- `event.go` parses message create payloads; `MuxContext.MessageEvent` is set for
  private, group-at and group messages, nil for other events.
- `example/ping` is the reference usage: env credentials, token refresh,
  `IntentGroupAndC2C` session, and passive replies built from the event `id`.
- `model.go` and `message.go` hold JSON structs; keep them next to the endpoints
  that use them and mirror the field names of the official docs.
- The package name is `goqqbot` even though the repository directory is
  `go-qq-bot`.

## Project Constraints

### Common

- **Never guess.** When a situation is ambiguous, ask the user to confirm
  instead of acting on assumptions. Example: the user asks you to read
  `AGENTS.md`, but the folder only contains `AGENT.md` — verify with the
  user before proceeding.
- **English only in code.** To keep behavior consistent across different
  LLMs, all comments and descriptions in code MUST be written in English.
- **Read nested guides.** Attempt to read the `AGENTS.md` in every directory
  you work on.

### DAO Layer Design

- **Singular model names.** Name model files in singular form
  (e.g. `book.go`, not `books.go`).
- **Shared database singleton.** Design and implement a connection-reusable
  database singleton and share it across the entire app.
- **Free functions over structs/classes (Go / Rust / Node.js).** Do NOT
  implement data-access actions inside a struct or class. Write standalone
  functions that take the connection as an explicit argument, e.g.:

  ```go
  func get_book(db: DbConnection, book_id: int) { ... }
  ```

## Common Commands

```bash
go build ./...     # compile the package and the example
go vet ./...       # static checks
go test ./...      # run tests; client_test.go/ws_test.go use httptest with SetEndpoint
gofmt -l .         # list files that need formatting; use `gofmt -w .` to apply
go mod tidy        # keep go.mod/go.sum in sync
go run ./example/ping  # run the example bot, needs QQ_BOT_APP_ID/QQ_BOT_CLIENT_SECRET
```
