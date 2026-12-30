package main

import (
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"
)

// The chat list is split into tabs. They sit in the header next to the
// wordmark, with a rule under them that thickens under the active one; the
// open chat's name is on the right of the same row.

const (
	tabContacts = iota
	tabGroups
	tabChannels
	tabStatus
	tabCount
)

var tabNames = [tabCount]string{"Contacts", "Groups", "Channels", "Status"}

var activeTab = tabContacts

// every chat, unfiltered; chatItems holds the active tab's share of it
var allChats []messages.Chat

// the chat last open in each tab, reopened when you come back to it
var tabLast [tabCount]string

// columns each tab label covers in headerTabs, for the rule and for clicks
var tabSpans [tabCount][2]int

var headerTabs, headerName *tview.TextView
var headerRule *tview.Box
var headerBox *tview.Flex

// which tab a chat belongs in: communities go with groups, broadcast lists
// with contacts
func chatTab(c messages.Chat) int {
	switch {
	case c.Id == messages.STATUSSUFFIX:
		return tabStatus
	case c.IsGroup:
		return tabGroups
	case strings.HasSuffix(c.Id, "@newsletter"):
		return tabChannels
	}
	return tabContacts
}

func tabByName(name string) int {
	for i, n := range tabNames {
		if strings.EqualFold(n, strings.TrimSpace(name)) {
			return i
		}
	}
	return tabContacts
}

