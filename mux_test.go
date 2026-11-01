package goqqbot

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
)

// muxTestLogger discards mux logs.
func muxTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newTestEvent builds a gateway event carrying the given payload.
func newTestEvent(t *testing.T, eventType string, payload string) *Event {
	t.Helper()

	return &Event{Type: eventType, Seq: 1, Data: json.RawMessage(payload)}
}

func TestParseCommand(t *testing.T) {
	cases := []struct {
		content    string
		wantName   string
		wantParams map[string]string
	}{
		{content: "/ping", wantName: "ping", wantParams: map[string]string{}},
		{content: "  /ping  ", wantName: "ping", wantParams: map[string]string{}},
		{content: "/command a b c", wantName: "command", wantParams: map[string]string{"1": "a", "2": "b", "3": "c"}},
		{content: "/command   a    b  ", wantName: "command", wantParams: map[string]string{"1": "a", "2": "b"}},
		{content: "ping", wantName: "", wantParams: nil},
		{content: "ping /command", wantName: "", wantParams: nil},
		{content: "/", wantName: "", wantParams: nil},
		{content: "", wantName: "", wantParams: nil},
	}

	for _, tc := range cases {
		name, params := parseCommand(tc.content, nil)
		if name != tc.wantName {
			t.Errorf("parseCommand(%q) name = %q, want %q", tc.content, name, tc.wantName)
		}
		if len(params) != len(tc.wantParams) {
			t.Errorf("parseCommand(%q) params = %v, want %v", tc.content, params, tc.wantParams)

			continue
		}
		for key, want := range tc.wantParams {
			if params[key] != want {
				t.Errorf("parseCommand(%q) params[%q] = %q, want %q", tc.content, key, params[key], want)
			}
		}
	}
}

func TestMuxDispatchesInOrder(t *testing.T) {
	mux := NewMux()
	mux.Logger = muxTestLogger()

	var order []string
	mux.On(EventGroupMessageCreate, func(ctx *MuxContext) { order = append(order, "on") })
	mux.OnGroupMessage(func(ctx *MuxContext) { order = append(order, "message") })
	mux.OnCommand("greet", func(ctx *MuxContext) { order = append(order, "command") })

	event := newTestEvent(t, EventGroupMessageCreate, `{
		"id": "msg-1",
		"content": "/greet alice bob",
		"group_openid": "GROUP1",
		"message_type": 0,
		"author": {"id": "U1", "member_openid": "MEMBER1", "member_role": "member", "username": "alice", "bot": false}
	}`)

	if err := mux.EventHandler()(event); err != nil {
		t.Fatalf("EventHandler() error = %v, want nil", err)
	}

	want := []string{"on", "message", "command"}
	if len(order) != len(want) {
		t.Fatalf("handlers called = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("handler order = %v, want %v", order, want)
		}
	}
}

func TestMuxContextCarriesMessageEventAndParams(t *testing.T) {
	mux := NewMux()
	mux.Logger = muxTestLogger()

	var got *MuxContext
	mux.OnCommand("greet", func(ctx *MuxContext) { got = ctx })

	event := newTestEvent(t, EventGroupMessageCreate, `{
		"id": "msg-2",
		"content": " /greet alice bob ",
		"group_openid": "GROUP1",
		"message_type": 0,
		"timestamp": "2026-07-21T08:00:00+08:00",
		"author": {"id": "U1", "member_openid": "MEMBER1", "member_role": "member", "username": "alice", "bot": false}
	}`)
	mux.Dispatch(event)

	if got == nil {
		t.Fatal("command handler was not called")
	}
	if got.Event != event {
		t.Error("ctx.Event does not point at the dispatched event")
	}

	message := got.MessageEvent
	if message == nil {
		t.Fatal("ctx.MessageEvent = nil, want the parsed payload")
	}
	if message.ID != "msg-2" || message.GroupOpenID != "GROUP1" {
		t.Errorf("MessageEvent = %+v, want id msg-2 in group GROUP1", message)
	}
	if message.Author.MemberOpenID != "MEMBER1" || message.Author.Username != "alice" {
		t.Errorf("MessageEvent.Author = %+v, want member_openid MEMBER1 of alice", message.Author)
	}

	if len(got.Params) != 2 || got.Params["1"] != "alice" || got.Params["2"] != "bob" {
		t.Errorf("ctx.Params = %v, want map[1:alice 2:bob]", got.Params)
	}
}

