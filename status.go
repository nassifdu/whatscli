package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
)

// The Status entry pinned to the top of the chat list opens a feed of the
// last day's statuses: unseen ones first, grouped by person (whoever posted
// most recently on top), then the ones already seen. Opening the feed marks
// them seen here only; the people who posted aren't told.

// statuses that were new when the feed was opened stay in "new" until it is
// opened again (the store marks them seen right away)
var statusNewIds = map[string]bool{}

// it also returns the statuses in the order shown (message selection moves
// through them in that order)
func renderStatusFeed(msgs []messages.Message, width int) (string, []messages.Message) {
	cutoff := uint64(time.Now().Add(-messages.StatusLifetime).Unix())
	var fresh, seen []messages.Message
	for _, m := range msgs {
		if m.Timestamp <= cutoff {
			continue
		}
		if m.Unread {
			statusNewIds[m.Id] = true
		}
		if statusNewIds[m.Id] {
			fresh = append(fresh, m)
		} else {
			seen = append(seen, m)
		}
	}
	var b strings.Builder
	if len(fresh)+len(seen) == 0 {
		b.WriteString(systemLine("no statuses in the last 24 hours") + "\n")
		return b.String(), nil
	}
	var shown []messages.Message
	if len(fresh) > 0 {
		b.WriteString(dayRule("new", width) + "\n")
		shown = writeStatusGroups(&b, fresh, width)
	}
	if len(seen) > 0 {
		if len(fresh) > 0 {
			b.WriteString("\n")
		}
		b.WriteString(dayRule("seen", width) + "\n")
		shown = append(shown, writeStatusGroups(&b, seen, width)...)
	}
	k := config.Config.Keymap
	b.WriteString("\n" + systemLine(keyLabel(k.FocusMessages)+" to select one, then "+k.MessageOpen+" opens it, "+k.MessageReply+" replies in their chat") + "\n")
	return b.String(), shown
}

// one block per person, newest poster first, their statuses in order
func writeStatusGroups(b *strings.Builder, msgs []messages.Message, width int) []messages.Message {
	byPerson := map[string][]messages.Message{}
	var order []string
	for _, m := range msgs {
		who := m.ContactId
		if m.FromMe {
			who = "me"
		}
		if _, ok := byPerson[who]; !ok {
			order = append(order, who)
		}
		byPerson[who] = append(byPerson[who], m)
	}
	latest := func(who string) uint64 {
		l := byPerson[who]
		return l[len(l)-1].Timestamp
	}
	sort.SliceStable(order, func(i, j int) bool { return latest(order[i]) > latest(order[j]) })
	var shown []messages.Message
	for _, who := range order {
		list := byPerson[who]
		for i := range list {
			writeStatus(b, &list[i], i+1, len(list), width)
		}
		shown = append(shown, list...)
	}
	return shown
}

func writeStatus(b *strings.Builder, m *messages.Message, n, of, width int) {
	t := config.T
	name, color := "You", t.Me
	if !m.FromMe {
		name, color = senderName(m), senderColor(m.ContactId)
	}
	when := time.Unix(int64(m.Timestamp), 0)
	stamp := when.Format("15:04")
	if !sameDay(m.Timestamp, uint64(time.Now().Unix())) {
		stamp = "yesterday " + stamp
	}
	if of > 1 {
		stamp += fmt.Sprintf(" · %d of %d", n, of)
	}
	b.WriteString("\n" + fg(color) + "[::b]" + tview.Escape(name) + "[::B][-] " + fg(t.Muted) + stamp + "[-]\n")

	inner := width - 1
	var lines []string
	caption := tview.Escape(clean(stripMediaPrefix(m.Text)))
	switch {
	case m.Kind == messages.MessageKindText:
		lines = statusCard(m, inner)
	case m.Kind == messages.MessageKindImage || m.Kind == messages.MessageKindVideo:
		if art := imageArt(m, inner); art != "" {
			lines = strings.Split(art, "\n")
			if m.Kind == messages.MessageKindVideo {
				lines = append(lines, fg(t.Accent2)+"▶ video[-]")
			}
			if caption != "" {
				lines = append(lines, tview.WordWrap(caption, inner)...)
			}
			break
		}
		fallthrough
	default:
		lines = tview.WordWrap(messageBody(m), inner)
	}
	if len(lines) == 0 {
		lines = []string{""}
	}
	lines[0] = `["` + m.Id + `"]` + lines[0]
	lines[len(lines)-1] += `[""]`
	b.WriteString(strings.Join(lines, "\n") + "\n")
}

// a text status: its text centred on its own background colour, as WhatsApp
// shows it
func statusCard(m *messages.Message, max int) []string {
	w := 32
	if w > max {
		w = max
	}
	bg, fgc := "#3d6b6b", "#f0ead8"
	if ext := m.RawMessage.GetExtendedTextMessage(); ext != nil {
		if a := ext.GetBackgroundArgb(); a != 0 {
			bg = fmt.Sprintf("#%06x", a&0xffffff)
		}
		if a := ext.GetTextArgb(); a != 0 {
			fgc = fmt.Sprintf("#%06x", a&0xffffff)
		}
	}
	text := tview.Escape(clean(m.Text))
	var body []string
	for _, para := range strings.Split(text, "\n") {
		body = append(body, tview.WordWrap(para, w-4)...)
	}
	row := func(s string) string {
		sw := tview.TaggedStringWidth(s)
		left := (w - sw) / 2
		if left < 0 {
			left = 0
		}
		right := w - sw - left
		if right < 0 {
			right = 0
		}
		return "[" + fgc + ":" + bg + ":b]" + strings.Repeat(" ", left) + s + strings.Repeat(" ", right) + "[-:-:-]"
	}
	lines := []string{row("")}
	for _, l := range body {
		lines = append(lines, row(strings.TrimSpace(l)))
	}
	return append(lines, row(""))
}

// the name shown above someone's message: the same name the chat list
// uses (yours for them from the address book), else their own (push) name,
// else "~ number" like WhatsApp
func senderName(msg *messages.Message) string {
	name := clean(msg.ContactName)
	if !hasLetter(name) || strings.Contains(name, "@") {
		name = clean(msg.ContactShort)
	}
	if !hasLetter(name) || strings.Contains(name, "@") {
		name = "~ " + bareID(clean(msg.ContactShort))
	}
	return name
}
