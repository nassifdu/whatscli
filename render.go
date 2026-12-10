package main

import (
	"hash/fnv"
	"strings"
	"time"
	"unicode"

	"github.com/normen/whatscli/config"
	"github.com/normen/whatscli/messages"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"
)

// Rendering in the style of agent CLIs: no boxes, one accent, muted
// secondary text, and messages grouped under the sender's name.

const groupGap = 5 * 60 // seconds between messages that still share a header

// fg returns an opening colour tag for a theme colour
func fg(c string) string {
	return "[" + config.Tag(c) + "]"
}

// stable colour per sender, picked from the theme's sender palette
func senderColor(id string) string {
	pal := config.T.Senders
	if len(pal) == 0 {
		return config.T.Accent2
	}
	h := fnv.New32a()
	h.Write([]byte(id))
	return pal[h.Sum32()%uint32(len(pal))]
}

func dayLabel(t time.Time) string {
	now := time.Now()
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return "Today"
	}
	yest := now.AddDate(0, 0, -1)
	if y, m, d := yest.Date(); y1 == y && m1 == m && d1 == d {
		return "Yesterday"
	}
	if y1 == y2 {
		return t.Format("Mon 2 Jan")
	}
	return t.Format("2 Jan 2006")
}

func sameDay(a, b uint64) bool {
	ta, tb := time.Unix(int64(a), 0), time.Unix(int64(b), 0)
	return ta.Format("2006-01-02") == tb.Format("2006-01-02")
}

// a centred dim rule with a label: ──────── Today ────────
func dayRule(label string, width int) string {
	label = " " + label + " "
	side := (width - uniseg.StringWidth(label)) / 2
	if side < 2 {
		side = 2
	}
	if side > 24 {
		side = 24
	}
	pad := strings.Repeat(" ", (width-2*side-uniseg.StringWidth(label))/2)
	if width-2*side-uniseg.StringWidth(label) < 0 {
		pad = ""
	}
	rule := strings.Repeat("─", side)
	return fg(config.T.Subtle) + pad + rule + fg(config.T.Muted) + label + fg(config.T.Subtle) + rule + "[-]"
}

var mediaLabels = map[messages.MessageKind][2]string{
	messages.MessageKindImage:    {"▣", "image"},
	messages.MessageKindVideo:    {"▶", "video"},
	messages.MessageKindAudio:    {"♪", "audio"},
	messages.MessageKindDocument: {"▤", "document"},
}

// strips the "[IMAGE] " style prefix the session manager adds to media text
func stripMediaPrefix(text string) string {
	for _, p := range []string{"[IMAGE]", "[VIDEO]", "[AUDIO]", "[DOCUMENT]", "[FILE]"} {
		if strings.HasPrefix(text, p) {
			return strings.TrimSpace(strings.TrimPrefix(text, p))
		}
	}
	return text
}

// message body as tagged text (before wrapping)
func messageBody(msg *messages.Message) string {
	if m, ok := mediaLabels[msg.Kind]; ok {
		rest := tview.Escape(clean(stripMediaPrefix(msg.Text)))
		label := fg(config.T.Accent2) + m[0] + " " + m[1] + "[-]"
		if rest != "" {
			return label + "  " + rest
		}
		return label
	}
	if msg.Text == "[message revoked]" {
		return fg(config.T.Muted) + "[::i]message deleted[::I][-]"
	}
	return tview.Escape(clean(msg.Text))
}

// Emoji written with the emoji variation selector (U+FE0F), like 🖥️ or ❤️,
// are one column wide to tcell but two to tview and most terminals. That
// mismatch shifts rows and leaves stray characters behind, so drop it.
func clean(s string) string {
	return strings.ReplaceAll(s, "\uFE0F", "")
}

// cuts a plain string to at most w screen columns, adding … when cut
func truncate(s string, w int) string {
	if uniseg.StringWidth(s) <= w {
		return s
	}
	out, used := "", 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		cw := g.Width()
		if used+cw > w-1 {
			break
		}
		out += g.Str()
		used += cw
	}
	return out + "…"
}

