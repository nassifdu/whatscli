package main

import (
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
)

// mouse behaviour on top of tview's own (wheel scrolling, list clicks,
// cursor placement in the input):
//   - clicking a chat opens it and leaves the keyboard in the input
//   - clicking a message selects it (its keys show under the input),
//     clicking empty space goes back to the input
//   - double-clicking a message opens its attachment or plays/stops its audio
//   - clicking anywhere in the input panel focuses the input
//
// tview calls a mouse capture before checking where the event happened, so
// every capture checks its own rectangle first.
func setupMouse() {
	chatList.SetMouseCapture(func(action tview.MouseAction, event *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		if !chatList.InRect(event.Position()) {
			return action, event
		}
		// the wheel scrolls the list freely, away from the open chat
		if action == tview.MouseScrollUp || action == tview.MouseScrollDown {
			offset, _ := chatList.GetOffset()
			if action == tview.MouseScrollUp {
				offset--
			} else {
				offset++
			}
			scrollChatList(offset)
			return tview.MouseConsumed, nil
		}
		if action == tview.MouseLeftClick {
			// after the list has handled the click (and taken focus)
			go app.QueueUpdateDraw(func() {
				ResetMsgSelection()
				app.SetFocus(textInput)
			})
		}
		return action, event
	})

	textView.SetMouseCapture(func(action tview.MouseAction, event *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		if !textView.InRect(event.Position()) {
			return action, event
		}
		switch action {
		case tview.MouseLeftDoubleClick:
			// on a waveform the first click already started playing there
			if _, ok := waveformAt(event.Position()); ok {
				return action, nil
			}
			// the first click already selected the message
			if hls := textView.GetHighlights(); len(hls) > 0 {
				sessionManager.CommandChannel <- messages.Command{Name: "open", Params: []string{hls[0]}}
			}
			return action, nil
		case tview.MouseLeftClick:
			if frac, ok := waveformAt(event.Position()); ok {
				// after the click has selected the message
				go app.QueueUpdateDraw(func() {
					if hls := textView.GetHighlights(); len(hls) > 0 {
						for _, m := range curRegions {
							if m.Id == hls[0] && m.Kind == messages.MessageKindAudio {
								seekAudio(m, frac)
							}
						}
					}
				})
				return action, event
			}
			go app.QueueUpdateDraw(func() {
				if len(textView.GetHighlights()) == 0 {
					app.SetFocus(textInput)
				}
			})
		}
		return action, event
	})

	// shows the selected message's keys in the line under the input
	textView.SetHighlightedFunc(func(added, removed, remaining []string) {
		if len(added) == 0 && len(remaining) == 0 {
			updateInputMeta()
			return
		}
		id := ""
		if len(added) > 0 {
			id = added[0]
		} else {
			id = remaining[0]
		}
		inputMeta.SetText(selectionHints(id))
	})

	inputRow.SetMouseCapture(func(action tview.MouseAction, event *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		if action == tview.MouseLeftDown && inputRow.InRect(event.Position()) {
			if len(textView.GetHighlights()) > 0 {
				textView.Highlight()
			}
			app.SetFocus(textInput)
		}
		return action, event
	})
}

// the keys that act on the selected message
func selectionHints(id string) string {
	k := config.Config.Keymap
	var msg *messages.Message
	for i := range curRegions {
		if curRegions[i].Id == id {
			msg = &curRegions[i]
			break
		}
	}
	h := []string{}
	if msg != nil {
		switch {
		case msg.Kind == messages.MessageKindAudio || strings.HasPrefix(msg.MimeType, "audio/"):
			h = append(h, hint(k.MessageOpen, "play/stop"), hint(k.MessageSpeed, speedLabel()), hint(k.MessageDownload, "save"))
		case msg.Kind == messages.MessageKindImage:
			h = append(h, hint(k.MessageOpen, "open"), hint(k.MessageShow, "show"), hint(k.MessageDownload, "save"))
		case msg.Kind == messages.MessageKindVideo || msg.Kind == messages.MessageKindDocument:
			h = append(h, hint(k.MessageOpen, "open"), hint(k.MessageDownload, "save"))
		case urlInText(msg.Text):
			h = append(h, hint(k.MessageUrl, "open link"))
		}
	}
	if k.MessageReply != "" {
		h = append(h, hint(k.MessageReply, "reply"))
	}
	if k.MessageReact != "" {
		h = append(h, hint(k.MessageReact, "react"))
	}
	h = append(h, hint(k.MessageInfo, "info"), hint("esc", "back"))
	return joinHints(h...)
}

func urlInText(s string) bool {
	return strings.Contains(s, "http://") || strings.Contains(s, "https://")
}

// where in a waveform (0 to 1) a click at x, y landed: waveforms are the
// only braille on screen, so the run of braille around x is the waveform
func waveformAt(x, y int) (float64, bool) {
	if lastScreen == nil {
		return 0, false
	}
	isBraille := func(x int) bool {
		r, _, _, _ := lastScreen.GetContent(x, y)
		return r >= 0x2800 && r <= 0x28FF
	}
	if !isBraille(x) {
		return 0, false
	}
	x0, _, w, _ := textView.GetInnerRect()
	start, end := x, x
	for start > x0 && isBraille(start-1) {
		start--
	}
	for end < x0+w-1 && isBraille(end+1) {
		end++
	}
	return float64(x-start) / float64(end-start+1), true
}
