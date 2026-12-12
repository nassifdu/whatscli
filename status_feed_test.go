package main

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/normen/whatscli/messages"
	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

var feedTagRe = regexp.MustCompile(`\[[^\[\]]*\]`)

func TestStatusFeed(t *testing.T) {
	now := uint64(time.Now().Unix())
	ana, bia := "1@s.whatsapp.net", "2@s.whatsapp.net"
	card := &waProto.Message{ExtendedTextMessage: &waProto.ExtendedTextMessage{
		Text: proto.String("running late"), BackgroundArgb: proto.Uint32(0xff3d6b6b)}}
	msgs := []messages.Message{
		{Id: "old", ContactId: ana, ContactShort: "Ana", Kind: messages.MessageKindText, Text: "expired", Timestamp: now - 90000},
		{Id: "b1", ContactId: bia, ContactShort: "Bia", Kind: messages.MessageKindText, Text: "seen one", Timestamp: now - 7200},
		{Id: "a1", ContactId: ana, ContactShort: "Ana", Kind: messages.MessageKindText, Text: "running late", RawData: messages.PackProto(card), Timestamp: now - 3600, Unread: true},
		{Id: "a2", ContactId: ana, ContactShort: "Ana", Kind: messages.MessageKindText, Text: "second", Timestamp: now - 60, Unread: true},
	}
	statusNewIds = map[string]bool{}
	out, shown := renderStatusFeed(msgs, 60)
	plain := feedTagRe.ReplaceAllString(out, "")
	t.Log("\n" + plain)
	if strings.Contains(plain, "expired") {
		t.Fatal("expired status shown")
	}
	if !(strings.Index(plain, "new") < strings.Index(plain, "running late") &&
		strings.Index(plain, "second") < strings.Index(plain, "seen") &&
		strings.Index(plain, "seen") < strings.Index(plain, "seen one")) {
		t.Fatal("sections out of order")
	}
	if !strings.Contains(plain, "1 of 2") || !strings.Contains(out, ":#3d6b6b") {
		t.Fatal("missing counter or card colour")
	}
	if len(shown) != 3 || shown[0].Id != "a1" || shown[2].Id != "b1" {
		t.Fatalf("display order: %v", shown)
	}
	// opened again with everything marked seen in the store: still "new"
	// until the feed is reopened
	for i := range msgs {
		msgs[i].Unread = false
	}
	out2, _ := renderStatusFeed(msgs, 60)
	if strings.Index(feedTagRe.ReplaceAllString(out2, ""), "running late") > strings.Index(feedTagRe.ReplaceAllString(out2, ""), "seen") {
		t.Fatal("new statuses moved to seen while the feed is open")
	}
}

func TestChatItemStatusDot(t *testing.T) {
	main, _ := chatItemText(messages.Chat{Id: "1@s.whatsapp.net", Name: "Ana", HasStatus: true, Unread: 2}, false)
	plain := feedTagRe.ReplaceAllString(main, "")
	if plain != "  Ana ● ●2" {
		t.Fatalf("got %q", plain)
	}
	main, sec := chatItemText(messages.Chat{Id: messages.STATUSSUFFIX, Unread: 3, StatusFrom: []string{"Ana", "Bia"}}, false)
	if feedTagRe.ReplaceAllString(main, "") != "  Status ●3" || !strings.Contains(sec, "Ana, Bia") {
		t.Fatalf("got %q / %q", main, sec)
	}
}

func TestStatusSubtitle(t *testing.T) {
	if got := chatSubtitle(messages.Chat{Id: messages.STATUSSUFFIX}); got != "last 24 hours" {
		t.Fatalf("got %q", got)
	}
}
