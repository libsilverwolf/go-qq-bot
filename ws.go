package goqqbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Gateway opcodes.
// https://bot.q.qq.com/wiki/develop/api-v2/dev-prepare/interface-framework/event-emit.html
const (
	OpDispatch       = 0  // receive: the gateway pushes an event
	OpHeartbeat      = 1  // send: keep the session alive
	OpIdentify       = 2  // send: authenticate and start a session
	OpResume         = 6  // send: restore a previous session
	OpReconnect      = 7  // receive: the gateway asks the client to reconnect
	OpInvalidSession = 9  // receive: identify or resume was rejected
	OpHello          = 10 // receive: first message, carries the heartbeat interval
	OpHeartbeatAck   = 11 // receive: heartbeat accepted
)

// Event intents, or-ed together into WsConfig.Intents.
const (
	IntentGuilds                = 1 << 0
	IntentGuildMembers          = 1 << 1
	IntentGuildMessages         = 1 << 9
	IntentGuildMessageReactions = 1 << 10
	IntentDirectMessage         = 1 << 12
	IntentGroupAndC2C           = 1 << 25
	IntentInteraction           = 1 << 26
	IntentMessageAudit          = 1 << 27
	IntentForums                = 1 << 28
	IntentAudioAction           = 1 << 29
	IntentPublicGuildMessages   = 1 << 30
)

// Event types dispatched by the gateway that this package handles itself.
const (
	eventReady   = "READY"
	eventResumed = "RESUMED"
)

const (
	wsHandshakeTimeout = 15 * time.Second
	wsHelloTimeout     = 15 * time.Second
	wsInitialBackoff   = time.Second
	wsMaxBackoff       = time.Minute
)

// WsPayload is the envelope of every gateway message.
// Data is kept raw because d is a different object per opcode and event.
type WsPayload struct {
	ID   string          `json:"id,omitempty"`
	Op   int             `json:"op"`
	Data json.RawMessage `json:"d"`
	Seq  int64           `json:"s,omitempty"`
	Type string          `json:"t,omitempty"`
}

// WsReady is the payload of the READY event.
type WsReady struct {
	Version   int         `json:"version"`
	SessionID string      `json:"session_id"`
	User      WsReadyUser `json:"user"`
	Shard     [2]int      `json:"shard"`
}

// WsReadyUser is the bot account described by the READY event.
type WsReadyUser struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Bot      bool   `json:"bot"`
}

// wsOutbound is the envelope of every message the client sends.
type wsOutbound struct {
	Op   int `json:"op"`
	Data any `json:"d"` // nil is encoded as null, as the first heartbeat requires
}

// wsIdentifyData is the payload of the identify (op 2) message.
type wsIdentifyData struct {
	Token      string            `json:"token"` // formatted as "QQBot {AccessToken}"
	Intents    int               `json:"intents"`
	Shard      [2]int            `json:"shard"`
	Properties map[string]string `json:"properties,omitempty"`
}

// wsResumeData is the payload of the resume (op 6) message.
type wsResumeData struct {
	Token     string `json:"token"`
	SessionID string `json:"session_id"`
	Seq       int64  `json:"seq"`
}

// wsHelloData is the payload of the hello (op 10) message.
type wsHelloData struct {
	HeartbeatInterval int `json:"heartbeat_interval"` // milliseconds
}

// Event is a dispatched gateway event (op 0, t not READY/RESUMED).
type Event struct {
	ID   string          // unique id of the pushing message
	Type string          // event name, e.g. C2C_MESSAGE_CREATE
	Seq  int64           // sequence number used by resume
	Data json.RawMessage // event body, decode into the matching model
}

// EventHandler handles one dispatched event.
// Returning an error stops the session, and Run returns that error.
// The event sequence is recorded only after the handler returns successfully.
type EventHandler func(event *Event) error

