package messages

import "testing"

func TestDuplicateDeliveryCountsOnce(t *testing.T) {
	md := &MessageDatabase{}
	md.Init()
	m := Message{Id: "a", ChatId: "c@s.whatsapp.net", ContactId: "c@s.whatsapp.net", Timestamp: 1}
	md.AddMessage(m, true)
	md.AddMessage(m, true)
	if got := md.chats["c@s.whatsapp.net"].Unread; got != 1 {
		t.Fatalf("unread = %d, want 1", got)
	}
}

func TestFixUnreadCounts(t *testing.T) {
	md := &MessageDatabase{}
	md.Init()
	md.chats["c"] = Chat{Id: "c", Unread: 79}
	md.chats["d"] = Chat{Id: "d", Unread: 1} // marked unread, nothing flagged
	md.messages["c"] = []Message{{Id: "1", Unread: true}, {Id: "2", Unread: true}, {Id: "3"}}
	md.fixUnreadCountsLocked()
	if md.chats["c"].Unread != 2 || md.chats["d"].Unread != 1 {
		t.Fatalf("got %d, %d", md.chats["c"].Unread, md.chats["d"].Unread)
	}
}

func TestRefreshContactNames(t *testing.T) {
	md := &MessageDatabase{}
	md.Init()
	id := "5511@s.whatsapp.net"
	md.AddMessage(Message{Id: "a", ChatId: id, ContactId: id, ContactName: "Old", ContactShort: "Pushy", Timestamp: 1}, false)
	md.AddMessage(Message{Id: "b", ChatId: id, FromMe: true, ContactId: id, ContactName: "Old", Timestamp: 2}, false)
	md.SetContact(Contact{Id: id, Name: "New Name", Short: "Pushy"})
	if !md.RefreshContactNames(id) {
		t.Fatal("nothing changed")
	}
	if md.chats[id].Name != "New Name" || md.messagesById["a"].ContactName != "New Name" || md.messages[id][0].ContactName != "New Name" {
		t.Fatalf("not renamed: %q %q", md.chats[id].Name, md.messagesById["a"].ContactName)
	}
	if md.RefreshContactNames(id) {
		t.Fatal("second refresh should be a no-op")
	}
}

func TestDisplayNamePrefersSavedName(t *testing.T) {
	m := Message{ContactName: "Ana (work)", ContactShort: "ana 🌸"}
	if m.DisplayName() != "Ana (work)" {
		t.Fatalf("got %q", m.DisplayName())
	}
	m.ContactName = "5511@s.whatsapp.net"
	if m.DisplayName() != "ana 🌸" {
		t.Fatalf("no saved name: got %q", m.DisplayName())
	}
}

func TestRefreshContactNamesFixesQuotes(t *testing.T) {
	md := &MessageDatabase{}
	md.Init()
	id, g := "5511@s.whatsapp.net", "1@g.us"
	md.AddMessage(Message{Id: "q", ChatId: g, ContactId: "9@s.whatsapp.net", QuotedSender: id, QuotedName: "Pushy", Timestamp: 1}, false)
	md.AddMessage(Message{Id: "y", ChatId: g, ContactId: "9@s.whatsapp.net", QuotedSender: id, QuotedName: "You", Timestamp: 2}, false)
	md.SetContact(Contact{Id: id, Name: "Saved", Short: "Pushy"})
	md.RefreshContactNames(id)
	if md.messagesById["q"].QuotedName != "Saved" || md.messagesById["y"].QuotedName != "You" {
		t.Fatalf("quotes: %q %q", md.messagesById["q"].QuotedName, md.messagesById["y"].QuotedName)
	}
}

func TestMarkChatReadUntil(t *testing.T) {
	md := &MessageDatabase{}
	md.Init()
	c := "5511@s.whatsapp.net"
	md.AddChat(Chat{Id: c, Name: "Ana"})
	md.AddMessage(Message{Id: "1", ChatId: c, ContactId: c, Timestamp: 100}, true)
	md.AddMessage(Message{Id: "2", ChatId: c, ContactId: c, Timestamp: 200}, true)
	md.AddMessage(Message{Id: "3", ChatId: c, ContactId: c, Timestamp: 300}, true)
	// read on the phone at 250: 1 and 2 are read, 3 came later
	if !md.MarkChatReadUntil(c, []string{"2"}, 250) {
		t.Fatal("nothing changed")
	}
	if md.messagesById["1"].Unread || md.messagesById["2"].Unread || !md.messagesById["3"].Unread || md.chats[c].Unread != 1 {
		t.Fatalf("unread: %v %v %v chat=%d", md.messagesById["1"].Unread, md.messagesById["2"].Unread, md.messagesById["3"].Unread, md.chats[c].Unread)
	}
	// an older message replayed after the receipt (reconnect) is not unread
	md.AddMessage(Message{Id: "0", ChatId: c, ContactId: c, Timestamp: 150}, true)
	if md.messagesById["0"].Unread || md.chats[c].Unread != 1 {
		t.Fatalf("replayed message counted: chat=%d", md.chats[c].Unread)
	}
	// a receipt listing a message newer than its own time covers that message
	md.MarkChatReadUntil(c, []string{"3"}, 10)
	if md.messagesById["3"].Unread || md.chats[c].Unread != 0 {
		t.Fatalf("listed message still unread: chat=%d", md.chats[c].Unread)
	}
}

