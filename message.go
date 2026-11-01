package goqqbot

// Message types accepted by the send message APIs (msg_type).
const (
	MessageTypeText        = 0 // content
	MessageTypeMarkdown    = 2 // markdown
	MessageTypeInputNotify = 6 // input_notify, private chat only
	MessageTypeMedia       = 7 // media, requires file_info from the upload API
	MessageTypeCard        = 8 // card
)

// MessageMarkdown is the markdown payload used when msg_type=2.
// When markdown is set, content must be empty.
// https://bot.q.qq.com/wiki/develop/api-v2/server-inter/message/type/markdown.html
type MessageMarkdown struct {
	TemplateID               int    `json:"template_id,omitempty"`                 // deprecated by the platform
	Content                  string `json:"content,omitempty"`                     // markdown source
	CustomTemplateID         string `json:"custom_template_id,omitempty"`          // deprecated by the platform
	ForceVerifyImageResource bool   `json:"force_verify_image_resource,omitempty"` // fail instead of sending when an image transfer fails
}

// Keyboard is the inline keyboard attached to a message.
// Use ID for a platform preset template, or Content for a custom layout; the two are mutually exclusive.
type Keyboard struct {
	ID      string           `json:"id,omitempty"`
	Content *KeyboardContent `json:"content,omitempty"`
}

// KeyboardContent is a custom keyboard layout.
type KeyboardContent struct {
	Rows []KeyboardRow `json:"rows,omitempty"`
}

// KeyboardRow is one row of buttons, ordered from left to right.
type KeyboardRow struct {
	Buttons []KeyboardButton `json:"buttons,omitempty"`
}

// KeyboardButton is a single keyboard button.
type KeyboardButton struct {
	ID         string            `json:"id,omitempty"` // unique within one keyboard
	RenderData *ButtonRenderData `json:"render_data,omitempty"`
	Action     *ButtonAction     `json:"action,omitempty"`
	GroupID    string            `json:"group_id,omitempty"` // buttons in the same group grey out together, action.type=1 only
}

// ButtonRenderData is the visual part of a keyboard button.
type ButtonRenderData struct {
	Label        string `json:"label,omitempty"`         // at most 10 characters
	VisitedLabel string `json:"visited_label,omitempty"` // label after the button is clicked, unchanged when empty
	Style        int    `json:"style,omitempty"`         // 0 grey border, 1 blue border, 3 white background with red text, 4 blue background with white text
}

// Button action types.
const (
	ButtonActionJump     = 0 // open an http or mini program link
	ButtonActionCallback = 1 // call back the bot backend with data
	ButtonActionCommand  = 2 // insert "@bot data" into the input box
)

// ButtonPermission types.
const (
	ButtonPermissionSpecifiedUsers = 0
	ButtonPermissionAdministrators = 1
	ButtonPermissionEveryone       = 2
)

// ButtonAction is what happens when a keyboard button is clicked.
type ButtonAction struct {
	Type          int               `json:"type,omitempty"`
	Permission    *ButtonPermission `json:"permission,omitempty"`
	Data          string            `json:"data,omitempty"`        // required when type is 1 or 2
	ClickLimit    int               `json:"click_limit,omitempty"` // deprecated by the platform
	UnsupportTips string            `json:"unsupport_tips,omitempty"`
	Enter         bool              `json:"enter,omitempty"`  // command buttons only, private chat only
	Reply         bool              `json:"reply,omitempty"`  // whether the command quotes the current message
	Anchor        int               `json:"anchor,omitempty"` // 1 opens the image picker on mobile, command buttons only
	Modal         *ButtonModal      `json:"modal,omitempty"`
}

// ButtonPermission restricts who can use a keyboard button.
type ButtonPermission struct {
	Type           int      `json:"type,omitempty"`
	SpecifyUserIDs []string `json:"specify_user_ids,omitempty"`
	SpecifyRoleIDs []string `json:"specify_role_ids,omitempty"` // channel only
}

