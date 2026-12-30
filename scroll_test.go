package main

import (
	"fmt"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
)

// redrawing the open chat (receipts, reactions, synced history, new
// messages) must not pull a reader who scrolled up back to the bottom
func TestRedrawKeepsScrolledUpView(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(60, 12)
	defer scr.Fini()
	textView = tview.NewTextView().SetDynamicColors(true).SetRegions(true).SetWordWrap(true)
	textView.SetRect(0, 0, 60, 12)
	renderWidth = 60
	curRegions, currentReceiver = nil, messages.Chat{Id: "c@s.whatsapp.net"}
	defer func() { curRegions, currentReceiver, renderWidth = nil, messages.Chat{}, 0 }()
	config.Config.General.MaxDisplayMessages = 50

	msg := func(i int) messages.Message {
		return messages.Message{Id: fmt.Sprint("m", i), ChatId: "c@s.whatsapp.net", Text: fmt.Sprint("message number ", i), Timestamp: uint64(1700000000 + i*60), ContactName: "Ana"}
	}
	chat := func(from, to int) []messages.Message {
		var out []messages.Message
		for i := from; i < to; i++ {
			out = append(out, msg(i))
		}
		return out
	}
	show := func(all []messages.Message) {
		msgs, hidden, row, keep := screenWindow(all)
		renderScreen(msgs, hidden)
		if keep {
			textView.ScrollTo(row, 0)
		}
		textView.Draw(scr)
	}
	top := func() string {
		row, _ := textView.GetScrollOffset()
		return fmt.Sprint(row, "/", curRegions[0].Id)
	}

	show(chat(100, 200)) // opens at the bottom
	if !atBottom() {
		t.Fatal("a newly shown chat should start at the bottom")
	}
	show(chat(100, 201)) // at the bottom, a new message: follows it
	if !atBottom() {
		t.Fatal("at the bottom, the view should follow new messages")
	}

	textView.ScrollTo(20, 0)
	textView.Draw(scr)
	before := top()
	show(chat(100, 202))                           // a new message while scrolled up
	show(append(chat(60, 100), chat(100, 202)...)) // older history synced in
	if got := top(); got != before {
		t.Fatalf("the view moved: %s, was %s", got, before)
	}
	if atBottom() {
		t.Fatal("scrolled up, but the redraw went to the bottom")
	}

	// another chat opens at its bottom
	other := []messages.Message{{Id: "x", ChatId: "d@s.whatsapp.net", Text: "hi", Timestamp: 1700000000}}
	show(other)
	if !atBottom() {
		t.Fatal("switching chats should show the bottom")
	}
}
