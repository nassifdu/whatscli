package main

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
)

func TestTintSelectedChat(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	scr.Init()
	scr.SetSize(30, 10)
	chatList = tview.NewList().ShowSecondaryText(true)
	chatList.SetBorderPadding(0, 0, 1, 1)
	chatList.SetRect(0, 0, 30, 10)
	chatItems = []messages.Chat{{Id: "a", Name: "A"}, {Id: "b", Name: "Bé 😀"}, {Id: "c", Name: "C"}}
	for _, c := range chatItems {
		m, s := chatItemText(c, false)
		chatList.AddItem(m, s, 0, nil)
	}
	currentReceiver = chatItems[1]
	chatList.Draw(scr)
	tintSelectedChat(scr)
	panel := panelColor()
	for y := 0; y < 6; y++ {
		_, _, st, _ := scr.GetContent(29, y)
		_, bg, _ := st.Decompose()
		if (bg == panel) != (y == 2 || y == 3) {
			t.Fatalf("row %d tinted=%v", y, bg == panel)
		}
	}
	_, _, st, _ := scr.GetContent(0, 2)
	if _, bg, _ := st.Decompose(); bg != panel {
		t.Fatal("left padding not tinted")
	}
}