// the unread mark after a tab label: chats with unread messages, or for
// Status the number of unseen statuses
func tabBadge(tab int) string {
	n := 0
	for _, c := range allChats {
		if chatTab(c) != tab {
			continue
		}
		if tab == tabStatus {
			n += c.Unread
		} else if c.Unread > 0 {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	color := config.T.Unread
	if tab == tabStatus {
		color = config.T.Ok
	}
	return fg(color) + "●" + fmt.Sprint(n) + "[-]"
}

func makeHeader() *tview.Flex {
	headerTabs = tview.NewTextView().SetDynamicColors(true).SetScrollable(false).SetWrap(false)
	headerName = tview.NewTextView().SetDynamicColors(true).SetScrollable(false).SetWrap(false).
		SetTextAlign(tview.AlignRight)
	headerName.SetBorderPadding(0, 0, 0, 1)
	headerRule = tview.NewBox()
	headerRule.SetDrawFunc(func(screen tcell.Screen, x, y, w, h int) (int, int, int, int) {
		bg := col(config.T.Bg)
		thin := tcell.StyleDefault.Background(bg).Foreground(col(config.T.Subtle))
		thick := tcell.StyleDefault.Background(bg).Foreground(col(config.T.Accent))
		s := tabSpans[activeTab]
		for i := 0; i < w; i++ {
			if i >= s[0]-1 && i <= s[1] {
				screen.SetContent(x+i, y, '━', nil, thick)
			} else {
				screen.SetContent(x+i, y, '─', nil, thin)
			}
		}
		return x, y, w, h
	})
	header = headerTabs
	headerBox = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(tview.NewFlex().
			AddItem(headerTabs, 1, 0, false).
			AddItem(headerName, 0, 1, false), 1, 0, false).
		AddItem(headerRule, 1, 0, false)
	return headerBox
}

func updateHeader() {
	if headerTabs == nil {
		return
	}
	t := config.T
	out := " " + "[" + config.Tag(t.BrandFg) + ":" + config.Tag(t.Brand) + ":b] whatscl" + wordmarkI() + " [-:-:-]   "
	x := 1 + 10 + 3
	for i, n := range tabNames {
		label := fg(t.Muted) + n + "[-]"
		if i == activeTab {
			label = fg(t.Fg) + "[::b]" + n + "[::B][-]"
		}
		w := len(n)
		if b := tabBadge(i); b != "" {
			label += " " + b
			w += 1 + uniseg.StringWidth(stripTags(b))
		}
		tabSpans[i] = [2]int{x, x + w}
		out += label + "   "
		x += w + 3
	}
	headerTabs.SetText(out)
	if headerBox != nil {
		headerBox.GetItem(0).(*tview.Flex).ResizeItem(headerTabs, x, 0)
	}
	name := ""
	if currentReceiver.Id != "" {
		name = fg(t.Fg) + "[::b]" + tview.Escape(chatName(currentReceiver)) + "[::B][-]"
	}
	headerName.SetText(name)
}

// drops tview colour tags, for measuring a label's width
func stripTags(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '[':
			in = true
		case r == ']' && in:
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// refills the chat list with the active tab's chats. keepScroll keeps the
// list where it was scrolled to (new messages reorder it); otherwise it starts
// at the top, scrolled to the open chat
func rebuildChatList(keepScroll bool) {
	rebuildingChats = true
	defer func() { rebuildingChats = false }()
	offset, _ := chatList.GetOffset()
	items := make([]messages.Chat, 0, len(allChats))
	for _, c := range allChats {
		if chatTab(c) == activeTab {
			items = append(items, c)
		}
	}
	chatItems = items
	chatList.Clear()
	sel := -1
	for i, c := range items {
		if c.Id == currentReceiver.Id {
			sel = i
		}
		main, sec := chatItemText(c, c.Id == currentReceiver.Id)
		chatList.AddItem(main, sec, 0, nil)
	}
	if sel >= 0 {
		chatList.SetCurrentItem(sel)
	}
	if keepScroll {
		scrollChatList(offset)
	} else {
		chatList.SetOffset(0, 0)
	}
	updateHeader()
}

// the chats that fit in the list (two rows each)
func visibleChats() int {
	_, _, _, h := chatList.GetInnerRect()
	if h < 2 {
		return 1
	}
	return h / 2
}

// scrolls the list so offset is its first chat. tview scrolls back to the
// list's current item whenever it draws, so that item (which is not shown:
// the open chat is the tinted row) moves into view too, without opening it
func scrollChatList(offset int) {
	vis := visibleChats()
	maxOff := chatList.GetItemCount() - vis
	if offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}
	chatList.SetOffset(offset, 0)
	cur := chatList.GetCurrentItem()
	switch {
	case cur < offset:
		setListItemQuietly(offset)
	case cur > offset+vis-1:
		setListItemQuietly(offset + vis - 1)
	}
}

// while set, the list's changed callback does not open the chat it moved to
var chatQuietMove bool

func setListItemQuietly(i int) {
	chatQuietMove = true
	chatList.SetCurrentItem(i)
	chatQuietMove = false
}

// puts the list's current item back on the open chat (after scrolling moved
// it), so keys move from the open chat
func syncListToOpenChat() {
	for i, c := range chatItems {
		if c.Id == currentReceiver.Id {
			if chatList.GetCurrentItem() != i {
				setListItemQuietly(i)
			}
			return
		}
	}
}

// shows another tab and opens the chat last open there (or its first one)
func setTab(tab int) {
	tab = (tab%tabCount + tabCount) % tabCount
	if tab == activeTab {
		return
	}
	activeTab = tab
	rebuildChatList(false)
	if len(chatItems) > 0 && chatTab(currentReceiver) != tab {
		next := chatItems[0]
		for _, c := range chatItems {
			if c.Id == tabLast[tab] {
				next = c
				break
			}
		}
		SetDisplayedChat(next)
	}
	go config.SaveUi("tab", strings.ToLower(tabNames[tab]))
}

func handleNextTab(ev *tcell.EventKey) *tcell.EventKey {
	setTab(activeTab + 1)
	return nil
}

func handlePrevTab(ev *tcell.EventKey) *tcell.EventKey {
	setTab(activeTab - 1)
	return nil
}

// 1-4 and left/right switch tabs while the chat list has focus
func handleChatListTabKeys(ev *tcell.EventKey) *tcell.EventKey {
	switch ev.Key() {
	case tcell.KeyEscape:
		app.SetFocus(textInput)
		return nil
	case tcell.KeyLeft:
		setTab(activeTab - 1)
		return nil
	case tcell.KeyRight:
		setTab(activeTab + 1)
		return nil
	case tcell.KeyRune:
		if r := ev.Rune(); r >= '1' && r < '1'+tabCount && ev.Modifiers() == tcell.ModNone {
			setTab(int(r - '1'))
			return nil
		}
	}
	return ev
}

// clicking a tab label switches to it
func setupTabMouse() {
	headerTabs.SetMouseCapture(func(action tview.MouseAction, event *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		if action != tview.MouseLeftClick || !headerTabs.InRect(event.Position()) {
			return action, event
		}
		x, _ := event.Position()
		rx, _, _, _ := headerTabs.GetRect()
		for i, s := range tabSpans {
			if x-rx >= s[0] && x-rx < s[1] {
				setTab(i)
				break
			}
		}
		return action, nil
	})
}