// two-column delivery mark for your own messages
func statusMark(st messages.MessageStatus) string {
	t := config.T
	set, ok := config.ReceiptStyles[config.Config.Ui.Receipts]
	if !ok {
		set = config.ReceiptStyles["circles"]
	}
	switch st {
	case messages.StatusPending:
		return fg(t.Muted) + "◌[-]"
	case messages.StatusSent:
		return fg(t.Muted) + set[0] + "[-]"
	case messages.StatusDelivered:
		// checks only differ by colour, so delivered is brighter than sent
		if set[0] == set[1] {
			return fg(t.Fg) + set[1] + "[-]"
		}
		return fg(t.Muted) + set[1] + "[-]"
	case messages.StatusRead, messages.StatusPlayed:
		return fg(t.Accent) + set[2] + "[-]"
	}
	return " "
}

// background tag for your own message blocks ("" when the theme has none)
func panelBg() string {
	if config.T.Panel == "" {
		return ""
	}
	return "[:" + config.T.Panel + "]"
}

// one line of a message block: plain for others; for your own messages a
// tinted panel with an accent bar, padded to the full width
func blockLine(mine bool, content string, width int) string {
	if !mine {
		return content + "\n"
	}
	pad := width - 2 - tview.TaggedStringWidth(content)
	if pad < 0 {
		pad = 0
	}
	return panelBg() + fg(config.T.Me) + "┃[-] " + content + strings.Repeat(" ", pad) + "[-:-]\n"
}

// renders one message; prev is the message shown just before it (or nil)
func renderMessage(prev, msg *messages.Message, width int) string {
	var b strings.Builder
	t := config.T
	mine := msg.FromMe
	newDay := prev == nil || !sameDay(prev.Timestamp, msg.Timestamp)
	if newDay {
		if prev != nil {
			b.WriteString("\n")
		}
		b.WriteString(dayRule(dayLabel(time.Unix(int64(msg.Timestamp), 0)), width))
		b.WriteString("\n")
	}
	newGroup := newDay || prev.FromMe != msg.FromMe || prev.ContactId != msg.ContactId ||
		msg.Timestamp > prev.Timestamp+groupGap
	stamp := time.Unix(int64(msg.Timestamp), 0).Format("15:04")
	if newGroup {
		b.WriteString("\n")
		if mine {
			b.WriteString(blockLine(true, fg(t.Me)+"[::b]You[::B][-] "+fg(t.Muted)+stamp+"[-]", width))
		} else {
			name := clean(msg.ContactShort)
			if !hasLetter(name) {
				name = clean(msg.ContactName)
			}
			if !hasLetter(name) || strings.Contains(name, "@") {
				// what WhatsApp shows for an unsaved contact: ~ and a number
				name = "~ " + bareID(clean(msg.ContactShort))
			}
			b.WriteString(fg(senderColor(msg.ContactId)) + "[::b]" + tview.Escape(name) + "[::B][-] " + fg(t.Muted) + stamp + "[-]\n")
		}
	}
	// your own messages: bar, space, 1-column delivery mark, space;
	// other people's start at the left edge under their coloured name
	inner := width - 1
	ind := ""
	if mine {
		inner = width - 5
		ind = "  "
	}
	if inner < 10 {
		inner = 10
	}
	if msg.Forwarded {
		b.WriteString(blockLine(mine, ind+fg(t.Muted)+"[::i]↪ forwarded[::I][-]", width))
	}
	if msg.QuotedId != "" {
		name := clean(msg.QuotedName)
		if name == "" {
			name = "message"
		}
		quote := clean(strings.Join(strings.Fields(stripMediaPrefix(msg.QuotedText)), " "))
		room := inner - uniseg.StringWidth(name) - 3
		if room < 4 {
			room = 4
		}
		b.WriteString(blockLine(mine, ind+fg(t.Subtle)+"▎[-] "+fg(senderColor(msg.QuotedSender))+tview.Escape(name)+"[-] "+
			fg(t.Muted)+tview.Escape(truncate(quote, room))+"[-]", width))
	}
	first := true
	paras := strings.Split(messageBody(msg), "\n")
	for i, para := range paras {
		lines := tview.WordWrap(para, inner)
		if len(lines) == 0 {
			lines = []string{""}
		}
		for j, line := range lines {
			gutter := ind
			if mine && first {
				gutter = statusMark(msg.Status) + " "
			}
			content := gutter + strings.TrimRight(line, " ")
			if first {
				content = gutter + `["` + msg.Id + `"]` + strings.TrimRight(line, " ")
			}
			last := i == len(paras)-1 && j == len(lines)-1
			if last {
				content += `[""]`
			}
			b.WriteString(blockLine(mine, content, width))
			first = false
		}
	}
	return b.String()
}

