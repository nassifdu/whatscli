package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/normen/whatscli/messages"
)

func TestUnreadRule(t *testing.T) {
	id := "1@s.whatsapp.net"
	msgs := []messages.Message{
		{Id: "a", ContactId: id, ContactShort: "Ana", Text: "hi", Timestamp: 1700000000},
		{Id: "b", FromMe: true, Text: "hey", Timestamp: 1700000060},
		{Id: "c", ContactId: id, ContactShort: "Ana", Text: "first unread", Timestamp: 1700000120, Unread: true},
		{Id: "d", ContactId: id, ContactShort: "Ana", Text: "second", Timestamp: 1700000130, Unread: true},
	}
	out := regexp.MustCompile(`\[[^\[\]]*\]`).ReplaceAllString(renderMessages(msgs, 60), "")
	t.Log("\n" + out)
	if strings.Count(out, "2 unread") != 1 {
		t.Fatal("want one rule counting 2")
	}
	if strings.Index(out, "2 unread") > strings.Index(out, "first unread") || strings.Index(out, "2 unread") < strings.Index(out, "hey") {
		t.Fatal("rule not right above the first unread message")
	}
	msgs[2].Unread, msgs[3].Unread = false, false
	if strings.Contains(renderMessages(msgs, 60), " unread ·") {
		t.Fatal("rule shown with nothing unread")
	}
}
