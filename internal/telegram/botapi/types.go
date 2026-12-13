package botapi

import (
	"strconv"
	"strings"
)

// User is a Telegram user or bot.
type User struct {
	ID                      int64  `json:"id"`
	IsBot                   bool   `json:"is_bot"`
	FirstName               string `json:"first_name"`
	LastName                string `json:"last_name,omitempty"`
	Username                string `json:"username,omitempty"`
	LanguageCode            string `json:"language_code,omitempty"`
	CanJoinGroups           bool   `json:"can_join_groups,omitempty"`
	CanReadAllGroupMessages bool   `json:"can_read_all_group_messages,omitempty"`
}

// Name is the user's full name.
func (u *User) Name() string {
	if u == nil {
		return ""
	}
	return strings.TrimSpace(u.FirstName + " " + u.LastName)
}

// Chat is a private chat, a group, a supergroup or a channel.
type Chat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Title     string `json:"title,omitempty"`
	Username  string `json:"username,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
}

// Key is the chat's id as Panmail stores it.
func (c Chat) Key() string { return strconv.FormatInt(c.ID, 10) }

// Label is what to call the chat: a group's or channel's title, or the
// person's name.
func (c Chat) Label() string {
	if c.Title != "" {
		return c.Title
	}
	return strings.TrimSpace(c.FirstName + " " + c.LastName)
}

// PhotoSize is one size of a photo.
type PhotoSize struct {
	FileID   string `json:"file_id"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	FileSize int64  `json:"file_size,omitempty"`
}

// FileInfo is the part every file kind shares: a document, video, audio,
// voice note, animation or sticker.
type FileInfo struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	FileSize int64  `json:"file_size,omitempty"`
	Emoji    string `json:"emoji,omitempty"`
	Title    string `json:"title,omitempty"`
}

// Location is a point on the map.
type Location struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// Contact is a shared phone contact.
type Contact struct {
	PhoneNumber string `json:"phone_number"`
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name,omitempty"`
}

// Poll is a poll; only its question is kept.
type Poll struct {
	Question string `json:"question"`
}

// Message is a message in a chat.
type Message struct {
	MessageID       int64       `json:"message_id"`
	From            *User       `json:"from,omitempty"`
	SenderChat      *Chat       `json:"sender_chat,omitempty"`
	Date            int64       `json:"date"`
	EditDate        int64       `json:"edit_date,omitempty"`
	Chat            Chat        `json:"chat"`
	ReplyToMessage  *Message    `json:"reply_to_message,omitempty"`
	Text            string      `json:"text,omitempty"`
	Caption         string      `json:"caption,omitempty"`
	Photo           []PhotoSize `json:"photo,omitempty"`
	Document        *FileInfo   `json:"document,omitempty"`
	Video           *FileInfo   `json:"video,omitempty"`
	Audio           *FileInfo   `json:"audio,omitempty"`
	Voice           *FileInfo   `json:"voice,omitempty"`
	Animation       *FileInfo   `json:"animation,omitempty"`
	VideoNote       *FileInfo   `json:"video_note,omitempty"`
	Sticker         *FileInfo   `json:"sticker,omitempty"`
	Location        *Location   `json:"location,omitempty"`
	Contact         *Contact    `json:"contact,omitempty"`
	Poll            *Poll       `json:"poll,omitempty"`
	MigrateToChatID int64       `json:"migrate_to_chat_id,omitempty"`
}

// Kind is what the message is: text, photo, document, video, audio, voice,
// animation, sticker, location, contact, poll or other. An animation also
// carries a document; it is read as an animation.
func (m *Message) Kind() string {
	switch {
	case m.Animation != nil:
		return "animation"
	case len(m.Photo) > 0:
		return "photo"
	case m.Video != nil, m.VideoNote != nil:
		return "video"
	case m.Voice != nil:
		return "voice"
	case m.Audio != nil:
		return "audio"
	case m.Document != nil:
		return "document"
	case m.Sticker != nil:
		return "sticker"
	case m.Location != nil:
		return "location"
	case m.Contact != nil:
		return "contact"
	case m.Poll != nil:
		return "poll"
	case m.Text != "":
		return "text"
	}
	return "other"
}