// WsConfig configures one gateway connection.
type WsConfig struct {
	// Intents selects the subscribed event types, or-ing Intent* constants.
	Intents int
	// ShardID and ShardCount split events across connections, as [ShardID, ShardCount].
	// Zero values mean a single shard, i.e. [0, 1].
	ShardID    int
	ShardCount int
	// Properties is the identify properties block, informational only.
	// Defaults to the OS, browser and device of this library.
	Properties map[string]string
}

// shard returns the [ShardID, ShardCount] pair sent by identify.
func (c WsConfig) shard() [2]int {
	shardCount := c.ShardCount
	if shardCount < 1 {
		shardCount = 1
	}

	return [2]int{c.ShardID, shardCount}
}

// WsSession keeps one gateway connection alive.
//
// Run dials the gateway, authenticates with identify, sends heartbeats and
// reconnects with resume when the connection drops. Call Close to stop it.
type WsSession struct {
	client  *QqBotClient
	config  WsConfig
	handler EventHandler

	// Logger receives connection lifecycle logs. nil discards them.
	Logger *slog.Logger

	closed     atomic.Bool
	pendingAck atomic.Bool

	mu        sync.Mutex
	conn      *websocket.Conn
	sessionID string
	seq       int64
}

// NewWsSession creates a gateway session. Nothing connects until Run is called.
func NewWsSession(client *QqBotClient, config WsConfig, handler EventHandler) *WsSession {
	return &WsSession{
		client:  client,
		config:  config,
		handler: handler,
	}
}

// SessionID returns the session id of the current connection, empty before READY.
func (s *WsSession) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.sessionID
}

// Seq returns the sequence number of the last handled event, 0 before READY.
func (s *WsSession) Seq() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.seq
}

// Run connects to the gateway and dispatches events until ctx is cancelled or
// the session is closed with Close. Transient failures are retried with resume,
// fatal ones are returned.
// https://bot.q.qq.com/wiki/develop/api-v2/dev-prepare/interface-framework/event-emit.html
func (s *WsSession) Run(ctx context.Context) error {
	backoff := wsInitialBackoff

	for {
		if s.closed.Load() {
			return nil
		}

		established, err := s.connect(ctx)

		if s.closed.Load() {
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}

		var fatal *fatalGatewayError
		if errors.As(err, &fatal) {
			return fatal.err
		}
		if established {
			backoff = wsInitialBackoff
		}

		s.log().Warn("gateway connection lost, reconnecting", "err", err, "backoff", backoff)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}

		if backoff < wsMaxBackoff {
			backoff *= 2
			if backoff > wsMaxBackoff {
				backoff = wsMaxBackoff
			}
		}
	}
}

// Close stops the session, making Run return nil.
func (s *WsSession) Close() error {
	s.closed.Store(true)

	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()

	if conn == nil {
		return nil
	}

	return conn.Close()
}

// connect dials the gateway, authenticates, and reads messages until the
// connection fails. established reports whether READY or RESUMED was received.
func (s *WsSession) connect(ctx context.Context) (established bool, err error) {
	gateway, err := s.client.GetWebsocketEndpoint()
	if err != nil {
		return false, fmt.Errorf("get gateway url: %w", err)
	}
	if gateway.Url == "" {
		return false, errors.New("get gateway url: empty url")
	}

	dialer := websocket.Dialer{HandshakeTimeout: wsHandshakeTimeout}
	conn, _, err := dialer.DialContext(ctx, gateway.Url, nil)
	if err != nil {
		return false, fmt.Errorf("dial gateway: %w", err)
	}

	s.setConn(conn)
	s.pendingAck.Store(false)
	defer func() {
		s.setConn(nil)
		_ = conn.Close()
	}()

	// Closing the connection on cancellation unblocks the read loop below.
	stopWatcher := make(chan struct{})
	defer close(stopWatcher)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stopWatcher:
		}
	}()

	interval, err := s.readHello(conn)
	if err != nil {
		return false, fmt.Errorf("read hello: %w", err)
	}

	if err := s.authenticate(); err != nil {
		return false, err
	}

	heartbeatCtx, stopHeartbeat := context.WithCancel(ctx)
	defer stopHeartbeat()
	go s.heartbeatLoop(heartbeatCtx, interval)

	for {
		payload, err := readPayload(conn)
		if err != nil {
			if s.closed.Load() {
				return established, err
			}

			return established, s.classifyClose(err)
		}

		switch payload.Op {
		case OpDispatch:
			if err := s.dispatch(payload); err != nil {
				return established, err
			}
			if payload.Type == eventReady || payload.Type == eventResumed {
				established = true
			}
		case OpHeartbeatAck:
			s.pendingAck.Store(false)
		case OpReconnect:
			return established, errors.New("gateway requested reconnect")
		case OpInvalidSession:
			s.invalidateSession()

			return established, errors.New("gateway rejected the session")
		case OpHello:
			// The gateway repeats hello on some reconnect paths, nothing to do.
		default:
			s.log().Debug("ignored gateway opcode", "op", payload.Op)
		}
	}
}

