package goqqbot

// Message create event types. The gateway only pushes these when the session
// subscribes to the matching intent, e.g. IntentGroupAndC2C.
const (
	// EventC2CMessageCreate is a private message sent to the bot.
	EventC2CMessageCreate = "C2C_MESSAGE_CREATE"
	// EventGroupAtMessageCreate is a group message that mentions the bot.
	EventGroupAtMessageCreate = "GROUP_AT_MESSAGE_CREATE"
	// EventGroupMessageCreate is every group message, mentions or not.
	EventGroupMessageCreate = "GROUP_MESSAGE_CREATE"
)

// MessageEvent is the payload of a message create event.
//
// The same shape covers C2C_MESSAGE_CREATE, GROUP_AT_MESSAGE_CREATE and
// GROUP_MESSAGE_CREATE: private messages fill Author.UserOpenID, group messages
// fill GroupOpenID and Author.MemberOpenID.
// https://bot.q.qq.com/wiki/develop/api-v2/autogen/event/group_message_create.html
type MessageEvent struct {
	ID      string `json:"id"`
	Content string `json:"content"`
	// GroupOpenID is the group the message belongs to, empty in private chat.
	GroupOpenID string `json:"group_openid,omitempty"`
	// MessageType is 0 for text, 3 for structured cards, 101 for parallel
	// messages, 102 for chat records and 103 for quoted messages.
	MessageType int           `json:"message_type,omitempty"`
	Timestamp   string        `json:"timestamp,omitempty"`
	Author      MessageAuthor `json:"author"`
	// Mentions lists the users mentioned in the message. Entries referring to
	// this bot itself carry is_you=true.
	Mentions []MessageMention `json:"mentions,omitempty"`
}

// MessageMention is one entry of the mentions array of a message event.
type MessageMention struct {
	ID       string `json:"id,omitempty"`
	Username string `json:"username,omitempty"`
	Bot      bool   `json:"bot,omitempty"`
	// UserOpenID is set in private chat scenarios.
	UserOpenID string `json:"user_openid,omitempty"`
	// MemberOpenID is set in group chat scenarios and is what a mention of the
	// bot carries, e.g. <@2E7C50B9742B9A199486CEE20243EDEF>.
	MemberOpenID string `json:"member_openid,omitempty"`
	MemberRole   string `json:"member_role,omitempty"`
	// IsYou is true when the mention refers to the bot that received the event.
	IsYou bool `json:"is_you,omitempty"`
}

// selfOpenIDs returns the mention openids that refer to this bot.
func (e *MessageEvent) selfOpenIDs() []string {
	var openIDs []string

	for _, mention := range e.Mentions {
		if !mention.IsYou {
			continue
		}

		if mention.MemberOpenID != "" {
			openIDs = append(openIDs, mention.MemberOpenID)

			continue
		}
		if mention.UserOpenID != "" {
			openIDs = append(openIDs, mention.UserOpenID)
		}
	}

	return openIDs
}

// MessageAuthor is the sender of a message event.
type MessageAuthor struct {
	ID       string `json:"id,omitempty"`
	Username string `json:"username,omitempty"`
	Bot      bool   `json:"bot,omitempty"`
	// UserOpenID is set in private chat.
	UserOpenID string `json:"user_openid,omitempty"`
	// MemberOpenID is set in group chat.
	MemberOpenID string `json:"member_openid,omitempty"`
	// MemberRole is member, admin or owner in group chat.
	MemberRole string `json:"member_role,omitempty"`
}

// isMessageCreateEvent reports whether the event type carries a MessageEvent payload.
func isMessageCreateEvent(eventType string) bool {
	return isGroupMessageEvent(eventType) || isPrivateMessageEvent(eventType)
}

// isGroupMessageEvent reports whether the event type is a group chat message.
func isGroupMessageEvent(eventType string) bool {
	return eventType == EventGroupMessageCreate || eventType == EventGroupAtMessageCreate
}

// isPrivateMessageEvent reports whether the event type is a private chat message.
func isPrivateMessageEvent(eventType string) bool {
	return eventType == EventC2CMessageCreate
}