func TestMuxCommandOnlyRunsForMatchingCommand(t *testing.T) {
	mux := NewMux()
	mux.Logger = muxTestLogger()

	called := 0
	mux.OnCommand("ping", func(ctx *MuxContext) { called++ })

	events := []*Event{
		newTestEvent(t, EventC2CMessageCreate, `{"id":"m1","content":"ping alice","author":{"user_openid":"U1"}}`),
		newTestEvent(t, EventC2CMessageCreate, `{"id":"m2","content":"/PING","author":{"user_openid":"U1"}}`),
		newTestEvent(t, EventC2CMessageCreate, `{"id":"m3","content":"/","author":{"user_openid":"U1"}}`),
		newTestEvent(t, EventC2CMessageCreate, `{"id":"m4","content":"/ping","author":{"user_openid":"U1"}}`),
		newTestEvent(t, EventC2CMessageCreate, `{"id":"m5","content":"/ping pong","author":{"user_openid":"U1"}}`),
	}

	for _, event := range events {
		mux.Dispatch(event)
	}

	// "/PING" is a different command because names are matched exactly,
	// "ping alice" is not a command, and the two "/ping" messages match.
	if called != 2 {
		t.Errorf("command handler called %d times, want 2", called)
	}
}

func TestMuxMessageHandlersSplitByChatType(t *testing.T) {
	mux := NewMux()
	mux.Logger = muxTestLogger()

	var groupCalls, privateCalls, eventCalls int
	mux.OnGroupMessage(func(ctx *MuxContext) {
		groupCalls++
		if ctx.MessageEvent == nil {
			t.Error("ctx.MessageEvent = nil in an OnGroupMessage handler")
		}
	})
	mux.OnPrivateMessage(func(ctx *MuxContext) {
		privateCalls++
		if ctx.MessageEvent == nil {
			t.Error("ctx.MessageEvent = nil in an OnPrivateMessage handler")
		}
	})
	mux.On("INTERACTION_CREATE", func(ctx *MuxContext) {
		eventCalls++
		if ctx.MessageEvent != nil {
			t.Error("ctx.MessageEvent is set for a non message event")
		}
	})

	mux.Dispatch(newTestEvent(t, "INTERACTION_CREATE", `{"id":"i1"}`))
	mux.Dispatch(newTestEvent(t, EventC2CMessageCreate, `{"id":"m1","content":"hi","author":{"user_openid":"U1"}}`))
	mux.Dispatch(newTestEvent(t, EventGroupAtMessageCreate, `{"id":"m2","content":"hi","group_openid":"G1","author":{"member_openid":"M1"}}`))
	mux.Dispatch(newTestEvent(t, EventGroupMessageCreate, `{"id":"m3","content":"hi","group_openid":"G1","author":{"member_openid":"M1"}}`))

	if privateCalls != 1 {
		t.Errorf("OnPrivateMessage called %d times, want 1", privateCalls)
	}
	if groupCalls != 2 {
		t.Errorf("OnGroupMessage called %d times, want 2", groupCalls)
	}
	if eventCalls != 1 {
		t.Errorf("On(INTERACTION_CREATE) called %d times, want 1", eventCalls)
	}
}

func TestMuxMultipleHandlersPerRegistration(t *testing.T) {
	mux := NewMux()
	mux.Logger = muxTestLogger()

	var calls []string
	mux.OnPrivateMessage(func(ctx *MuxContext) { calls = append(calls, "first") })
	mux.OnPrivateMessage(func(ctx *MuxContext) { calls = append(calls, "second") })
	mux.OnCommand("ping", func(ctx *MuxContext) { calls = append(calls, "cmd-1") })
	mux.OnCommand("ping", func(ctx *MuxContext) { calls = append(calls, "cmd-2") })

	mux.Dispatch(newTestEvent(t, EventC2CMessageCreate, `{"id":"m1","content":"/ping","author":{"user_openid":"U1"}}`))

	want := []string{"first", "second", "cmd-1", "cmd-2"}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("calls = %v, want %v", calls, want)
		}
	}
}

func TestMuxIgnoresNilAndEmptyRegistrations(t *testing.T) {
	mux := NewMux()

	mux.On("", nil)
	mux.OnGroupMessage(nil)
	mux.OnPrivateMessage(nil)
	mux.OnCommand("", func(ctx *MuxContext) { t.Error("handler for an empty command must be dropped") })
	mux.OnCommand("/", func(ctx *MuxContext) { t.Error("handler for an empty command must be dropped") })

	mux.Dispatch(newTestEvent(t, EventC2CMessageCreate, `{"id":"m1","content":"/","author":{"user_openid":"U1"}}`))
}

func TestMuxLogsEveryEventAtDebugLevel(t *testing.T) {
	var buf bytes.Buffer
	mux := NewMux()
	mux.Logger = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	mux.Dispatch(newTestEvent(t, EventC2CMessageCreate, `{"id":"m1","content":"hello","author":{"user_openid":"U1"}}`))
	mux.Dispatch(newTestEvent(t, "GROUP_ADD_ROBOT", `{"group_openid":"G1"}`))

	logged := buf.String()
	for _, want := range []string{
		"event received",
		EventC2CMessageCreate,
		"hello",
		"GROUP_ADD_ROBOT",
		"G1",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("debug log does not contain %q:\n%s", want, logged)
		}
	}
}