// authenticate sends identify, or resume when a session is still valid.
func (s *WsSession) authenticate() error {
	token := s.token()
	if token == "" {
		return &fatalGatewayError{errors.New("access token is empty, call SetAccessToken first")}
	}

	if sessionID := s.SessionID(); sessionID != "" {
		return s.writeJSON(wsOutbound{
			Op:   OpResume,
			Data: wsResumeData{Token: token, SessionID: sessionID, Seq: s.Seq()},
		})
	}

	properties := s.config.Properties
	if len(properties) == 0 {
		properties = map[string]string{
			"$os":      runtime.GOOS,
			"$browser": "go-qq-bot",
			"$device":  "go-qq-bot",
		}
	}

	return s.writeJSON(wsOutbound{
		Op: OpIdentify,
		Data: wsIdentifyData{
			Token:      token,
			Intents:    s.config.Intents,
			Shard:      s.config.shard(),
			Properties: properties,
		},
	})
}

// dispatch handles one op 0 message.
func (s *WsSession) dispatch(payload *WsPayload) error {
	switch payload.Type {
	case eventReady:
		var ready WsReady
		if err := json.Unmarshal(payload.Data, &ready); err != nil {
			return &fatalGatewayError{fmt.Errorf("decode ready payload: %w", err)}
		}

		s.mu.Lock()
		s.sessionID = ready.SessionID
		s.seq = payload.Seq
		s.mu.Unlock()

		s.log().Info("gateway session ready",
			"session_id", ready.SessionID,
			"bot_id", ready.User.ID,
			"bot_username", ready.User.Username,
			"shard", ready.Shard,
		)

		return nil
	case eventResumed:
		s.setSeq(payload.Seq)
		s.log().Info("gateway session resumed", "session_id", s.SessionID())

		return nil
	}

	if s.handler != nil {
		event := &Event{ID: payload.ID, Type: payload.Type, Seq: payload.Seq, Data: payload.Data}
		if err := s.handler(event); err != nil {
			return &fatalGatewayError{fmt.Errorf("handle %s event: %w", payload.Type, err)}
		}
	}

	s.setSeq(payload.Seq)

	return nil
}

// heartbeatLoop sends op 1 every interval and reconnects when the previous
// heartbeat was not acknowledged.
func (s *WsSession) heartbeatLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.pendingAck.Load() {
				s.log().Warn("gateway did not acknowledge the last heartbeat, reconnecting")
				s.closeConn()

				return
			}

			var data any // the first heartbeat carries null
			if seq := s.Seq(); seq > 0 {
				data = seq
			}

			s.pendingAck.Store(true)
			if err := s.writeJSON(wsOutbound{Op: OpHeartbeat, Data: data}); err != nil {
				s.log().Warn("send gateway heartbeat", "err", err)
				s.closeConn()

				return
			}
		}
	}
}