// ButtonModal is the second confirmation dialog shown before the action runs.
type ButtonModal struct {
	Content     string `json:"content,omitempty"`      // at most 40 characters, no URL
	ConfirmText string `json:"confirm_text,omitempty"` // at most 4 characters, defaults to "确认"
	CancelText  string `json:"cancel_text,omitempty"`  // at most 4 characters, defaults to "取消"
}

// MediaInfo is the rich media payload used when msg_type=7.
type MediaInfo struct {
	FileInfo string `json:"file_info,omitempty"` // returned by the file upload API
}

// MessageReference quotes another message.
type MessageReference struct {
	MessageID string `json:"message_id,omitempty"` // e.g. REFIDX_xxxxxx
}

// MessageCard is the image-and-text card payload used when msg_type=8.
type MessageCard struct {
	Type    string `json:"type,omitempty"`    // "tuwen" is the only documented type
	Content any    `json:"content,omitempty"` // for "tuwen": CardTuwenContent
}

// CardTuwenContent is the content of a "tuwen" card.
type CardTuwenContent struct {
	Title       string `json:"title"`       // 1-50 characters
	Description string `json:"description"` // 1-200 characters
	URL         string `json:"url"`         // https, at most 1024 characters
	PicURL      string `json:"pic_url"`     // https, at most 1024 characters
}

// InputNotify shows a "bot is typing" state, private chat only, used when msg_type=6.
type InputNotify struct {
	InputType   int `json:"input_type,omitempty"`   // always 1
	InputSecond int `json:"input_second,omitempty"` // duration in seconds, at most 60
}

// SendPrivateMessageRequest is the body of POST /v2/users/{user_openid}/messages.
// Pass MsgID (replies to a C2C_MESSAGE_CREATE event, valid for 60 minutes) or
// EventID for passive replies; omit both to send a proactive message.
type SendPrivateMessageRequest struct {
	MsgType          int               `json:"msg_type"`
	Content          string            `json:"content,omitempty"`
	Markdown         *MessageMarkdown  `json:"markdown,omitempty"`
	Keyboard         *Keyboard         `json:"keyboard,omitempty"`
	MsgID            string            `json:"msg_id,omitempty"`
	EventID          string            `json:"event_id,omitempty"`
	MsgSeq           int               `json:"msg_seq,omitempty"` // defaults to 1 on the server side
	Media            *MediaInfo        `json:"media,omitempty"`
	MessageReference *MessageReference `json:"message_reference,omitempty"`
	IsWakeup         bool              `json:"is_wakeup,omitempty"` // proactive recall message, mutually exclusive with MsgID/EventID
	Card             *MessageCard      `json:"card,omitempty"`
	InputNotify      *InputNotify      `json:"input_notify,omitempty"`
}

// SendGroupMessageRequest is the body of POST /v2/groups/{group_openid}/messages.
// Pass MsgID (replies to a GROUP_AT_MESSAGE_CREATE event, valid for 5 minutes) or
// EventID for passive replies; omit both to send a proactive message.
type SendGroupMessageRequest struct {
	MsgType          int               `json:"msg_type"`
	Content          string            `json:"content,omitempty"`
	Markdown         *MessageMarkdown  `json:"markdown,omitempty"`
	Keyboard         *Keyboard         `json:"keyboard,omitempty"`
	MsgID            string            `json:"msg_id,omitempty"`
	EventID          string            `json:"event_id,omitempty"`
	MsgSeq           int               `json:"msg_seq,omitempty"` // defaults to 1 on the server side
	Media            *MediaInfo        `json:"media,omitempty"`
	MessageReference *MessageReference `json:"message_reference,omitempty"`
	Card             *MessageCard      `json:"card,omitempty"`
}

// SendMessageResponse is returned by both send message APIs.
type SendMessageResponse struct {
	ID        string          `json:"id"`        // message ID, usable for recall
	Timestamp string          `json:"timestamp"` // RFC3339, UTC+8
	ExtInfo   *MessageExtInfo `json:"ext_info,omitempty"`
}

// MessageExtInfo carries extra metadata of a sent message.
type MessageExtInfo struct {
	RefIdx string `json:"ref_idx,omitempty"` // reference index of the quoted message
}
