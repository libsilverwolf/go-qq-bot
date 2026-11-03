# go-qq-bot

一个面向 **QQ 机器人 OpenAPI v2** 的 Go 客户端库（包名 `goqqbot`），封装了官方 HTTP 接口与
WebSocket 网关，并提供事件路由（`Mux`）和开箱即用的机器人组件（`Bot`）。

QQ 官方 SDK 的能力边界由平台决定，本库只做「可用、可扩展、依赖少」这三件事：

- 依赖只有标准库 + `gorilla/websocket`（网关），日志统一用 `log/slog`
- 单聊（C2C）与群聊消息的收发，不包含频道/子频道相关功能
- 与 docs 字段一一对应的强类型模型，出问题可以对着文档排查

## 特性

| 能力 | 说明 |
| --- | --- |
| 访问令牌 | `GetAppAccessToken`，`Bot` 会按每次返回的 `expires_in` 在过期前续期 |
| 发送消息 | 单聊 `SendPrivateMessage`、群聊 `SendGroupMessage`，支持文本 / Markdown / 内嵌键盘 / 富媒体 / 图文卡片 |
| 网关会话 | `WsSession`：Hello → Identify/Resume → 心跳 → 断线重连（指数退避）、按关闭码区分可否重试 |
| 事件路由 | `Mux`：`On` / `OnGroupMessage` / `OnPrivateMessage` / `OnCommand`，命令参数解析、被动回复 `ctx.Reply` |
| 素材管理 | `UploadImage`（prepare → PUT → complete）、`ListMediaImages`、`DeleteMediaImage`，用于 Markdown 图片引用 |
| 一体化 | `Bot`：`NewBot(BotConfig{...}).Run()` 一行跑起来，信号退出、token 续期都由它管 |

## 安装

```bash
go get github.com/libsilverwolf/go-qq-bot
```

要求 Go 1.25 及以上，导入路径 `github.com/libsilverwolf/go-qq-bot`，包名 `goqqbot`。

## 最小可运行示例

一个只会在收到 `ping` 时回复 `pong` 的机器人，完整代码就是下面这些：

```go
// main.go
package main

import (
	"log/slog"
	"os"
	"strings"

	goqqbot "github.com/libsilverwolf/go-qq-bot"
)

func main() {
	mux := goqqbot.NewMux()

	reply := func(ctx *goqqbot.MuxContext) {
		if !strings.EqualFold(strings.TrimSpace(ctx.MessageEvent.Content), "ping") {
			return
		}

		// Reply 自动判断单聊/群聊，并用事件 id 作为 msg_id 走被动回复。
		if err := ctx.Reply("pong"); err != nil {
			slog.Error("send pong", "err", err)
		}
	}

	// 群聊（含 @机器人）和私聊分别注册；要一套逻辑就复用同一个 handler。
	mux.OnGroupMessage(reply)
	mux.OnPrivateMessage(reply)

	bot := goqqbot.NewBot(goqqbot.BotConfig{
		Mux:          mux,
		AppID:        os.Getenv("QQ_BOT_APP_ID"),
		ClientSecret: os.Getenv("QQ_BOT_CLIENT_SECRET"),
	})
	bot.Logger = slog.Default()

	if err := bot.Run(); err != nil {
		slog.Error("bot stopped", "err", err)
		os.Exit(1)
	}
}
```

运行：

```bash
export QQ_BOT_APP_ID=<你的 AppID>
export QQ_BOT_CLIENT_SECRET=<你的 AppSecret>
go run .
```

仓库里的 [`example/ping`](example/ping) 就是这份代码（另外每次 `ping` 只回一条 Markdown：
`pong ![img](图片)`，演示 `UploadImage` 发图流程），可以直接 `go run ./example/ping`。

`Bot` 内部依次完成：

1. 用 AppID / AppSecret 换取 `access_token`，并按**每次返回的** `expires_in` 在过期前 1 分钟自动续期（平台每次给的有效期可能不同，刷新失败或 token 尚未轮换时 1 分钟后重试）；
2. 用 `IntentGroupAndC2C`（`1 << 25`）打开网关会话，订阅单聊与群聊事件；
3. 把网关事件交给 `mux.EventHandler()` 分发，直到收到 `Ctrl+C` / `SIGTERM`（此时 `Run` 返回 `nil`）。

## 路由：Mux

```go
mux := goqqbot.NewMux()

// 1. 指定事件类型，事件名直接用 t 字段的字符串
mux.On(goqqbot.EventGroupMessageCreate, func(ctx *goqqbot.MuxContext) {
	// ctx.Event 是原始事件，ctx.MessageEvent 仅在消息事件时非 nil
})

// 2a. 群聊消息：GROUP_MESSAGE_CREATE 与 GROUP_AT_MESSAGE_CREATE
mux.OnGroupMessage(func(ctx *goqqbot.MuxContext) {
	_ = ctx.Reply("收到群消息：" + ctx.MessageEvent.Content)
})

// 2b. 私聊消息：C2C_MESSAGE_CREATE
mux.OnPrivateMessage(func(ctx *goqqbot.MuxContext) {
	_ = ctx.Reply("收到私聊：" + ctx.MessageEvent.Content)
})

// 3. 命令：/开播 主播名
mux.OnCommand("开播", func(ctx *goqqbot.MuxContext) {
	// 群聊里用户 @机器人 后再发命令也生效：<@openid> /开播 name
	name := ctx.Params["1"]
	_ = ctx.Reply("开播：" + name)
})
```