// readHello reads the first message of a connection, which must be op 10.
func (s *WsSession) readHello(conn *websocket.Conn) (time.Duration, error) {
	if err := conn.SetReadDeadline(time.Now().Add(wsHelloTimeout)); err != nil {
		return 0, err
	}

	payload, err := readPayload(conn)
	if err != nil {
		return 0, err
	}
	if payload.Op != OpHello {
		return 0, fmt.Errorf("unexpected opcode %d, want hello (%d)", payload.Op, OpHello)
	}

	var hello wsHelloData
	if err := json.Unmarshal(payload.Data, &hello); err != nil {
		return 0, fmt.Errorf("decode hello payload: %w", err)
	}
	if hello.HeartbeatInterval <= 0 {
		return 0, fmt.Errorf("invalid heartbeat interval %d", hello.HeartbeatInterval)
	}

	return time.Duration(hello.HeartbeatInterval) * time.Millisecond, conn.SetReadDeadline(time.Time{})
}

// readPayload reads one gateway message.
func readPayload(conn *websocket.Conn) (*WsPayload, error) {
	_, message, err := conn.ReadMessage()
	if err != nil {
		return nil, err
	}

	var payload WsPayload
	if err := json.Unmarshal(message, &payload); err != nil {
		return nil, fmt.Errorf("decode gateway message: %w", err)
	}

	return &payload, nil
}

// writeJSON marshals and sends one message to the gateway.
func (s *WsSession) writeJSON(payload wsOutbound) error {
	message, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode gateway message: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.conn == nil {
		return errors.New("gateway connection is closed")
	}

	return s.conn.WriteMessage(websocket.TextMessage, message)
}

// classifyClose maps a closed connection to the retry rules of the docs.
// https://bot.q.qq.com/wiki/develop/api-v2/dev-prepare/interface-framework/event-emit.html
func (s *WsSession) classifyClose(err error) error {
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) {
		return err
	}

	code := closeErr.Code
	s.log().Warn("gateway closed the connection", "code", code, "reason", closeErr.Text)

	switch {
	case code == 4914 || code == 4915:
		return &fatalGatewayError{fmt.Errorf("gateway refused the connection with code %d: %s", code, closeErr.Text)}
	case code == 4001 || code == 4002 || (code >= 4010 && code <= 4014):
		return &fatalGatewayError{fmt.Errorf("gateway closed the connection with code %d: %s", code, closeErr.Text)}
	case code == 4006 || code == 4007, code >= 4900 && code <= 4913:
		// The session cannot be resumed, identify again on the next connection.
		s.invalidateSession()
	}

	return fmt.Errorf("gateway closed the connection with code %d: %s", code, closeErr.Text)
}

// token formats the access token the way identify and resume expect it.
func (s *WsSession) token() string {
	if s.client == nil {
		return ""
	}

	if token := s.client.token(); token != "" {
		return "QQBot " + token
	}

	return ""
}

// invalidateSession forces the next connection to identify instead of resume.
func (s *WsSession) invalidateSession() {
	s.mu.Lock()
	s.sessionID = ""
	s.seq = 0
	s.mu.Unlock()
}

func (s *WsSession) setSeq(seq int64) {
	if seq <= 0 {
		return
	}

	s.mu.Lock()
	s.seq = seq
	s.mu.Unlock()
}

func (s *WsSession) setConn(conn *websocket.Conn) {
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
}

// closeConn closes the current connection to force a reconnect.
func (s *WsSession) closeConn() {
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()

	if conn != nil {
		_ = conn.Close()
	}
}

func (s *WsSession) log() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}

	return slog.New(slog.DiscardHandler)
}

// fatalGatewayError marks an error that must stop the session, not reconnect.
type fatalGatewayError struct {
	err error
}

func (e *fatalGatewayError) Error() string { return e.err.Error() }

func (e *fatalGatewayError) Unwrap() error { return e.err }
