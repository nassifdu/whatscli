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
		Kind: MessageKindText, RawData: PackProto(&waProto.Message{Conversation: proto.String("hello")})}, true)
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
	if msgs[0].Text != "hello" || !msgs[0].Unread || msgs[0].Proto().GetConversation() != "hello" {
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

func TestRawDataStaysOnDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.db")
	open := func() *MessageDatabase {
		md := &MessageDatabase{}
		md.Init()
		if err := md.OpenFile(path); err != nil {
			t.Fatal(err)
		}
		return md
	}
	raw := PackProto(&waProto.Message{Conversation: proto.String("hi")})
	md := open()
	md.AddChat(Chat{Id: "c@s.whatsapp.net"})
	md.AddMessage(Message{Id: "m", ChatId: "c@s.whatsapp.net", Timestamp: 1, RawData: raw}, true)
	md.AddMessage(Message{Id: "r", ChatId: "c@s.whatsapp.net", Timestamp: 2, RawData: raw}, false)
	md.Close()

	// loaded without raw data in memory; a change to other fields keeps it on disk
	md = open()
	if m, _ := md.GetMessage("m"); m.RawData != nil || m.Proto().GetConversation() != "hi" {
		t.Fatalf("after load: in memory %v, proto %v", m.RawData != nil, m.Proto())
	}
	md.MarkChatRead("c@s.whatsapp.net")
	md.MarkMessageRevoked("r")
	md.Close()

	md = open()
	defer md.Close()
	if m, _ := md.GetMessage("m"); m.Unread || m.Proto().GetConversation() != "hi" {
		t.Fatalf("raw lost by a metadata save: unread %v proto %v", m.Unread, m.Proto())
	}
	if m, _ := md.GetMessage("r"); m.Proto() != nil {
		t.Fatal("revoked message kept its raw data on disk")
	}
	// a new message lets go of its raw data once it is saved
	md.AddMessage(Message{Id: "n", ChatId: "c@s.whatsapp.net", Timestamp: 3, RawData: raw}, false)
	md.flush()
	if m, _ := md.GetMessage("n"); m.RawData != nil || m.Proto().GetConversation() != "hi" {
		t.Fatalf("after save: in memory %v, proto %v", m.RawData != nil, m.Proto())
	}
}
