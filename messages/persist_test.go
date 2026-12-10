package messages

import (
	"path/filepath"
	"testing"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"google.golang.org/protobuf/proto"
)

func TestPersistRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.db")

	md := &MessageDatabase{}
	md.Init()
	if err := md.OpenFile(path); err != nil {
		t.Fatal(err)
	}
	md.AddChat(Chat{Id: "1@g.us", IsGroup: true, Name: "Group"})
	md.AddMessage(Message{Id: "a", ChatId: "1@g.us", Timestamp: 10, Text: "hello",
		Kind: MessageKindText, RawMessage: &waProto.Message{Conversation: proto.String("hello")}}, true)
	md.AddMessage(Message{Id: "b", ChatId: "1@g.us", Timestamp: 20, Text: "world", FromMe: true}, false)
	md.MarkMessageRevoked("b")
	md.AddMessage(Message{Id: "c", ChatId: "1@g.us", Timestamp: 15, Text: "re", FromMe: true,
		Status: StatusSent, QuotedId: "a", QuotedName: "Ana", QuotedText: "hello"}, false)
	md.SetMessageStatus([]string{"c"}, StatusRead)
	md.SetMessageStatus([]string{"c"}, StatusDelivered) // must not go back
	md.Close()

	md2 := &MessageDatabase{}
	md2.Init()
	if err := md2.OpenFile(path); err != nil {
		t.Fatal(err)
	}
	defer md2.Close()
	msgs := md2.GetMessages("1@g.us")
	if len(msgs) != 3 {
		t.Fatalf("want 3 messages, got %d", len(msgs))
	}
	if c := msgs[1]; c.Status != StatusRead || c.QuotedId != "a" || c.QuotedName != "Ana" || c.QuotedText != "hello" {
		t.Fatalf("status/quote not restored: %+v", c)
	}
	if msgs[0].Text != "hello" || !msgs[0].Unread || msgs[0].RawMessage.GetConversation() != "hello" {
		t.Fatalf("first message not restored: %+v", msgs[0])
	}
	if msgs[2].Text != "[message revoked]" || !msgs[2].FromMe {
		t.Fatalf("revoke not persisted: %+v", msgs[2])
	}
	chats := md2.GetChatIds()
	if len(chats) != 1 || chats[0].Name != "Group" || chats[0].LastMessage != 20 || chats[0].Unread != 1 {
		t.Fatalf("chat not restored: %+v", chats)
	}
}