- **分发顺序**：`On` → `OnGroupMessage` / `OnPrivateMessage` → `OnCommand`，同一 key 可注册多个 handler，按注册顺序执行。
- **群聊 / 私聊分开**：`OnGroupMessage` 收 `GROUP_MESSAGE_CREATE` 与 `GROUP_AT_MESSAGE_CREATE`，`OnPrivateMessage` 收 `C2C_MESSAGE_CREATE`；两边逻辑一样时复用同一个 handler 即可。
- **`Params`**：命令后面的参数按空格切分，key 从 `"1"` 开始。`/开播 主播 abc` → `{"1": "主播", "2": "abc"}`，非命令消息为 `nil`。
- **命令识别**：内容以 `/` 开头；命令名精确匹配（`/PING` 不等于 `ping`）。群聊里如果内容以「@机器人」开头（例如
  `<@2E7C50B9742B9A199486CEE20243EDEF> /开播 主播名`），会先查 `mentions` 里 `is_you=true` 的
  `member_openid`，命中就剥掉这个 at 再解析。
- **`ctx.Reply`**：用事件 `id` 作 `msg_id` 发送被动回复（单聊 60 分钟内 4 次、群聊 5 分钟内 5 次），单聊走
  `user_openid`、群聊走 `group_openid`。
- **错误处理**：handler 无返回值，单个功能出错不会中断会话，需要自己 `slog.Error` 记录。
- **调试**：把日志级别调到 `Debug` 就会打印每一条收到的事件（type / id / seq / 原始 data），`Bot` 会把
  `Bot.Logger` 传给没有单独设置 logger 的 `Mux`：

  ```go
  slog.SetLogLoggerLevel(slog.LevelDebug)
  ```

## 直接发消息

`MuxContext.Reply` 只发纯文本。需要 Markdown、键盘、富媒体时用 `Bot.Client()` 或自己创建的客户端：

```go
client := bot.Client()

_, err := client.SendGroupMessage(groupOpenID, goqqbot.SendGroupMessageRequest{
	MsgType: goqqbot.MessageTypeMarkdown,
	Markdown: &goqqbot.MessageMarkdown{
		Content: "## 今日签到\n\n获得 **50** 积分",
	},
	Keyboard: &goqqbot.Keyboard{Content: &goqqbot.KeyboardContent{
		Rows: []goqqbot.KeyboardRow{{Buttons: []goqqbot.KeyboardButton{{
			ID:         "signin",
			RenderData: &goqqbot.ButtonRenderData{Label: "签到", Style: 1},
			Action: &goqqbot.ButtonAction{
				Type:       goqqbot.ButtonActionCommand,
				Permission: &goqqbot.ButtonPermission{Type: goqqbot.ButtonPermissionEveryone},
				Data:       "/签到",
				Enter:      true,
			},
		}}}},
	}},
	MsgID:  event.ID, // 被动回复；主动消息留空
	MsgSeq: 1,        // 同一 msg_id 多次回复要递增，否则报 40054005
})
```

主动消息不需要 `MsgID`，但受平台频控限制（且用户可以在客户端关闭「允许主动推送」）。

## 上传图片素材（Markdown 引用）

图片可以预先上传到平台，拿到 `qqbot-media://` 引用后写进 Markdown，不依赖公网图床。
`UploadImage` 用 `io.Reader` 读入文件，内部跑完 `prepare` → `PUT` 预签名地址 → `complete` 三步：

```go
file, err := os.Open("kline.png")
if err != nil {
	return err
}
defer file.Close()

image, err := bot.Client().UploadImage(ctx, file, goqqbot.ImageUploadOptions{
	FileName: "kline.png", // 扩展名需与内容类型一致；留空则按内容类型推断
})
if err != nil {
	return err
}

_, err = bot.Client().SendGroupMessage(groupOpenID, goqqbot.SendGroupMessageRequest{
	MsgType: goqqbot.MessageTypeMarkdown,
	Markdown: &goqqbot.MessageMarkdown{
		Content: "![分时K线 #800px #400px](" + image.Url + ")",
	},
	MsgID:  eventID,
	MsgSeq: 1,
})
```

- 参数都是 struct：`ImageUploadOptions`、`PrepareImageUploadRequest`、`CompleteImageUploadRequest`
- `io.Reader` 直接丢给 `UploadImage` 即可，内部会缓冲（prepare 需要 size / md5 / sha1）；
  [`example/ping`](example/ping) 就是「下载图片 → 上传 → Markdown 引用」的完整可运行示例
- 限制：单张 ≤ 10MB（`MaxImageSize`），仅 `png` / `jpeg` / `gif` / `webp`，单机器人默认 100 张
- 有效期：平台按「每次被引用后顺延 90 天」滑动过期，`image.Lifetime()` 读取平台返回的 `ttl`；
  平台没返回时回退到 `DefaultImageTTL`（10 分钟）
