package goqqbot

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
)

// commandPrefix marks a message content as a command, e.g. "/ping".
const commandPrefix = "/"

// mentionPrefix and mentionSuffix wrap an @ mention in the message content,
// e.g. "<@2E7C50B9742B9A199486CEE20243EDEF>".
const (
	mentionPrefix = "<@"
	mentionSuffix = ">"
)

// MuxHandler handles one routed event. Errors cannot be reported back because
// one gateway event may fan out to several handlers; log them instead.
type MuxHandler func(ctx *MuxContext)

// MuxContext is what every Mux handler receives.
type MuxContext struct {
	// Event is the raw gateway event, always set.
	Event *Event
	// MessageEvent is the parsed payload of a message create event, nil for
	// every other event type.
	MessageEvent *MessageEvent
	// Params holds the command arguments keyed from "1", e.g. "/command a b c"
	// yields {"1": "a", "2": "b", "3": "c"}. Nil when the content is not a command.
	Params map[string]string
	// Client is the HTTP client of the bot, nil when the mux is used standalone.
	// Reply uses it.
	Client *QqBotClient
}

// Reply sends content back to the conversation the event came from and uses the
// event id as msg_id, so the message is a passive reply: valid for 60 minutes
// in private chat and 5 minutes in group chat.
func (ctx *MuxContext) Reply(content string) error {
	if ctx.Client == nil {
		return errors.New("mux: no client, register the handlers on a bot")
	}

	message := ctx.MessageEvent
	if message == nil {
		return errors.New("mux: the event is not a message")
	}
	if message.ID == "" {
		return errors.New("mux: the message event has no id")
	}

	switch {
	case message.GroupOpenID != "":
		_, err := ctx.Client.SendGroupMessage(message.GroupOpenID, SendGroupMessageRequest{
			MsgType: MessageTypeText,
			Content: content,
			MsgID:   message.ID,
			MsgSeq:  1,
		})

		return err
	case message.Author.UserOpenID != "":
		_, err := ctx.Client.SendPrivateMessage(message.Author.UserOpenID, SendPrivateMessageRequest{
			MsgType: MessageTypeText,
			Content: content,
			MsgID:   message.ID,
			MsgSeq:  1,
		})

		return err
	default:
		return errors.New("mux: the message event has no openid")
	}
}

// Mux routes gateway events to handlers split by concern, so one bot can host
// several features side by side.
//
// Events are dispatched in this order: handlers registered with On for the
// event type, then OnGroupMessage or OnPrivateMessage for message create events,
// then OnCommand handlers when the message content is a command.
type Mux struct {
	// Logger receives decode errors. nil discards them.
	Logger *slog.Logger

	mu                     sync.RWMutex
	client                 *QqBotClient
	eventHandlers          map[string][]MuxHandler
	groupMessageHandlers   []MuxHandler
	privateMessageHandlers []MuxHandler
	commandHandlers        map[string][]MuxHandler
}

// NewMux creates an empty mux.
func NewMux() *Mux {
	return &Mux{
		eventHandlers:   make(map[string][]MuxHandler),
		commandHandlers: make(map[string][]MuxHandler),
	}
}

// SetClient installs the client handed to every handler as MuxContext.Client.
// NewBot calls it, so handlers registered before the bot exists can reply.
func (m *Mux) SetClient(client *QqBotClient) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.client = client
}