func TestMuxLogsNothingAtInfoLevel(t *testing.T) {
	var buf bytes.Buffer
	mux := NewMux()
	mux.Logger = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	mux.Dispatch(newTestEvent(t, EventC2CMessageCreate, `{"id":"m1","content":"hello","author":{"user_openid":"U1"}}`))

	if logged := buf.String(); logged != "" {
		t.Errorf("info level logger got %q, want nothing", logged)
	}
}

func TestParseCommandSkipsSelfMention(t *testing.T) {
	const self = "2E7C50B9742B9A199486CEE20243EDEF"

	cases := []struct {
		content    string
		selfIDs    []string
		wantName   string
		wantParams map[string]string
	}{
		{content: "<@" + self + "> /开播at我", selfIDs: []string{self}, wantName: "开播at我", wantParams: map[string]string{}},
		{content: "<@" + self + "> /cmd a b", selfIDs: []string{self}, wantName: "cmd", wantParams: map[string]string{"1": "a", "2": "b"}},
		{content: "  <@" + self + ">   /cmd  a ", selfIDs: []string{self}, wantName: "cmd", wantParams: map[string]string{"1": "a"}},
		// A mention of somebody else is not dropped, so this is not a command.
		{content: "<@SOMEONE_ELSE> /cmd", selfIDs: []string{self}, wantName: "", wantParams: nil},
		{content: "<@all> /cmd", selfIDs: []string{self}, wantName: "", wantParams: nil},
		// Without knowing which mention is the bot, nothing is dropped.
		{content: "<@" + self + "> /cmd", wantName: "", wantParams: nil},
		// Only the first mention is dropped, later ones stay part of the params.
		{content: "<@" + self + "> /cmd <@" + self + ">", selfIDs: []string{self}, wantName: "cmd", wantParams: map[string]string{"1": "<@" + self + ">"}},
		// No command behind the mention.
		{content: "<@" + self + "> hello", selfIDs: []string{self}, wantName: "", wantParams: nil},
		// Unterminated mention.
		{content: "<@" + self + " /cmd", selfIDs: []string{self}, wantName: "", wantParams: nil},
	}

	for _, tc := range cases {
		name, params := parseCommand(tc.content, tc.selfIDs)
		if name != tc.wantName {
			t.Errorf("parseCommand(%q, %v) name = %q, want %q", tc.content, tc.selfIDs, name, tc.wantName)
		}
		if len(params) != len(tc.wantParams) {
			t.Errorf("parseCommand(%q, %v) params = %v, want %v", tc.content, tc.selfIDs, params, tc.wantParams)

			continue
		}
		for key, want := range tc.wantParams {
			if params[key] != want {
				t.Errorf("parseCommand(%q, %v) params[%q] = %q, want %q", tc.content, tc.selfIDs, key, params[key], want)
			}
		}
	}
}

func TestMuxCommandAfterSelfMention(t *testing.T) {
	const self = "2E7C50B9742B9A199486CEE20243EDEF"

	payload := func(mentions string) string {
		return `{
			"id": "msg-1",
			"content": "<@` + self + `> /开播at我 主播名",
			"group_openid": "GROUP1",
			"message_type": 0,
			"author": {"member_openid": "MEMBER1", "username": "alice"},
			"mentions": ` + mentions + `
		}`
	}

	cases := []struct {
		name      string
		mentions  string
		wantCalls int
	}{
		{
			name:      "self mentioned",
			mentions:  `[{"member_openid":"` + self + `","username":"bot","is_you":true}]`,
			wantCalls: 1,
		},
		{
			name:      "self mention not flagged",
			mentions:  `[{"member_openid":"` + self + `","username":"bot"}]`,
			wantCalls: 0,
		},
		{
			name:      "no mentions",
			mentions:  `[]`,
			wantCalls: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := NewMux()
			mux.Logger = muxTestLogger()

			var got *MuxContext
			mux.OnCommand("开播at我", func(ctx *MuxContext) { got = ctx })

			mux.Dispatch(newTestEvent(t, EventGroupMessageCreate, payload(tc.mentions)))

			if tc.wantCalls == 0 {
				if got != nil {
					t.Fatal("command handler was called, want no call")
				}

				return
			}

			if got == nil {
				t.Fatal("command handler was not called")
			}
			if got.Params["1"] != "主播名" {
				t.Errorf("Params = %v, want the argument 主播名", got.Params)
			}
		})
	}
}