- `ListMediaImages(ctx, cursor)` 分页查有效图片，`DeleteMediaImage(ctx, imageID)` 释放配额

## 不使用 Bot，自己组装

需要自定义生命周期时，可以直接用 `QqBotClient` + `WsSession`：

```go
client := goqqbot.NewQqBotClient()

resp, err := client.GetAppAccessToken(appID, appSecret)
if err != nil {
	return err
}
client.SetAccessToken(resp.AccessToken)

session := goqqbot.NewWsSession(client, goqqbot.WsConfig{
	Intents:    goqqbot.IntentGroupAndC2C,
	ShardID:    0, // 默认 [0, 1]，无需分片
	ShardCount: 1,
}, mux.EventHandler())
session.Logger = slog.Default()

return session.Run(ctx) // ctx 取消即退出
```

`WsSession` 的行为：

- 连接后等 Hello，按 `heartbeat_interval` 发心跳；上一次心跳没收到 ACK 视为僵尸连接，主动重连；
- 断线自动重连，有 `session_id` 时走 `Resume` 补发遗漏事件，否则重新 `Identify`；
- 关闭码按官方文档分类：`4001/4002/4010-4014/4914/4915` 直接返回错误不再重试，
  `4006/4007/4900-4913` 丢弃会话重新鉴权，`4008/4009` 保留会话继续 Resume。

## 事件与 Intents

`WsConfig.Intents` 决定网关推哪些事件，按位或组合：

| 常量 | 位 | 事件 |
| --- | --- | --- |
| `IntentGuilds` | `1 << 0` | `GUILD_*`、`CHANNEL_*` |
| `IntentGuildMembers` | `1 << 1` | `GUILD_MEMBER_*` |
| `IntentGuildMessages` | `1 << 9` | 私域频道消息 |
| `IntentGroupAndC2C` | `1 << 25` | `C2C_MESSAGE_CREATE`、`GROUP_AT_MESSAGE_CREATE`、`GROUP_MESSAGE_CREATE` 等 |
| `IntentInteraction` | `1 << 26` | `INTERACTION_CREATE` |
| `IntentPublicGuildMessages` | `1 << 30` | 公域频道 `AT_MESSAGE_CREATE` |

上表只列了常用项，完整的 `Intent*` 位定义见 `ws.go`。常用的消息事件常量：
`EventC2CMessageCreate`、`EventGroupAtMessageCreate`、`EventGroupMessageCreate`。

`MessageEvent` 是三种消息事件的公共结构：单聊填 `Author.UserOpenID`，群聊填 `GroupOpenID` +
`Author.MemberOpenID`；`Mentions` 是本次消息 @ 到的用户列表。其他事件用 `ctx.Event.Data`
（`json.RawMessage`）自行解析。

## 可调配置

`Bot`（`NewBot` 之后、`Run` 之前设置）：

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `Intents` | `IntentGroupAndC2C` | 订阅的事件 |
| `Logger` | 静默 | `*slog.Logger`，同时传给 Mux 与会话 |
| `Endpoint` | `https://api.sgroup.qq.com` | 接口地址，测试用 |
| `TokenEndpoint` | `https://bots.qq.com/app/getAppAccessToken` | 取 token 的地址，测试用 |

`QqBotClient` 的 `SetEndpoint` / `SetTokenEndpoint` / `SetAccessToken` / `SetLogger` 都是并发安全的，可以在运行中刷新。
客户端在 **debug** 等级打印每个请求（method / url / status / body / response）；`Bot` 会把 `Bot.Logger` 传给客户端。

## 测试

```bash
go build ./...   # 编译库与示例
go vet ./...     # 静态检查
go test ./...    # 全部用例，使用 httptest 假网关与假接口，无需真实凭据
gofmt -l .       # 检查格式
```

## 注意事项

- **被动回复有时效**：单聊 60 分钟 / 4 次，群聊 5 分钟 / 5 次，超时返回 `40034005`。
- **消息去重**：同一 `msg_id` + `msg_seq` 重复发送会失败（`40054005`），多次回复请递增 `MsgSeq`。
- **富媒体**：`msg_type=7` 需要先上传文件拿 `file_info`（分片上传 / 整文件上传接口），本库暂未实现；
  已实现的是 Markdown 图片素材（`UploadImage`）。
- **Markdown**：`msg_type=2` 时 `content` 必须为空，两者互斥。
- **频道功能**：未实现（子频道消息、频道私信等），如需可基于 `client.request` 扩展。

## 目录结构

```
go-qq-bot/
├── bot.go       # Bot：凭据 + token 续期 + 会话 + mux
├── client.go    # QqBotClient：HTTP 请求与各接口
├── mux.go       # Mux：事件 / 消息 / 命令路由
├── event.go     # 消息事件模型
├── message.go   # 发消息请求与响应模型（文本、Markdown、键盘、卡片…）
├── model.go     # token、网关等通用请求响应
├── ws.go        # WsSession：网关连接、心跳、Resume、事件分发
└── example/ping # 最小可运行示例
```
