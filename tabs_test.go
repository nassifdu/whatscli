package main

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
)

func TestChatTab(t *testing.T) {
	cases := map[int]messages.Chat{
		tabStatus:   {Id: messages.STATUSSUFFIX},
		tabGroups:   {Id: "1@g.us", IsGroup: true, IsCommunity: true},
		tabChannels: {Id: "9@newsletter"},
		tabContacts: {Id: "5@broadcast"},
	}
	for want, c := range cases {
		if got := chatTab(c); got != want {
			t.Errorf("%s: tab %d, want %d", c.Id, got, want)
		}
	}
	if chatTab(messages.Chat{Id: "123" + messages.CONTACTSUFFIX}) != tabContacts {
		t.Error("contact not in Contacts")
	}
}

func TestTabsFilterAndHeader(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	scr.Init()
	scr.SetSize(100, 2)
	chatList = tview.NewList().ShowSecondaryText(true)
	makeHeader()
	currentReceiver = messages.Chat{}
	allChats = []messages.Chat{
		{Id: "a" + messages.CONTACTSUFFIX, Name: "Ana", Unread: 2},
		{Id: "g@g.us", IsGroup: true, Name: "Family", Unread: 5},
		{Id: "h@g.us", IsGroup: true, Name: "Run"},
		{Id: messages.STATUSSUFFIX, Unread: 3},
	}
	activeTab = tabContacts
	rebuildChatList()
	if len(chatItems) != 1 || chatItems[0].Name != "Ana" {
		t.Fatalf("contacts tab holds %v", chatItems)
	}
	activeTab = tabGroups
	rebuildChatList()
	if len(chatItems) != 2 {
		t.Fatalf("groups tab holds %d chats", len(chatItems))
	}
	headerBox.SetRect(0, 0, 100, 2)
	headerBox.Draw(scr)
	row := func(y int) string {
		var b strings.Builder
		for x := 0; x < 100; x++ {
			r, _, _, _ := scr.GetContent(x, y)
			b.WriteRune(r)
		}
		return b.String()
	}
	top, rule := []rune(row(0)), []rune(row(1))
	// the thick part of the rule sits under "Groups ●1"
	start := strings.Index(row(0), "Groups")
	start = len([]rune(row(0)[:start]))
	if rule[start] != '━' || rule[start-2] != '─' || rule[start+len([]rune("Groups ●1"))] != '━' || rule[start+len([]rune("Groups ●1"))+1] != '─' {
		t.Fatalf("rule misplaced:\n%s\n%s", string(top), string(rule))
	}
	if !strings.Contains(row(0), "Status ●3") || !strings.Contains(row(0), "Contacts ●1") {
		t.Fatalf("badges missing: %s", row(0))
	}
}