// On registers a handler for one event type, e.g. EventGroupMessageCreate.
// Handlers run in registration order.
func (m *Mux) On(eventType string, handler MuxHandler) {
	if handler == nil {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.eventHandlers[eventType] = append(m.eventHandlers[eventType], handler)
}

// OnGroupMessage registers a handler for group chat messages, i.e. both
// EventGroupMessageCreate and EventGroupAtMessageCreate.
func (m *Mux) OnGroupMessage(handler MuxHandler) {
	if handler == nil {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.groupMessageHandlers = append(m.groupMessageHandlers, handler)
}

// OnPrivateMessage registers a handler for private chat messages, i.e.
// EventC2CMessageCreate.
func (m *Mux) OnPrivateMessage(handler MuxHandler) {
	if handler == nil {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.privateMessageHandlers = append(m.privateMessageHandlers, handler)
}

// OnCommand registers a handler for "/commandName" messages. The command name
// is matched exactly and a leading "/" is ignored, so both "ping" and "/ping"
// register the same command.
func (m *Mux) OnCommand(commandName string, handler MuxHandler) {
	if handler == nil {
		return
	}

	commandName = strings.TrimPrefix(strings.TrimSpace(commandName), commandPrefix)
	if commandName == "" {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.commandHandlers[commandName] = append(m.commandHandlers[commandName], handler)
}

// EventHandler adapts the mux to a gateway session:
//
//	session := goqqbot.NewWsSession(client, config, mux.EventHandler())
//
// It never returns an error, so a failing handler cannot stop the session.
func (m *Mux) EventHandler() EventHandler {
	return func(event *Event) error {
		m.Dispatch(event)

		return nil
	}
}

// Dispatch routes one event to the registered handlers. It is called by the
// EventHandler returned from EventHandler. Every received event is also logged
// at debug level, so setting a debug logger shows the full gateway traffic.
func (m *Mux) Dispatch(event *Event) {
	logger := m.log()
	if logger.Enabled(context.Background(), slog.LevelDebug) {
		logger.Debug("event received",
			"type", event.Type,
			"id", event.ID,
			"seq", event.Seq,
			"data", string(event.Data),
		)
	}

	ctx := &MuxContext{Event: event, Client: m.clientOf()}

	if isMessageCreateEvent(event.Type) {
		var message MessageEvent
		if err := json.Unmarshal(event.Data, &message); err != nil {
			logger.Error("decode message event", "type", event.Type, "err", err)
		} else {
			ctx.MessageEvent = &message
		}
	}

	// Params are parsed up front so message and command handlers can read them too.
	var commandName string
	if ctx.MessageEvent != nil {
		commandName, ctx.Params = parseCommand(ctx.MessageEvent.Content, ctx.MessageEvent.selfOpenIDs())
	}

	for _, handler := range m.eventHandlerList(event.Type) {
		handler(ctx)
	}

	if ctx.MessageEvent == nil {
		return
	}

	switch {
	case isGroupMessageEvent(event.Type):
		for _, handler := range m.groupMessageHandlerList() {
			handler(ctx)
		}
	case isPrivateMessageEvent(event.Type):
		for _, handler := range m.privateMessageHandlerList() {
			handler(ctx)
		}
	}

	if commandName == "" {
		return
	}

	for _, handler := range m.commandHandlerList(commandName) {
		handler(ctx)
	}
}

// parseCommand splits a message content like "/command a b c" into the command
// name and its 1-based parameters, e.g. {"1": "a", "2": "b", "3": "c"}.
// The name is empty when the content is not a command. Arguments are whitespace
// separated; leading and repeated spaces are ignored.
//
// A leading mention of the bot itself is dropped first, so
// "<@2E7C50B9742B9A199486CEE20243EDEF> /开播at我" is parsed as the command
// "开播at我". selfOpenIDs is the list of mention openids that refer to the bot;
// a leading mention of somebody else leaves the content untouched.
func parseCommand(content string, selfOpenIDs []string) (string, map[string]string) {
	fields := strings.Fields(trimSelfMention(content, selfOpenIDs))
	if len(fields) == 0 {
		return "", nil
	}
	if !strings.HasPrefix(fields[0], commandPrefix) {
		return "", nil
	}

	name := strings.TrimPrefix(fields[0], commandPrefix)
	if name == "" {
		return "", nil
	}

	params := make(map[string]string, len(fields)-1)
	for i, param := range fields[1:] {
		params[strconv.Itoa(i+1)] = param
	}

	return name, params
}

// trimSelfMention removes one leading "<@openid>" mention when it refers to the
// bot itself, and returns the content unchanged otherwise.
func trimSelfMention(content string, selfOpenIDs []string) string {
	if len(selfOpenIDs) == 0 {
		return content
	}

	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, mentionPrefix) {
		return content
	}

	end := strings.Index(trimmed, mentionSuffix)
	if end < 0 {
		return content
	}

	mentioned := trimmed[len(mentionPrefix):end]
	for _, selfOpenID := range selfOpenIDs {
		if mentioned == selfOpenID {
			return trimmed[end+len(mentionSuffix):]
		}
	}

	return content
}

// clientOf returns the client installed with SetClient.
func (m *Mux) clientOf() *QqBotClient {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.client
}

// eventHandlerList copies the handlers of one event type, so handlers may
// register more handlers without deadlocking.
func (m *Mux) eventHandlerList(eventType string) []MuxHandler {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return append([]MuxHandler(nil), m.eventHandlers[eventType]...)
}

// groupMessageHandlerList copies the OnGroupMessage handlers.
func (m *Mux) groupMessageHandlerList() []MuxHandler {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return append([]MuxHandler(nil), m.groupMessageHandlers...)
}

// privateMessageHandlerList copies the OnPrivateMessage handlers.
func (m *Mux) privateMessageHandlerList() []MuxHandler {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return append([]MuxHandler(nil), m.privateMessageHandlers...)
}

// commandHandlerList copies the handlers of one command.
func (m *Mux) commandHandlerList(commandName string) []MuxHandler {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return append([]MuxHandler(nil), m.commandHandlers[commandName]...)
}

func (m *Mux) log() *slog.Logger {
	if m.Logger != nil {
		return m.Logger
	}

	return slog.New(slog.DiscardHandler)
}