func renderMessages(msgs []messages.Message, width int) string {
	var b strings.Builder
	for i := range msgs {
		var prev *messages.Message
		if i > 0 {
			prev = &msgs[i-1]
		}
		b.WriteString(renderMessage(prev, &msgs[i], width))
	}
	return b.String()
}

// a system line: · connecting…
func systemLine(txt string) string {
	return fg(config.T.Muted) + "· " + txt + "[-]"
}

func errorLine(txt string) string {
	return fg(config.T.Err) + "✗ " + txt + "[-]"
}

// help rows: key in accent, description muted, aligned
type helpRow struct{ key, desc string }

func helpSection(title string, rows []helpRow) string {
	var b strings.Builder
	b.WriteString("\n" + fg(config.T.Fg) + "[::b]" + title + "[::B][-]\n")
	w := 0
	for _, r := range rows {
		if l := uniseg.StringWidth(r.key); l > w {
			w = l
		}
	}
	for _, r := range rows {
		pad := strings.Repeat(" ", w-uniseg.StringWidth(r.key)+2)
		b.WriteString("  " + fg(config.T.Accent) + tview.Escape(r.key) + "[-]" + pad + fg(config.T.Muted) + tview.Escape(r.desc) + "[-]\n")
	}
	return b.String()
}

// key hint for the footer: key in accent, label muted
func hint(key, label string) string {
	return fg(config.T.Accent) + key + "[-] " + fg(config.T.Muted) + label + "[-]"
}

func joinHints(h ...string) string {
	return strings.Join(h, fg(config.T.Subtle)+"  ·  [-]")
}

// lower-cases cbind key names for display: "Ctrl+b" -> "^b"
func keyLabel(k string) string {
	if strings.HasPrefix(k, "Ctrl+") {
		return "^" + strings.ToLower(strings.TrimPrefix(k, "Ctrl+"))
	}
	return strings.ToLower(k)
}

func chatSubtitle(c messages.Chat) string {
	switch {
	case c.IsGroup:
		return "group"
	case strings.HasSuffix(c.Id, "@newsletter"):
		return "channel"
	case strings.HasSuffix(c.Id, messages.CONTACTSUFFIX):
		return "+" + strings.TrimSuffix(c.Id, messages.CONTACTSUFFIX)
	}
	return "contact"
}

// names like "." or "~" say nothing: prefer the full name then
func hasLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// display name for a chat; falls back to the id without its @server part
func chatName(c messages.Chat) string {
	if c.Name != "" && !strings.Contains(c.Name, "@") {
		return clean(c.Name)
	}
	id := c.Id
	if i := strings.Index(id, "@"); i >= 0 {
		id = id[:i]
	}
	if strings.HasSuffix(c.Id, messages.CONTACTSUFFIX) {
		return "+" + id
	}
	return id
}

// one-line preview of a chat's last message for the chat list
func chatPreview(c messages.Chat) string {
	if c.Preview == "" {
		return tview.Escape(chatSubtitle(c))
	}
	p := strings.Join(strings.Fields(clean(stripMediaPrefix(c.Preview))), " ")
	if p == "" { // media without a caption
		for _, m := range mediaLabels {
			if strings.HasPrefix(c.Preview, "["+strings.ToUpper(m[1])+"]") {
				p = m[0] + " " + m[1]
			}
		}
	}
	if c.PreviewFromMe {
		p = "you: " + p
	}
	return tview.Escape(p)
}

// "12345:26@lid" → "12345" (the user part of a JID, without device)
func bareID(s string) string {
	if i := strings.IndexAny(s, ":@"); i >= 0 {
		return s[:i]
	}
	return s
}