// File is the message's file, if it carries one: the largest photo size,
// or the document, video, audio, voice note, animation or sticker.
func (m *Message) File() (FileInfo, bool) {
	switch {
	case m.Animation != nil:
		return *m.Animation, true
	case len(m.Photo) > 0:
		p := m.Photo[len(m.Photo)-1]
		return FileInfo{FileID: p.FileID, FileSize: p.FileSize, MimeType: "image/jpeg"}, true
	case m.Video != nil:
		return *m.Video, true
	case m.VideoNote != nil:
		return *m.VideoNote, true
	case m.Voice != nil:
		return *m.Voice, true
	case m.Audio != nil:
		return *m.Audio, true
	case m.Document != nil:
		return *m.Document, true
	case m.Sticker != nil:
		return *m.Sticker, true
	}
	return FileInfo{}, false
}

// Body is the message's words: its text or caption, or a line saying what
// it is when it has none (a sticker's emoji, a location, a contact, a
// poll's question).
func (m *Message) Body() string {
	switch {
	case m.Text != "":
		return m.Text
	case m.Caption != "":
		return m.Caption
	case m.Sticker != nil:
		return m.Sticker.Emoji
	case m.Location != nil:
		return strconv.FormatFloat(m.Location.Latitude, 'f', 6, 64) + ", " + strconv.FormatFloat(m.Location.Longitude, 'f', 6, 64)
	case m.Contact != nil:
		return strings.TrimSpace(m.Contact.FirstName+" "+m.Contact.LastName) + " " + m.Contact.PhoneNumber
	case m.Poll != nil:
		return m.Poll.Question
	}
	return ""
}

// CallbackQuery is a press of one of the bot's inline buttons.
type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message,omitempty"`
	Data    string   `json:"data,omitempty"`
}

// ChatMember is a member's standing in a chat.
type ChatMember struct {
	Status string `json:"status"`
	User   User   `json:"user"`
}

// ChatMemberUpdated is a change of the bot's own standing in a chat: blocked
// or unblocked in a private chat, added to or removed from a group.
type ChatMemberUpdated struct {
	Chat          Chat       `json:"chat"`
	From          User       `json:"from"`
	Date          int64      `json:"date"`
	OldChatMember ChatMember `json:"old_chat_member"`
	NewChatMember ChatMember `json:"new_chat_member"`
}

// Update is one webhook call's content.
type Update struct {
	UpdateID          int64              `json:"update_id"`
	Message           *Message           `json:"message,omitempty"`
	EditedMessage     *Message           `json:"edited_message,omitempty"`
	ChannelPost       *Message           `json:"channel_post,omitempty"`
	EditedChannelPost *Message           `json:"edited_channel_post,omitempty"`
	CallbackQuery     *CallbackQuery     `json:"callback_query,omitempty"`
	MyChatMember      *ChatMemberUpdated `json:"my_chat_member,omitempty"`
}

// AllowedUpdates are the updates Panmail asks Telegram for.
var AllowedUpdates = []string{
	"message", "edited_message", "channel_post", "edited_channel_post", "callback_query", "my_chat_member",
}

// WebhookInfo is the bot's webhook as Telegram reports it.
type WebhookInfo struct {
	URL                  string `json:"url"`
	PendingUpdateCount   int    `json:"pending_update_count"`
	LastErrorDate        int64  `json:"last_error_date,omitempty"`
	LastErrorMessage     string `json:"last_error_message,omitempty"`
	MaxConnections       int    `json:"max_connections,omitempty"`
	HasCustomCertificate bool   `json:"has_custom_certificate,omitempty"`
}

// File is a file Telegram can serve, from getFile.
type File struct {
	FileID   string `json:"file_id"`
	FileSize int64  `json:"file_size,omitempty"`
	FilePath string `json:"file_path,omitempty"`
}
