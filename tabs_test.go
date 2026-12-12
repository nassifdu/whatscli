package main

import (
	"fmt"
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
	rebuildChatList(false)
	if len(chatItems) != 1 || chatItems[0].Name != "Ana" {
		t.Fatalf("contacts tab holds %v", chatItems)
	}
	activeTab = tabGroups
	rebuildChatList(false)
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

func TestChatListWheelScrollsFreely(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	scr.Init()
	scr.SetSize(30, 10)
	chatList = tview.NewList().ShowSecondaryText(true)
	chatList.SetRect(0, 0, 30, 10) // 5 chats fit
	opened := []string{}
	chatList.SetChangedFunc(func(i int, _, _ string, _ rune) {
		if !rebuildingChats && !chatQuietMove {
			opened = append(opened, chatItems[i].Id)
			currentReceiver = chatItems[i]
		}
	})
	makeHeader()
	allChats = nil
	for i := 0; i < 20; i++ {
		allChats = append(allChats, messages.Chat{Id: fmt.Sprintf("%d%s", i, messages.CONTACTSUFFIX), Name: fmt.Sprint("C", i)})
	}
	activeTab = tabContacts
	currentReceiver = allChats[0]
	rebuildChatList(false)
	chatList.Draw(scr)

	scrollChatList(8)
	chatList.Draw(scr) // tview would snap back to the current item here
	if off, _ := chatList.GetOffset(); off != 8 {
		t.Fatalf("offset after draw %d, want 8", off)
	}
	if len(opened) != 0 {
		t.Fatalf("scrolling opened %v", opened)
	}
	// a new message rebuilds the list: the scroll stays
	rebuildChatList(true)
	chatList.Draw(scr)
	if off, _ := chatList.GetOffset(); off != 8 {
		t.Fatalf("offset after rebuild %d, want 8", off)
	}
	// past the end it stops at the last screenful
	scrollChatList(100)
	if off, _ := chatList.GetOffset(); off != 15 {
		t.Fatalf("offset at the end %d, want 15", off)
	}
	// tab moves on from the open chat, not from where the list was scrolled
	handleChatMove(tcell.KeyDown)(nil)
	if len(opened) != 1 || opened[0] != allChats[1].Id {
		t.Fatalf("tab opened %v, want chat 1", opened)
	}
}
