//this package manages the messages
package messages

import (
	"io"

	waProto "go.mau.fi/whatsmeow/binary/proto"
)

// TODO: move these funcs/interface to channels
type UiMessageHandler interface {
	NewMessage(Message)
	NewScreen([]Message)
	SetChats([]Chat)
	PrintError(error)
	PrintText(string)
	PrintFile(string)
	SetStatus(SessionStatus)
	OpenFile(string)
	PlayAudio(Message, string)
	StickerReady(chatId string)
	GetWriter() io.Writer
}

// data struct for current session status
type SessionStatus struct {
	BatteryCharge    int
	BatteryLoading   bool
	BatteryPowersave bool
	Connected        bool
	LastSeen         string
}

// message struct for battery messages
type BatteryMsg struct {
	charge    int
	loading   bool
	powersave bool
}

// message struct for status messages
type StatusMsg struct {
	connected bool
	err       error
}

// message object for commands
type Command struct {
	Name   string
	Params []string
}

type MessageKind string

const (
	MessageKindText     MessageKind = "text"
	MessageKindImage    MessageKind = "image"
	MessageKindVideo    MessageKind = "video"
	MessageKindAudio    MessageKind = "audio"
	MessageKindDocument MessageKind = "document"
	MessageKindSticker  MessageKind = "sticker"
	MessageKindUnknown  MessageKind = "unknown"
)

// internal message representation to abstract from message lib
type Message struct {
	Id           string
	ChatId       string // the source of the message (group id or contact id)
	SenderId     string
	ContactId    string
	ContactName  string
	ContactShort string
	Timestamp    uint64
	FromMe       bool
	Forwarded    bool
	Text         string
	Kind         MessageKind
	MimeType     string
	FileName     string
	Unread       bool
	RawMessage   *waProto.Message
	// delivery state of messages you sent
	Status MessageStatus
	// set when this message replies to another one
	QuotedId     string
	QuotedSender string
	QuotedName   string
	QuotedText   string
	// emoji reactions: reactor ("me" or their JID) -> emoji
	Reactions map[string]string
}

// MessageStatus follows WhatsApp's WebMessageInfo.Status numbering.
type MessageStatus int

const (
	StatusUnknown   MessageStatus = 0
	StatusPending   MessageStatus = 1
	StatusSent      MessageStatus = 2
	StatusDelivered MessageStatus = 3
	StatusRead      MessageStatus = 4
	StatusPlayed    MessageStatus = 5
)

// internal contact representation to abstract from message lib
type Chat struct {
	Id      string
	IsGroup bool
	Name    string
	Unread  int
	// communities: the community itself, or the community a group is in
	IsCommunity bool
	Parent      string
	//TODO: convert to uint64
	LastMessage int64
	// filled by GetChatIds for the chat list, not stored
	Preview       string
	PreviewFromMe bool
	// a contact with a status you haven't seen (last 24h); for the status
	// feed itself, who posted the unseen ones
	HasStatus  bool
	StatusFrom []string
}

type Contact struct {
	Id    string
	Name  string
	Short string
}

const GROUPSUFFIX = "@g.us"
const CONTACTSUFFIX = "@s.whatsapp.net"
const STATUSSUFFIX = "status@broadcast"
