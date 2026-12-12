package main

import (
	"strings"
	"testing"

	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
)

func TestRenderOwnMessageReceiptsOffByDefault(t *testing.T) {
	prevTheme := config.T
	prevReceipts := config.Config.Ui.Receipts
	defer func() {
		config.T = prevTheme
		config.Config.Ui.Receipts = prevReceipts
	}()

	config.ApplyTheme("miasma")

	msg := &messages.Message{
		Id:        "m1",
		FromMe:    true,
		Timestamp: 1700000000,
		Text:      "hello world",
		Status:    messages.StatusRead,
	}

	got := renderMessage(nil, msg, 40)
	for _, glyph := range []string{"●", "○", "◐", "◌"} {
		if strings.Contains(got, glyph) {
			t.Fatalf("expected no receipt glyph %q by default, got:\n%s", glyph, got)
		}
	}
	if !strings.Contains(got, `┃[-] ["m1"]hello world[""]`) {
		t.Fatalf("expected own message text right after panel bar without extra indent, got:\n%s", got)
	}

	config.Config.Ui.Receipts = "circles"
	withReceipts := renderMessage(nil, msg, 40)
	if !strings.Contains(withReceipts, "●") {
		t.Fatalf("expected circle receipt glyph when receipts=circles, got:\n%s", withReceipts)
	}
}

func TestSenderNameMatchesChatList(t *testing.T) {
	msg := messages.Message{ContactName: "Ana (work)", ContactShort: "ana"}
	if senderName(&msg) != "Ana (work)" {
		t.Fatalf("got %q", senderName(&msg))
	}
	msg = messages.Message{ContactName: "~", ContactShort: "ana"}
	if senderName(&msg) != "ana" {
		t.Fatalf("no saved name: got %q", senderName(&msg))
	}
}
