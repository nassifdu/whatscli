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
